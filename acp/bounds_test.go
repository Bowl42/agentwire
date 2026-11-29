package acp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

func agentMsg(s string) Message  { return Message{From: "agent", Message: json.RawMessage(s)} }
func clientMsg(s string) Message { return Message{From: "client", Message: json.RawMessage(s)} }

func chunkMsg(session, text string) Message {
	return agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"` + session +
		`","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"` + text + `"}}}}`)
}

func limitsWith(t *testing.T, m map[string]int64) validate.Limits {
	t.Helper()
	l, err := validate.WithOverrides(m)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func wantErr(t *testing.T, name string, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("%s: got %v, want an error naming %q", name, err, part)
	}
}

// Every message is checked at the boundary before it is decoded (codecs.md §2.2): its size, I-JSON, depth,
// key count and sender.
func TestMessageBoundary(t *testing.T) {
	ok := chunkMsg("s1", "a")
	_, err := Codec{}.Decode([]Message{ok, chunkMsg("s1", strings.Repeat("a", int(validate.Defaults().NativeEvent)))})
	wantErr(t, "oversized", err, "native-event")
	_, err = Codec{}.Decode([]Message{ok, agentMsg(`{"jsonrpc":"2.0","jsonrpc":"2.0","method":"x"}`)})
	wantErr(t, "duplicate key", err, "duplicate")
	deep := `{"jsonrpc":"2.0","method":"x","params":{"a":` + strings.Repeat("[", 70) + strings.Repeat("]", 70) + `}}`
	_, err = Codec{}.Decode([]Message{ok, agentMsg(deep)})
	wantErr(t, "deep", err, "depth")
	var keys []string
	for i := 0; i < 1100; i++ {
		b, _ := json.Marshal(i)
		keys = append(keys, `"k`+string(b)+`":0`)
	}
	_, err = Codec{}.Decode([]Message{ok, agentMsg(`{"jsonrpc":"2.0","method":"x","params":{` + strings.Join(keys, ",") + `}}`)})
	wantErr(t, "wide", err, "object-key")
	_, err = Codec{}.Decode([]Message{ok, {From: "server", Message: json.RawMessage(`{"jsonrpc":"2.0","method":"x"}`)}})
	wantErr(t, "unknown sender", err, "from")
}

// One log is one session: a message of another session is refused, in a notification, a request's params
// or a response's result.
func TestSessionMismatch(t *testing.T) {
	_, err := Codec{}.Decode([]Message{chunkMsg("s1", "a"), chunkMsg("s2", "b")})
	wantErr(t, "notification", err, "session")
	_, err = Codec{}.Decode([]Message{chunkMsg("s1", "a"),
		clientMsg(`{"jsonrpc":"2.0","id":5,"method":"session/prompt","params":{"sessionId":"s2","prompt":[]}}`)})
	wantErr(t, "request", err, "session")
	_, err = Codec{}.Decode([]Message{chunkMsg("s1", "a"),
		clientMsg(`{"jsonrpc":"2.0","id":6,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}`),
		agentMsg(`{"jsonrpc":"2.0","id":6,"result":{"sessionId":"s2"}}`)})
	wantErr(t, "response", err, "session")
}

// What the codec keeps is bounded, and supplied limits are checked: the connection within the memory
// budget, pending requests within the live-entity bound, entries within the encoded-update bound.
func TestCodecLimits(t *testing.T) {
	bad := validate.Defaults()
	bad.ListEntries = 0
	_, err := Codec{Limits: bad}.Decode([]Message{chunkMsg("s1", "a")})
	wantErr(t, "invalid limits", err, "limits")

	in := connection(t)
	total := 0
	for _, m := range in {
		total += len(m.Message)
	}
	_, err = Codec{Limits: limitsWith(t, map[string]int64{"MemoryBudget": int64(total - 1)})}.Decode(in)
	wantErr(t, "memory budget", err, "memory budget")

	var reqs []Message
	for i := 0; i < 5; i++ {
		b, _ := json.Marshal(i)
		reqs = append(reqs, clientMsg(`{"jsonrpc":"2.0","id":`+string(b)+`,"method":"session/list","params":{}}`))
	}
	_, err = Codec{Limits: limitsWith(t, map[string]int64{"LiveEntities": 4})}.Decode(reqs)
	wantErr(t, "pending requests", err, "live-entity")

	_, err = Codec{Limits: limitsWith(t, map[string]int64{"EncodedUpdate": 200})}.Decode(in)
	wantErr(t, "encoded update", err, "encoded-update")
}
