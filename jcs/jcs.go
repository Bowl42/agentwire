// Package jcs writes canonical JSON as RFC 8785 (the JSON Canonicalization Scheme) defines it: members
// sorted by the UTF-16 code units of their names, strings escaped as the RFC says, and numbers written as
// ECMAScript writes the IEEE 754 double they denote. agentwire uses it for derived ids, duplicate
// detection and digests (spec/neutral.md §3.1); conformance/jcs holds vectors shared with other
// implementations.
package jcs

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Canonicalize returns the canonical form of one JSON value given as text. Only I-JSON (RFC 7493), which
// RFC 8785 requires, is accepted: see Check.
func Canonicalize(raw []byte) ([]byte, error) {
	v, canonical, err := Read(raw, 0, 0)
	if err != nil {
		return nil, err
	}
	if canonical {
		return bytes.Clone(raw), nil
	}
	return Value(v)
}

// Check reports whether raw is exactly one I-JSON value: valid UTF-8, no unpaired surrogate escapes, no
// object with two members of one name, nothing after the value. encoding/json repairs or collapses all of
// these silently, so Check reads the text itself.
func Check(raw []byte) error {
	_, _, err := Read(raw, 0, 0)
	return err
}

func hex4(b []byte, at int) (rune, bool) {
	if at+4 > len(b) {
		return 0, false
	}
	n, err := strconv.ParseUint(string(b[at:at+4]), 16, 32)
	return rune(n), err == nil
}

