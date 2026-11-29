package fold

import (
	"encoding/json"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/Bowl42/agentwire/validate"
)

// streamed builds a log that streams one entity in n chunks of the given shape.
func streamed(shape string, n int) []json.RawMessage {
	log := []json.RawMessage{json.RawMessage(`{"agentwire":1,"namespace":"t","sessionId":"n:s","history":"exact"}`)}
	seq := 0
	add := func(u string) {
		seq++
		log = append(log, json.RawMessage(fmt.Sprintf(`{"seq":"%d","update":%s}`, seq, u)))
	}
	add(`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"running","promptMessageId":"n:u1"}`)
	add(`{"sessionUpdate":"step_update","stepId":"n:s1","turnId":"n:t1","status":"running"}`)
	switch shape {
	case "delta":
		add(`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","content":{"kind":"part","part":{"type":"text","text":""}}}`)
		for i := 0; i < n; i++ {
			add(`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","delta":{"text":"word \"x\""}}`)
		}
	case "content":
		for i := 0; i < n; i++ {
			add(`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","content":{"kind":"part","part":{"type":"text","text":"word x"}}}`)
		}
	case "tool":
		add(`{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","name":"t","status":"in_progress"}`)
		for i := 0; i < n; i++ {
			add(`{"sessionUpdate":"tool_call_content_chunk","toolCallId":"n:c1","content":{"type":"content","content":{"kind":"part","part":{"type":"text","text":"line"}}}}`)
		}
	case "terminal":
		add(`{"sessionUpdate":"terminal_update","terminalId":"n:x1","command":"run"}`)
		for i := 0; i < n; i++ {
			add(`{"sessionUpdate":"terminal_output_chunk","terminalId":"n:x1","data":"out\n"}`)
		}
	}
	return log
}

// cost folds a log runs times and returns the fastest fold's time, and the bytes and the allocations
// the first fold made. The fastest of several runs is the time the fold takes when nothing else on the
// machine interferes; the allocations are the same on every run.
func cost(t *testing.T, log []json.RawMessage, lim validate.Limits, runs int) (time.Duration, uint64, uint64) {
	t.Helper()
	var best time.Duration
	var bytes, allocs uint64
	for i := 0; i < runs; i++ {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		if _, err := Fold(log, lim); err != nil {
			t.Fatal(err)
		}
		d := time.Since(start)
		runtime.ReadMemStats(&after)
		if i == 0 {
			best, bytes, allocs = d, after.TotalAlloc-before.TotalAlloc, after.Mallocs-before.Mallocs
		}
		best = min(best, d)
	}
	return best, bytes, allocs
}

// Folding a streamed entity costs memory and time linear in its chunks, for text deltas, content entries,
// tool content and terminal output alike: ten times the chunks allocate at most fifteen times the bytes
// and the allocations, and take at most thirty times the time. Allocations measure the work exactly, so
// their bound is tight; time, even the fastest of several runs, varies with what else the machine runs,
// so its bound is looser, still well below the hundredfold of a fold quadratic in its chunks. -short
// leaves the time out.
func TestStreamingFoldScalesLinearly(t *testing.T) {
	lim := validate.Defaults()
	lim.ListEntries = validate.Table["ListEntries"].Hard // content entries stay under the list bound
	for _, shape := range []string{"delta", "content", "tool", "terminal"} {
		t.Run(shape, func(t *testing.T) {
			n := 2000
			if shape == "content" {
				n = 1500 // ten times stays within the list bound's hard limit
			}
			small, large := streamed(shape, n), streamed(shape, 10*n)
			cost(t, small, lim, 1) // warm up
			ts, bs, as := cost(t, small, lim, 5)
			tl, bl, al := cost(t, large, lim, 5)
			tr, br, ar := float64(tl)/float64(ts), float64(bl)/float64(bs), float64(al)/float64(as)
			t.Logf("%s: bytes %d -> %d (%.1fx), allocations %d -> %d (%.1fx), time %v -> %v (%.1fx)",
				shape, bs, bl, br, as, al, ar, ts, tl, tr)
			if br > 15 || ar > 15 {
				t.Errorf("10x the chunks allocate %.1fx the bytes and %.1fx the allocations", br, ar)
			}
			if !testing.Short() && tr > 30 {
				t.Errorf("10x the chunks take %.1fx the time", tr)
			}
		})
	}
}

// checkSizes verifies the folder's size accounting against a full measure: every entity's recorded size
// is its canonical size (RFC 8785), and the total is their sum (§20.7).
func checkSizes(f *Folder) error {
	sum := 0
	for kind, m := range f.ents {
		for id, e := range m {
			r := Ref{Kind: kind, ID: id}
			if got, want := f.sizes[r], int(canonicalSize(e)); got != want {
				return fmt.Errorf("%s %s: recorded %d bytes, canonical %d", kind, id, got, want)
			}
			sum += f.sizes[r]
		}
	}
	if sum != f.total {
		return fmt.Errorf("total %d, entities sum to %d", f.total, sum)
	}
	if want := int(canonicalSize(f.session)); f.sessionSize != want {
		return fmt.Errorf("session: recorded %d bytes, canonical %d", f.sessionSize, want)
	}
	return nil
}

// The incremental accounting matches the full measure on streamed logs, within and past their bounds.
func TestStreamedSizesExact(t *testing.T) {
	low, err := validate.WithOverrides(map[string]int64{"ToolContentItems": 50, "Output": 400, "ListEntries": 100,
		"TextPart": 600})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		shape string
		lim   validate.Limits
	}{{"delta", validate.Defaults()}, {"content", validate.Defaults()}, {"tool", validate.Defaults()},
		{"terminal", validate.Defaults()}, {"delta", low}, {"content", low}, {"tool", low}, {"terminal", low}} {
		shape := c.shape
		log := streamed(shape, 300)
		f, err := New(log[0], c.lim)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range log[1:] {
			f.Feed(e)
		}
		if err := checkSizes(f); err != nil {
			t.Errorf("%s: %v", shape, err)
		}
	}
}

// Removing a plan entry and removing a plan change the plan's size; the accounting follows.
func TestPlanRemovalSizes(t *testing.T) {
	log := []json.RawMessage{
		json.RawMessage(`{"agentwire":1,"namespace":"t","sessionId":"n:s","history":"exact"}`),
		json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"plan_update","planId":"n:p1","type":"items","entries":[{"id":"n:e1","content":"a","status":"pending"},{"id":"n:e2","content":"b","status":"pending"}]}}`),
		json.RawMessage(`{"seq":"2","update":{"sessionUpdate":"plan_entry_removed","planId":"n:p1","entryId":"n:e1"}}`),
		json.RawMessage(`{"seq":"3","update":{"sessionUpdate":"plan_removed","planId":"n:p1"}}`),
	}
	f, err := New(log[0], validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range log[1:] {
		f.Feed(e)
		if err := checkSizes(f); err != nil {
			t.Fatalf("after %s: %v", e, err)
		}
	}
}
