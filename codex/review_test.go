package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

func rl(typ string, payload string) json.RawMessage {
	return json.RawMessage(`{"timestamp":"2026-11-27T10:00:00.000Z","type":"` + typ + `","payload":` + payload + `}`)
}

const meta = `{"id":"th_1","cwd":"/w","cli_version":"0.0.0","history_mode":"paginated"}`

func userItem(id, text, provenance string) json.RawMessage {
	return rl("response_item", `{"type":"message","role":"user","id":"`+id+`","content":[{"type":"input_text","text":"`+text+
		`"}],"internal_chat_message_metadata_passthrough":{"content_item_metadata":[{"provenance":{"type":"`+provenance+`"}}]}}`)
}

func completedUser(turn, id, client, text string) json.RawMessage {
	return rl("event_msg", `{"type":"item_completed","thread_id":"th_1","turn_id":"`+turn+`","item":{"type":"UserMessage","id":"`+id+
		`","client_id":"`+client+`","content":[{"type":"text","text":"`+text+`"}]}}`)
}

func entryUpdates(t *testing.T, log []json.RawMessage) []map[string]any {
	var out []map[string]any
	for _, e := range log[1:] {
		out = append(out, decodeObj(t, e)["update"].(map[string]any))
	}
	return out
}

// Codex records a prompt's prepared items before it emits the prompt's UserMessage, and preparing can add
// items of its own (an image-resize notice). Such an item between the prompt and its item_completed must
// neither take the prompt's id nor push the prompt onto its fallback id, and the step's inputs keep file
// order.
func TestPairingAcrossSyntheticItem(t *testing.T) {
	log, err := Codec{}.DecodeRollout([]json.RawMessage{
		rl("session_meta", meta),
		rl("event_msg", `{"type":"task_started","turn_id":"tu_1"}`),
		userItem("msg_u", "look at this", "user"),
		userItem("msg_n", "the image was resized", "harness"),
		completedUser("tu_1", "item_u", "client_1", "look at this"),
		rl("response_item", `{"type":"message","role":"assistant","id":"msg_a","content":[{"type":"output_text","text":"ok"}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, state, _ := folded(t, log)
	if m := get(state, "message", "n:client_1"); m == nil || m["delivery"] != "prompt" {
		t.Fatalf("the prompt did not take its item_completed id: %v", keys(ents(state, "message")))
	}
	if get(state, "message", "n:msg_u") != nil {
		t.Fatal("the prompt fell back to its own id")
	}
	if m := get(state, "message", "n:msg_n"); m == nil || m["source"] != "synthetic" {
		t.Fatalf("the synthetic item: %v", m)
	}
	step := only(t, ents(state, "step"))
	if in := mustJSON(step["inputs"]); strings.Index(in, "n:client_1") > strings.Index(in, "n:msg_n") || !strings.Contains(in, "n:msg_n") {
		t.Fatalf("inputs out of file order: %s", in)
	}
}

// An item_completed of another turn does not pair with this turn's typed item.
func TestPairingChecksTurn(t *testing.T) {
	log, err := Codec{}.DecodeRollout([]json.RawMessage{
		rl("session_meta", meta),
		rl("event_msg", `{"type":"task_started","turn_id":"tu_1"}`),
		userItem("msg_u", "hi", "user"),
		completedUser("tu_other", "item_u", "client_1", "hi"),
		rl("response_item", `{"type":"message","role":"assistant","id":"msg_a","content":[{"type":"output_text","text":"ok"}]}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, state, _ := folded(t, log)
	if get(state, "message", "n:client_1") != nil || get(state, "message", "n:msg_u") == nil {
		t.Fatalf("paired across turns: %v", keys(ents(state, "message")))
	}
}

// Batches stay within modelwire's aggregate byte bound as well as the list bound: items whose bytes add up
// past it, though few, still decode.
func TestBatchByBytes(t *testing.T) {
	lines := []json.RawMessage{rl("session_meta", `{"id":"th_1","cwd":"/w","cli_version":"0.0.0"}`),
		rl("event_msg", `{"type":"task_started","turn_id":"tu_1"}`)}
	text := strings.Repeat("a", 1<<20)
	for i := 0; i < 40; i++ {
		lines = append(lines, rl("response_item", `{"type":"message","role":"assistant","id":"msg_`+itoa(i)+
			`","content":[{"type":"output_text","text":"`+text+`"}]}`))
	}
	log, err := Codec{}.DecodeRollout(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, state, _ := folded(t, log)
	if n := len(ents(state, "message")); n != 40 {
		t.Fatalf("%d messages, want 40", n)
	}
}

// Pending client requests count against the live-entity bound, and invalid limits are refused.
func TestAppServerBounds(t *testing.T) {
	var lines []Line
	for i := 1; i <= 5; i++ {
		lines = append(lines, Line{Dir: "in", Line: json.RawMessage(`{"id":` + itoa(i) + `,"method":"model/list","params":{}}`)})
	}
	l, err := validate.WithOverrides(map[string]int64{"LiveEntities": 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Codec{Limits: l}).DecodeAppServer(lines); err == nil || !strings.Contains(err.Error(), "live-entity") {
		t.Errorf("five pending requests under a bound of four: %v", err)
	}
	zero := validate.Defaults()
	zero.ListEntries = 0
	if _, err := (Codec{Limits: zero}).DecodeRollout(rolloutLines(t)); err == nil || !strings.Contains(err.Error(), "limits") {
		t.Errorf("rollout under ListEntries 0: %v", err)
	}
	if _, err := (Codec{Limits: zero}).DecodeAppServer(appLines(t)); err == nil || !strings.Contains(err.Error(), "limits") {
		t.Errorf("app-server under ListEntries 0: %v", err)
	}
}

// User input the codec does not map yet is kept and reported, never dropped silently.
func TestNonTextInputKept(t *testing.T) {
	var lines []Line
	for _, l := range appLines(t) {
		if strings.Contains(string(l.Line), `"method":"turn/start"`) {
			l.Line = json.RawMessage(strings.Replace(string(l.Line), `"input":[`, `"input":[{"type":"image","url":"https://example.invalid/i.png"},`, 1))
		}
		lines = append(lines, l)
	}
	log, err := Codec{}.DecodeAppServer(lines)
	if err != nil {
		t.Fatal(err)
	}
	lost, kept := false, false
	for _, u := range entryUpdates(t, log) {
		if u["sessionUpdate"] == "loss" {
			lost = true
		}
		if u["sessionUpdate"] == "raw" && strings.Contains(mustJSON(u), "example.invalid") {
			kept = true
		}
	}
	if !lost || !kept {
		t.Fatalf("non-text input: loss %v, kept %v", lost, kept)
	}
}

// A notification the codec does not know may affect history: it is kept raw without claiming otherwise.
func TestUnknownNotificationMayAffectHistory(t *testing.T) {
	thread := ""
	for _, l := range appLines(t) {
		if m := decodeObj(t, l.Line); m["method"] == "thread/started" {
			thread = str(m["params"].(map[string]any)["thread"].(map[string]any)["id"])
		}
	}
	lines := append(appLines(t), Line{Dir: "out", Line: json.RawMessage(`{"method":"thread/somethingNew","params":{"threadId":"` + thread + `"}}`)})
	log, err := Codec{}.DecodeAppServer(lines)
	if err != nil {
		t.Fatal(err)
	}
	last := decodeObj(t, log[len(log)-1])
	if last["affectsHistory"] == false || last["update"].(map[string]any)["type"] != "thread/somethingNew" {
		t.Fatalf("unknown notification entry %v", last)
	}
}

// Inputs held behind a typed user item count against the memory budget while they wait, across reads and
// idle points, not only once they are written.
func TestHeldInputsCountAgainstBudget(t *testing.T) {
	lines := []json.RawMessage{
		rl("session_meta", meta),
		rl("event_msg", `{"type":"task_started","turn_id":"tu_1"}`),
		userItem("msg_u", "hi", "user"), // its completion never comes
	}
	for i := 0; i < 30; i++ {
		lines = append(lines, userItem("msg_n"+itoa(i), strings.Repeat("n", 200), "harness"))
	}
	l, err := validate.WithOverrides(map[string]int64{"MemoryBudget": 3000})
	if err != nil {
		t.Fatal(err)
	}
	r := Codec{Limits: l}.NewRolloutReader()
	for _, line := range lines {
		if err = r.Read([]json.RawMessage{line}); err != nil {
			break
		}
		if err = r.Idle(); err != nil {
			break
		}
	}
	if err == nil || !strings.Contains(err.Error(), "memory budget") {
		t.Fatalf("held inputs over the budget while reading: %v", err)
	}
}
