package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The validator: the embedded schemas compiled into a graph of nodes, one per subschema, that a value is
// checked against by walking it, without allocating. It implements the keywords the generated schemas
// use, with draft 2020-12's meaning as the validator agentwire used before reads it (format and content
// keywords are annotations); a schema with an assertion keyword it does not implement fails to compile,
// so a schema change cannot be checked short. Tests compare it with that validator over the conformance
// suite, its mutations and fuzzing.

// types is a set of JSON types; tInteger appears only in a schema's type keyword.
type types uint8

const (
	tNull types = 1 << iota
	tBoolean
	tNumber
	tInteger
	tString
	tArray
	tObject
)

type node struct {
	always, never bool // a boolean schema

	types     types
	hasConst  bool
	constV    any
	enum      []any
	enumTypes types
	ref       *node

	minLength, maxLength int // -1 when absent
	pattern              *regexp.Regexp
	hasMinimum           bool
	minimum              int64

	required []string
	props    map[string]*node
	addl     *node
	items    *node

	allOf, anyOf, oneOf []*node
	ifN, thenN, elseN   *node
}

// annotations are the keywords that assert nothing to the validator this one replaces (draft 2020-12,
// without format or content assertion); keywords named x-... are annotations too.
var annotations = map[string]bool{"$schema": true, "$id": true, "$defs": true, "$comment": true, "title": true,
	"description": true, "examples": true, "default": true, "deprecated": true, "readOnly": true,
	"writeOnly": true, "format": true, "contentEncoding": true, "contentMediaType": true}

type compiler struct {
	docs  map[string]any   // by file name
	nodes map[string]*node // by file#pointer
}

func newCompiler(files map[string][]byte) (*compiler, error) {
	c := &compiler{docs: map[string]any{}, nodes: map[string]*node{}}
	for name, b := range files {
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.UseNumber()
		var v any
		if err := d.Decode(&v); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		c.docs[name] = v
	}
	return c, nil
}

