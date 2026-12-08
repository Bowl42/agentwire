package schema

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Error is why a value is not valid against a definition: the JSON Pointer (RFC 6901) of the member at
// fault, "" for the value itself, and the rule it breaks.
type Error struct {
	Pointer string
	Reason  string
}

func (e *Error) Error() string {
	at := e.Pointer
	if at == "" {
		at = "(the value)"
	}
	return "schema: " + at + ": " + e.Reason
}

// Check reports whether a decoded JSON value is valid, and if not, an *Error naming where and why. A
// valid value is checked as Valid checks it, without allocating; only a failure is explained.
func (v *Validator) Check(x any) error {
	if v == nil {
		return &Error{Reason: "no definition"}
	}
	if v.n.valid(x) {
		return nil
	}
	if e := v.n.explain(x, ""); e != nil {
		return e
	}
	return &Error{Reason: "not valid"} // explain mirrors valid; kept so a failure is never reported as nil
}

// CheckValue is Check against the definition at path of the open schema.
func CheckValue(path string, v any) error {
	d, err := OpenDef(path)
	if err != nil {
		return err
	}
	return d.Check(v)
}

// CheckClosedValue is Check against the definition at path of the closed schema (spec/neutral.md §16.4).
func CheckClosedValue(path string, v any) error {
	d, err := ClosedDef(path)
	if err != nil {
		return err
	}
	return d.Check(v)
}

// CheckClosed decodes raw and checks it against the closed schema's definition at path.
func CheckClosed(path string, raw json.RawMessage) error {
	v, ok := decode(raw)
	if !ok {
		return &Error{Reason: "not exactly one JSON value"}
	}
	return CheckClosedValue(path, v)
}

var typeNames = []struct {
	t    types
	name string
}{{tNull, "null"}, {tBoolean, "boolean"}, {tNumber, "number"}, {tInteger, "integer"}, {tString, "string"},
	{tArray, "array"}, {tObject, "object"}}

func (t types) String() string {
	var out []string
	for _, x := range typeNames {
		if t&x.t != 0 {
			out = append(out, x.name)
		}
	}
	return strings.Join(out, " or ")
}

func compact(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	if len(b) > 80 {
		return string(b[:77]) + "..."
	}
	return string(b)
}

// explain says why v fails n, where valid says that it does: the first failing rule, in valid's order,
// members in name order. It returns nil if v is valid.
func (n *node) explain(v any, at string) *Error {
	fail := func(format string, args ...any) *Error {
		return &Error{Pointer: at, Reason: fmt.Sprintf(format, args...)}
	}
	if n.always {
		return nil
	}
	if n.never {
		return fail("no value is allowed here")
	}
	t := typeOf(v)
	if t == 0 {
		return fail("a %T is not a JSON value", v)
	}
	if n.types != 0 && n.types&t == 0 && !(n.types&tInteger != 0 && t == tNumber && isInteger(v)) {
		return fail("is %s, want %s", t, n.types)
	}
	if n.hasConst && !equal(v, n.constV) {
		return fail("is %s, want the constant %s", compact(v), compact(n.constV))
	}
	if n.enum != nil {
		found := n.enumTypes&t != 0
		if found {
			found = false
			for _, e := range n.enum {
				if equal(v, e) {
					found = true
					break
				}
			}
		}
		if !found {
			return fail("is %s, want one of %s", compact(v), compact(n.enum))
		}
	}
	if n.ref != nil {
		if e := n.ref.explain(v, at); e != nil {
			return e
		}
	}
	switch x := v.(type) {
	case map[string]any:
		for _, r := range n.required {
			if _, ok := x[r]; !ok {
				return fail("member %q is required", r)
			}
		}
		if n.props != nil || n.addl != nil {
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				sub := at + "/" + escape(k)
				if p, ok := n.props[k]; ok {
					if e := p.explain(x[k], sub); e != nil {
						return e
					}
				} else if n.addl != nil {
					if n.addl.never {
						return &Error{Pointer: sub, Reason: "member not allowed here"}
					}
					if e := n.addl.explain(x[k], sub); e != nil {
						return e
					}
				}
			}
		}
	case []any:
		if n.items != nil {
			for i, y := range x {
				if e := n.items.explain(y, fmt.Sprintf("%s/%d", at, i)); e != nil {
					return e
				}
			}
		}
	case string:
		if n.minLength >= 0 || n.maxLength >= 0 {
			l := utf8.RuneCountInString(x)
			if n.minLength >= 0 && l < n.minLength {
				return fail("has %d characters, want at least %d", l, n.minLength)
			}
			if n.maxLength >= 0 && l > n.maxLength {
				return fail("has %d characters, want at most %d", l, n.maxLength)
			}
		}
		if n.pattern != nil && !n.pattern.MatchString(x) {
			return fail("does not match the pattern %s", n.pattern)
		}
	default:
		if t == tNumber && n.hasMinimum {
			if d, ok := decimalOf(v); !ok || d.cmpInt(n.minimum) < 0 {
				return fail("is %s, want at least %d", compact(v), n.minimum)
			}
		}
	}
	for _, s := range n.allOf {
		if e := s.explain(v, at); e != nil {
			return e
		}
	}
	if n.anyOf != nil {
		if e := alternatives(n.anyOf, v, at); e != nil {
			return e
		}
	}
	if n.oneOf != nil {
		matched := 0
		for _, s := range n.oneOf {
			if s.valid(v) {
				matched++
			}
		}
		switch {
		case matched > 1:
			return fail("matches %d alternatives, want exactly one", matched)
		case matched == 0:
			return alternatives(n.oneOf, v, at)
		}
	}
	if n.ifN != nil {
		if n.ifN.valid(v) {
			if n.thenN != nil {
				if e := n.thenN.explain(v, at); e != nil {
					return e
				}
			}
		} else if n.elseN != nil {
			if e := n.elseN.explain(v, at); e != nil {
				return e
			}
		}
	}
	return nil
}

// alternatives explains a value no alternative accepts: by the alternative that got furthest into it,
// whose failure lies deepest, or as a whole where none got past the value itself.
func alternatives(alts []*node, v any, at string) *Error {
	var best *Error
	var reasons []string
	for _, s := range alts {
		e := s.explain(v, at)
		if e == nil {
			return nil
		}
		if best == nil || depth(e.Pointer) > depth(best.Pointer) {
			best = e
		}
		if e.Pointer == at && len(reasons) < 4 {
			reasons = append(reasons, e.Reason)
		}
	}
	if best != nil && depth(best.Pointer) > depth(at) {
		return best
	}
	return &Error{Pointer: at, Reason: fmt.Sprintf("matches none of the %d alternatives (%s)", len(alts), strings.Join(reasons, "; "))}
}

func depth(pointer string) int { return strings.Count(pointer, "/") }
