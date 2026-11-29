package pi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

const hdr = `{"type":"session","version":3,"id":"00000000-0000-4000-8000-0000000000aa","timestamp":"2026-11-27T00:00:00Z","cwd":"/w"}`

func ent(id, parent, body string) json.RawMessage {
	p := `null`
	if parent != "" {
		p = `"` + parent + `"`
	}
	return json.RawMessage(`{"id":"` + id + `","parentId":` + p + `,"timestamp":"2026-11-27T00:00:00Z",` + body + `}`)
}

func msg(id, parent, message string) json.RawMessage {
	return ent(id, parent, `"type":"message","message":`+message)
}

const sysMsg = `{"role":"system","content":"base","toolsAdded":[{"name":"bash","description":"d","parameters":{"type":"object"}}],"timestamp":1}`

func assistantMsg(ts int, content, stop string) string {
	return `{"role":"assistant","content":` + content + `,"api":"anthropic-messages","provider":"p","model":"m","usage":{"input":1,"output":1},"stopReason":"` + stop + `","timestamp":` + itoa(ts) + `}`
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func stateOf(t *testing.T, lines []json.RawMessage, c Codec) (map[string]any, map[string]any, []json.RawMessage) {
	t.Helper()
	log, err := c.DecodeSession(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, state, proj := folded(t, log)
	return state, proj, log
}

// Deleting an assistant message from context removes all it made, its tool calls too.
func TestDeleteAssistantWithToolCall(t *testing.T) {
	lines := []json.RawMessage{json.RawMessage(hdr),
		msg("e1", "", sysMsg),
		msg("e2", "e1", `{"role":"user","content":"go","timestamp":10}`),
		msg("e3", "e2", assistantMsg(11, `[{"type":"text","text":"calling"},{"type":"toolCall","id":"t1","name":"bash","arguments":{"command":"x"}}]`, "toolUse")),
		msg("e4", "e3", `{"role":"toolResult","toolCallId":"t1","toolName":"bash","content":[{"type":"text","text":"out"}],"isError":false,"timestamp":12}`),
		ent("e5", "e4", `"type":"context_edit","targetId":"e3","replacement":null`),
		msg("e6", "e5", assistantMsg(13, `[{"type":"text","text":"done"}]`, "stop")),
	}
	state, proj, _ := stateOf(t, lines, Codec{})
	if c := ents(state, "toolCall")["n:t1"].(map[string]any); c["retracted"] == nil {
		t.Fatalf("the deleted message's tool call stays: %v", c)
	}
	if m := mustJSON(proj["messages"]); strings.Contains(m, `"tool_call"`) || strings.Contains(m, "calling") {
		t.Fatalf("messages %s", m)
	}
}

// Replacing a tool result keeps the original result's identity and metadata: its call id, even where the
// tool call's id is derived, and its error flag.
func TestEditedErrorResult(t *testing.T) {
	long := strings.Repeat("t", 220) // over the native-id bound: the tool call's id is derived
	lines := []json.RawMessage{json.RawMessage(hdr),
		msg("e1", "", sysMsg),
		msg("e2", "e1", `{"role":"user","content":"go","timestamp":10}`),
		msg("e3", "e2", assistantMsg(11, `[{"type":"toolCall","id":"`+long+`","name":"bash","arguments":{"command":"x"}}]`, "toolUse")),
		msg("e4", "e3", `{"role":"toolResult","toolCallId":"`+long+`","toolName":"bash","content":[{"type":"text","text":"boom"}],"isError":true,"timestamp":12}`),
		ent("e5", "e4", `"type":"context_edit","targetId":"e4","replacement":{"content":"short"}`),
	}
	state, _, _ := stateOf(t, lines, Codec{})
	var call map[string]any
	for _, c := range ents(state, "toolCall") {
		call = c.(map[string]any)
	}
	cr, _ := call["contextResult"].(map[string]any)
	if cr["call_id"] != long || cr["is_error"] != true || !strings.Contains(mustJSON(cr), "short") {
		t.Fatalf("contextResult %v", cr)
	}
}

// Ordinals count every earlier message with the role and timestamp, not only the last one's run.
func TestOrdinalsAcrossInterleavedTimestamps(t *testing.T) {
	lines := []json.RawMessage{json.RawMessage(hdr),
		msg("e1", "", `{"role":"user","content":"a","timestamp":100}`),
		msg("e2", "e1", `{"role":"user","content":"b","timestamp":101}`),
		msg("e3", "e2", `{"role":"user","content":"c","timestamp":100}`),
	}
	state, _, _ := stateOf(t, lines, Codec{})
	if n := len(ents(state, "message")); n != 3 {
		t.Fatalf("%d messages, want 3", n)
	}
}

func rpcLine(dir, s string) Line { return Line{Dir: dir, Line: json.RawMessage(s)} }

const stateLine = `{"id":"state","type":"response","command":"get_state","success":true,"data":{"sessionId":"00000000-0000-4000-8000-0000000000aa"}}`

// Identical message objects cannot be told apart by get_entries: an edit of one of them is reported, not
// applied to either.
func TestAmbiguousEntries(t *testing.T) {
	same := `{"role":"user","content":"same","timestamp":5}`
	lines := []Line{rpcLine("out", stateLine),
		rpcLine("out", `{"type":"message_end","message":`+same+`}`),
		rpcLine("out", `{"type":"message_end","message":`+same+`}`),
		rpcLine("out", `{"type":"entry_appended","entry":{"type":"context_edit","id":"e3","parentId":"e2","timestamp":"t","targetId":"e2","replacement":{"content":"edited"}}}`),
		rpcLine("out", `{"id":"entries","type":"response","command":"get_entries","success":true,"data":{"entries":[`+
			`{"type":"message","id":"e1","parentId":null,"timestamp":"t","message":`+same+`},`+
			`{"type":"message","id":"e2","parentId":"e1","timestamp":"t","message":`+same+`},`+
			`{"type":"context_edit","id":"e3","parentId":"e2","timestamp":"t","targetId":"e2","replacement":{"content":"edited"}}],"leafId":"e3"}}`),
	}
	log, err := Codec{}.DecodeRPC(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, state, _ := folded(t, log)
	for id, m := range ents(state, "message") {
		if m.(map[string]any)["contextContent"] != nil {
			t.Errorf("the edit was applied to %s", id)
		}
	}
	if !hasLoss(t, log, "unreconciled") {
		t.Error("the ambiguity was not reported")
	}
}

func hasLoss(t *testing.T, log []json.RawMessage, kind string) bool {
	for _, e := range log[1:] {
		u := decodeObj(t, e)["update"].(map[string]any)
		if u["sessionUpdate"] == "loss" && u["kind"] == kind {
			return true
		}
	}
	return false
}

// Nothing is stated unreported by default; a known profile and a log starting with pi's system message
// state []; an unknown profile is refused; a profile without the leading system message states nothing.
func TestUnreportedNeedsProfile(t *testing.T) {
	_, proj, _ := stateOf(t, sessionLines(t), Codec{})
	if _, ok := proj["unreported"]; ok {
		t.Errorf("unreported stated without a profile: %v", proj["unreported"])
	}
	_, proj, _ = stateOf(t, sessionLines(t), Codec{Profile: profile})
	if mustJSON(proj["unreported"]) != `[]` {
		t.Errorf("unreported with the profile: %v", proj["unreported"])
	}
	if _, err := (Codec{Profile: "pi-coding-agent@0.0.0"}).DecodeSession(sessionLines(t)); err == nil {
		t.Error("an unknown profile was accepted")
	}
	late := []json.RawMessage{json.RawMessage(hdr),
		msg("e1", "", `{"role":"user","content":"go","timestamp":10}`),
		msg("e2", "e1", sysMsg),
	}
	_, proj, _ = stateOf(t, late, Codec{Profile: profile})
	if _, ok := proj["unreported"]; ok {
		t.Errorf("unreported stated though the log does not start with the system message: %v", proj["unreported"])
	}
}

// Removing the last tool leaves an empty tool list, not the stale one.
func TestLastToolRemoved(t *testing.T) {
	lines := []json.RawMessage{json.RawMessage(hdr),
		msg("e1", "", sysMsg),
		msg("e2", "e1", `{"role":"system","content":"","toolsRemoved":[{"name":"bash"}],"timestamp":2}`),
	}
	state, _, _ := stateOf(t, lines, Codec{})
	if tools, ok := state["session"].(map[string]any)["tools"]; !ok || len(tools.([]any)) != 0 {
		t.Fatalf("tools %v", tools)
	}
}

// While a live context edit waits for get_entries the projection is incomplete; resolving it later does not
// make the earlier interval exact, though the end is.
func TestWaitingEditInterval(t *testing.T) {
	log, err := Codec{Profile: profile}.DecodeRPC(rpcLines(t))
	if err != nil {
		t.Fatal(err)
	}
	cut := -1
	for i, e := range log[1:] {
		u := decodeObj(t, e)["update"].(map[string]any)
		if u["sessionUpdate"] == "tool_call_update" && u["contextResult"] != nil {
			cut = i + 1 // the entry that applies the edit
		}
	}
	if cut < 0 {
		t.Fatal("the edit was never applied")
	}
	_, _, before := folded(t, log[:cut])
	if before["complete"] != false {
		t.Error("projection complete while the edit waited")
	}
	_, _, after := folded(t, log)
	if after["complete"] != true {
		t.Errorf("projection incomplete after the edit was applied: %v", after["reasons"])
	}
}

func low(t *testing.T, m map[string]int64) Codec {
	l, err := validate.WithOverrides(m)
	if err != nil {
		t.Fatal(err)
	}
	return Codec{Limits: l}
}

// Every map and list the codec keeps is bounded: get_entries mappings, streamed blocks, waiting inputs.
func TestLowLimits(t *testing.T) {
	if _, err := low(t, map[string]int64{"Tombstones": 7}).DecodeRPC(rpcLines(t)); err == nil {
		t.Error("get_entries mappings over the tombstone bound")
	}
	blocks := []Line{rpcLine("out", stateLine),
		rpcLine("out", `{"type":"message_start","message":{"role":"assistant","content":[],"timestamp":1}}`),
		rpcLine("out", `{"type":"message_update","assistantMessageEvent":{"type":"thinking_start","contentIndex":0}}`),
		rpcLine("out", `{"type":"message_update","assistantMessageEvent":{"type":"text_start","contentIndex":1}}`),
		rpcLine("out", `{"type":"message_update","assistantMessageEvent":{"type":"toolcall_start","contentIndex":2,"id":"t","toolName":"bash"}}`),
	}
	if _, err := low(t, map[string]int64{"ListEntries": 2}).DecodeRPC(blocks); err == nil {
		t.Error("streamed blocks over the list-entry bound")
	}
	inputs := []Line{rpcLine("out", stateLine)}
	for i := 0; i < 3; i++ {
		inputs = append(inputs, rpcLine("out", `{"type":"message_end","message":{"role":"user","content":"x","timestamp":`+itoa(i)+`}}`))
	}
	if _, err := low(t, map[string]int64{"ListEntries": 2}).DecodeRPC(inputs); err == nil {
		t.Error("waiting inputs over the list-entry bound")
	}
}
