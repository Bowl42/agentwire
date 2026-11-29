package pi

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

// The fixture is one prompt to a real pi 1.6.1 against a synthetic model (tools/pislice): thinking, text and
// a bash call in one response, the call's result, a synthetic extension's context edit replacing that
// result, a final answer, then get_entries.
const fixture = "../conformance/codecs/pi/turn-tool-context-edit/"

const replacement = "[output elided by the slice extension]"

// profile is the compatibility profile the slice verified (spec/codecs.md §5.5).
const profile = "pi-coding-agent@1.6.1"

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

func rpcLines(t *testing.T) []Line {
	var out []Line
	for _, l := range readLines(t, "rpc.jsonl") {
		var x Line
		if err := json.Unmarshal(l, &x); err != nil {
			t.Fatal(err)
		}
		out = append(out, x)
	}
	return out
}

func sessionLines(t *testing.T) []json.RawMessage {
	var out []json.RawMessage
	for _, l := range readLines(t, "session.jsonl") {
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

func decodeBoth(t *testing.T) (rpc, session []json.RawMessage) {
	t.Helper()
	r, err := Codec{Profile: profile}.DecodeRPC(rpcLines(t))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Codec{Profile: profile}.DecodeSession(sessionLines(t))
	if err != nil {
		t.Fatal(err)
	}
	return r, s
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

func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// Decoded logs are valid against the closed schema.
func TestLogsSchemaValid(t *testing.T) {
	r, s := decodeBoth(t)
	for name, log := range map[string][]json.RawMessage{"rpc": r, "session": s} {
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

// Both forms fold to a complete projection that is the request pi sends: the system prompt and tools from
// pi's system message, the prompt, the response with signed thinking, text and the call, the result as the
// context edit replaced it, and the answer; nothing unreported.
func TestProjectionsComplete(t *testing.T) {
	r, s := decodeBoth(t)
	for name, log := range map[string][]json.RawMessage{"rpc": r, "session": s} {
		res, state, proj := folded(t, log)
		if len(res.Losses) != 0 {
			t.Errorf("%s losses: %+v", name, res.Losses)
		}
		if proj["complete"] != true {
			t.Errorf("%s projection incomplete: %v", name, proj["reasons"])
		}
		if u := mustJSON(proj["unreported"]); u != `[]` {
			t.Errorf("%s unreported %s", name, u)
		}
		if len(proj["system"].([]any)) == 0 || len(proj["tools"].([]any)) != 4 {
			t.Errorf("%s system %v, tools %v", name, proj["system"], proj["tools"])
		}
		for _, tool := range proj["tools"].([]any) {
			if tool.(map[string]any)["inputSchema"] == nil {
				t.Errorf("%s tool without its schema: %v", name, tool)
			}
		}
		msgs := proj["messages"].([]any)
		var roles []string
		for _, m := range msgs {
			roles = append(roles, m.(map[string]any)["role"].(string))
		}
		if want := []string{"user", "assistant", "tool", "assistant"}; !reflect.DeepEqual(roles, want) {
			t.Fatalf("%s roles %v:\n%s", name, roles, mustJSON(msgs))
		}
		for i, want := range map[int][]string{
			0: {"SLICE: write hello to a file"},
			1: {`"signature":"c3ludGhldGljLXNpZ25hdHVyZQ=="`, `"origin":"anthropic.messages"`, "bash will do.", "Writing it now.",
				`"name":"bash"`, `"command":"echo hello \u003e greeting.txt"`},
			2: {replacement},
			3: {"The file now says hello."},
		} {
			for _, w := range want {
				if !strings.Contains(mustJSON(msgs[i]), w) {
					t.Errorf("%s message %d lacks %s:\n%s", name, i, w, mustJSON(msgs[i]))
				}
			}
		}
		call := ents(state, "toolCall")["n:toolu_pi_01"].(map[string]any)
		if !strings.Contains(mustJSON(call["result"]), "(no output)") || !strings.Contains(mustJSON(call["contextResult"]), replacement) {
			t.Errorf("%s tool call keeps the original and the replacement: %v", name, call)
		}
		if call["kind"] != "execute" {
			t.Errorf("%s tool kind %v", name, call["kind"])
		}
		for _, turn := range ents(state, "turn") {
			if tm := turn.(map[string]any); tm["status"] != "completed" || tm["stopReason"] != "end_turn" {
				t.Errorf("%s turn %v", name, tm)
			}
		}
	}
}

// Both forms give the same ids: session, messages, tool call, turn and steps.
func TestIdentityAcrossForms(t *testing.T) {
	r, s := decodeBoth(t)
	_, rs, _ := folded(t, r)
	_, ss, _ := folded(t, s)
	if a, b := rs["session"].(map[string]any)["sessionId"], ss["session"].(map[string]any)["sessionId"]; a != b {
		t.Fatalf("sessions %v and %v", a, b)
	}
	for _, kind := range []string{"message", "toolCall", "turn", "step"} {
		if a, b := keys(ents(rs, kind)), keys(ents(ss, kind)); !reflect.DeepEqual(a, b) || len(a) == 0 {
			t.Errorf("%s ids: rpc %v, session %v", kind, a, b)
		}
	}
	for id, m := range ents(ss, "message") {
		if mm := m.(map[string]any); mm["native"] != nil && mustJSON(mm["native"]) != mustJSON(ents(rs, "message")[id].(map[string]any)["native"]) {
			t.Errorf("message %s native ids differ", id)
		}
	}
}

// The native evidence the ids rest on (spec/codecs.md §5.1), checked on the raw lines.
func TestNativeEvidence(t *testing.T) {
	var live []map[string]any
	var sessionID string
	var entries []any
	for _, l := range rpcLines(t) {
		m := decodeObj(t, l.Line)
		switch {
		case m["type"] == "message_end":
			live = append(live, m["message"].(map[string]any))
		case m["type"] == "response" && m["command"] == "get_state":
			sessionID = m["data"].(map[string]any)["sessionId"].(string)
		case m["type"] == "response" && m["command"] == "get_entries":
			entries = m["data"].(map[string]any)["entries"].([]any)
		}
	}
	lines := sessionLines(t)
	header := decodeObj(t, lines[0])
	if header["id"] != sessionID {
		t.Errorf("header id %v, get_state sessionId %s", header["id"], sessionID)
	}
	var stored []map[string]any
	for i, l := range lines[1:] {
		e := decodeObj(t, l)
		if mustJSON(e) != mustJSON(entries[i]) {
			t.Errorf("entry %d differs from get_entries", i)
		}
		if e["type"] == "message" {
			stored = append(stored, e["message"].(map[string]any))
		}
	}
	if len(live) != len(stored) || len(live) != 5 {
		t.Fatalf("%d live messages, %d stored", len(live), len(stored))
	}
	for i := range live {
		if mustJSON(live[i]) != mustJSON(stored[i]) {
			t.Errorf("message %d: the event's object differs from the file's", i)
		}
	}
}

// What the synthetic model received, as capture.json records it (spec/codecs.md §5.5).
func TestCaptureStructure(t *testing.T) {
	raw, err := os.ReadFile(fixture + "capture.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Requests []struct {
			System   struct{ EqualsSystemMessage bool }
			Tools    struct{ EqualToolsAdded bool }
			Messages []struct {
				Blocks []struct {
					Type        string
					Entry       string
					ContextEdit string
					Unexplained bool
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	edited := false
	for i, r := range c.Requests {
		if !r.System.EqualsSystemMessage || !r.Tools.EqualToolsAdded {
			t.Errorf("request %d: system %v, tools %v", i, r.System, r.Tools)
		}
		for _, m := range r.Messages {
			for _, b := range m.Blocks {
				if b.Unexplained || b.Entry == "" {
					t.Errorf("request %d: block %+v unexplained", i, b)
				}
				edited = edited || (b.Type == "tool_result" && b.ContextEdit != "")
			}
		}
	}
	if !edited {
		t.Error("no request carried the context edit's replacement")
	}
}

// A live context edit whose target no get_entries response names is reported, and the projection says it
// is incomplete rather than give the unedited result.
func TestUnresolvedLiveContextEdit(t *testing.T) {
	var lines []Line
	for _, l := range rpcLines(t) {
		if !strings.Contains(string(l.Line), `"command":"get_entries"`) {
			lines = append(lines, l)
		}
	}
	log, err := Codec{}.DecodeRPC(lines)
	if err != nil {
		t.Fatal(err)
	}
	unreconciled := false
	for _, e := range log[1:] {
		u := decodeObj(t, e)["update"].(map[string]any)
		unreconciled = unreconciled || (u["sessionUpdate"] == "loss" && u["kind"] == "unreconciled")
	}
	_, _, proj := folded(t, log)
	if !unreconciled || proj["complete"] != false {
		t.Fatalf("unreconciled %v, complete %v", unreconciled, proj["complete"])
	}
}

// Inputs are validated at the boundary, limits are checked, and one log is one session.
func TestBoundaryValidation(t *testing.T) {
	head := sessionLines(t)[:1]
	big := json.RawMessage(`{"type":"x","pad":"` + strings.Repeat("a", int(validate.Defaults().NativeEvent)) + `"}`)
	dup := json.RawMessage(`{"type":"x","type":"y"}`)
	deep := json.RawMessage(`{"type":"x","a":` + strings.Repeat("[", 70) + strings.Repeat("]", 70) + `}`)
	for name, l := range map[string]json.RawMessage{"oversized": big, "duplicate key": dup, "deep": deep} {
		if _, err := (Codec{}).DecodeSession(append(append([]json.RawMessage{}, head...), l)); err == nil {
			t.Errorf("a %s line was accepted", name)
		}
	}
	second := json.RawMessage(`{"type":"session","version":3,"id":"00000000-0000-4000-8000-0000000000ff","timestamp":"2026-11-27T00:00:00Z","cwd":"/w"}`)
	if _, err := (Codec{}).DecodeSession(append(sessionLines(t), second)); err == nil {
		t.Error("a second session header was merged")
	}
	l := validate.Defaults()
	l.ListEntries = 0
	if _, err := (Codec{Limits: l}).DecodeSession(sessionLines(t)); err == nil || !strings.Contains(err.Error(), "limits") {
		t.Errorf("invalid limits: %v", err)
	}
	if _, err := (Codec{Limits: l}).DecodeRPC(rpcLines(t)); err == nil || !strings.Contains(err.Error(), "limits") {
		t.Errorf("invalid limits: %v", err)
	}
}

// The system prompt is rendered as pi renders it (spec/codecs.md §5.1): content, then the sections in the
// order they are written, joined by blank lines. Decoding into a map would lose that order.
func TestSystemPromptRendering(t *testing.T) {
	var want []string
	for _, l := range sessionLines(t) {
		e := decodeObj(t, l)
		if m, _ := e["message"].(map[string]any); m != nil && m["role"] == "system" {
			if c, _ := m["content"].(string); c != "" {
				want = append(want, c)
			}
			for _, k := range keysAt(l, "message", "sections") {
				want = append(want, m["sections"].(map[string]any)[k].(string))
			}
		}
	}
	if len(want) < 3 {
		t.Fatalf("fixture: %d system parts", len(want))
	}
	r, s := decodeBoth(t)
	for name, log := range map[string][]json.RawMessage{"rpc": r, "session": s} {
		_, _, proj := folded(t, log)
		if got := proj["system"].([]any)[0].(map[string]any)["text"]; got != strings.Join(want, "\n\n") {
			t.Errorf("%s system prompt out of order:\n%v", name, got)
		}
	}
}
