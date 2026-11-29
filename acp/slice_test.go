package acp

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

// The fixture is one connection to a real ACP agent (agy acp 1.5.18) against a synthetic model
// (tools/acpslice): a turn with a thought, text, a plan tool call, a permitted shell command and an answered
// question, then the session's replay.
const fixture = "../conformance/codecs/acp/slice-turn/"

func connection(t *testing.T) []Message {
	t.Helper()
	f, err := os.Open(fixture + "acp.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []Message
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var m Message
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func obj_(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// split cuts the connection at the session/load request: the live part and the replay.
func split(t *testing.T) (live, replay []Message) {
	all := connection(t)
	for i, m := range all {
		if obj_(t, m.Message)["method"] == "session/load" {
			return all[:i], all[i:]
		}
	}
	t.Fatal("no session/load")
	return nil, nil
}

func fold_(t *testing.T, log []json.RawMessage) (fold.Result, map[string]any) {
	t.Helper()
	r, err := fold.Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return r, obj_(t, r.State)
}

func entities(state map[string]any, kind string) map[string]any {
	m, _ := state["entities"].(map[string]any)[kind].(map[string]any)
	return m
}

func ids(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func js(v any) string { b, _ := json.Marshal(v); return string(b) }

// ACP in then ACP out gives the real connection back, every message of both sides (codecs.md §2.3).
func TestSliceRoundTrip(t *testing.T) {
	in := connection(t)
	log, err := Codec{}.Decode(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Codec{}.Encode(log)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("%d messages back, %d in", len(out), len(in))
	}
	for i := range in {
		if out[i].From != in[i].From || js(obj_(t, out[i].Message)) != js(obj_(t, in[i].Message)) {
			t.Fatalf("message %d:\n got %s %s\nwant %s %s", i, out[i].From, out[i].Message, in[i].From, in[i].Message)
		}
	}
}

// The live part decodes to a log valid against the closed schema whose state holds the turn, the prompt,
// the tool calls, the permission request allowed and the question answered, and the agent's statement.
func TestSliceLog(t *testing.T) {
	live, _ := split(t)
	log, err := Codec{}.Decode(live)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range log[1:] {
		if !schema.ValidClosed("Entry", e) {
			t.Errorf("entry invalid: %s", e)
		}
	}
	if h := string(log[0]); !strings.Contains(h, `"unreported":["injected_context","system_prompt","tool_definitions"]`) {
		t.Errorf("header %s", h)
	}
	res, state := fold_(t, log)
	if len(res.Losses) != 0 {
		t.Fatalf("losses %+v", res.Losses)
	}
	turns := entities(state, "turn")
	if len(turns) != 1 {
		t.Fatalf("%d turns", len(turns))
	}
	for _, x := range turns {
		if tm := x.(map[string]any); tm["status"] != "completed" || tm["stopReason"] != "end_turn" || tm["usage"] == nil {
			t.Errorf("turn %v", tm)
		}
	}
	if m := entities(state, "message")["n:00000000-0000-4000-8000-0000000000e1"]; m == nil || m.(map[string]any)["delivery"] != "prompt" {
		t.Errorf("prompt %v", m)
	}
	calls := entities(state, "toolCall")
	if len(calls) != 3 {
		t.Fatalf("%d tool calls", len(calls))
	}
	for id, c := range calls {
		if c.(map[string]any)["status"] != "completed" {
			t.Errorf("tool call %s: %v", id, c)
		}
	}
	kinds := map[string]map[string]any{}
	for _, r := range entities(state, "request") {
		rm := r.(map[string]any)
		kinds[rm["type"].(string)] = rm
	}
	if p := kinds["permission"]; p == nil || p["status"] != "answered" || p["answer"].(map[string]any)["optionId"] != "allow" {
		t.Errorf("permission %v", p)
	}
	if q := kinds["question"]; q == nil || q["status"] != "answered" || q["answer"].(map[string]any)["action"] != "accept" || q["toolCallId"] == nil {
		t.Errorf("question %v", q)
	}
}

// The replay, decoded as a log of its own, gives the live ids for the turn, the agent's messages and
// thoughts and the tool calls; the prompt's user message is the one it cannot: the client's messageId is
// not replayed (codecs.md §2.1).
func TestReplayIdentity(t *testing.T) {
	live, replay := split(t)
	ll, err := Codec{}.Decode(live)
	if err != nil {
		t.Fatal(err)
	}
	rl, err := Codec{}.Decode(replay)
	if err != nil {
		t.Fatal(err)
	}
	_, ls := fold_(t, ll)
	_, rs := fold_(t, rl)
	for _, kind := range []string{"turn", "toolCall"} {
		if a, b := ids(entities(ls, kind)), ids(entities(rs, kind)); !reflect.DeepEqual(a, b) || len(a) == 0 {
			t.Errorf("%s: live %v, replay %v", kind, a, b)
		}
	}
	lm, rm := entities(ls, "message"), entities(rs, "message")
	for id, m := range lm {
		if strings.HasPrefix(id, "n:") {
			if rm[id] != nil {
				t.Errorf("the replay kept the client's message id %s", id)
			}
			continue
		}
		if rm[id] == nil {
			t.Errorf("live message %s (%v) not in the replay", id, m.(map[string]any)["content"])
		}
	}
	if len(rm) != len(lm) {
		t.Errorf("%d replayed messages, %d live", len(rm), len(lm))
	}
}

// The native evidence (codecs.md §2.1), on the raw messages: every replayed tool call id is a live one, the
// permission request's tool call and the question's are live tool calls.
func TestNativeEvidence(t *testing.T) {
	live, replay := split(t)
	calls := func(ms []Message) map[string]bool {
		out := map[string]bool{}
		for _, m := range ms {
			x := obj_(t, m.Message)
			p, _ := x["params"].(map[string]any)
			if u, ok := p["update"].(map[string]any); ok && u["toolCallId"] != nil {
				out[u["toolCallId"].(string)] = true
			}
		}
		return out
	}
	lc, rc := calls(live), calls(replay)
	if !reflect.DeepEqual(lc, rc) || len(lc) != 3 {
		t.Fatalf("live %v, replay %v", lc, rc)
	}
	for _, m := range live {
		x := obj_(t, m.Message)
		p, _ := x["params"].(map[string]any)
		switch x["method"] {
		case "session/request_permission":
			if !lc[p["toolCall"].(map[string]any)["toolCallId"].(string)] {
				t.Error("permission for an unknown tool call")
			}
		case "elicitation/create":
			if !lc[p["toolCallId"].(string)] {
				t.Error("question from an unknown tool call")
			}
		}
	}
}

// What the model received, as capture.json records it (codecs.md §2.2, unreported context): the prompt
// wrapped in more text, a system instruction and tool definitions, none of them in the ACP messages.
func TestCaptureStructure(t *testing.T) {
	raw, err := os.ReadFile(fixture + "capture.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Requests []struct {
			Tools, ToolsWithParameters, SystemInstructionParts int
			Contents                                           []struct {
				Role  string
				Parts []struct {
					Kind                         string
					EqualsPrompt, ContainsPrompt bool
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	main := 0
	for _, r := range c.Requests {
		if r.Tools == 0 {
			continue // an auxiliary request (a title)
		}
		main++
		if r.ToolsWithParameters == 0 || r.SystemInstructionParts == 0 {
			t.Errorf("request %+v", r)
		}
		first := r.Contents[0].Parts[0]
		if !first.ContainsPrompt || first.EqualsPrompt {
			t.Errorf("the prompt was not wrapped: %+v", first)
		}
	}
	if main == 0 {
		t.Fatal("no main request")
	}
}
