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

// cost folds a log and returns its time and the bytes it allocated.
func cost(t *testing.T, log []json.RawMessage, lim validate.Limits) (time.Duration, uint64) {
	t.Helper()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	if _, err := Fold(log, lim); err != nil {
		t.Fatal(err)
	}
	d := time.Since(start)
	runtime.ReadMemStats(&after)
	return d, after.TotalAlloc - before.TotalAlloc
}

// Folding a streamed entity costs time and memory linear in its chunks: ten times the chunks cost at most
// about fifteen times as much, for text deltas, content entries, tool content and terminal output alike.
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
			cost(t, small, lim) // warm up
			ts, bs := cost(t, small, lim)
			tl, bl := cost(t, large, lim)
			tr, br := float64(tl)/float64(ts), float64(bl)/float64(bs)
			t.Logf("%s: time %v -> %v (%.1fx), bytes %d -> %d (%.1fx)", shape, ts, tl, tr, bs, bl, br)
			if tr > 15 || br > 15 {
				t.Errorf("10x the chunks cost %.1fx the time and %.1fx the bytes", tr, br)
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