func lookup(v any, pointer string) (any, bool) {
	if pointer == "" {
		return v, true
	}
	for _, t := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		t = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			if v, ok = x[t]; !ok {
				return nil, false
			}
		case []any:
			i, err := strconv.Atoi(t)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

func escape(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1") }

// at compiles the subschema at a JSON pointer of a document, once: a node is registered before its
// children compile, so recursive schemas close on themselves.
func (c *compiler) at(file, pointer string) (*node, error) {
	key := file + "#" + pointer
	if n, ok := c.nodes[key]; ok {
		return n, nil
	}
	doc, ok := c.docs[file]
	if !ok {
		return nil, fmt.Errorf("no schema document %s", file)
	}
	v, ok := lookup(doc, pointer)
	if !ok {
		return nil, fmt.Errorf("%s: no subschema", key)
	}
	n := &node{minLength: -1, maxLength: -1}
	c.nodes[key] = n
	if err := c.fill(n, file, pointer, v); err != nil {
		delete(c.nodes, key)
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return n, nil
}

func (c *compiler) ref(file, ref string) (*node, error) {
	target, pointer, ok := strings.Cut(strings.TrimPrefix(ref, Base), "#")
	if !ok {
		pointer = ""
	}
	if target == "" {
		target = file
	}
	return c.at(target, pointer)
}

func integerValue(v any) (int64, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%v is not a number", v)
	}
	return strconv.ParseInt(string(n), 10, 64)
}

func (c *compiler) fill(n *node, file, pointer string, v any) error {
	switch s := v.(type) {
	case bool:
		n.always, n.never = s, !s
		return nil
	case map[string]any:
		if _, ok := s["$id"]; ok && pointer != "" {
			return errors.New("$id below a document's root")
		}
		sub := func(k string) (*node, error) { return c.at(file, pointer+"/"+escape(k)) }
		list := func(k string) ([]*node, error) {
			xs, ok := s[k].([]any)
			if !ok || len(xs) == 0 {
				return nil, fmt.Errorf("%s is not a non-empty array", k)
			}
			out := make([]*node, len(xs))
			for i := range xs {
				var err error
				if out[i], err = c.at(file, pointer+"/"+k+"/"+strconv.Itoa(i)); err != nil {
					return nil, err
				}
			}
			return out, nil
		}
		var err error
		for k, x := range s {
			switch k {
			case "type":
				var names []any
				if t, ok := x.(string); ok {
					names = []any{t}
				} else if names, ok = x.([]any); !ok {
					return errors.New("type is neither a string nor an array")
				}
				for _, t := range names {
					m := map[any]types{"null": tNull, "boolean": tBoolean, "number": tNumber, "integer": tInteger,
						"string": tString, "array": tArray, "object": tObject}[t]
					if m == 0 {
						return fmt.Errorf("type %v", t)
					}
					n.types |= m
				}
			case "const":
				if err := constant(x); err != nil {
					return err
				}
				n.hasConst, n.constV = true, x
			case "enum":
				xs, ok := x.([]any)
				if !ok {
					return errors.New("enum is not an array")
				}
				for _, e := range xs {
					if err := constant(e); err != nil {
						return err
					}
					n.enumTypes |= typeOf(e)
				}
				n.enum = xs
			case "$ref":
				r, ok := x.(string)
				if !ok {
					return errors.New("$ref is not a string")
				}
				if n.ref, err = c.ref(file, r); err != nil {
					return err
				}
			case "minLength", "maxLength":
				i, err := integerValue(x)
				if err != nil || i < 0 {
					return fmt.Errorf("%s: %v", k, x)
				}
				if k == "minLength" {
					n.minLength = int(i)
				} else {
					n.maxLength = int(i)
				}
			case "pattern":
				p, ok := x.(string)
				if !ok {
					return errors.New("pattern is not a string")
				}
				if n.pattern, err = regexp.Compile(p); err != nil {
					return err
				}
			case "minimum":
				if n.minimum, err = integerValue(x); err != nil {
					return fmt.Errorf("minimum %v: only an int64 is implemented", x)
				}
				n.hasMinimum = true
			case "required":
				xs, ok := x.([]any)
				if !ok {
					return errors.New("required is not an array")
				}
				for _, r := range xs {
					name, ok := r.(string)
					if !ok {
						return errors.New("required holds a non-string")
					}
					n.required = append(n.required, name)
				}
			case "properties":
				ps, ok := x.(map[string]any)
				if !ok {
					return errors.New("properties is not an object")
				}
				n.props = make(map[string]*node, len(ps))
				for name := range ps {
					if n.props[name], err = c.at(file, pointer+"/properties/"+escape(name)); err != nil {
						return err
					}
				}
			case "additionalProperties":
				n.addl, err = sub(k)
			case "items":
				if _, ok := x.([]any); ok {
					return errors.New("items as an array is not draft 2020-12")
				}
				n.items, err = sub(k)
			case "allOf":
				n.allOf, err = list(k)
			case "anyOf":
				n.anyOf, err = list(k)
			case "oneOf":
				n.oneOf, err = list(k)
			case "if":
				n.ifN, err = sub(k)
			case "then":
				n.thenN, err = sub(k)
			case "else":
				n.elseN, err = sub(k)
			default:
				if !annotations[k] && !strings.HasPrefix(k, "x-") {
					return fmt.Errorf("keyword %s is not implemented", k)
				}
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("a schema that is a %T", v)
}

// constant refuses const and enum values whose comparison the validator replaced made in a way this one
// does not: a string it would read as a number, which a number instance would then equal.
func constant(v any) error {
	switch x := v.(type) {
	case string:
		if _, ok := new(big.Rat).SetString(x); ok {
			return fmt.Errorf("const or enum string %q reads as a number: its comparison is not implemented", x)
		}
	case map[string]any:
		for _, y := range x {
			if err := constant(y); err != nil {
				return err
			}
		}
	case []any:
		for _, y := range x {
			if err := constant(y); err != nil {
				return err
			}
		}
	}
	return nil
}

// typeOf is a value's JSON type, as decoded values and Go numbers hold it; 0 for anything else, which no
// schema but true accepts.
func typeOf(v any) types {
	switch v.(type) {
	case nil:
		return tNull
	case bool:
		return tBoolean
	case json.Number, float32, float64, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return tNumber
	case string:
		return tString
	case []any:
		return tArray
	case map[string]any:
		return tObject
	}
	return 0
}

func (n *node) valid(v any) bool {
	if n.always {
		return true
	}
	if n.never {
		return false
	}
	t := typeOf(v)
	if t == 0 {
		return false
	}
	if n.types != 0 && n.types&t == 0 && !(n.types&tInteger != 0 && t == tNumber && isInteger(v)) {
		return false
	}
	if n.hasConst && !equal(v, n.constV) {
		return false
	}
	if n.enum != nil {
		if n.enumTypes&t == 0 {
			return false
		}
		found := false
		for _, e := range n.enum {
			if equal(v, e) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if n.ref != nil && !n.ref.valid(v) {
		return false
	}
	switch x := v.(type) {
	case map[string]any:
		for _, r := range n.required {
			if _, ok := x[r]; !ok {
				return false
			}
		}
		if n.props != nil || n.addl != nil {
			for k, y := range x {
				if p, ok := n.props[k]; ok {
					if !p.valid(y) {
						return false
					}
				} else if n.addl != nil && !n.addl.valid(y) {
					return false
				}
			}
		}
	case []any:
		if n.items != nil {
			for _, y := range x {
				if !n.items.valid(y) {
					return false
				}
			}
		}
	case string:
		if n.minLength >= 0 || n.maxLength >= 0 {
			l := utf8.RuneCountInString(x)
			if n.minLength >= 0 && l < n.minLength || n.maxLength >= 0 && l > n.maxLength {
				return false
			}
		}
		if n.pattern != nil && !n.pattern.MatchString(x) {
			return false
		}
	default:
		if t == tNumber && n.hasMinimum {
			d, ok := decimalOf(v)
			if !ok || d.cmpInt(n.minimum) < 0 {
				return false
			}
		}
	}
	for _, s := range n.allOf {
		if !s.valid(v) {
			return false
		}
	}
	if n.anyOf != nil {
		ok := false
		for _, s := range n.anyOf {
			if s.valid(v) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if n.oneOf != nil {
		matched := 0
		for _, s := range n.oneOf {
			if s.valid(v) {
				if matched++; matched > 1 {
					return false
				}
			}
		}
		if matched != 1 {
			return false
		}
	}
	if n.ifN != nil {
		if n.ifN.valid(v) {
			if n.thenN != nil && !n.thenN.valid(v) {
				return false
			}
		} else if n.elseN != nil && !n.elseN.valid(v) {
			return false
		}
	}
	return true
}

// equal compares an instance with a const or enum value as JSON values: numbers by their value.
func equal(v, c any) bool {
	switch x := v.(type) {
	case map[string]any:
		y, ok := c.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, a := range x {
			b, ok := y[k]
			if !ok || !equal(a, b) {
				return false
			}
		}
		return true
	case []any:
		y, ok := c.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equal(x[i], y[i]) {
				return false
			}
		}
		return true
	case nil:
		return c == nil
	case bool:
		y, ok := c.(bool)
		return ok && x == y
	case string:
		y, ok := c.(string)
		return ok && x == y
	}
	if typeOf(v) != tNumber {
		return false
	}
	a, ok := decimalOf(v)
	if !ok {
		return false
	}
	b, ok := decimalOf(c)
	return ok && a.equal(b)
}

// decimal is a number's text read as digits × 10^exp, without converting it: significant digits are the
// text's digits from first to last non-zero, skipping the point.
type decimal struct {
	s          string
	neg, zero  bool
	intEnd     int   // where the integer digits end in s (a point or the exponent follows)
	first      int   // index, among all digits, of the first and last significant one
	last       int   // (digits counted across the integer and fraction parts)
	exp        int64 // the power of ten of the last significant digit
	digits     int   // len of the integer and fraction digits together
	intStart   int
	fracStart  int // index in s of the fraction digits, or -1
	fracDigits int
}

// maxRatExp is the largest power of ten, net of the fraction's digits, the replaced validator reads a
// number with: it reads every number as an exact rational (math/big), and refuses one beyond, which
// is then no integer and equal to nothing. This validator refuses the same numbers.
const maxRatExp = 1e6

func decimalOf(v any) (decimal, bool) {
	switch x := v.(type) {
	case json.Number:
		return parseDecimal(string(x))
	case string:
		return decimal{}, false
	}
	if typeOf(v) != tNumber {
		return decimal{}, false
	}
	return parseDecimal(fmt.Sprint(v)) // Go numbers, which decoded values never hold
}

func parseDecimal(s string) (decimal, bool) {
	d := decimal{s: s, fracStart: -1}
	i := 0
	if i < len(s) && s[i] == '-' {
		d.neg = true
		i++
	}
	d.intStart = i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == d.intStart {
		return d, false
	}
	d.intEnd = i
	if i < len(s) && s[i] == '.' {
		i++
		d.fracStart = i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		d.fracDigits = i - d.fracStart
		if d.fracDigits == 0 {
			return d, false
		}
	}
	var e int64
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		sign := ""
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			sign = s[i : i+1]
			i++
		}
		start := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == start {
			return d, false
		}
		var err error
		if e, err = strconv.ParseInt(sign+s[start:i], 10, 64); err != nil {
			return d, false // an exponent past int64, which math/big refuses too, even of zero
		}
	}
	if i != len(s) {
		return d, false
	}
	d.digits = d.intEnd - d.intStart + d.fracDigits
	d.first, d.last = -1, -1
	for j := 0; j < d.digits; j++ {
		if d.digit(j) != '0' {
			if d.first < 0 {
				d.first = j
			}
			d.last = j
		}
	}
	if d.first < 0 {
		d.zero = true
		return d, true
	}
	if net := e - int64(d.fracDigits); net > maxRatExp || net < -maxRatExp {
		return d, false
	}
	// value = digits × 10^(e - fracDigits); the last significant digit is (digits-1-last) places up.
	d.exp = e - int64(d.fracDigits) + int64(d.digits-1-d.last)
	return d, true
}

// digit is the j-th of the integer and fraction digits.
func (d decimal) digit(j int) byte {
	if n := d.intEnd - d.intStart; j < n {
		return d.s[d.intStart+j]
	} else {
		return d.s[d.fracStart+j-n]
	}
}

func (d decimal) significant() int { return d.last - d.first + 1 }

// isInteger reports a number with no fraction: zero, or whose last significant digit is units or above.
func isInteger(v any) bool {
	d, ok := decimalOf(v)
	return ok && (d.zero || d.exp >= 0)
}

func (a decimal) equal(b decimal) bool {
	if a.zero || b.zero {
		return a.zero && b.zero
	}
	if a.neg != b.neg || a.exp != b.exp || a.significant() != b.significant() {
		return false
	}
	for j := 0; j < a.significant(); j++ {
		if a.digit(a.first+j) != b.digit(b.first+j) {
			return false
		}
	}
	return true
}

// cmpInt compares the number with an integer: -1, 0 or 1.
func (d decimal) cmpInt(m int64) int {
	if d.zero {
		return cmp(0, m)
	}
	if d.neg != (m < 0) {
		if d.neg {
			return -1
		}
		return 1
	}
	sign := 1
	if d.neg {
		sign = -1
	}
	am := uint64(m)
	if m < 0 {
		am = uint64(-m)
	}
	// The magnitude's integer part, and whether a fraction is left.
	order := d.exp + int64(d.significant()) // digits before the point
	if order > 19 {
		return sign
	}
	var ip uint64
	frac := false
	for j := 0; j < d.significant(); j++ {
		place := order - 1 - int64(j) // the power of ten of this digit
		if place < 0 {
			frac = true
			break
		}
		ip = ip*10 + uint64(d.digit(d.first+j)-'0')
	}
	for p := d.exp; p > 0; p-- {
		if ip > (1<<64-1)/10 {
			return sign
		}
		ip *= 10
	}
	switch {
	case ip > am:
		return sign
	case ip < am:
		return -sign
	case frac:
		return sign
	}
	return 0
}

func cmp(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
