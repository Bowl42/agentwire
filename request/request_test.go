package request

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
 "permission":{"options":[{"optionId":"allow","name":"Allow","kind":"allow_once"},{"optionId":"always","name":"Always","kind":"allow_always"},
  {"optionId":"deny","name":"Deny","kind":"reject_once"}]}}`

const formRequest = `{"requestId":"n:r3","type":"question","revision":1,"status":"pending",
 "question":{"message":"m","mode":"form","schema":{"type":"object","required":["name"],"properties":{
  "name":{"type":"string"},"count":{"type":"integer"},"ok":{"type":"boolean"},
  "color":{"type":"string","enum":["red","blue"]},"size":{"type":"string","oneOf":[{"const":"s","title":"Small"},{"const":"l","title":"Large"}]},
  "tags":{"type":"array","items":{"type":"string","enum":["t1","t2"]},"maxItems":2},
  "word":{"type":"string","minLength":2,"maxLength":4},"level":{"type":"integer","minimum":1,"maximum":3}}}}}`

const urlRequest = `{"requestId":"n:r4","type":"question","revision":1,"status":"pending","question":{"message":"m","mode":"url","url":"https://example.org/x"}}`

func TestAcceptsAnswersBoundToWhatWasAsked(t *testing.T) {
	for _, c := range []struct{ req, ans string }{
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"accept","content":{"q1":"Yes","q2":["a","b"],"q3":"something else","q4":"anything"},"notes":{"q1":"after the tests"}}`},
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"accept","content":{"q1":"No"}}`},
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"decline"}`},
		{permissionRequest, `{"revision":1,"outcome":"selected","optionId":"allow","updatedInput":{"path":"b"}}`},
		{permissionRequest, `{"revision":1,"outcome":"cancelled"}`},
		{formRequest, `{"revision":1,"action":"accept","content":{"name":"x","count":3,"ok":true,"color":"red","size":"l","tags":["t2"],"word":"abc","level":3}}`},
		{formRequest, `{"revision":1.0,"action":"accept","content":{"name":"x","count":3.0}}`},
		{permissionRequest, `{"revision":1,"outcome":"selected","optionId":"always","rules":[{"optionId":"always","kind":"k","value":1}]}`},
		{permissionRequest, `{"revision":1,"outcome":"selected","optionId":"deny","message":"not now","interrupt":true}`},
		{questionRequest, `{"revision":2,"inputDigest":"` + digest + `","action":"accept","content":{"q2":[]},"notes":{"q2":"none fit"}}`},
		{strings.Replace(formRequest, `"schema"`, `"questions":[],"schema"`, 1), `{"revision":1,"action":"accept","content":{"name":"x"}}`},
		{urlRequest, `{"revision":1,"action":"accept"}`},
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
		{"rules with a one-time option", permissionRequest, `{"revision":1,"outcome":"selected","optionId":"allow","rules":[{"optionId":"allow","kind":"k","value":1}]}`, "/rules", "always"},
		{"rules naming another option", permissionRequest, `{"revision":1,"outcome":"selected","optionId":"always","rules":[{"optionId":"zzz","kind":"k","value":1}]}`, "/rules/0/optionId", "always"},
		{"an edit with a cancel", permissionRequest, `{"revision":1,"outcome":"cancelled","updatedInput":{}}`, "/updatedInput", "selected"},
		{"rules with a cancel", permissionRequest, `{"revision":1,"outcome":"cancelled","rules":[]}`, "/rules", "selected"},
		{"a message with an allow", permissionRequest, `{"revision":1,"outcome":"selected","optionId":"allow","message":"x"}`, "/message", "reject"},
		{"an interrupt with an allow", permissionRequest, `{"revision":1,"outcome":"selected","optionId":"allow","interrupt":true}`, "/interrupt", "reject"},
		{"an acknowledgement in an answer", permissionRequest, `{"revision":1,"outcome":"cancelled","acknowledged":true}`, "/acknowledged", "reader"},
		{"a permission's message in a question's answer", questionRequest, q(`"action":"decline","message":"x"`), "/message", "permission"},
		{"notes with a decline", questionRequest, q(`"action":"decline","notes":{"q1":"x"}`), "/notes", "accept"},
		{"notes on a form", formRequest, `{"revision":1,"action":"accept","content":{"name":"x"},"notes":{"name":"y"}}`, "/notes", "questions"},
		{"content for a url", urlRequest, `{"revision":1,"action":"accept","content":{"a":"b"}}`, "/content", "no content"},
		{"an accept for an incomplete question", strings.Replace(questionRequest, `"status":"pending"`, `"status":"pending","incomplete":true`, 1), q(`"action":"accept","content":{"q1":"Yes"}`), "/action", "incomplete"},
		{"two questions of one id", strings.Replace(questionRequest, `"id":"q2"`, `"id":"q1"`, 1), q(`"action":"accept","content":{"q4":"x"}`), "", "two questions"},
		{"a string too short", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","word":"a"}}`, "/content/word", "at least"},
		{"a string too long", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","word":"abcde"}}`, "/content/word", "at most"},
		{"a number below its minimum", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","level":0}}`, "/content/level", "at least"},
		{"a number above its maximum", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","level":4}}`, "/content/level", "at most"},
		{"too many items", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","tags":["t1","t2","t1"]}}`, "/content/tags", "at most"},
		{"an item twice", formRequest, `{"revision":1,"action":"accept","content":{"name":"x","tags":["t1","t1"]}}`, "/content/tags/1", "twice"},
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

// TestGoNumbers: an answer built in Go, with Go numbers rather than decoded json.Number, is read by value.
func TestGoNumbers(t *testing.T) {
	ans := map[string]any{"revision": 1, "action": "accept", "content": map[string]any{"name": "x", "count": 3, "level": 2.0}}
	if err := CheckAnswer(parse(t, formRequest), ans); err != nil {
		t.Fatal(err)
	}
	ans["content"].(map[string]any)["count"] = 1.5
	if err := CheckAnswer(parse(t, formRequest), ans); err == nil {
		t.Fatal("1.5 passed for an integer")
	}
}

const releaseRequest = `{"requestId":"n:r5","type":"permission","revision":1,"status":"pending","incomplete":%s,
 "permission":{"subject":{"type":"data_release","destination":"api.example.org"},"options":[
  {"optionId":"masked","name":"Send masked","kind":"allow_once","effect":"allow_modified"},
  {"optionId":"no","name":"Do not send","kind":"reject_once"},
  {"optionId":"odd","name":"Odd","kind":"reject_once","effect":"allow"}]}}`

// TestOptionEffects: an option allows or rejects by its effect, its kind's where it states none; an
// allow_modified option allows, and so is refused for an incomplete request; an option whose effect
// contradicts its kind cannot be answered.
func TestOptionEffects(t *testing.T) {
	req := func(incomplete bool) map[string]any {
		return parse(t, fmt.Sprintf(releaseRequest, strconv.FormatBool(incomplete)))
	}
	if err := CheckAnswer(req(false), parse(t, `{"revision":1,"outcome":"selected","optionId":"masked","updatedInput":{"x":1}}`)); err != nil {
		t.Errorf("allow_modified with an edit: %v", err)
	}
	if err := CheckAnswer(req(true), parse(t, `{"revision":1,"outcome":"selected","optionId":"masked"}`)); err == nil {
		t.Error("allow_modified accepted for an incomplete request")
	}
	if err := CheckAnswer(req(true), parse(t, `{"revision":1,"outcome":"selected","optionId":"no"}`)); err != nil {
		t.Errorf("a reject for an incomplete request: %v", err)
	}
	if err := CheckAnswer(req(false), parse(t, `{"revision":1,"outcome":"selected","optionId":"odd"}`)); err == nil {
		t.Error("an option whose effect contradicts its kind was answered")
	}
}

// TestUnknownEffect: an option whose effect is none of the three cannot be answered.
func TestUnknownEffect(t *testing.T) {
	req := parse(t, `{"requestId":"n:r","type":"permission","revision":1,"status":"pending","permission":{"options":[
	 {"optionId":"x","name":"X","kind":"allow_once","effect":"send_twice"}]}}`)
	if err := CheckAnswer(req, parse(t, `{"revision":1,"outcome":"selected","optionId":"x"}`)); err == nil {
		t.Fatal("an unknown effect was answered")
	}
}
