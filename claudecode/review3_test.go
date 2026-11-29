package claudecode

import (
	"encoding/json"
	"strings"
	"testing"
)

func toolFragment(sid, uuid, response, id, input string) json.RawMessage {
	return json.RawMessage(`{"type":"assistant","uuid":"` + uuid + `","sessionId":"` + sid + `","apiBlockIndex":0` +
		`,"message":{"id":"` + response + `","type":"message","role":"assistant","model":"m","stop_reason":"tool_use","content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":` + input + `}]}}`)
}

// Past the record window, a late tool-use fragment must not reach the call its earlier fragment made: the
// call keeps its input and its status, and the projection is incomplete.
func TestLateToolFragmentPastWindow(t *testing.T) {
	sid := fixtureSession(t)
	lines := []json.RawMessage{
		json.RawMessage(`{"type":"user","uuid":"00000000-0000-4000-8000-0000000000c0","sessionId":"` + sid + `","message":{"role":"user","content":"go"}}`),
		toolFragment(sid, "00000000-0000-4000-8000-0000000000c1", "msg_a", "toolu_a", `{"command":"one"}`),
		json.RawMessage(`{"type":"user","uuid":"00000000-0000-4000-8000-0000000000c2","sessionId":"` + sid + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_a","content":"done"}]}}`),
		fragment(sid, "00000000-0000-4000-8000-0000000000c3", "msg_b", 0, "b0"),
		fragment(sid, "00000000-0000-4000-8000-0000000000c4", "msg_c", 0, "c0"),
		toolFragment(sid, "00000000-0000-4000-8000-0000000000c5", "msg_a", "toolu_a", `{"command":"two"}`),
	}
	log, err := (Codec{Limits: limits(t, map[string]int64{"Tombstones": 1})}).DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range updates(t, log) {
		if u["toolCallId"] == "n:toolu_a" && strings.Contains(mustJSON(u["input"]), "two") {
			t.Fatalf("the late fragment was written to the earlier call: %v", u)
		}
	}
	_, state, proj := folded(t, log)
	call := state["entities"].(map[string]any)["toolCall"].(map[string]any)["n:toolu_a"].(map[string]any)
	if !strings.Contains(mustJSON(call["input"]), "one") || call["status"] != "completed" {
		t.Fatalf("the earlier call was overwritten: %v", call)
	}
	if proj["complete"] != false {
		t.Fatal("projection complete past the record window")
	}
}

// A message_start repeating a response that already ended is reported, and the ended step keeps its output
// and its status.
func TestRepeatedMessageStart(t *testing.T) {
	lines := streamLines(t)
	start := indexOf(t, lines, func(m map[string]any) bool {
		ev, _ := m["event"].(map[string]any)
		return ev["type"] == "message_start"
	})
	repeat := append(append([]Line{}, lines...), lines[start:start+3]...) // message_start and its first block again
	log, err := (Codec{}).DecodeStream(repeat)
	if err != nil {
		t.Fatal(err)
	}
	if lossSeq(t, log, "invalid") < 0 {
		t.Fatal("the repeated response was not reported")
	}
	_, state, _ := folded(t, log)
	s := state["entities"].(map[string]any)["step"].(map[string]any)[stepID("msg_slice_01")].(map[string]any)
	if s["status"] != "completed" || len(s["output"].([]any)) != 4 {
		t.Fatalf("the ended step changed: %v", s)
	}
}
