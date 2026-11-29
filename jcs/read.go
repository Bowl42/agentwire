package jcs

import (
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf8"
)

// ErrBounds is the error Read returns for a value nested deeper, or with an object of more members, than
// its bounds allow.
var ErrBounds = errors.New("jcs: value over its nesting or member bound")

var (
	errSyntax    = errors.New("jcs: not exactly one JSON value")
	errUTF8      = errors.New("jcs: invalid UTF-8")
	errSurrogate = errors.New("jcs: unpaired surrogate escape")
	errDuplicate = errors.New("jcs: duplicate member name")
)

// Read decodes exactly one I-JSON value in one pass over its text: nil, bool, string, json.Number,
// []any and map[string]any, as encoding/json decodes with UseNumber. It checks what Check checks and,
// when maxDepth or maxKeys is positive, that no container nests deeper than maxDepth and no object has
// more than maxKeys members (counting repeated names); a value over them is ErrBounds, reported where
// the text first goes over, before any later error. canonical reports whether the text is already the
// value's canonical form, so a caller can hash the text instead of writing the form again.
func Read(raw []byte, maxDepth, maxKeys int) (v any, canonical bool, err error) {
	r := reader{b: raw, maxDepth: maxDepth, maxKeys: maxKeys, canon: true}
	r.space()
	if v, err = r.value(); err != nil {
		return nil, false, err
	}
	r.space()
	if r.i != len(r.b) {
		return nil, false, errSyntax
	}
	if r.bad != nil {
		return nil, false, r.bad
	}
	return v, r.canon, nil
}

// reader is one pass over a value's text. A syntax error or a bound ends it; an I-JSON violation in
// well-formed text (bad UTF-8, an unpaired surrogate, a repeated name) is kept in bad and the pass goes
// on, so a bound later in the text is still the error reported, as when bounds were checked first.
type reader struct {
	b                 []byte
	i                 int
	depth             int
	maxDepth, maxKeys int
	canon             bool
	bad               error
	scratch           []byte
}

func (r *reader) space() {
	start := r.i
	for r.i < len(r.b) {
		switch r.b[r.i] {
		case ' ', '\t', '\n', '\r':
			r.i++
			continue
		}
		break
	}
	if r.i != start {
		r.canon = false
	}
}

func (r *reader) fail(err error) {
	if r.bad == nil {
		r.bad = err
	}
}

func (r *reader) value() (any, error) {
	if r.i >= len(r.b) {
		return nil, errSyntax
	}
	switch c := r.b[r.i]; {
	case c == '{':
		return r.object()
	case c == '[':
		return r.array()
	case c == '"':
		return r.str()
	case c == 't':
		return true, r.literal("true")
	case c == 'f':
		return false, r.literal("false")
	case c == 'n':
		return nil, r.literal("null")
	case c == '-' || c >= '0' && c <= '9':
		return r.number()
	}
	return nil, errSyntax
}

func (r *reader) literal(s string) error {
	if len(r.b)-r.i < len(s) || string(r.b[r.i:r.i+len(s)]) != s {
		return errSyntax
	}
	r.i += len(s)
	return nil
}

func (r *reader) open() error {
	r.i++
	r.depth++
	if r.maxDepth > 0 && r.depth > r.maxDepth {
		return ErrBounds
	}
	r.space()
	return nil
}

func (r *reader) object() (any, error) {
	if err := r.open(); err != nil {
		return nil, err
	}
	m := map[string]any{}
	if r.i < len(r.b) && r.b[r.i] == '}' {
		r.i++
		r.depth--
		return m, nil
	}
	prev, keys := "", 0
	for {
		if r.i >= len(r.b) || r.b[r.i] != '"' {
			return nil, errSyntax
		}
		k, err := r.str()
		if err != nil {
			return nil, err
		}
		if keys++; r.maxKeys > 0 && keys > r.maxKeys {
			return nil, ErrBounds
		}
		if _, dup := m[k]; dup {
			r.fail(errDuplicate)
		}
		if r.canon && keys > 1 && !lessUTF16(prev, k) {
			r.canon = false
		}
		prev = k
		r.space()
		if r.i >= len(r.b) || r.b[r.i] != ':' {
			return nil, errSyntax
		}
		r.i++
		r.space()
		v, err := r.value()
		if err != nil {
			return nil, err
		}
		m[k] = v
		r.space()
		if r.i >= len(r.b) {
			return nil, errSyntax
		}
		switch r.b[r.i] {
		case ',':
			r.i++
			r.space()
			continue
		case '}':
			r.i++
			r.depth--
			return m, nil
		}
		return nil, errSyntax
	}
}

func (r *reader) array() (any, error) {
	if err := r.open(); err != nil {
		return nil, err
	}
	a := []any{}
	if r.i < len(r.b) && r.b[r.i] == ']' {
		r.i++
		r.depth--
		return a, nil
	}
	for {
		v, err := r.value()
		if err != nil {
			return nil, err
		}
		a = append(a, v)
		r.space()
		if r.i >= len(r.b) {
			return nil, errSyntax
		}
		switch r.b[r.i] {
		case ',':
			r.i++
			r.space()
			continue
		case ']':
			r.i++
			r.depth--
			return a, nil
		}
		return nil, errSyntax
	}
}

