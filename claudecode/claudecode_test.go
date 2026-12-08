package claudecode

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

// The fixture is one turn of a real Claude Code 2.1.332 against a synthetic model (tools/claudeslice):
// thinking, text and a Bash tool call that asks for permission, the host's answer, the result and the
// final answer.
const fixture = "../conformance/codecs/claude-code/turn-tool-permission/"

func readLines(t *testing.T, name string) [][]byte {
	t.Helper()
	f, err := os.Open(fixture + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<22)
	for sc.Scan() {
		out = append(out, append([]byte{}, sc.Bytes()...))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func streamLines(t *testing.T) []Line {
	var out []Line
	for _, l := range readLines(t, "stream.jsonl") {
		var x Line
		if err := json.Unmarshal(l, &x); err != nil {
			t.Fatal(err)
		}
		out = append(out, x)
	}
	return out
}

func transcriptLines(t *testing.T) []json.RawMessage {
	var out []json.RawMessage
	for _, l := range readLines(t, "transcript.jsonl") {
		out = append(out, l)
	}
	return out
}

func decodeBoth(t *testing.T) (stream, transcript []json.RawMessage) {
	t.Helper()
	s, err := Codec{}.DecodeStream(streamLines(t))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := Codec{}.DecodeTranscript(transcriptLines(t))
	if err != nil {
		t.Fatal(err)
	}
	return s, tr
}

func folded(t *testing.T, log []json.RawMessage) (fold.Result, map[string]any, map[string]any) {
	t.Helper()
	r, err := fold.Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var state, proj map[string]any
	if err := json.Unmarshal(r.State, &state); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(r.Projection, &proj); err != nil {
		t.Fatal(err)
	}
	return r, state, proj
}

// The expected model history of the turn, as the synthetic model was asked and answered.
const wantMessages = `[
 {"role":"user","parts":[{"type":"text","text":"SLICE: print hello with echo"}]},
 {"role":"assistant","extra":{"agentwire":{"model":"claude-sonnet-4-5"}},"parts":[
  {"type":"reasoning","origin":"anthropic.messages","reasoning":{"text":"The user wants a greeting printed; I will write it with echo."},"signature":"c3ludGhldGljLXNpZ25hdHVyZQ=="},
  {"type":"text","text":"Let me run that."},
  {"type":"text","text":"It writes one file."},
  {"type":"tool_call","tool_call":{"id":"toolu_slice_01","name":"Bash","arguments":{"command":"echo hello > greeting.txt","description":"Write hello to a file"}}}]},
 {"role":"tool","parts":[{"type":"tool_result","tool_result":{"call_id":"toolu_slice_01","content":[{"type":"text","text":"(Bash completed with no output)"}]}}]},
 {"role":"assistant","extra":{"agentwire":{"model":"claude-sonnet-4-5"}},"parts":[{"type":"text","text":"The file now says hello."}]}
]`

func messages(t *testing.T, proj map[string]any) any {
	t.Helper()
	b, _ := json.Marshal(proj["messages"])
	var v any
	json.Unmarshal(b, &v)
	return v
}

func want(t *testing.T) any {
	var v any
	if err := json.Unmarshal([]byte(wantMessages), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Decoded logs are valid against the closed schema: no field the reader would not know.
func TestLogsSchemaValid(t *testing.T) {
	s, tr := decodeBoth(t)
	for name, log := range map[string][]json.RawMessage{"stream": s, "transcript": tr} {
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

// The live log folds to a complete projection holding the whole turn.
func TestStreamProjectionComplete(t *testing.T) {
	s, _ := decodeBoth(t)
	r, state, proj := folded(t, s)
	if len(r.Losses) != 0 {
		t.Fatalf("losses: %+v", r.Losses)
	}
	if proj["complete"] != true {
		t.Fatalf("projection incomplete: %v", proj["reasons"])
	}
	if got := messages(t, proj); !reflect.DeepEqual(got, want(t)) {
		g, _ := json.Marshal(got)
		t.Fatalf("messages:\n%s", g)
	}
	ents := state["entities"].(map[string]any)
	req := only(t, ents["request"])
	if req["status"] != "answered" || req["answer"].(map[string]any)["optionId"] != "allow" {
		t.Fatalf("permission request: %v", req)
	}
	turn := only(t, ents["turn"])
	if turn["status"] != "completed" || turn["stopReason"] != "end_turn" {
		t.Fatalf("turn: %v", turn)
	}
	call := only(t, ents["toolCall"])
	if call["status"] != "completed" || call["kind"] != "execute" {
		t.Fatalf("tool call: %v", call)
	}
}

func only(t *testing.T, v any) map[string]any {
	t.Helper()
	m, _ := v.(map[string]any)
	if len(m) != 1 {
		t.Fatalf("want one entity, have %d", len(m))
	}
	for _, x := range m {
		return x.(map[string]any)
	}
	return nil
}

// The transcript yields the same messages. Its attachment lines of known injected types become injected
// contexts: they stay out of the messages and the projection, complete for the conversation, says that
// Claude Code adds context it does not report.
func TestTranscriptProjection(t *testing.T) {
	_, tr := decodeBoth(t)
	r, state, proj := folded(t, tr)
	if len(r.Losses) != 0 {
		t.Fatalf("losses: %+v", r.Losses)
	}
	if got := messages(t, proj); !reflect.DeepEqual(got, want(t)) {
		g, _ := json.Marshal(got)
		t.Fatalf("messages:\n%s", g)
	}
	if proj["complete"] != true {
		t.Fatalf("projection incomplete: %v", proj["reasons"])
	}
	if u := mustJSON(proj["unreported"]); u != `["injected_context","system_prompt","tool_definitions"]` {
		t.Fatalf("unreported %s", u)
	}
	// The fixture has nine attachment lines of injected types (total_tokens_reminder twice) and three of types
	// observed to add nothing.
	if n := len(state["entities"].(map[string]any)["injectedContext"].(map[string]any)); n != 9 {
		t.Fatalf("%d injected contexts", n)
	}
}

// The live form shows no injected context at all; the projection must still not pass for the request sent.
func TestStreamStatesUnreported(t *testing.T) {
	s, _ := decodeBoth(t)
	_, _, proj := folded(t, s)
	if u := mustJSON(proj["unreported"]); u != `["injected_context","system_prompt","tool_definitions"]` {
		t.Fatalf("unreported %s", u)
	}
}

// The statement rests on evidence for a version: a version without evidence gets none, so its projection
// makes no claim either way.
func TestUnreportedOnlyForKnownVersions(t *testing.T) {
	var lines []json.RawMessage
	for _, l := range transcriptLines(t) {
		lines = append(lines, json.RawMessage(strings.ReplaceAll(string(l), `"version":"2.1.332"`, `"version":"9.9.9"`)))
	}
	var drop []json.RawMessage
	for _, l := range lines {
		if !bytes.Contains(l, []byte(`"type":"attachment"`)) {
			drop = append(drop, l)
		}
	}
	log, err := Codec{}.DecodeTranscript(drop)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(log[0], []byte("unreported")) {
		t.Fatalf("header %s", log[0])
	}
	_, _, proj := folded(t, log)
	if _, ok := proj["unreported"]; ok {
		t.Fatalf("unreported %v", proj["unreported"])
	}
}

// What Claude Code rendered for the model, where a line holds it, is kept as the injected context's content
// and still never enters the messages. An attachment type not known as injected context stays raw and keeps
// the projection incomplete.
func TestAttachmentMapping(t *testing.T) {
	sid := `"sessionId":"` + fixtureSession(t) + `"`
	lines := append(transcriptLines(t),
		json.RawMessage(`{"type":"attachment","uuid":"00000000-0000-4000-8000-0000000000a1",`+sid+
			`,"attachment":{"type":"date"},"rendered":[{"content":"Today is a synthetic day."}]}`))
	log, err := Codec{}.DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, state, proj := folded(t, log)
	x := state["entities"].(map[string]any)["injectedContext"].(map[string]any)["n:00000000-0000-4000-8000-0000000000a1"]
	if !strings.Contains(mustJSON(x), "Today is a synthetic day.") {
		t.Fatalf("injected context %v", x)
	}
	if strings.Contains(mustJSON(proj["messages"]), "synthetic day") || proj["complete"] != true {
		t.Fatalf("projection %v", proj)
	}

	lines = append(transcriptLines(t),
		json.RawMessage(`{"type":"attachment","uuid":"00000000-0000-4000-8000-0000000000a2",`+sid+
			`,"attachment":{"type":"something_new"}}`))
	log, err = Codec{}.DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, _, proj = folded(t, log)
	if proj["complete"] != false || !strings.Contains(mustJSON(proj["reasons"]), "unknown_update") {
		t.Fatalf("projection with an unknown attachment: %v", proj["reasons"])
	}
}

// Live and stored forms of the same session decode to the same entity ids, so a host can switch between
// them. The permission request exists only live.
func TestIdentityAcrossForms(t *testing.T) {
	s, tr := decodeBoth(t)
	_, ss, _ := folded(t, s)
	_, ts, _ := folded(t, tr)
	if a, b := ss["session"].(map[string]any)["sessionId"], ts["session"].(map[string]any)["sessionId"]; a != b {
		t.Fatalf("session ids %v and %v", a, b)
	}
	se, te := ss["entities"].(map[string]any), ts["entities"].(map[string]any)
	for _, kind := range []string{"turn", "message", "step", "toolCall"} {
		if a, b := keys(se[kind]), keys(te[kind]); !reflect.DeepEqual(a, b) || len(a) == 0 {
			t.Errorf("%s ids differ: live %v, transcript %v", kind, a, b)
		}
	}
	if len(keys(te["request"])) != 0 {
		t.Error("a request decoded from the transcript")
	}
}

func keys(v any) []string {
	m, _ := v.(map[string]any)
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The native evidence the ids rest on (spec/codecs.md §3.1), checked on the raw lines rather than assumed.
// Live, a fragment's block index is the stream block open when it arrives, of the same type; each
// transcript assistant line has a stream fragment with the same uuid and message id, and its apiBlockIndex
// is that index. Matching by uuid, not by block type, so a response with two text blocks (the fixture has
// one) cannot pass by accident. The prompt's and the tool result's uuids are the same in both forms, and
// the session id names the session in both.
func TestNativeEvidence(t *testing.T) {
	type frag struct {
		msg   string
		index int
	}
	live := map[string]frag{}
	streamUser := map[string]bool{}
	var streamSession string
	open, openType := -1, ""
	for _, l := range streamLines(t) {
		m := decodeObj(t, l.Line)
		if sid := str(m["session_id"]); sid != "" {
			streamSession = sid
		}
		switch m["type"] {
		case "user":
			streamUser[str(m["uuid"])] = true
		case "assistant":
			mm := m["message"].(map[string]any)
			typ := str(mm["content"].([]any)[0].(map[string]any)["type"])
			if open < 0 || typ != openType {
				t.Fatalf("fragment %s (%s) arrived with block %d (%s) open", m["uuid"], typ, open, openType)
			}
			live[str(m["uuid"])] = frag{str(mm["id"]), open}
		case "stream_event":
			ev := m["event"].(map[string]any)
			switch ev["type"] {
			case "content_block_start":
				open, openType = atoi(t, ev["index"]), str(ev["content_block"].(map[string]any)["type"])
			case "content_block_stop":
				open, openType = -1, ""
			}
		}
	}
	matched, texts := 0, map[string]int{}
	for _, raw := range transcriptLines(t) {
		m := decodeObj(t, raw)
		if sid := str(m["sessionId"]); sid != "" && sid != streamSession {
			t.Fatalf("transcript session %s, stream session %s", sid, streamSession)
		}
		switch m["type"] {
		case "user":
			if !streamUser[str(m["uuid"])] {
				t.Errorf("transcript user %s not in the stream", m["uuid"])
			}
		case "assistant":
			mm := m["message"].(map[string]any)
			f, ok := live[str(m["uuid"])]
			if !ok || f.msg != str(mm["id"]) || f.index != atoi(t, m["apiBlockIndex"]) {
				t.Errorf("transcript %s %s index %v: live %+v", m["uuid"], mm["id"], m["apiBlockIndex"], f)
			}
			texts[str(mm["id"])+"/"+str(mm["content"].([]any)[0].(map[string]any)["type"])]++
			matched++
		}
	}
	if matched != 5 || texts["msg_slice_01/text"] != 2 {
		t.Fatalf("matched %d assistant lines (%v), want 5 with two text blocks in one response", matched, texts)
	}
}

func decodeObj(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

// fixtureSession is the session id the fixture's transcript names.
func fixtureSession(t *testing.T) string {
	for _, l := range transcriptLines(t) {
		if sid := str(decodeObj(t, l)["sessionId"]); sid != "" {
			return sid
		}
	}
	t.Fatal("no session id in the fixture")
	return ""
}

// What the synthetic model received, as capture.json records its structure (spec/codecs.md §3.6): every
// block of every request came from a transcript line; the context before the prompt is exactly the
// attachments of recognized injected types, and attachments of other types never reach the model; the
// tool result carries an attachment appended to it; tool definitions are sent whole while the forms give
// names at most; a system prompt is sent.
func TestCaptureStructure(t *testing.T) {
	raw, err := os.ReadFile(fixture + "capture.json")
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Requests []struct {
			System   struct{ Blocks int }
			Tools    struct{ Count, WithInputSchema int }
			Messages []struct {
				Role   string
				Blocks []struct {
					Type     string
					From     map[string]any
					Appended []map[string]any
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	attachments := map[string]string{}
	lines := map[string]string{}
	for _, l := range transcriptLines(t) {
		m := decodeObj(t, l)
		lines[str(m["uuid"])] = str(m["type"])
		if m["type"] == "attachment" {
			attachments[str(m["uuid"])] = str(m["attachment"].(map[string]any)["type"])
		}
	}
	sent := map[string]bool{}
	note := func(from map[string]any) {
		if from["unexplained"] != nil {
			t.Errorf("a request block no transcript line explains")
		}
		if a := str(from["attachment"]); a != "" {
			typ, ok := attachments[a]
			if !ok || !injectedTypes[typ] {
				t.Errorf("attachment %s (%q) reached the model but is not recognized injected context", a, typ)
			}
			sent[a] = true
		}
		for _, k := range []string{"user", "assistant"} {
			if u := str(from[k]); u != "" && lines[u] != k {
				t.Errorf("%s %s is not a %s line of the transcript", k, u, k)
			}
		}
	}
	appended := 0
	for _, r := range c.Requests {
		if r.System.Blocks == 0 || r.Tools.Count == 0 || r.Tools.WithInputSchema != r.Tools.Count {
			t.Errorf("request system %d, tools %+v", r.System.Blocks, r.Tools)
		}
		for _, m := range r.Messages {
			for _, b := range m.Blocks {
				note(b.From)
				for _, a := range b.Appended {
					if b.Type != "tool_result" {
						t.Errorf("appended context on a %s block", b.Type)
					}
					note(a)
					appended++
				}
			}
		}
	}
	for a, typ := range attachments {
		if injectedTypes[typ] && !sent[a] {
			t.Errorf("attachment %s (%s) is recognized injected context but never reached the model", a, typ)
		}
		if notInjected[typ] && sent[a] {
			t.Errorf("attachment %s (%s) reached the model", a, typ)
		}
	}
	if appended == 0 {
		t.Error("no context appended to a tool result")
	}
}

func atoi(t *testing.T, v any) int {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("not a number: %v", v)
	}
	i, err := n.Int64()
	if err != nil {
		t.Fatal(err)
	}
	return int(i)
}

// Each transcript fragment repeats its response's stop reason: the step completes once, after its last
// fragment, so no fragment lands on a closed step.
func TestStepCompletesOnce(t *testing.T) {
	_, tr := decodeBoth(t)
	completed := map[string]int{}
	afterClose := 0
	for _, e := range tr[1:] {
		var x struct {
			Update map[string]any `json:"update"`
		}
		json.Unmarshal(e, &x)
		u := x.Update
		step := str(u["stepId"])
		if u["sessionUpdate"] == "step_update" && u["status"] == "completed" {
			completed[step]++
		} else if step != "" && completed[step] > 0 {
			afterClose++
		}
	}
	if len(completed) != 2 || afterClose != 0 {
		t.Fatalf("completions %v, updates after completion %d", completed, afterClose)
	}
	for s, n := range completed {
		if n != 1 {
			t.Errorf("step %s completed %d times", s, n)
		}
	}
}

// A prompt the host sent without a uuid cannot name its turn: decoding fails rather than inventing an id.
func TestPromptWithoutUUID(t *testing.T) {
	lines := []Line{{Dir: "in", Line: json.RawMessage(`{"type":"user","message":{"role":"user","content":"hi"},"session_id":""}`)}}
	if _, err := (Codec{}).DecodeStream(lines); err == nil || !strings.Contains(err.Error(), "uuid") {
		t.Fatalf("err = %v", err)
	}
}

// Subagent lines are not mapped yet: a log holding them is labelled partial, so its projection is never
// reported complete.
func TestSubagentLinesMakeLogPartial(t *testing.T) {
	lines := streamLines(t)
	sub := json.RawMessage(`{"type":"assistant","parent_tool_use_id":"toolu_parent","session_id":"` + fixtureSession(t) + `","uuid":"u","message":{"id":"msg_sub","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"x"}]}}`)
	lines = append(lines[:len(lines)-1:len(lines)-1], Line{Dir: "out", Line: sub}, lines[len(lines)-1])
	log, err := Codec{}.DecodeStream(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(log[0], []byte(`"history":"partial"`)) {
		t.Fatalf("header %s", log[0])
	}
	_, _, proj := folded(t, log)
	if proj["complete"] != false {
		t.Fatal("projection complete with unmapped subagent lines")
	}
}

// Inputs are validated at the boundary: a line over the native-event bound, or one that is not I-JSON, is
// refused.
func TestBoundaryValidation(t *testing.T) {
	big := json.RawMessage(`{"type":"x","pad":"` + strings.Repeat("a", int(validate.Defaults().NativeEvent)) + `"}`)
	if _, err := (Codec{}).DecodeStream([]Line{{Dir: "out", Line: big}}); err == nil {
		t.Error("an oversized stream line was accepted")
	}
	if _, err := (Codec{}).DecodeTranscript([]json.RawMessage{big}); err == nil {
		t.Error("an oversized transcript line was accepted")
	}
	dup := json.RawMessage(`{"type":"x","type":"y"}`)
	if _, err := (Codec{}).DecodeStream([]Line{{Dir: "out", Line: dup}}); err == nil {
		t.Error("a line with duplicate keys was accepted")
	}
}

// A fragment written twice (equal uuid) is applied once: the projection does not repeat its block.
func TestDuplicateFragment(t *testing.T) {
	lines := transcriptLines(t)
	var out []json.RawMessage
	for _, l := range lines {
		out = append(out, l)
		if bytes.Contains(l, []byte(`"apiBlockIndex":1`)) {
			out = append(out, l)
		}
	}
	log, err := Codec{}.DecodeTranscript(out)
	if err != nil {
		t.Fatal(err)
	}
	_, _, proj := folded(t, log)
	if got := messages(t, proj); !reflect.DeepEqual(got, want(t)) {
		g, _ := json.Marshal(got)
		t.Fatalf("messages:\n%s", g)
	}
}

// A user line holding tool results and text keeps both, in block order, as the next step's inputs: the text
// is not dropped.
func TestMixedUserLine(t *testing.T) {
	lines := transcriptLines(t)
	for i, l := range lines {
		if bytes.Contains(l, []byte(`"tool_result"`)) && bytes.Contains(l, []byte(`"type":"user"`)) {
			var m map[string]any
			json.Unmarshal(l, &m)
			msg := m["message"].(map[string]any)
			msg["content"] = append(msg["content"].([]any), map[string]any{"type": "text", "text": "also note this"})
			lines[i], _ = json.Marshal(m)
		}
	}
	log, err := Codec{}.DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, _, proj := folded(t, log)
	msgs := proj["messages"].([]any)
	if len(msgs) != 5 {
		g, _ := json.Marshal(msgs)
		t.Fatalf("messages:\n%s", g)
	}
	user := msgs[3].(map[string]any)
	if user["role"] != "user" || !strings.Contains(mustJSON(user), "also note this") {
		t.Fatalf("message 3: %v", user)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// Claude Code's request bodies in a transcript are not conversation: they are dropped and the drop is
// recorded, never folded in silently.
func TestRequestBodiesDroppedAndReported(t *testing.T) {
	lines := append(transcriptLines(t), json.RawMessage(`{"type":"api-request","sessionId":"`+fixtureSession(t)+`","body":{}}`))
	log, err := Codec{}.DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "dropped") {
		t.Fatal("no loss recorded")
	}
	_, _, proj := folded(t, log)
	if !strings.Contains(mustJSON(proj["reasons"]), "data_lost") {
		t.Fatalf("reasons %v", proj["reasons"])
	}
	if strings.Contains(mustJSON(log), "body") {
		t.Fatal("request body copied into the log")
	}
}

// In a transcript a turn ends where the next prompt begins: two prompts make two turns, the first completed
// and the last still running, since the file's end does not end it.
func TestTranscriptNextPromptEndsTurn(t *testing.T) {
	lines := append(transcriptLines(t),
		json.RawMessage(`{"type":"user","uuid":"00000000-0000-4000-8000-000000000002","sessionId":"`+fixtureSession(t)+`","message":{"role":"user","content":"again"}}`))
	log, err := Codec{}.DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, state, _ := folded(t, log)
	turns := state["entities"].(map[string]any)["turn"].(map[string]any)
	if len(turns) != 2 {
		t.Fatalf("%d turns", len(turns))
	}
	second := turnID(fixtureSession(t), "00000000-0000-4000-8000-000000000002")
	for id, x := range turns {
		want := "completed"
		if id == second {
			want = "running"
		}
		if x.(map[string]any)["status"] != want {
			t.Errorf("turn %s: %v, want %s", id, x, want)
		}
	}
}

// Compaction is not mapped yet: a transcript holding a compact boundary is labelled partial.
func TestCompactionMakesLogPartial(t *testing.T) {
	lines := append(transcriptLines(t), json.RawMessage(`{"type":"system","subtype":"compact_boundary","uuid":"u","sessionId":"`+fixtureSession(t)+`"}`))
	log, err := Codec{}.DecodeTranscript(lines)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(log[0], []byte(`"history":"partial"`)) {
		t.Fatalf("header %s", log[0])
	}
}
