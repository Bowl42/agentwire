package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

// The fixture is one turn of a real Codex 0.172.0 against a synthetic model (tools/codexslice): encrypted
// reasoning with a summary, text and a shell call that needs approval, a steer sent while the approval
// waits, the call's output and a final answer.
const fixture = "../conformance/codecs/codex/turn-approval-steer/"

// The client message ids the driver gave its prompt and its steer.
const (
	promptID = "00000000-0000-4000-8000-0000000000c1"
	steerID  = "00000000-0000-4000-8000-0000000000c2"
)

func readLines(t *testing.T, name string) [][]byte {
	t.Helper()
	f, err := os.Open(fixture + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		out = append(out, append([]byte{}, sc.Bytes()...))
	}
	return out
}

func appLines(t *testing.T) []Line {
	var out []Line
	for _, l := range readLines(t, "appserver.jsonl") {
		var x Line
		if err := json.Unmarshal(l, &x); err != nil {
			t.Fatal(err)
		}
		out = append(out, x)
	}
	return out
}

func rolloutLines(t *testing.T) []json.RawMessage {
	var out []json.RawMessage
	for _, l := range readLines(t, "rollout.jsonl") {
		out = append(out, l)
	}
	return out
}

func decodeObj(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func decodeBoth(t *testing.T) (app, rollout []json.RawMessage) {
	t.Helper()
	a, err := Codec{}.DecodeAppServer(appLines(t))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Codec{}.DecodeRollout(rolloutLines(t))
	if err != nil {
		t.Fatal(err)
	}
	return a, r
}

func folded(t *testing.T, log []json.RawMessage) (fold.Result, map[string]any, map[string]any) {
	t.Helper()
	r, err := fold.Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return r, decodeObj(t, r.State), decodeObj(t, r.Projection)
}

func ents(state map[string]any, kind string) map[string]any {
	m, _ := state["entities"].(map[string]any)[kind].(map[string]any)
	return m
}

func get(state map[string]any, kind, id string) map[string]any {
	m, _ := ents(state, kind)[id].(map[string]any)
	return m
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// Decoded logs are valid against the closed schema: no field a reader would not know.
func TestLogsSchemaValid(t *testing.T) {
	a, r := decodeBoth(t)
	for name, log := range map[string][]json.RawMessage{"app-server": a, "rollout": r} {
		if !schema.ValidClosed("Header", log[0]) {
			t.Errorf("%s header invalid: %s", name, log[0])
		}
		for _, e := range log[1:] {
			if !schema.ValidClosed("Entry", e) {
				t.Errorf("%s entry invalid: %s", name, e)
			}
		}
	}
}

// The rollout folds to a complete projection of the whole turn: Codex's own environment item, the prompt,
// the response with encrypted reasoning, text and the call, the call's output, the steer and the answer.
// It still says what Codex sends that the rollout does not hold.
func TestRolloutProjectionComplete(t *testing.T) {
	_, r := decodeBoth(t)
	res, state, proj := folded(t, r)
	if len(res.Losses) != 0 {
		t.Fatalf("losses: %+v", res.Losses)
	}
	if proj["complete"] != true {
		t.Fatalf("projection incomplete: %v", proj["reasons"])
	}
	if u := mustJSON(proj["unreported"]); u != `["system_prompt","tool_definitions"]` {
		t.Fatalf("unreported %s", u)
	}
	if len(proj["system"].([]any)) == 0 {
		t.Error("no system parts from the leading developer item")
	}
	msgs := proj["messages"].([]any)
	var roles []string
	for _, m := range msgs {
		roles = append(roles, str(m.(map[string]any)["role"]))
	}
	if want := []string{"user", "user", "assistant", "tool", "user", "assistant"}; !reflect.DeepEqual(roles, want) {
		t.Fatalf("roles %v, want %v:\n%s", roles, want, mustJSON(msgs))
	}
	text := func(i int) string { return mustJSON(msgs[i]) }
	for i, want := range map[int][]string{
		1: {"SLICE: write hello to a file"},
		2: {`"encrypted":"c3ludGhldGljLWVuY3J5cHRlZC1yZWFzb25pbmc="`, `"summary":true`, "Writing a greeting with echo.",
			"Let me write it.", `"name":"exec_command"`, `"cmd":"echo hello \u003e greeting.txt"`},
		3: {`"call_id":"call_slice_01"`},
		4: {"Keep the file short."},
		5: {"The file now says hello."},
	} {
		for _, w := range want {
			if !strings.Contains(text(i), w) {
				t.Errorf("message %d lacks %s:\n%s", i, w, text(i))
			}
		}
	}
	turn := only(t, ents(state, "turn"))
	if turn["status"] != "completed" || turn["stopReason"] != "end_turn" || turn["promptMessageId"] != "n:"+promptID {
		t.Errorf("turn %v", turn)
	}
	if m := get(state, "message", "n:"+steerID); m["delivery"] != "steer" || m["deliveryState"] != "delivered" {
		t.Errorf("steer %v", m)
	}
	var responses []string
	for _, s := range ents(state, "step") {
		responses = append(responses, str(s.(map[string]any)["responseId"]))
	}
	sort.Strings(responses)
	if !reflect.DeepEqual(responses, []string{"resp_slice_01", "resp_slice_02"}) {
		t.Errorf("step responses %v", responses)
	}
}

func only(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	if len(m) != 1 {
		t.Fatalf("want one entity, have %d", len(m))
	}
	for _, x := range m {
		return x.(map[string]any)
	}
	return nil
}

// The app-server log: partial (it reports no steps), with the turn, both user messages delivered, the
// reasoning summary, the agent messages, the command and its approval, answered once Codex resolved it.
func TestAppServerLog(t *testing.T) {
	a, _ := decodeBoth(t)
	if !strings.Contains(string(a[0]), `"history":"partial"`) {
		t.Fatalf("header %s", a[0])
	}
	res, state, proj := folded(t, a)
	if len(res.Losses) != 0 {
		t.Fatalf("losses: %+v", res.Losses)
	}
	if u := mustJSON(proj["unreported"]); u != `["injected_context","system_prompt","tool_definitions"]` {
		t.Fatalf("unreported %s", u)
	}
	turn := only(t, ents(state, "turn"))
	if turn["status"] != "completed" || turn["stopReason"] != "end_turn" {
		t.Errorf("turn %v", turn)
	}
	for id, delivery := range map[string]string{promptID: "prompt", steerID: "steer"} {
		if m := get(state, "message", "n:"+id); m["delivery"] != delivery || m["deliveryState"] != "delivered" {
			t.Errorf("message %s: %v", id, m)
		}
	}
	if m := get(state, "message", "n:rs_slice_01"); !strings.Contains(mustJSON(m["content"]), "Writing a greeting with echo.") {
		t.Errorf("reasoning %v", m)
	}
	if m := get(state, "message", "n:msg_slice_02"); !strings.Contains(mustJSON(m["content"]), "The file now says hello.") {
		t.Errorf("answer %v", m)
	}
	call := get(state, "toolCall", "n:call_slice_01")
	if call["status"] != "completed" || call["kind"] != "execute" {
		t.Errorf("tool call %v", call)
	}
	req := only(t, ents(state, "request"))
	if req["status"] != "answered" || req["toolCallId"] != "n:call_slice_01" {
		t.Errorf("request %v", req)
	}
	if a := req["answer"].(map[string]any); a["optionId"] != "accept" || a["acknowledged"] != true {
		t.Errorf("answer %v", a)
	}
}

// A steer stays pending from the client's turn/steer until Codex reports its item, which it does when the
// steered input enters the model's input.
func TestSteerDelivery(t *testing.T) {
	a, _ := decodeBoth(t)
	var states []string
	for _, e := range a[1:] {
		u := decodeObj(t, e)["update"].(map[string]any)
		if u["sessionUpdate"] == "user_message" && u["messageId"] == "n:"+steerID && u["deliveryState"] != nil {
			states = append(states, str(u["deliveryState"]))
		}
	}
	if !reflect.DeepEqual(states, []string{"pending", "delivered"}) {
		t.Fatalf("steer delivery states %v", states)
	}
}

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Both forms decode to the same ids: session, turn, tool call, and every message the app-server reports.
// The rollout has more messages only where Codex's own items are, which the app-server does not report.
func TestIdentityAcrossForms(t *testing.T) {
	a, r := decodeBoth(t)
	_, as, _ := folded(t, a)
	_, rs, _ := folded(t, r)
	if x, y := as["session"].(map[string]any)["sessionId"], rs["session"].(map[string]any)["sessionId"]; x != y {
		t.Fatalf("sessions %v and %v", x, y)
	}
	for _, kind := range []string{"turn", "toolCall"} {
		if x, y := keys(ents(as, kind)), keys(ents(rs, kind)); !reflect.DeepEqual(x, y) || len(x) == 0 {
			t.Errorf("%s ids: app-server %v, rollout %v", kind, x, y)
		}
	}
	am, rm := ents(as, "message"), ents(rs, "message")
	if len(am) != 5 { // prompt, steer, reasoning, two agent messages
		t.Errorf("%d app-server messages, want 5", len(am))
	}
	for id := range am {
		if rm[id] == nil {
			t.Errorf("message %s only in the app-server log", id)
		}
	}
	for id, m := range rm {
		if am[id] == nil && m.(map[string]any)["source"] != "synthetic" {
			t.Errorf("message %s only in the rollout and not Codex's own: %v", id, m)
		}
	}
}

// The native evidence the ids rest on (spec/codecs.md §4.1), checked on the raw lines rather than assumed.
func TestNativeEvidence(t *testing.T) {
	var thread, turn string
	appItems := map[string]map[string]any{} // id -> item, from item/completed
	var appUsers []map[string]any
	for _, l := range appLines(t) {
		m := decodeObj(t, l.Line)
		p, _ := m["params"].(map[string]any)
		switch m["method"] {
		case "thread/started":
			thread = str(p["thread"].(map[string]any)["id"])
		case "turn/started":
			turn = str(p["turn"].(map[string]any)["id"])
		case "item/completed":
			it := p["item"].(map[string]any)
			appItems[str(it["id"])] = it
			if it["type"] == "userMessage" {
				appUsers = append(appUsers, it)
			}
		}
	}
	var typed []map[string]any // user-typed response items, in order
	var completedUsers []map[string]any
	items := map[string]map[string]any{}
	for _, l := range rolloutLines(t) {
		m := decodeObj(t, l)
		p := m["payload"].(map[string]any)
		switch m["type"] {
		case "session_meta":
			if p["id"] != thread {
				t.Errorf("session_meta.id %v, thread %s", p["id"], thread)
			}
		case "event_msg":
			switch p["type"] {
			case "task_started":
				if p["turn_id"] != turn {
					t.Errorf("task_started.turn_id %v, turn %s", p["turn_id"], turn)
				}
			case "item_completed":
				if p["turn_id"] != turn || p["thread_id"] != thread {
					t.Errorf("item_completed of %v/%v", p["thread_id"], p["turn_id"])
				}
				if it := p["item"].(map[string]any); it["type"] == "UserMessage" {
					completedUsers = append(completedUsers, it)
				}
			}
		case "response_item":
			if id := str(p["id"]); id != "" {
				items[id] = p
			}
			if c := str(p["call_id"]); c != "" && p["type"] == "function_call" {
				items["call:"+c] = p
			}
			if p["type"] == "message" && p["role"] == "user" && strings.Contains(mustJSON(p), `"provenance":{"type":"user"}`) {
				typed = append(typed, p)
			}
		}
	}
	for id, it := range appItems {
		switch it["type"] {
		case "reasoning", "agentMessage":
			if items[id] == nil {
				t.Errorf("app-server %s %s has no response_item with its id", it["type"], id)
			}
		case "commandExecution":
			if items["call:"+id] == nil {
				t.Errorf("app-server command %s has no function_call with that call_id", id)
			}
		}
	}
	if len(appUsers) != 2 || len(completedUsers) != 2 || len(typed) != 2 {
		t.Fatalf("user items: app-server %d, item_completed %d, typed response items %d", len(appUsers), len(completedUsers), len(typed))
	}
	// The pairing itself (spec/codecs.md §4.1): within the turn, the k-th typed response_item and the k-th
	// UserMessage item_completed carry the same input, and the completion names the turn.
	for k := range typed {
		var sent []string
		for _, c := range list(typed[k]["content"]) {
			sent = append(sent, str(o(c)["text"]))
		}
		var done []string
		for _, c := range list(completedUsers[k]["content"]) {
			done = append(done, str(o(c)["text"]))
		}
		if mustJSON(sent) != mustJSON(done) {
			t.Errorf("pair %d: response_item %v, item_completed %v", k, sent, done)
		}
	}
	for k := range appUsers {
		a, c := appUsers[k], completedUsers[k]
		if a["id"] != c["id"] || a["clientId"] != c["client_id"] {
			t.Errorf("user %d: app-server %v/%v, rollout %v/%v", k, a["id"], a["clientId"], c["id"], c["client_id"])
		}
	}
	if appUsers[0]["clientId"] != promptID || appUsers[1]["clientId"] != steerID {
		t.Errorf("client ids %v, %v", appUsers[0]["clientId"], appUsers[1]["clientId"])
	}
}

// What the synthetic model received, as capture.json records it (spec/codecs.md §4.6): every input item is
// a rollout response_item, in file order, except the instructions, whose text is consistent with the rollout's base
// instructions; every request carries tool definitions; the items Codex adds itself (developer, environment)
// are sent and are in the rollout, but no app-server item reports them.
func TestCaptureStructure(t *testing.T) {
	raw, err := os.ReadFile(fixture + "capture.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Requests []struct {
			Tools struct{ Count, WithParameters int }
			Input []struct {
				Type, Role   string
				RolloutLine  *int
				Instructions map[string]bool
				Unexplained  bool
			}
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	rollout := rolloutLines(t)
	appIDs := map[string]bool{}
	for _, l := range appLines(t) {
		m := decodeObj(t, l.Line)
		if p, ok := m["params"].(map[string]any); ok {
			if it, ok := p["item"].(map[string]any); ok {
				appIDs[str(it["id"])] = true
			}
		}
	}
	own := 0
	for i, r := range c.Requests {
		if r.Tools.Count == 0 || r.Tools.WithParameters == 0 {
			t.Errorf("request %d tools %+v", i, r.Tools)
		}
		last := -1
		instructions := 0
		for j, in := range r.Input {
			switch {
			case in.Unexplained:
				t.Errorf("request %d item %d unexplained", i, j)
			case in.Instructions["consistentWithBaseInstructions"]:
				instructions++
			case in.RolloutLine != nil:
				n := *in.RolloutLine
				if n <= last {
					t.Errorf("request %d: rollout line %d after %d", i, n, last)
				}
				last = n
				l := decodeObj(t, rollout[n])
				p := l["payload"].(map[string]any)
				if l["type"] != "response_item" || p["type"] != in.Type {
					t.Errorf("request %d item %d: rollout line %d is %v %v", i, j, n, l["type"], p["type"])
				}
				if p["type"] == "message" && p["role"] != "assistant" && !strings.Contains(mustJSON(p), `"provenance":{"type":"user"}`) {
					own++
					if appIDs[str(p["id"])] {
						t.Errorf("Codex's own item %v is an app-server item", p["id"])
					}
				}
			}
		}
		if instructions != 1 {
			t.Errorf("request %d: %d instruction items", i, instructions)
		}
	}
	if own == 0 {
		t.Error("no item of Codex's own reached the model")
	}
}

// Reading the rollout in batches, cut anywhere and with the file seen idle at the cut, gives the log read
// whole (spec/codecs.md §4.7).
func TestRolloutSplitsOnFixture(t *testing.T) {
	lines := rolloutLines(t)
	whole, err := Codec{}.DecodeRollout(lines)
	if err != nil {
		t.Fatal(err)
	}
	read := func(cuts []int, idle bool) []json.RawMessage {
		r := Codec{}.NewRolloutReader()
		from := 0
		for _, c := range append(cuts, len(lines)) {
			if err := r.Read(lines[from:c]); err != nil {
				t.Fatal(err)
			}
			if idle {
				if err := r.Idle(); err != nil {
					t.Fatal(err)
				}
			}
			from = c
		}
		log, err := r.Log(true)
		if err != nil {
			t.Fatal(err)
		}
		return log
	}
	for i := 0; i <= len(lines); i++ {
		if got := read([]int{i}, true); mustJSON(got) != mustJSON(whole) {
			t.Fatalf("cut at %d differs from the whole read", i)
		}
	}
	var every []int
	for i := 1; i < len(lines); i++ {
		every = append(every, i)
	}
	if got := read(every, true); mustJSON(got) != mustJSON(whole) {
		t.Fatal("line by line differs from the whole read")
	}
}

// Inputs are validated at the boundary, and one log is one thread.
func TestBoundaryValidation(t *testing.T) {
	big := json.RawMessage(`{"type":"x","payload":{"pad":"` + strings.Repeat("a", int(validate.Defaults().NativeEvent)) + `"}}`)
	if _, err := (Codec{}).DecodeRollout(append(rolloutLines(t)[:1], big)); err == nil {
		t.Error("an oversized rollout line was accepted")
	}
	dup := json.RawMessage(`{"type":"x","type":"y","payload":{}}`)
	if _, err := (Codec{}).DecodeRollout(append(rolloutLines(t)[:1], dup)); err == nil {
		t.Error("a rollout line with duplicate keys was accepted")
	}
	deep := json.RawMessage(`{"type":"x","payload":{"a":` + strings.Repeat("[", 70) + strings.Repeat("]", 70) + `}}`)
	if _, err := (Codec{}).DecodeRollout(append(rolloutLines(t)[:1], deep)); err == nil {
		t.Error("a rollout line over the depth bound was accepted")
	}
	other := json.RawMessage(`{"timestamp":"2026-11-27T00:00:00Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"00000000-0000-4000-8000-0000000000ff","turn_id":"t","item":{"type":"AgentMessage","id":"m","content":[]}}}`)
	if _, err := (Codec{}).DecodeRollout(append(rolloutLines(t), other)); err == nil {
		t.Error("a rollout line of another thread was merged")
	}
	otherLive := Line{Dir: "out", Line: json.RawMessage(`{"method":"turn/started","params":{"threadId":"00000000-0000-4000-8000-0000000000ff","turn":{"id":"t"}}}`)}
	if _, err := (Codec{}).DecodeAppServer(append(appLines(t), otherLive)); err == nil {
		t.Error("an app-server message of another thread was merged")
	}
}

// Supplied limits are checked before use.
func TestInvalidLimitsRefused(t *testing.T) {
	l := validate.Defaults()
	l.NativeEvent = validate.Table["NativeEvent"].Hard + 1 // over its hard limit; nothing would trip it naturally
	if _, err := (Codec{Limits: l}).DecodeAppServer(appLines(t)); err == nil {
		t.Error("app-server session decoded under invalid limits")
	}
	if _, err := (Codec{Limits: l}).DecodeRollout(rolloutLines(t)); err == nil {
		t.Error("rollout decoded under invalid limits")
	}
}
