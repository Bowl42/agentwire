package claudecode

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

// lossSeq returns the seq of the first loss of the kind, or -1.
func lossSeq(t *testing.T, log []json.RawMessage, kind string) int {
	for i, u := range updates(t, log) {
		if u["sessionUpdate"] == "loss" && u["kind"] == kind {
			return i
		}
	}
	return -1
}

func indexOf(t *testing.T, lines []Line, pred func(m map[string]any) bool) int {
	t.Helper()
	for i, l := range lines {
		if pred(decodeObj(t, l.Line)) {
			return i
		}
	}
	t.Fatal("no such line")
	return -1
}

// A response cut off and followed by the next one: the next message_start ends the cut decoder and reports
// it, instead of dropping it unchecked.
func TestTruncatedResponseThenAnother(t *testing.T) {
	lines := streamLines(t)
	cut := len(cutAfter(t, lines, delta("text_delta", 1)))
	next := indexOf(t, lines, func(m map[string]any) bool {
		return m["type"] == "user" && strings.Contains(mustJSON(m), "tool_result")
	})
	log, err := (Codec{}).DecodeStream(append(append([]Line{}, lines[:cut]...), lines[next:]...))
	if err != nil {
		t.Fatal(err)
	}
	if lossSeq(t, log, "unreadable") < 0 {
		t.Fatal("the cut response was not reported")
	}
	_, state, _ := folded(t, log)
	if s := state["entities"].(map[string]any)["step"].(map[string]any)[stepID("msg_slice_01")]; s == nil || s.(map[string]any)["incomplete"] != true {
		t.Fatalf("the cut step: %v", s)
	}
}

// A result ends an open response too: the loss comes before the turn's end, not at the input's end.
func TestResultEndsOpenResponse(t *testing.T) {
	lines := streamLines(t)
	cut := len(cutAfter(t, lines, delta("text_delta", 1)))
	result := indexOf(t, lines, func(m map[string]any) bool { return m["type"] == "result" })
	prompt := Line{Dir: "in", Line: json.RawMessage(`{"type":"user","uuid":"00000000-0000-4000-8000-000000000009","session_id":"","message":{"role":"user","content":"next"}}`)}
	log, err := (Codec{}).DecodeStream(append(append(append([]Line{}, lines[:cut]...), lines[result]), prompt))
	if err != nil {
		t.Fatal(err)
	}
	loss, end := lossSeq(t, log, "unreadable"), -1
	for i, u := range updates(t, log) {
		if u["sessionUpdate"] == "turn_update" && u["status"] == "completed" {
			end = i
			break
		}
	}
	if loss < 0 || end < 0 || loss > end {
		t.Fatalf("unreadable loss at %d, turn end at %d", loss, end)
	}
}

// An interrupt ends the open response; its events after the interrupt are invalid input, not a failure.
func TestInterruptEndsOpenResponse(t *testing.T) {
	lines := streamLines(t)
	cut := len(cutAfter(t, lines, delta("text_delta", 1)))
	stray := lines[cut] // the next event of the interrupted response
	interrupt := Line{Dir: "in", Line: json.RawMessage(`{"type":"control_request","request_id":"r9","request":{"subtype":"interrupt"}}`)}
	log, err := (Codec{}).DecodeStream(append(append([]Line{}, lines[:cut]...), interrupt, stray))
	if err != nil {
		t.Fatal(err)
	}
	u, i := lossSeq(t, log, "unreadable"), lossSeq(t, log, "invalid")
	if u < 0 || i < 0 || u > i {
		t.Fatalf("unreadable at %d, invalid at %d", u, i)
	}
}

// The log-wide budget includes the header: a budget that fits the entries but not the header fails.
func TestBudgetIncludesHeader(t *testing.T) {
	var lines []json.RawMessage
	sid := fixtureSession(t)
	for i := 0; i < 50; i++ { // small lines whose raw entries outgrow them, so the output is bigger than the input
		lines = append(lines, json.RawMessage(`{"type":"x","sessionId":"`+sid+`"}`))
	}
	log, err := (Codec{}).DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	entries := 0
	for _, e := range log[1:] {
		entries += len(e)
	}
	in := 0
	for _, l := range lines {
		in += len(l)
	}
	if in > entries {
		t.Fatalf("fixture: input %d over entries %d", in, entries)
	}
	if _, err := (Codec{Limits: limits(t, map[string]int64{"MemoryBudget": int64(entries)})}).DecodeTranscript(lines); err == nil {
		t.Error("a log over the memory budget with its header was written")
	}
	if _, err := (Codec{Limits: limits(t, map[string]int64{"MemoryBudget": int64(entries + len(log[0]))})}).DecodeTranscript(lines); err != nil {
		t.Errorf("a log within the budget with its header failed: %v", err)
	}
	if _, err := (Codec{Limits: limits(t, map[string]int64{"EncodedUpdate": int64(len(log[0]) - 1)})}).DecodeTranscript(lines[:1]); err == nil {
		t.Error("a header over the encoded-update bound was written")
	}
}

