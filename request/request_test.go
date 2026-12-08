package request

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func parse(t *testing.T, raw string) map[string]any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var v map[string]any
	if err := d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

const questionRequest = `{"requestId":"n:r1","type":"question","revision":2,"status":"pending","inputDigest":"` + digest + `",
 "question":{"message":"m","mode":"form","questions":[
  {"id":"q1","question":"Proceed?","options":[{"label":"Yes"},{"label":"No"}]},
  {"id":"q2","question":"Which?","options":[{"label":"a"},{"label":"b"}],"multiSelect":true},
  {"id":"q3","question":"Other?","options":[{"label":"x"}],"allowOther":true},
  {"id":"q4","question":"Free text?"}]}}`

const digest = "0000000000000000000000000000000000000000000000000000000000000000"
const other = "1111111111111111111111111111111111111111111111111111111111111111"

const permissionRequest = `{"requestId":"n:r2","type":"permission","revision":1,"status":"pending",
 "permission":{"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"deny","name":"Deny","kind":"reject_once"}]}}`

const formRequest = `{"requestId":"n:r3","type":"question","revision":1,"status":"pending",
 "question":{"message":"m","mode":"form","schema":{"type":"object","required":["name"],"properties":{
  "name":{"type":"string"},"count":{"type":"integer"},"ok":{"type":"boolean"},
  "color":{"type":"string","enum":["red","blue"]},"size":{"type":"string","oneOf":[{"const":"s","title":"Small"},{"const":"l","title":"Large"}]},
  "tags":{"type":"array","items":{"type":"string","enum":["t1","t2"]}}}}}}`

func TestAcceptsAnswersBoundToWhatWasAsked(t *testing.T) {
	for _, c := range []struct{ req, ans string }{
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"accept","content":{"q1":"Yes","q2":["a","b"],"q3":"something else","q4":"anything"},"notes":{"q1":"after the tests"}}`},
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"accept","content":{"q1":"No"}}`},
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"decline"}`},
		{permissionRequest, `{"revision":1,"outcome":"selected","optionId":"allow","updatedInput":{"path":"b"}}`},
		{permissionRequest, `{"revision":1,"outcome":"cancelled"}`},
		{formRequest, `{"revision":1,"action":"accept","content":{"name":"x","count":3,"ok":true,"color":"red","size":"l","tags":["t2"]}}`},
	} {
		if err := CheckAnswer(parse(t, c.req), parse(t, c.ans)); err != nil {
			t.Errorf("%s: %v", c.ans, err)
		}
	}
}

// TestRefusesAnswersNotBoundToWhatWasAsked checks each binding rule of spec/neutral.md §9.2, §9.3 and §18
// refuses, naming where in the answer.
func TestRefusesAnswersNotBoundToWhatWasAsked(t *testing.T) {
	incomplete := strings.Replace(permissionRequest, `"status":"pending"`, `"status":"pending","incomplete":true`, 1)
	answered := strings.Replace(questionRequest, `"status":"pending"`, `"status":"answered"`, 1)
	dupLabels := strings.Replace(questionRequest, `{"label":"Yes"},{"label":"No"}`, `{"label":"Yes"},{"label":"Yes"}`, 1)
	q := func(rest string) string { return `{"revision":2,"inputDigest":"` + digest + `",` + rest + `}` }
	for _, c := range []struct{ name, req, ans, pointer, want string }{
		{"a malformed answer", questionRequest, `{"revision":"2"}`, "/revision", ""},
		{"a request no longer pending", answered, q(`"action":"accept","content":{"q1":"Yes"}`), "", "answered"},
		{"a stale revision", questionRequest, `{"revision":1,"inputDigest":"` + digest + `","action":"decline"}`, "/revision", "revision"},
		{"another input", questionRequest, `{"revision":2,"inputDigest":"` + other + `","action":"decline"}`, "/inputDigest", "input"},
		{"no input named", questionRequest, `{"revision":2,"action":"decline"}`, "/inputDigest", "input"},
		{"an unknown option", permissionRequest, `{"revision":1,"outcome":"selected","optionId":"maybe"}`, "/optionId", "option"},
		{"a selection without an option", permissionRequest, `{"revision":1,"outcome":"selected"}`, "/optionId", "required"},
		{"an allow for an incomplete request", incomplete, `{"revision":1,"outcome":"selected","optionId":"allow"}`, "/optionId", "incomplete"},
		{"an edit with a reject", permissionRequest, `{"revision":1,"outcome":"selected","optionId":"deny","updatedInput":{}}`, "/updatedInput", "allow"},
		{"a question's field in a permission", permissionRequest, `{"revision":1,"outcome":"cancelled","action":"accept"}`, "/action", "permission"},
		{"no action", questionRequest, q(`"content":{"q1":"Yes"}`), "/action", "required"},
		{"content with a decline", questionRequest, q(`"action":"decline","content":{"q1":"Yes"}`), "/content", "accept"},
		{"an unknown question", questionRequest, q(`"action":"accept","content":{"q9":"Yes"}`), "/content/q9", "question"},
		{"a list for a single choice", questionRequest, q(`"action":"accept","content":{"q1":["Yes"]}`), "/content/q1", "string"},
		{"a string for a multi-select", questionRequest, q(`"action":"accept","content":{"q2":"a"}`), "/content/q2", "list"},
		{"a label not offered", questionRequest, q(`"action":"accept","content":{"q1":"Maybe"}`), "/content/q1", "option"},
		{"a repeated choice", questionRequest, q(`"action":"accept","content":{"q2":["a","a"]}`), "/content/q2/1", "twice"},
		{"a choice not offered in a multi-select", questionRequest, q(`"action":"accept","content":{"q2":["a","c"]}`), "/content/q2/1", "option"},
		{"a note for an unanswered question", questionRequest, q(`"action":"accept","content":{"q1":"Yes"},"notes":{"q2":"x"}`), "/notes/q2", "answer"},
		{"an ambiguous question", dupLabels, q(`"action":"accept","content":{"q1":"Yes"}`), "/content/q1", "label"},
		{"a missing required property", formRequest, `{"revision":1,"action":"accept","content":{"count":1}}`, "/content", "name"},
		{"a property of the wrong type", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","count":1.5}}`, "/content/count", "integer"},
		{"a value not enumerated", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","color":"green"}}`, "/content/color", "one of"},
		{"a value not among oneOf", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","size":"m"}}`, "/content/size", "one of"},
		{"an item not enumerated", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","tags":["t3"]}}`, "/content/tags/0", "one of"},
		{"an unknown property", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","zzz":1}}`, "/content/zzz", "property"},
	} {
		err := CheckAnswer(parse(t, c.req), parse(t, c.ans))
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s: %v, want an *Error", c.name, err)
			continue
		}
		if e.Pointer != c.pointer || !strings.Contains(e.Reason, c.want) {
			t.Errorf("%s: %q at %q, want %q at %q", c.name, e.Reason, e.Pointer, c.want, c.pointer)
		}
	}
}

func TestIsInteger(t *testing.T) {
	for s, want := range map[string]bool{"0": true, "-0": true, "3": true, "1.0": true, "1e2": true, "120e-1": true,
		"1.5": false, "1e-1": false, "0.0": true, "2.50e1": true, "2.55e1": false, "-7": true, "1E+3": true} {
		if got := isInteger(s); got != want {
			t.Errorf("isInteger(%s) = %v, want %v", s, got, want)
		}
	}
}
