package pi

import (
	"encoding/json"
	"strings"
	"testing"
)

// The latest of several edits of one entry wins (pi docs, session format): a replacement after a deletion
// brings the result back, as the replacement, and the user message likewise.
func TestReplacementAfterDeletion(t *testing.T) {
	lines := []json.RawMessage{json.RawMessage(hdr),
		msg("e1", "", sysMsg),
		msg("e2", "e1", `{"role":"user","content":"go","timestamp":10}`),
		msg("e3", "e2", assistantMsg(11, `[{"type":"toolCall","id":"t1","name":"bash","arguments":{"command":"x"}}]`, "toolUse")),
		msg("e4", "e3", `{"role":"toolResult","toolCallId":"t1","toolName":"bash","content":[{"type":"text","text":"out"}],"isError":false,"timestamp":12}`),
		ent("e5", "e4", `"type":"context_edit","targetId":"e4","replacement":null`),
		ent("e6", "e5", `"type":"context_edit","targetId":"e4","replacement":{"content":"short"}`),
		ent("e7", "e6", `"type":"context_edit","targetId":"e2","replacement":null`),
		ent("e8", "e7", `"type":"context_edit","targetId":"e2","replacement":{"content":"go, briefly"}`),
		msg("e9", "e8", assistantMsg(13, `[{"type":"text","text":"done"}]`, "stop")),
	}
	_, proj, _ := stateOf(t, lines, Codec{})
	m := mustJSON(proj["messages"])
	if !strings.Contains(m, "short") || strings.Contains(m, `"out"`) {
		t.Errorf("the restored result is not the replacement: %s", m)
	}
	if !strings.Contains(m, "go, briefly") {
		t.Errorf("the restored user message is missing: %s", m)
	}
}
