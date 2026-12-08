package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/validate"
)

const header = `{"agentwire":1,"namespace":"test","sessionId":"n:s","history":"exact","requires":[]}`

// session is a turn whose prompt and tool result carry a secret, and whose tool call has a display title
// with it too; the answer streams in chunks.
func session() []json.RawMessage {
	us := []string{
		`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"running","promptMessageId":"n:u1"}`,
		`{"sessionUpdate":"user_message","messageId":"n:u1","content":[{"kind":"part","part":{"type":"text","text":"my key is SECRET"}}],"delivery":"prompt","deliveryState":"delivered"}`,
		`{"sessionUpdate":"step_update","stepId":"n:s1","turnId":"n:t1","status":"running"}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","name":"read","kind":"read","title":"read SECRET","status":"pending","stepId":"n:s1","input":{"path":"a.txt"},"modelPart":{"type":"tool_call","tool_call":{"id":"c1","name":"read","arguments":null}}}`,
		`{"sessionUpdate":"step_update","stepId":"n:s1","turnId":"n:t1","status":"completed","output":[{"ref":{"kind":"toolCall","id":"n:c1"}}]}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","status":"completed","resultDelivery":"delivered","result":{"call_id":"c1","content":[{"type":"text","text":"SECRET contents"}]}}`,
		`{"sessionUpdate":"step_update","stepId":"n:s2","turnId":"n:t1","status":"running","inputs":[{"ref":{"kind":"toolCall","id":"n:c1"}}]}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","stepId":"n:s2","content":{"kind":"part","part":{"type":"text","text":"It says"}}}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","delta":{"text":" SECRET"}}`,
		`{"sessionUpdate":"step_update","stepId":"n:s2","turnId":"n:t1","status":"completed","output":[{"ref":{"kind":"message","id":"n:a1"}}]}`,
		`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"completed","stopReason":"end_turn"}`,
	}
	log := []json.RawMessage{json.RawMessage(header)}
	for i, u := range us {
		log = append(log, json.RawMessage(fmt.Sprintf(`{"seq":"%d","update":%s}`, i+1, u)))
	}
	return log
}

// secret selects what holds the secret: the prompt's and the answer's content, the result, the title.
func secret(r fold.Ref, field string) bool {
	switch {
	case r.Kind == "message" && field == "content":
		return true
	case r.Kind == "toolCall" && (field == "result" || field == "title"):
		return true
	}
	return false
}

func redactLog(t *testing.T, log []json.RawMessage) []json.RawMessage {
	t.Helper()
	rd, err := New(log[0], secret)
	if err != nil {
		t.Fatal(err)
	}
	out := []json.RawMessage{log[0]}
	for _, e := range log[1:] {
		x, keep, err := rd.Entry(e)
		if err != nil {
			t.Fatal(err)
		}
		if keep {
			out = append(out, x)
		}
	}
	return out
}

// TestRedactedLogHoldsNoSecret: what a redacted copy keeps holds none of the selected values, says what it
// left out (§20.8), and folds to a history incomplete for redaction only where history was left out.
func TestRedactedLogHoldsNoSecret(t *testing.T) {
	red := redactLog(t, session())
	for _, e := range red {
		if strings.Contains(string(e), "SECRET") {
			t.Fatalf("a redacted entry holds the secret: %s", e)
		}
	}
	r, err := fold.Fold(red, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(r.State), "SECRET") || strings.Contains(string(r.Projection), "SECRET") {
		t.Fatal("the fold of the redacted copy holds the secret")
	}
	var proj struct {
		Complete bool
		Reasons  []fold.Reason
	}
	json.Unmarshal(r.Projection, &proj)
	got := map[string]bool{}
	for _, x := range proj.Reasons {
		if x.Code != "redacted" {
			t.Errorf("a reason other than redaction: %+v", x)
		}
		if x.Ref != nil {
			got[x.Ref.Kind+" "+x.Ref.ID] = true
		}
	}
	for _, want := range []string{"message n:u1", "toolCall n:c1", "message n:a1"} {
		if !got[want] {
			t.Errorf("no redacted reason for %s: %+v", want, proj.Reasons)
		}
	}
	var st struct {
		Entities map[string]map[string]map[string]any
	}
	json.Unmarshal(r.State, &st)
	call := st.Entities["toolCall"]["n:c1"]
	if call["incomplete"] != true {
		t.Errorf("the call left its result out and is not incomplete: %v", call)
	}
	recs, _ := call["omitted"].([]any)
	fields := map[string]bool{}
	for _, x := range recs {
		m := x.(map[string]any)
		if m["reason"] != "redacted" || m["sha256"] != nil || m["bytes"] != nil {
			t.Errorf("a redaction record with more than the field: %v", m)
		}
		fields[m["field"].(string)] = true
	}
	if !fields["result"] || !fields["title"] {
		t.Errorf("records %v, want result and title", recs)
	}
}

// TestStateMatchesTheRedactedLog: redacting a folded state leaves the entities as folding the redacted log
// does.
func TestStateMatchesTheRedactedLog(t *testing.T) {
	log := session()
	whole, err := fold.Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	d := json.NewDecoder(strings.NewReader(string(whole.State)))
	d.UseNumber()
	if err := d.Decode(&st); err != nil {
		t.Fatal(err)
	}
	got, err := State(st, secret)
	if err != nil {
		t.Fatal(err)
	}
	red, err := fold.Fold(redactLog(t, log), validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	json.Unmarshal(red.State, &want)
	g, _ := json.Marshal(got["entities"].(map[string]any)["toolCall"])
	w, _ := json.Marshal(want["entities"].(map[string]any)["toolCall"])
	if string(g) != string(w) {
		t.Fatalf("redacted state:\n%s\nfold of the redacted log:\n%s", g, w)
	}
	if strings.Contains(fmt.Sprint(got), "SECRET") {
		t.Fatal("the redacted state holds the secret")
	}
}

// TestDisplayFieldLeavesEntityComplete: a display field left out does not make its entity incomplete.
func TestDisplayFieldLeavesEntityComplete(t *testing.T) {
	st := map[string]any{"entities": map[string]any{"toolCall": map[string]any{"n:c1": map[string]any{
		"toolCallId": "n:c1", "title": "read SECRET", "createdSeq": "1"}}}}
	got, err := State(st, func(r fold.Ref, f string) bool { return f == "title" })
	if err != nil {
		t.Fatal(err)
	}
	e := got["entities"].(map[string]any)["toolCall"].(map[string]any)["n:c1"].(map[string]any)
	if _, ok := e["title"]; ok || e["incomplete"] != nil {
		t.Fatalf("%v", e)
	}
}
