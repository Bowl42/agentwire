package fold

import (
	"encoding/json"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

// TestDeriveIDMatchesReference pins the derivation (§2.3) to a value computed independently (Python's
// hashlib over the same RFC 8785 array), so two implementations cannot drift apart.
func TestDeriveIDMatchesReference(t *testing.T) {
	got := DeriveID("pi", "session", "s1", "e5", nil, json.Number("3"))
	if want := "d:o5qgedffmb3fqnl6yfs4eaq2hb4z6cbg"; got != want {
		t.Fatalf("DeriveID = %s, want %s", got, want)
	}
}

// TestFoldIsDeterministic guards against map-order effects: the same log folds to the same state,
// projection, losses (with refs) and authority, every time.
func TestFoldIsDeterministic(t *testing.T) {
	log := []json.RawMessage{
		json.RawMessage(`{"agentwire":1,"namespace":"t","sessionId":"n:s","history":"exact"}`),
		json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"turn_update","turnId":"n:t1","status":"running","promptMessageId":"n:u1"}}`),
		json.RawMessage(`{"seq":"2","update":{"sessionUpdate":"user_message","messageId":"n:u1","delivery":"prompt","deliveryState":"delivered","content":[{"kind":"part","part":{"type":"text","text":"hi"}}]}}`),
		json.RawMessage(`{"seq":"3","update":{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","name":"a","title":null,"status":"pending","result":{"call_id":"c1"},"resultDelivery":"delivered"}}`),
		json.RawMessage(`{"seq":"4","update":{"sessionUpdate":"tool_call_update","toolCallId":"n:c2","name":"b","status":"completed","result":{"call_id":"c2"}}}`),
		json.RawMessage(`{"seq":"5","update":{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","name":"z","kind":"read"}}`),
	}
	first, err := Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	firstLosses, _ := json.Marshal(first.Losses)
	for i := 0; i < 100; i++ {
		again, _ := Fold(log, validate.Defaults())
		losses, _ := json.Marshal(again.Losses)
		if string(again.State) != string(first.State) || string(again.Projection) != string(first.Projection) ||
			string(losses) != string(firstLosses) || again.Authoritative != first.Authoritative {
			t.Fatalf("fold differs between runs:\n%s\n%s\n%s\n%s", again.Projection, first.Projection, losses, firstLosses)
		}
	}
}

// TestRead checks the reading checks of §20.7 on their own.
func TestRead(t *testing.T) {
	cases := []struct {
		in         string
		depth, key int
		want       string
	}{
		{`{"a":{"b":[1,{"c":2}]}}`, 4, 10, ""},
		{`{"a":{"b":[1,{"c":2}]}}`, 3, 10, "resource_exhausted"},
		{`{"a":1,"b":2,"c":{"d":1}}`, 5, 2, "resource_exhausted"},
		{`{"a":1,"b":2,"c":{"d":1}}`, 5, 3, ""},
		{`{"a":1} {"b":2}`, 5, 5, "unreadable"},
		{`{"a":`, 5, 5, "unreadable"},
		{`{"k":"v","s":"t"}`, 5, 2, ""},
	}
	for _, c := range cases {
		if _, _, got := read([]byte(c.in), c.depth, c.key); got != c.want {
			t.Errorf("read(%s, %d, %d) = %q, want %q", c.in, c.depth, c.key, got, c.want)
		}
	}
}
