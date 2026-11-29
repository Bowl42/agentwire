package claudecode

import (
	"encoding/json"
	"strings"
	"testing"
)

// toolResponse streams one response holding one tool use, with its fragment, then the tool's result.
func toolResponse(sid, response, toolUse string) []Line {
	ev := func(e string) Line {
		return Line{Dir: "out", Line: json.RawMessage(`{"type":"stream_event","session_id":"` + sid + `","event":` + e + `}`)}
	}
	return []Line{
		ev(`{"type":"message_start","message":{"id":"` + response + `","type":"message","role":"assistant","model":"m","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`),
		ev(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"` + toolUse + `","name":"Bash","input":{}}}`),
		ev(`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"x\"}"}}`),
		{Dir: "out", Line: json.RawMessage(`{"type":"assistant","session_id":"` + sid + `","uuid":"u-` + toolUse + `","message":{"id":"` + response +
			`","type":"message","role":"assistant","model":"m","content":[{"type":"tool_use","id":"` + toolUse + `","name":"Bash","input":{"command":"x"}}]}}`)},
		ev(`{"type":"content_block_stop","index":0}`),
		ev(`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":1}}`),
		ev(`{"type":"message_stop"}`),
		{Dir: "out", Line: json.RawMessage(`{"type":"user","session_id":"` + sid + `","uuid":"r-` + toolUse + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + toolUse + `","content":"done"}]}}`)},
	}
}

func resultTarget(t *testing.T, log []json.RawMessage, toolUse string) (call, result string) {
	for _, u := range updates(t, log) {
		if u["sessionUpdate"] != "tool_call_update" {
			continue
		}
		if u["name"] != nil && strings.Contains(mustJSON(u["modelPart"]), toolUse) {
			call = u["toolCallId"].(string)
		}
		if r, ok := u["result"].(map[string]any); ok && r["call_id"] == toolUse {
			result = u["toolCallId"].(string)
		}
	}
	return
}

// Past the record window a streamed tool call is isolated; registering it at its stream start and again at
// its fragment must not cost its mapping, so its result reaches the isolated call.
func TestIsolatedCallRegisteredOnce(t *testing.T) {
	lines := streamLines(t)
	lines = append(lines[:len(lines)-1:len(lines)-1], toolResponse(fixtureSession(t), "msg_c", "toolu_c")...)
	log, err := (Codec{Limits: limits(t, map[string]int64{"Tombstones": 1})}).DecodeStream(lines)
	if err != nil {
		t.Fatal(err)
	}
	call, result := resultTarget(t, log, "toolu_c")
	if call == "" || strings.HasPrefix(call, "n:") || result != call {
		t.Fatalf("the call is %q, its result went to %q", call, result)
	}
}

// When an isolated call's mapping cannot be kept, the decode fails rather than let a later result fall back
// to the native id, which may name an earlier call.
func TestIsolatedMappingsBounded(t *testing.T) {
	lines := streamLines(t)
	lines = append(lines[:len(lines)-1:len(lines)-1], toolResponse(fixtureSession(t), "msg_c", "toolu_c")...)
	lines = append(lines, toolResponse(fixtureSession(t), "msg_d", "toolu_d")...)
	if _, err := (Codec{Limits: limits(t, map[string]int64{"Tombstones": 1})}).DecodeStream(lines); err == nil ||
		!strings.Contains(err.Error(), "isolated") {
		t.Fatalf("isolated mappings over their bound: %v", err)
	}
}
