package schema

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func decoded(t *testing.T, raw string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// TestCheckNamesWhereAndWhy: a value that fails is reported with the JSON Pointer of the member at fault
// and the rule it breaks, so a writer can tell which field to fix.
func TestCheckNamesWhereAndWhy(t *testing.T) {
	cases := []struct {
		closed        bool
		def, value    string
		pointer, want string
	}{
		{false, "Update_tool_call_update", `{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","status":5}`, "/status", "string"},
		{false, "Update_tool_call_update", `{"sessionUpdate":"tool_call_update","status":"pending"}`, "", "toolCallId"},
		{true, "Update_tool_call_update", `{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","unknownField":1}`, "/unknownField", "not allowed"},
		{false, "Update_tool_call_update", `{"sessionUpdate":"tool_call_update","toolCallId":"bad id"}`, "/toolCallId", "pattern"},
		{false, "Update_user_message", `{"sessionUpdate":"user_message","messageId":"n:m","content":[{"kind":"part","part":{"type":"text","text":"x"}},{"kind":"nope"}]}`, "/content/1", ""},
		{false, "Update_plan_entry_update", `{"sessionUpdate":"plan_entry_update","planId":"n:p","entry":{"id":"e","content":"c","status":"pending"},"after":7}`, "/after", ""},
		{false, "Header", `{"agentwire":2,"namespace":"n","sessionId":"n:s","history":"exact"}`, "/agentwire", "constant"},
		{false, "Header", `[]`, "", "array"},
	}
	for _, c := range cases {
		v := decoded(t, c.value)
		var err error
		if c.closed {
			err = CheckClosedValue(c.def, v)
		} else {
			err = CheckValue(c.def, v)
		}
		var se *Error
		if !errors.As(err, &se) {
			t.Errorf("%s %s: %v, want an *Error", c.def, c.value, err)
			continue
		}
		if se.Pointer != c.pointer || !strings.Contains(se.Reason, c.want) {
			t.Errorf("%s %s: %q at %q, want %q at %q", c.def, c.value, se.Reason, se.Pointer, c.want, c.pointer)
		}
	}
	if err := CheckValue("Header", decoded(t, `{"agentwire":1,"namespace":"n","sessionId":"n:s","history":"exact"}`)); err != nil {
		t.Fatalf("a valid header: %v", err)
	}
	if err := CheckClosed("Header", json.RawMessage(`{"agentwire":1,`)); err == nil {
		t.Fatal("unreadable JSON passed")
	}
}

// TestContinueAndForkActions: the actions of spec/neutral.md §18 to resume a stopped turn and to fork a
// session take what they act on.
func TestContinueAndForkActions(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"action":"continue","actionId":"a1","sessionId":"n:s","turnId":"n:t1"}`:                 true,
		`{"action":"continue","actionId":"a1","sessionId":"n:s"}`:                                 false,
		`{"action":"fork","actionId":"a2","sessionId":"n:s","at":{"kind":"message","id":"n:m3"}}`: true,
		`{"action":"fork","actionId":"a2","sessionId":"n:s"}`:                                     false,
		`{"action":"fork","actionId":"a2","sessionId":"n:s","at":{"kind":"message"}}`:             false,
	} {
		if got := CheckClosedValue("Action", decoded(t, raw)) == nil; got != want {
			t.Errorf("%s: valid %v, want %v", raw, got, want)
		}
	}
}