// Value returns the canonical form of a decoded JSON value: nil, bool, string, json.Number or float64,
// []any and map[string]any.
func Value(v any) ([]byte, error) {
	var b bytes.Buffer
	w := writer{out: &b}
	if err := w.write(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Digest returns the SHA-256 of a decoded value's canonical form and the form's length, writing the form
// straight into the hash.
func Digest(v any) (sum [32]byte, size int64, err error) {
	h := hashSink{h: sha256.New()}
	w := writer{out: &h}
	if err := w.write(v); err != nil {
		return sum, 0, err
	}
	h.flush()
	h.h.Sum(sum[:0])
	return sum, h.size, nil
}

// Size returns the length of a decoded value's canonical form without writing it.
func Size(v any) (int64, error) {
	var c counter
	w := writer{out: &c}
	if err := w.write(v); err != nil {
		return 0, err
	}
	return int64(c), nil
}

// counter counts the bytes written to it.
type counter int64

func (c *counter) WriteByte(byte) error { *c++; return nil }

func (c *counter) WriteString(s string) (int, error) { *c += counter(len(s)); return len(s), nil }

// sink is where canonical form is written.
type sink interface {
	io.ByteWriter
	io.StringWriter
}

// hashSink buffers canonical form into a hash, counting its bytes.
type hashSink struct {
	h    hash.Hash
	buf  [4096]byte
	n    int
	size int64
}

func (s *hashSink) flush() {
	s.h.Write(s.buf[:s.n])
	s.n = 0
}

func (s *hashSink) WriteByte(c byte) error {
	if s.n == len(s.buf) {
		s.flush()
	}
	s.buf[s.n] = c
	s.n++
	s.size++
	return nil
}

func (s *hashSink) WriteString(x string) (int, error) {
	s.size += int64(len(x))
	if len(x) > len(s.buf)-s.n {
		s.flush()
		if len(x) > len(s.buf) {
			s.h.Write([]byte(x))
			return len(x), nil
		}
	}
	s.n += copy(s.buf[s.n:], x)
	return len(x), nil
}

// writer writes canonical form. keys is a stack the members of the objects being written are sorted on.
type writer struct {
	out  sink
	keys []string
}

func (w *writer) write(v any) error {
	b := w.out
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeString(b, x)
	case json.Number:
		f, err := strconv.ParseFloat(string(x), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return fmt.Errorf("jcs: number %q: %w", x, err)
		}
		s, err := Number(f)
		if err != nil {
			return err
		}
		b.WriteString(s)
	case float64:
		s, err := Number(x)
		if err != nil {
			return err
		}
		b.WriteString(s)
	case int:
		s, _ := Number(float64(x))
		b.WriteString(s)
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := w.write(e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		base := len(w.keys)
		for k := range x {
			w.keys = append(w.keys, k)
		}
		keys := w.keys[base:] // nested objects append past it; a reallocation leaves this view intact
		slices.SortFunc(keys, compareUTF16)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, k)
			b.WriteByte(':')
			if err := w.write(x[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
		w.keys = w.keys[:base]
	default:
		return fmt.Errorf("jcs: unsupported type %T", v)
	}
	return nil
}

func lessUTF16(a, b string) bool { return compareUTF16(a, b) < 0 }

// compareUTF16 orders strings by their UTF-16 code units without encoding them. UTF-8 orders as code
// points do; UTF-16 differs only where a character beyond U+FFFF, written as surrogates from U+D800,
// meets one from U+E000 to U+FFFF.
func compareUTF16(a, b string) int {
	for a != "" && b != "" {
		if a[0] < utf8.RuneSelf && b[0] < utf8.RuneSelf {
			if a[0] != b[0] {
				return int(a[0]) - int(b[0])
			}
			a, b = a[1:], b[1:]
			continue
		}
		ra, na := utf8.DecodeRuneInString(a)
		rb, nb := utf8.DecodeRuneInString(b)
		if ra != rb {
			return int(utf16Key(ra)) - int(utf16Key(rb))
		}
		a, b = a[na:], b[nb:]
	}
	return len(a) - len(b)
}

// utf16Key orders characters as their UTF-16 code units do: those beyond U+FFFF, whose first unit is a
// surrogate, after U+D7FF and before U+E000, in code point order among themselves.
func utf16Key(r rune) rune {
	switch {
	case r >= 0x10000:
		return 0xD800 + (r - 0x10000)
	case r >= 0xE000:
		return r + 0x100000
	}
	return r
}

// writeString escapes as RFC 8785 §3.2.2.2: the two-character escapes for \b \t \n \f \r " \, \u00xx
// (lower-case hex) for other control characters, and every other character as it is.
func writeString(b sink, s string) {
	b.WriteByte('"')
	if !utf8.ValidString(s) { // each invalid byte is written as U+FFFD, as ranging over the string reads it
		var v strings.Builder
		for _, r := range s {
			v.WriteRune(r)
		}
		s = v.String()
	}
	run := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		b.WriteString(s[run:i])
		run = i + 1
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xF])
		}
	}
	b.WriteString(s[run:])
	b.WriteByte('"')
}

const hexDigits = "0123456789abcdef"

// Number writes a double as ECMAScript's Number.prototype.toString does (RFC 8785 §3.2.2.3).
func Number(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", errors.New("jcs: NaN and infinity have no JSON form")
	}
	if f == 0 {
		return "0", nil
	}
	if f < 0 {
		s, err := Number(-f)
		return "-" + s, err
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // shortest digits: d.ddde±xx
	mant, exp, _ := strings.Cut(e, "e")
	digits := strings.TrimRight(strings.Replace(mant, ".", "", 1), "0")
	x, _ := strconv.Atoi(exp)
	k, n := len(digits), x+1 // value = 0.d1...dk × 10^n
	switch {
	case k <= n && n <= 21:
		return digits + strings.Repeat("0", n-k), nil
	case 0 < n && n <= 21:
		return digits[:n] + "." + digits[n:], nil
	case -6 < n && n <= 0:
		return "0." + strings.Repeat("0", -n) + digits, nil
	}
	sign := "+"
	if n-1 < 0 {
		sign = "-"
	}
	ex := strconv.Itoa(abs(n - 1))
	if k == 1 {
		return digits + "e" + sign + ex, nil
	}
	return digits[:1] + "." + digits[1:] + "e" + sign + ex, nil
}

func abs(i int) int {
	if i < 0 {
		return -i
	}
	return i
}
