package claudecode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

// cutAfter returns the stream lines up to and including the first one for which keep is true.
func cutAfter(t *testing.T, lines []Line, keep func(m map[string]any) bool) []Line {
	t.Helper()
	for i, l := range lines {
		if keep(decodeObj(t, l.Line)) {
			return lines[:i+1]
		}
	}
	t.Fatal("no line to cut at")
	return nil
}

func delta(kind string, index int) func(map[string]any) bool {
	return func(m map[string]any) bool {
		ev, _ := m["event"].(map[string]any)
		d, _ := ev["delta"].(map[string]any)
		n, _ := ev["index"].(json.Number)
		return ev["type"] == "content_block_delta" && d["type"] == kind && string(n) == itoa(index)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

// entries returns the decoded log's updates.
func updates(t *testing.T, log []json.RawMessage) []map[string]any {
	var out []map[string]any
	for _, e := range log[1:] {
		out = append(out, decodeObj(t, e)["update"].(map[string]any))
	}
	return out
}

func hasLoss(t *testing.T, log []json.RawMessage, kind string) bool {
	for _, u := range updates(t, log) {
		if u["sessionUpdate"] == "loss" && u["kind"] == kind {
			return true
		}
	}
	return false
}

// A capture that ends inside a block is truncated input: the open decoder is ended, the loss recorded and
// the step and its open entities left incomplete, never passed off as whole.
func TestStreamCutMidText(t *testing.T) {
	lines := cutAfter(t, streamLines(t), delta("text_delta", 1))
	log, err := (Codec{}).DecodeStream(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "unreadable") {
		t.Fatal("no unreadable loss for a stream cut mid-text")
	}
	_, state, proj := folded(t, log)
	step := state["entities"].(map[string]any)["step"].(map[string]any)
	for id, s := range step {
		if s.(map[string]any)["incomplete"] != true || s.(map[string]any)["status"] == "completed" {
			t.Errorf("step %s: %v", id, s)
		}
	}
	cut := state["entities"].(map[string]any)["message"].(map[string]any)[blockID("msg_slice_01", 1)]
	if cut == nil || cut.(map[string]any)["incomplete"] != true {
		t.Errorf("the cut text block: %v", cut)
	}
	if proj["complete"] != false {
		t.Fatal("projection complete over a truncated stream")
	}
}

// The same for a cut inside a tool call's streamed arguments.
func TestStreamCutMidToolArguments(t *testing.T) {
	lines := cutAfter(t, streamLines(t), delta("input_json_delta", 3))
	log, err := (Codec{}).DecodeStream(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "unreadable") {
		t.Fatal("no unreadable loss for a stream cut mid-arguments")
	}
	_, state, proj := folded(t, log)
	call := only(t, state["entities"].(map[string]any)["toolCall"])
	if call["incomplete"] != true {
		t.Fatalf("tool call %v", call)
	}
	if proj["complete"] != false {
		t.Fatal("projection complete over a truncated stream")
	}
}

// A transcript may be read while Claude Code still writes it: its end does not complete the last turn.
func TestTranscriptEndKeepsTurnRunning(t *testing.T) {
	_, tr := decodeBoth(t)
	_, state, _ := folded(t, tr)
	if turn := only(t, state["entities"].(map[string]any)["turn"]); turn["status"] != "running" {
		t.Fatalf("turn %v", turn)
	}
}

// Step output is written once per step, whole, so the log grows linearly with the blocks.
func TestStepOutputWrittenOnce(t *testing.T) {
	s, tr := decodeBoth(t)
	for name, log := range map[string][]json.RawMessage{"stream": s, "transcript": tr} {
		writes := map[string]int{}
		size := map[string]int{}
		for _, u := range updates(t, log) {
			if u["sessionUpdate"] == "step_update" && u["output"] != nil {
				writes[str(u["stepId"])]++
				size[str(u["stepId"])] = len(u["output"].([]any))
			}
		}
		if len(writes) != 2 {
			t.Errorf("%s: output written for %d steps", name, len(writes))
		}
		total := 0
		for id, n := range writes {
			if n != 1 {
				t.Errorf("%s: step %s output written %d times", name, id, n)
			}
			total += size[id]
		}
		if total != 5 {
			t.Errorf("%s: %d output refs, want 5", name, total)
		}
	}
}

func limits(t *testing.T, m map[string]int64) validate.Limits {
	t.Helper()
	l, err := validate.WithOverrides(m)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// What the codec keeps is bounded, and over a bound it fails rather than growing or truncating silently.
func TestCodecBounds(t *testing.T) {
	if _, err := (Codec{Limits: limits(t, map[string]int64{"LiveEntities": 1})}).DecodeStream(streamLines(t)); err == nil {
		t.Error("two steps decoded under a one-entity bound")
	}
	if _, err := (Codec{Limits: limits(t, map[string]int64{"EncodedUpdate": 300})}).DecodeStream(streamLines(t)); err == nil {
		t.Error("entries over the encoded-update bound written")
	}
	deep := `{"type":"x","sessionId":"s","a":` + strings.Repeat("[", 70) + strings.Repeat("]", 70) + `}`
	if _, err := (Codec{}).DecodeTranscript([]json.RawMessage{json.RawMessage(deep)}); err == nil {
		t.Error("a line deeper than the JSON depth bound accepted")
	}
	var keys []string
	for i := 0; i < 1100; i++ {
		keys = append(keys, `"k`+itoa(i)+`":0`)
	}
	wide := `{"type":"x","sessionId":"s",` + strings.Join(keys, ",") + `}`
	if _, err := (Codec{}).DecodeTranscript([]json.RawMessage{json.RawMessage(wide)}); err == nil {
		t.Error("an object over the object-key bound accepted")
	}
}

// Without stream events a live fragment's block index is only its position, which is not evidence: the log
// is labelled partial.
func TestLiveIndexWithoutStreamEvents(t *testing.T) {
	var lines []Line
	for _, l := range streamLines(t) {
		if decodeObj(t, l.Line)["type"] != "stream_event" {
			lines = append(lines, l)
		}
	}
	log, err := (Codec{}).DecodeStream(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log[0]), `"history":"partial"`) {
		t.Fatalf("header %s", log[0])
	}
}

// A fragment that arrives with no block open has no evidenced index either.
func TestLiveFragmentOutsideItsBlock(t *testing.T) {
	lines := streamLines(t)
	var frag int = -1
	for i, l := range lines {
		m := decodeObj(t, l.Line)
		if m["type"] == "assistant" && strings.Contains(string(l.Line), "It writes one file.") {
			frag = i
		}
	}
	moved := append([]Line{}, lines[:frag]...)
	rest := lines[frag+1:]
	moved = append(moved, rest[0]) // the block's content_block_stop, now before its fragment
	moved = append(moved, lines[frag])
	moved = append(moved, rest[1:]...)
	if decodeObj(t, rest[0].Line)["event"].(map[string]any)["type"] != "content_block_stop" {
		t.Fatal("fixture: the fragment is not followed by its block's stop")
	}
	log, err := (Codec{}).DecodeStream(moved)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log[0]), `"history":"partial"`) {
		t.Fatalf("header %s", log[0])
	}
}

