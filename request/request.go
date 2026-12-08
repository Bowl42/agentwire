// Package request checks an answer against the request it answers, as an encoder must before it sends
// one (spec/neutral.md §9.2, §9.3, §18): bound to the request's revision and input, naming options the
// request offers, typed as its questions or form ask. It checks what the neutral form says; whether the
// request is still pending on a live connection is the encoder's to know.
package request

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Bowl42/agentwire/schema"
)

// Error is why an answer may not be sent: the JSON Pointer of the member of the answer at fault ("" for
// the answer as a whole) and the rule it breaks.
type Error struct {
	Pointer string
	Reason  string
}

func (e *Error) Error() string {
	at := e.Pointer
	if at == "" {
		at = "(the answer)"
	}
	return "request: " + at + ": " + e.Reason
}

func fail(at, format string, args ...any) error {
	return &Error{Pointer: at, Reason: fmt.Sprintf(format, args...)}
}

func escape(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1") }

type obj = map[string]any

// CheckAnswer reports whether answer, an Answer, may be sent for req, a request as the fold holds it.
func CheckAnswer(req, answer obj) error {
	if err := schema.CheckClosedValue("Answer", answer); err != nil {
		var se *schema.Error
		if errors.As(err, &se) {
			return &Error{Pointer: se.Pointer, Reason: se.Reason}
		}
		return err
	}
	if _, ok := answer["acknowledged"]; ok {
		return fail("/acknowledged", "is the reader's to set, from the agent's acknowledgement, not the answer's")
	}
	if s, _ := req["status"].(string); s != "pending" {
		return fail("", "the request is %s, not pending", or(s, "of no status"))
	}
	if !sameNumber(answer["revision"], req["revision"]) {
		return fail("/revision", "answers revision %v, the request is at revision %v", answer["revision"], req["revision"])
	}
	if d, ok := req["inputDigest"]; ok && answer["inputDigest"] != d {
		return fail("/inputDigest", "does not name the input the request presents")
	}
	if _, ok := req["inputDigest"]; !ok {
		if _, has := answer["inputDigest"]; has {
			return fail("/inputDigest", "names an input the request does not present")
		}
	}
	switch req["type"] {
	case "permission":
		return permission(req, answer)
	case "question":
		return question(req, answer)
	}
	return fail("", "the request is of type %v, which takes no answer this package knows", req["type"])
}

func or(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

// sameNumber reports whether two JSON numbers are equal by value (1.0 is 1).
func sameNumber(a, b any) bool {
	c, ok := schema.CompareNumbers(a, b)
	return ok && c == 0
}

// absent reports the first of names present in answer, which the request's type does not take.
func absent(answer obj, names ...string) (string, bool) {
	for _, n := range names {
		if _, ok := answer[n]; ok {
			return n, true
		}
	}
	return "", false
}

func permission(req, answer obj) error {
	if n, ok := absent(answer, "action", "content", "notes"); ok {
		return fail("/"+n, "is a question's answer field, not a permission's")
	}
	perm, _ := req["permission"].(obj)
	options := map[string]obj{}
	for _, o := range list(perm["options"]) {
		if m, ok := o.(obj); ok {
			options[str(m["optionId"])] = m
		}
	}
	outcome, ok := answer["outcome"].(string)
	if !ok {
		return fail("/outcome", "is required in a permission's answer")
	}
	id, hasID := answer["optionId"].(string)
	if outcome == "cancelled" {
		if n, ok := absent(answer, "optionId", "updatedInput", "rules", "message", "interrupt"); ok {
			return fail("/"+n, "goes with outcome selected, not cancelled")
		}
		return nil
	}
	if !hasID {
		return fail("/optionId", "is required with outcome selected")
	}
	opt, offered := options[id]
	if !offered {
		return fail("/optionId", "%q is not an option of this revision", id)
	}
	kind := str(opt["kind"])
	effect, err := effectOf(opt)
	if err != nil {
		return fail("/optionId", "%q: %v", id, err)
	}
	allow := effect != "reject"
	if req["incomplete"] == true && allow {
		return fail("/optionId", "an incomplete request takes only a reject option or cancel")
	}
	if _, edits := answer["updatedInput"]; edits && !allow {
		return fail("/updatedInput", "goes only with an allow option")
	}
	for _, n := range []string{"message", "interrupt"} {
		if _, ok := answer[n]; ok && allow {
			return fail("/"+n, "goes only with a reject option")
		}
	}
	if rules, ok := answer["rules"].([]any); ok {
		if !strings.HasSuffix(kind, "_always") {
			return fail("/rules", "rules are remembered only by an *_always option, and %q is %s", id, or(kind, "of no kind"))
		}
		for i, x := range rules {
			if m, _ := x.(obj); str(m["optionId"]) != id {
				return fail(fmt.Sprintf("/rules/%d/optionId", i), "a rule belongs to the option chosen, %q, the *_always option that remembers it", id)
			}
		}
	}
	return nil
}

// effectOf is what an option does (§9.1): its effect, or its kind's where it states none. An effect that
// contradicts the kind (a reject_* option said to allow, an allow_* one to reject) leaves the option
// without a meaning an answer can rely on.
func effectOf(opt obj) (string, error) {
	kind := str(opt["kind"])
	fromKind := ""
	switch {
	case strings.HasPrefix(kind, "allow"):
		fromKind = "allow"
	case strings.HasPrefix(kind, "reject"):
		fromKind = "reject"
	}
	effect := str(opt["effect"])
	switch effect {
	case "", "allow", "reject", "allow_modified":
	default:
		return "", fmt.Errorf("its effect, %q, is none this package knows", effect)
	}
	if effect == "" {
		if fromKind == "" {
			return "", fmt.Errorf("the option has neither a known kind nor an effect")
		}
		return fromKind, nil
	}
	if fromKind != "" && (effect == "reject") != (fromKind == "reject") {
		return "", fmt.Errorf("its effect, %s, contradicts its kind, %s", effect, kind)
	}
	return effect, nil
}

func question(req, answer obj) error {
	if n, ok := absent(answer, "outcome", "optionId", "updatedInput", "rules", "interrupt", "message"); ok {
		return fail("/"+n, "is a permission's answer field, not a question's")
	}
	action, ok := answer["action"].(string)
	if !ok {
		return fail("/action", "is required in a question's answer")
	}
	content, hasContent := answer["content"].(obj)
	notes, hasNotes := answer["notes"].(obj)
	if action != "accept" {
		if hasContent {
			return fail("/content", "goes only with accept")
		}
		if hasNotes {
			return fail("/notes", "goes only with accept")
		}
		return nil
	}
	if req["incomplete"] == true {
		return fail("/action", "an incomplete request takes only decline or cancel")
	}
	q, _ := req["question"].(obj)
	if qs, ok := q["questions"].([]any); ok && len(qs) > 0 {
		return questions(qs, content, notes)
	}
	if hasNotes {
		return fail("/notes", "goes only with questions")
	}
	if s, ok := q["schema"].(obj); ok {
		return form(s, content)
	}
	if hasContent {
		return fail("/content", "a request without questions or a form takes no content")
	}
	return nil
}

// questions checks content and notes against a request's questions (§9.2).
func questions(qs []any, content, notes obj) error {
	byID := map[string]obj{}
	for _, x := range qs {
		if m, ok := x.(obj); ok {
			id := str(m["id"])
			if _, twice := byID[id]; twice {
				return fail("", "the request has two questions of id %q, so no answer can name one", id)
			}
			byID[id] = m
		}
	}
	for _, id := range keys(content) {
		at := "/content/" + escape(id)
		q, ok := byID[id]
		if !ok {
			return fail(at, "names no question of the request")
		}
		labels := map[string]bool{}
		for _, o := range list(q["options"]) {
			m, _ := o.(obj)
			l := str(m["label"])
			if labels[l] {
				return fail(at, "question %s has two options labelled %q, so no answer can name one", id, l)
			}
			labels[l] = true
		}
		free := q["allowOther"] == true || len(labels) == 0
		choice := func(at, s string) error {
			if !labels[s] && !free {
				return fail(at, "%q is not an option of question %s, which takes no free text", s, id)
			}
			return nil
		}
		v := content[id]
		if q["multiSelect"] == true {
			items, ok := v.([]any)
			if !ok {
				return fail(at, "a multi-select question takes a list of strings")
			}
			seen := map[string]bool{}
			for i, x := range items {
				s, _ := x.(string) // the schema holds items to strings
				if seen[s] {
					return fail(fmt.Sprintf("%s/%d", at, i), "%q is chosen twice", s)
				}
				seen[s] = true
				if err := choice(fmt.Sprintf("%s/%d", at, i), s); err != nil {
					return err
				}
			}
			continue
		}
		s, ok := v.(string)
		if !ok {
			return fail(at, "a single-choice or free-text question takes a string")
		}
		if err := choice(at, s); err != nil {
			return err
		}
	}
	for _, id := range keys(notes) {
		if _, ok := content[id]; !ok {
			return fail("/notes/"+escape(id), "a note goes beside the answer to its question, and question %s is not answered", id)
		}
	}
	return nil
}

// form checks content against a form's schema (ACP's ElicitationSchema, §9.2): its required properties,
// and each value's type and, where the property gives them, its enumerated values.
func form(s, content obj) error {
	props, _ := s["properties"].(obj)
	for _, r := range list(s["required"]) {
		if _, ok := content[str(r)]; !ok {
			return fail("/content", "property %q is required", str(r))
		}
	}
	for _, name := range keys(content) {
		at := "/content/" + escape(name)
		p, ok := props[name].(obj)
		if !ok {
			return fail(at, "names no property of the form")
		}
		if err := property(at, p, content[name]); err != nil {
			return err
		}
	}
	return nil
}

func property(at string, p obj, v any) error {
	switch str(p["type"]) {
	case "string":
		s, ok := v.(string)
		if !ok {
			return fail(at, "the property takes a string")
		}
		if err := bounded(at, p, "minLength", "maxLength", utf8.RuneCountInString(s), "characters"); err != nil {
			return err
		}
		return enumerated(at, p, s)
	case "number", "integer":
		if !schema.IsNumber(v) {
			return fail(at, "the property takes a number")
		}
		if str(p["type"]) == "integer" && !schema.IsInteger(v) {
			return fail(at, "the property takes an integer")
		}
		if m, ok := p["minimum"]; ok {
			if c, ok := schema.CompareNumbers(v, m); ok && c < 0 {
				return fail(at, "is below the minimum, %v: want at least that", m)
			}
		}
		if m, ok := p["maximum"]; ok {
			if c, ok := schema.CompareNumbers(v, m); ok && c > 0 {
				return fail(at, "is above the maximum, %v: want at most that", m)
			}
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fail(at, "the property takes a boolean")
		}
	case "array":
		items, ok := v.([]any)
		if !ok {
			return fail(at, "the property takes a list of strings")
		}
		if err := bounded(at, p, "minItems", "maxItems", len(items), "items"); err != nil {
			return err
		}
		item, _ := p["items"].(obj)
		seen := map[string]bool{}
		for i, x := range items {
			s, _ := x.(string)
			ia := fmt.Sprintf("%s/%d", at, i)
			if seen[s] {
				return fail(ia, "%q is chosen twice", s) // a multi-select is a set of choices
			}
			seen[s] = true
			if err := enumerated(ia, item, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// bounded checks a count against a property's minimum and maximum keywords for it.
func bounded(at string, p obj, minKey, maxKey string, n int, what string) error {
	if m, ok := p[minKey]; ok {
		if c, ok := schema.CompareNumbers(n, m); ok && c < 0 {
			return fail(at, "has %d %s, want at least %v", n, what, m)
		}
	}
	if m, ok := p[maxKey]; ok {
		if c, ok := schema.CompareNumbers(n, m); ok && c > 0 {
			return fail(at, "has %d %s, want at most %v", n, what, m)
		}
	}
	return nil
}

// enumerated checks a string against the values a property schema enumerates: enum, or the consts of
// oneOf or anyOf (ACP's titled options). A schema enumerating nothing takes any string.
func enumerated(at string, p obj, s string) error {
	var values []string
	for _, e := range list(p["enum"]) {
		values = append(values, str(e))
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		for _, o := range list(p[k]) {
			if m, ok := o.(obj); ok {
				if c, ok := m["const"].(string); ok {
					values = append(values, c)
				}
			}
		}
	}
	if len(values) == 0 {
		return nil
	}
	for _, x := range values {
		if x == s {
			return nil
		}
	}
	return fail(at, "%q is not one of %s", s, strings.Join(values, ", "))
}

func keys(m obj) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
