package acp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

func entryOf(t *testing.T, log []json.RawMessage, pred func(u map[string]any) bool) map[string]any {
	t.Helper()
	for _, e := range log[1:] {
		x := obj_(t, e)
		if pred(x["update"].(map[string]any)) {
			return x
		}
	}
	return nil
}

func rawOf(method string) func(u map[string]any) bool {
	return func(u map[string]any) bool {
		if u["sessionUpdate"] != "raw" {
			return false
		}
		m, _ := u["data"].(map[string]any)["message"].(map[string]any)
		return m["method"] == method || (method == "" && m["method"] == nil)
	}
}

func hasLoss(t *testing.T, log []json.RawMessage, kind string) bool {
	return entryOf(t, log, func(u map[string]any) bool { return u["sessionUpdate"] == "loss" && u["kind"] == kind }) != nil
}

// Only messages known to leave the conversation alone are kept raw without a history effect; a message the
// codec cannot read as standard, an unknown method, or a known update with unfamiliar fields may change it.
func TestRawHistoryEffect(t *testing.T) {
	log, err := Codec{}.Decode([]Message{
		clientMsg(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":1}}`),
		clientMsg(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s1","prompt":[]},"extra":1}`),
		agentMsg(`{"jsonrpc":"2.0","method":"_vendor/thing","params":{"sessionId":"s1"}}`),
		agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"session_info_update","title":"x","newField":1}}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if e := entryOf(t, log, rawOf("initialize")); e == nil || e["affectsHistory"] != false {
		t.Errorf("initialize: %v", e)
	}
	for _, m := range []string{"session/prompt", "_vendor/thing"} {
		if e := entryOf(t, log, rawOf(m)); e == nil || e["affectsHistory"] == false {
			t.Errorf("%s kept raw as harmless: %v", m, e)
		}
	}
	info := entryOf(t, log, func(u map[string]any) bool {
		return u["sessionUpdate"] == "raw" && strings.Contains(js(u), "newField")
	})
	if info == nil || info["affectsHistory"] == false {
		t.Errorf("session_info_update with an unfamiliar field kept raw as harmless: %v", info)
	}
}

// A replay that holds history the log does not (a turn before the live ones) is not skipped: it is kept,
// may affect history, and its reconciliation is reported unresolved.
func TestReplayNotHeldByLog(t *testing.T) {
	chunk := func(kind, text string) Message {
		return agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"` + kind +
			`","content":{"type":"text","text":"` + text + `"}}}}`)
	}
	log, err := Codec{}.Decode([]Message{
		clientMsg(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"hi"}]}}`),
		chunk("agent_message_chunk", "hello"),
		agentMsg(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`),
		clientMsg(`{"jsonrpc":"2.0","id":2,"method":"session/load","params":{"sessionId":"s1","cwd":"/w","mcpServers":[]}}`),
		chunk("user_message_chunk", "earlier"), chunk("agent_message_chunk", "before"),
		chunk("user_message_chunk", "hi"), chunk("agent_message_chunk", "hello"),
		agentMsg(`{"jsonrpc":"2.0","id":2,"result":{}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "unreconciled") {
		t.Error("the unmatched replay was not reported")
	}
	if e := entryOf(t, log, rawOf("session/update")); e == nil || e["affectsHistory"] == false {
		t.Errorf("the unmatched replay was kept as harmless: %v", e)
	}
}

// A replay the log holds entirely is still skipped, without a report.
func TestReplayHeldByLog(t *testing.T) {
	in := connection(t)
	log, err := Codec{}.Decode(in)
	if err != nil {
		t.Fatal(err)
	}
	if hasLoss(t, log, "unreconciled") {
		t.Error("a replay of the log's own history was reported")
	}
}

// Members of params the codec does not map are never dropped: a chunk or tool call carrying them comes back
// whole.
func TestParamsMembersKept(t *testing.T) {
	in := []Message{
		agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","seq":7,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"a"}}}}`),
		agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","seq":8,"update":{"sessionUpdate":"tool_call","toolCallId":"c1","title":"t","status":"pending"}}}`),
	}
	log, err := Codec{}.Decode(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Codec{}.Encode(log)
	if err != nil {
		t.Fatal(err)
	}
	for i := range in {
		if i >= len(out) || js(obj_(t, out[i].Message)) != js(obj_(t, in[i].Message)) {
			t.Fatalf("message %d did not come back: %v", i, out)
		}
	}
}

// General encoding reports what has no ACP place; the strict round trip refuses a log it cannot write
// whole.
func TestEncodeReportsLosses(t *testing.T) {
	log := []json.RawMessage{
		json.RawMessage(`{"agentwire":1,"namespace":"t","sessionId":"n:s1","history":"partial"}`),
		json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"step_update","stepId":"n:st1","status":"running"}}`),
		json.RawMessage(`{"seq":"2","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m1","content":{"kind":"part","part":{"type":"text","text":"a"}}}}`),
	}
	out, losses, err := Codec{}.EncodeReport(log)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || len(losses) != 1 || losses[0].Seq != "1" {
		t.Errorf("messages %d, losses %+v", len(out), losses)
	}
	if _, err := (Codec{}).Encode(log); err == nil {
		t.Error("the strict round trip wrote a log with a loss")
	}
}

// Encoding is bounded like decoding: limits are checked, entries are read at the boundary, and the output
// and what the encoder tracks stay within their bounds; decoding's request ordinals too.
func TestEncodeLimits(t *testing.T) {
	log, err := Codec{}.Decode(connection(t))
	if err != nil {
		t.Fatal(err)
	}
	bad := validate.Defaults()
	bad.ListEntries = 0
	_, _, err = Codec{Limits: bad}.EncodeReport(log)
	wantErr(t, "invalid limits", err, "limits")
	_, _, err = Codec{Limits: limitsWith(t, map[string]int64{"MemoryBudget": 2000})}.EncodeReport(log)
	wantErr(t, "output", err, "memory budget")
	_, _, err = Codec{Limits: limitsWith(t, map[string]int64{"Tombstones": 2})}.EncodeReport(log)
	wantErr(t, "identities", err, "tombstone")
	deep := append(append([]json.RawMessage{}, log[0]), json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"raw","codec":"x","type":"t","data":`+
		strings.Repeat("[", 70)+strings.Repeat("]", 70)+`}}`))
	_, _, err = Codec{}.EncodeReport(deep)
	wantErr(t, "deep entry", err, "depth")

	var reqs []Message
	for i := 0; i < 4; i++ {
		b, _ := json.Marshal(i)
		reqs = append(reqs, agentMsg(`{"jsonrpc":"2.0","id":`+string(b)+`,"method":"session/request_permission","params":{"sessionId":"s1","toolCall":{"toolCallId":"c`+string(b)+`"},"options":[]}}`),
			clientMsg(`{"jsonrpc":"2.0","id":`+string(b)+`,"result":{"outcome":{"outcome":"cancelled"}}}`))
	}
	_, err = Codec{Limits: limitsWith(t, map[string]int64{"Tombstones": 3})}.Decode(reqs)
	wantErr(t, "request ordinals", err, "tombstone")
}