// A transcript assistant line without apiBlockIndex has only its position: partial.
func TestTranscriptWithoutBlockIndex(t *testing.T) {
	var lines []json.RawMessage
	for _, l := range transcriptLines(t) {
		m := decodeObj(t, l)
		if m["type"] == "assistant" {
			delete(m, "apiBlockIndex")
			l, _ = json.Marshal(m)
		}
		lines = append(lines, l)
	}
	log, err := (Codec{}).DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log[0]), `"history":"partial"`) {
		t.Fatalf("header %s", log[0])
	}
}

// A replay with the same uuid but other content is a conflict: reported, and the first kept.
func TestConflictingReplay(t *testing.T) {
	var lines []json.RawMessage
	for _, l := range transcriptLines(t) {
		lines = append(lines, l)
		if strings.Contains(string(l), "Let me run that.") {
			lines = append(lines, json.RawMessage(strings.Replace(string(l), "Let me run that.", "Something else.", 1)))
		}
	}
	log, err := (Codec{}).DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "conflict") {
		t.Fatal("conflicting replay not reported")
	}
	_, _, proj := folded(t, log)
	if m := mustJSON(proj["messages"]); !strings.Contains(m, "Let me run that.") || strings.Contains(m, "Something else.") {
		t.Fatalf("messages %s", m)
	}
}

// One log is one session: a line of another session is refused, not merged.
func TestMixedSessions(t *testing.T) {
	other := `{"type":"user","uuid":"00000000-0000-4000-8000-0000000000b1","sessionId":"00000000-0000-4000-8000-0000000000ff","message":{"role":"user","content":"x"}}`
	if _, err := (Codec{}).DecodeTranscript(append(transcriptLines(t), json.RawMessage(other))); err == nil {
		t.Error("a transcript line of another session merged")
	}
	otherLive := `{"type":"system","subtype":"status","session_id":"00000000-0000-4000-8000-0000000000ff"}`
	if _, err := (Codec{}).DecodeStream(append(streamLines(t), Line{Dir: "out", Line: json.RawMessage(otherLive)})); err == nil {
		t.Error("a stream line of another session merged")
	}
}