// str reads a string. Text without escapes is copied once; escapes are decoded into scratch. Only the
// escapes canonical form uses keep the text canonical: \" \\ \b \f \n \r \t, and \u00xx in lower case
// for the other control characters.
func (r *reader) str() (string, error) {
	r.i++ // the opening quote
	start := r.i
	for r.i < len(r.b) {
		c := r.b[r.i]
		switch {
		case c == '"':
			s := string(r.b[start:r.i])
			r.i++
			return s, nil
		case c == '\\':
			return r.escaped(start)
		case c < 0x20:
			return "", errSyntax
		case c < utf8.RuneSelf:
			r.i++
		default:
			r.utf8()
		}
	}
	return "", errSyntax
}

// utf8 steps over one multi-byte character, noting it when it is not valid UTF-8.
func (r *reader) utf8() {
	ch, n := utf8.DecodeRune(r.b[r.i:])
	if ch == utf8.RuneError && n == 1 {
		r.fail(errUTF8)
	}
	r.i += n
}

func (r *reader) escaped(start int) (string, error) {
	buf := append(r.scratch[:0], r.b[start:r.i]...)
	defer func() { r.scratch = buf[:0] }()
	for r.i < len(r.b) {
		c := r.b[r.i]
		switch {
		case c == '"':
			r.i++
			return string(buf), nil
		case c < 0x20:
			return "", errSyntax
		case c != '\\':
			at := r.i
			if c < utf8.RuneSelf {
				r.i++
			} else {
				r.utf8()
			}
			buf = append(buf, r.b[at:r.i]...)
			continue
		}
		if r.i+1 >= len(r.b) {
			return "", errSyntax
		}
		switch e := r.b[r.i+1]; e {
		case '"', '\\':
			buf = append(buf, e)
		case '/':
			buf = append(buf, '/')
			r.canon = false
		case 'b':
			buf = append(buf, '\b')
		case 'f':
			buf = append(buf, '\f')
		case 'n':
			buf = append(buf, '\n')
		case 'r':
			buf = append(buf, '\r')
		case 't':
			buf = append(buf, '\t')
		case 'u':
			ch, ok := hex4(r.b, r.i+2)
			if !ok {
				return "", errSyntax
			}
			if !canonicalEscape(r.b[r.i+2:r.i+6], ch) {
				r.canon = false
			}
			r.i += 6
			switch {
			case ch >= 0xD800 && ch <= 0xDBFF:
				if r.i+1 < len(r.b) && r.b[r.i] == '\\' && r.b[r.i+1] == 'u' {
					if lo, ok := hex4(r.b, r.i+2); ok && lo >= 0xDC00 && lo <= 0xDFFF {
						buf = utf8.AppendRune(buf, 0x10000+(ch-0xD800)<<10+(lo-0xDC00))
						r.i += 6
						continue
					}
				}
				r.fail(errSurrogate)
				ch = utf8.RuneError
			case ch >= 0xDC00 && ch <= 0xDFFF:
				r.fail(errSurrogate)
				ch = utf8.RuneError
			}
			buf = utf8.AppendRune(buf, ch)
			continue
		default:
			return "", errSyntax
		}
		r.i += 2
	}
	return "", errSyntax
}

// canonicalEscape reports whether \u followed by hex is how canonical form writes ch: only control
// characters without a two-character escape are written so, as \u00xx in lower case.
func canonicalEscape(hex []byte, ch rune) bool {
	switch ch {
	case '\b', '\t', '\n', '\f', '\r':
		return false
	}
	if ch >= 0x20 {
		return false
	}
	for _, h := range hex {
		if h >= 'A' && h <= 'F' {
			return false
		}
	}
	return true
}

// number reads a number as RFC 8259 writes one, kept as its text.
func (r *reader) number() (any, error) {
	start := r.i
	if r.b[r.i] == '-' {
		r.i++
	}
	digits := func() int {
		n := 0
		for r.i < len(r.b) && r.b[r.i] >= '0' && r.b[r.i] <= '9' {
			r.i++
			n++
		}
		return n
	}
	switch {
	case r.i >= len(r.b):
		return nil, errSyntax
	case r.b[r.i] == '0':
		r.i++
	case r.b[r.i] >= '1' && r.b[r.i] <= '9':
		digits()
	default:
		return nil, errSyntax
	}
	integer := true
	if r.i < len(r.b) && r.b[r.i] == '.' {
		r.i++
		if digits() == 0 {
			return nil, errSyntax
		}
		integer = false
	}
	if r.i < len(r.b) && (r.b[r.i] == 'e' || r.b[r.i] == 'E') {
		r.i++
		if r.i < len(r.b) && (r.b[r.i] == '+' || r.b[r.i] == '-') {
			r.i++
		}
		if digits() == 0 {
			return nil, errSyntax
		}
		integer = false
	}
	text := string(r.b[start:r.i])
	if r.canon && !canonicalNumber(text, integer) {
		r.canon = false
	}
	return json.Number(text), nil
}

// canonicalNumber reports whether a number's text is its canonical form. Integers of up to 15 digits are
// exact doubles that ECMAScript writes as they are, except -0; others are compared with the form.
func canonicalNumber(text string, integer bool) bool {
	if integer && text != "-0" {
		n := len(text)
		if text[0] == '-' {
			n--
		}
		if n <= 15 {
			return true
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return false
	}
	s, err := Number(f)
	return err == nil && s == text
}