// Open blocks count against the live-entity bound (spec/codecs.md §3.9): one step and its four blocks are
// over a bound of three.
func TestOpenBlocksAreTracked(t *testing.T) {
	if _, err := (Codec{Limits: limits(t, map[string]int64{"LiveEntities": 3})}).DecodeStream(streamLines(t)); err == nil {
		t.Error("a response with four open blocks decoded under a bound of three")
	}
}

// Supplied limits are checked before use.
func TestInvalidLimitsRefused(t *testing.T) {
	l := validate.Defaults()
	l.NativeEvent = validate.Table["NativeEvent"].Hard + 1 // over its hard limit; nothing would trip it naturally
	if _, err := (Codec{Limits: l}).DecodeStream(streamLines(t)); err == nil {
		t.Error("stream decoded under invalid limits")
	}
	if _, err := (Codec{Limits: l}).DecodeTranscript(transcriptLines(t)); err == nil {
		t.Error("transcript decoded under invalid limits")
	}
}

// fragment is a synthetic transcript assistant line holding one text block.
func fragment(sid, uuid, response string, index int, text string) json.RawMessage {
	return json.RawMessage(`{"type":"assistant","uuid":"` + uuid + `","sessionId":"` + sid + `","apiBlockIndex":` + itoa(index) +
		`,"message":{"id":"` + response + `","type":"message","role":"assistant","model":"m","stop_reason":"end_turn","content":[{"type":"text","text":"` + text + `"}]}}`)
}

func lateTranscript(t *testing.T) []json.RawMessage {
	sid := fixtureSession(t)
	return []json.RawMessage{
		json.RawMessage(`{"type":"user","uuid":"00000000-0000-4000-8000-0000000000a0","sessionId":"` + sid + `","message":{"role":"user","content":"go"}}`),
		fragment(sid, "00000000-0000-4000-8000-0000000000a1", "msg_a", 0, "a0"),
		fragment(sid, "00000000-0000-4000-8000-0000000000a2", "msg_a", 1, "a1"),
		fragment(sid, "00000000-0000-4000-8000-0000000000b1", "msg_b", 0, "b0"),
		fragment(sid, "00000000-0000-4000-8000-0000000000a3", "msg_a", 1, "late"),
	}
}

// A late fragment of an ended response, within the record window: reported, and the response's history
// stays as it was.
func TestLateFragmentWithinWindow(t *testing.T) {
	log, err := (Codec{}).DecodeTranscript(lateTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	if lossSeq(t, log, "invalid") < 0 {
		t.Fatal("late fragment not reported")
	}
	_, _, proj := folded(t, log)
	if m := mustJSON(proj["messages"]); !strings.Contains(m, `"a0"`) || !strings.Contains(m, `"a1"`) || strings.Contains(m, "late") {
		t.Fatalf("messages %s", m)
	}
}

// Past the record window the codec can no longer tell a late fragment from a new response. It says so, and
// never reopens the ended step: the response's history is preserved and the projection is incomplete.
func TestLateFragmentPastWindow(t *testing.T) {
	log, err := (Codec{Limits: limits(t, map[string]int64{"Tombstones": 1})}).DecodeTranscript(lateTranscript(t))
	if err != nil {
		t.Fatal(err)
	}
	if lossSeq(t, log, "resource_exhausted") < 0 {
		t.Fatal("exhausted response records not reported")
	}
	_, state, proj := folded(t, log)
	if proj["complete"] != false {
		t.Fatal("projection complete past the record window")
	}
	a := state["entities"].(map[string]any)["step"].(map[string]any)[stepID("msg_a")].(map[string]any)
	if out := mustJSON(a["output"]); !strings.Contains(out, blockID("msg_a", 0)) || !strings.Contains(out, blockID("msg_a", 1)) {
		t.Fatalf("the ended step's output was replaced: %s", out)
	}
	if m := mustJSON(proj["messages"]); !strings.Contains(m, `"a0"`) || !strings.Contains(m, `"a1"`) {
		t.Fatalf("messages %s", m)
	}
}
