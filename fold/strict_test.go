package fold_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/validate"
)

const strictHeader = `{"agentwire":1,"namespace":"test","sessionId":"n:s","history":"exact","requires":[]}`

// strictBase is a valid start of a log: a turn, its prompt, a pending tool call, a final message.
var strictBase = []string{
	`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"running","promptMessageId":"n:u1"}`,
	`{"sessionUpdate":"user_message","messageId":"n:u1","content":[{"kind":"part","part":{"type":"text","text":"Read a"}}],"delivery":"prompt","deliveryState":"delivered"}`,
	`{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","name":"read","kind":"read","status":"pending","input":{"path":"a.txt"}}`,
	`{"sessionUpdate":"agent_message","messageId":"n:m1","status":"final","content":[{"kind":"part","part":{"type":"text","text":"Done."}}]}`,
}

func entry(seq int, update string, extra string) []byte {
	return []byte(`{"seq":"` + strconv.Itoa(seq) + `"` + extra + `,"update":` + update + `}`)
}

func strictFolder(t *testing.T, lim validate.Limits) *fold.Folder {
	t.Helper()
	f, err := fold.New(json.RawMessage(strictHeader), lim)
	if err != nil {
		t.Fatal(err)
	}
	for i, u := range strictBase {
		if err := f.FeedStrict(entry(i+1, u, "")); err != nil {
			t.Fatalf("base entry %d refused: %v", i+1, err)
		}
	}
	return f
}

// TestStrictRefusesWhatAReaderWouldApplyInPart checks each way an entry falls short of a complete,
// valid fact (spec/neutral.md §3.8) is refused, where the tolerant Feed would apply the rest of it.
func TestStrictRefusesWhatAReaderWouldApplyInPart(t *testing.T) {
	n := len(strictBase) + 1
	low := validate.Defaults()
	low.SemanticJSON = 20
	cases := []struct {
		name  string
		lim   validate.Limits
		entry []byte
		want  string
	}{
		{"a field breaking its schema", validate.Defaults(), entry(n, `{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","status":5}`, ""), "invalid"},
		{"null on a field that is not clearable", validate.Defaults(), entry(n, `{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","title":null}`, ""), "invalid"},
		{"an unknown field", validate.Defaults(), entry(n, `{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","status":"in_progress","unknownField":1}`, ""), "unknown_field"},
		{"an unknown update type, even without history effect", validate.Defaults(), entry(n, `{"sessionUpdate":"future_update","x":1}`, `,"affectsHistory":false`), "unknown_update"},
		{"a notice the tolerant reader ignores", validate.Defaults(), entry(n, `{"sessionUpdate":"notice","severity":"info"}`, ""), "invalid"},
		{"a set-once value contradicted", validate.Defaults(), entry(n, `{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","name":"write"}`, ""), "conflict"},
		{"a chunk to closed content", validate.Defaults(), entry(n, `{"sessionUpdate":"agent_message_chunk","messageId":"n:m1","delta":{"text":"more"}}`, ""), "late_chunk"},
		{"a seq taken by another entry", validate.Defaults(), entry(2, `{"sessionUpdate":"notice","severity":"info","title":"x"}`, ""), "seq_conflict"},
		{"an invalid envelope", validate.Defaults(), entry(n, `{"sessionUpdate":"notice","severity":"info","title":"x"}`, `,"turnId":"no id"`), "invalid"},
		{"an entity id that is not an id", validate.Defaults(), entry(n, `{"sessionUpdate":"tool_call_update","toolCallId":"bad id","status":"pending"}`, ""), "invalid"},
		{"a value omitted at the bounds", low, entry(n, `{"sessionUpdate":"tool_call_update","toolCallId":"n:c2","status":"pending","input":{"path":"a-long-path-over-the-bound.txt"}}`, ""), "omitted"},
		{"an unknown required feature", validate.Defaults(), entry(n, `{"sessionUpdate":"notice","severity":"info","title":"x"}`, `,"requires":["a-future-feature"]`), "required_feature"},
		{"text that is not JSON", validate.Defaults(), []byte(`{"seq":`), "unreadable"},
	}
	for _, c := range cases {
		f := strictFolder(t, c.lim)
		err := f.FeedStrict(c.entry)
		var se *fold.StrictError
		if !errors.As(err, &se) {
			t.Errorf("%s: %v, want a StrictError", c.name, err)
			continue
		}
		found := false
		for _, k := range se.Issues {
			found = found || k == c.want
		}
		if !found {
			t.Errorf("%s: %v, want %s among them", c.name, se.Issues, c.want)
		}
		// A refusal sticks: the state may hold the entry in part.
		if err := f.FeedStrict(entry(n+1, `{"sessionUpdate":"notice","severity":"info","title":"x"}`, "")); !errors.Is(err, fold.ErrRefused) {
			t.Errorf("%s: after the refusal: %v, want ErrRefused", c.name, err)
		}
	}
}

// TestStrictAcceptsCompleteFacts checks what a writer may state is accepted: facts it records about
// missing data or unknown effects, a recovery close, and an exact duplicate, which changes nothing; and
// that folding strictly gives what the tolerant fold gives.
func TestStrictAcceptsCompleteFacts(t *testing.T) {
	f := strictFolder(t, validate.Defaults())
	more := []string{
		`{"sessionUpdate":"loss","kind":"dropped","detail":"the writer lost a record"}`,
		`{"sessionUpdate":"raw","codec":"native","type":"x","data":{"a":1}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"n:c1","status":"interrupted","resultDelivery":"not_delivered"}`,
		`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"completed","stopReason":"interrupted"}`,
	}
	log := []json.RawMessage{json.RawMessage(strictHeader)}
	for i, u := range strictBase {
		log = append(log, entry(i+1, u, ""))
	}
	for i, u := range more {
		e := entry(len(strictBase)+1+i, u, "")
		if err := f.FeedStrict(e); err != nil {
			t.Fatalf("%s: %v", u, err)
		}
		log = append(log, e)
	}
	if err := f.FeedStrict(entry(3, strictBase[2], "")); err != nil {
		t.Fatalf("an exact duplicate: %v", err)
	}
	got := f.End()
	want, err := fold.Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("strict folding differs from the tolerant fold:\n%v\n%v", got, want)
	}
}

// TestStrictAcceptsNamespacedExtensions: an update type of an extension, owner/name (§3.6), is a fact
// its writer states and is accepted; an unknown type without a namespace, which a later version of the
// neutral form may define, and a malformed namespaced one are refused.
func TestStrictAcceptsNamespacedExtensions(t *testing.T) {
	n := len(strictBase) + 1
	for _, c := range []struct {
		update, extra string
		ok            bool
	}{
		{`{"sessionUpdate":"acme/audit_mark","note":"x"}`, `,"affectsHistory":false`, true},
		{`{"sessionUpdate":"example.org/review-note","note":"x"}`, ``, true},
		{`{"sessionUpdate":"future_update","note":"x"}`, `,"affectsHistory":false`, false},
		{`{"sessionUpdate":"Acme/Mark","note":"x"}`, `,"affectsHistory":false`, false},
		{`{"sessionUpdate":"acme/mark/sub","note":"x"}`, `,"affectsHistory":false`, false},
	} {
		f := strictFolder(t, validate.Defaults())
		if err := f.FeedStrict(entry(n, c.update, c.extra)); (err == nil) != c.ok {
			t.Errorf("%s: %v, want accepted %v", c.update, err, c.ok)
		}
	}
}
