package jcs

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// The reader replaced four steps: a token walk for the bounds, Check, a decode, and Value for the
// digest. These are those steps as they were, the oracle Read must agree with on every input.

func oracleScan(raw []byte, maxDepth, maxKeys int) string {
	type frame struct {
		object  bool
		keys    int
		wantKey bool
	}
	var stack []frame
	done := func() {
		if n := len(stack); n > 0 && stack[n-1].object {
			stack[n-1].wantKey = true
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	values := 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "unreadable"
		}
		if len(stack) == 0 {
			if values++; values > 1 {
				return "unreadable"
			}
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{', '[':
				stack = append(stack, frame{object: t == '{', wantKey: t == '{'})
				if len(stack) > maxDepth {
					return "resource_exhausted"
				}
			default:
				stack = stack[:len(stack)-1]
				done()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].object && stack[n-1].wantKey {
				stack[n-1].keys++
				stack[n-1].wantKey = false
				if stack[n-1].keys > maxKeys {
					return "resource_exhausted"
				}
				continue
			}
			done()
		default:
			done()
		}
	}
	if values != 1 || len(stack) > 0 {
		return "unreadable"
	}
	return ""
}

func oracleCheck(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("invalid UTF-8")
	}
	if err := oracleSurrogates(raw); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	type frame struct {
		object  bool
		wantKey bool
		names   map[string]bool
	}
	var stack []frame
	done := func() {
		if n := len(stack); n > 0 && stack[n-1].object {
			stack[n-1].wantKey = true
		}
	}
	values := 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(stack) == 0 {
			if values++; values > 1 {
				return errors.New("more than one JSON value")
			}
		}
		switch x := tok.(type) {
		case json.Delim:
			switch x {
			case '{':
				stack = append(stack, frame{object: true, wantKey: true, names: map[string]bool{}})
			case '[':
				stack = append(stack, frame{})
			default:
				stack = stack[:len(stack)-1]
				done()
			}
		case string:
			if n := len(stack); n > 0 && stack[n-1].object && stack[n-1].wantKey {
				if stack[n-1].names[x] {
					return fmt.Errorf("duplicate member name %q", x)
				}
				stack[n-1].names[x] = true
				stack[n-1].wantKey = false
				continue
			}
			done()
		default:
			done()
		}
	}
	if values != 1 || len(stack) > 0 {
		return errors.New("not exactly one JSON value")
	}
	return nil
}

func oracleSurrogates(raw []byte) error {
	in := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !in {
			if c == '"' {
				in = true
			}
			continue
		}
		switch c {
		case '"':
			in = false
		case '\\':
			if i+1 >= len(raw) {
				return nil
			}
			if raw[i+1] != 'u' {
				i++
				continue
			}
			r, ok := hex4(raw, i+2)
			if !ok {
				return nil
			}
			switch {
			case r >= 0xD800 && r <= 0xDBFF:
				if i+7 < len(raw) && raw[i+6] == '\\' && raw[i+7] == 'u' {
					if lo, ok := hex4(raw, i+8); ok && lo >= 0xDC00 && lo <= 0xDFFF {
						i += 11
						continue
					}
				}
				return errors.New("unpaired surrogate escape")
			case r >= 0xDC00 && r <= 0xDFFF:
				return errors.New("unpaired surrogate escape")
			}
			i += 5
		}
	}
	return nil
}

func oracleDecode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return v, nil
}

func oracleValue(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := oracleWrite(&b, v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func oracleWrite(b *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case string:
		oracleString(b, x)
	case json.Number:
		f, err := strconv.ParseFloat(string(x), 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return err
		}
		s, err := Number(f)
		if err != nil {
			return err
		}
		b.WriteString(s)
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := oracleWrite(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			ua, ub := utf16.Encode([]rune(keys[i])), utf16.Encode([]rune(keys[j]))
			for n := 0; n < len(ua) && n < len(ub); n++ {
				if ua[n] != ub[n] {
					return ua[n] < ub[n]
				}
			}
			return len(ua) < len(ub)
		})
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			oracleString(b, k)
			b.WriteByte(':')
			if err := oracleWrite(b, x[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("unsupported type %T", v)
	}
	return nil
}

func oracleString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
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
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// agree checks Read against the oracle on one input and one pair of bounds (0 for none).
func agree(t *testing.T, raw []byte, depth, keys int) {
	t.Helper()
	want := ""
	if depth > 0 {
		want = oracleScan(raw, depth, keys)
	} else if oracleScan(raw, 1<<30, 1<<30) != "" {
		want = "unreadable"
	}
	var wantV any
	if want == "" {
		if oracleCheck(raw) != nil {
			want = "unreadable"
		} else if v, err := oracleDecode(raw); err != nil {
			want = "unreadable"
		} else {
			wantV = v
		}
	}
	v, canonical, err := Read(raw, depth, keys)
	got := ""
	switch {
	case errors.Is(err, ErrBounds):
		got = "resource_exhausted"
	case err != nil:
		got = "unreadable"
	}
	if got != want {
		t.Fatalf("Read(%q, %d, %d): %q (%v), oracle %q", raw, depth, keys, got, err, want)
	}
	if want != "" {
		return
	}
	if !reflect.DeepEqual(v, wantV) {
		t.Fatalf("Read(%q) decoded %#v, oracle %#v", raw, v, wantV)
	}
	canon, cerr := oracleValue(wantV)
	if is := cerr == nil && bytes.Equal(canon, raw); canonical != is {
		t.Fatalf("Read(%q): canonical %v, but the text is canonical: %v", raw, canonical, is)
	}
	sum, size, err := Digest(v)
	if (err != nil) != (cerr != nil) {
		t.Fatalf("Digest(%q): %v, oracle %v", raw, err, cerr)
	}
	if cerr == nil && (sum != sha256.Sum256(canon) || size != int64(len(canon))) {
		t.Fatalf("Digest(%q) = %x, %d; oracle %x, %d", raw, sum, size, sha256.Sum256(canon), len(canon))
	}
	if n, err := Size(v); cerr == nil && (err != nil || n != int64(len(canon))) {
		t.Fatalf("Size(%q) = %d, %v; oracle %d", raw, n, err, len(canon))
	}
	if cerr == nil {
		if got, _ := Value(v); !bytes.Equal(got, canon) {
			t.Fatalf("Value(%q) = %s, oracle %s", raw, got, canon)
		}
	}
}

var bounds = [][2]int{{0, 0}, {64, 1024}, {1, 1}, {2, 3}, {3, 2}, {4, 8}}

// handCases are the edges: each I-JSON rule, each bound, the escapes and numbers canonical form keeps or
// rewrites, and the orders of names UTF-16 and UTF-8 disagree on.
var handCases = []string{
	``, ` `, `1`, `-0`, `0`, `-`, `01`, `1.`, `1.0`, `1e5`, `1E5`, `1e+5`, `1e-7`, `0.1`, `1e400`, `-1e400`,
	`1e-400`, `123456789012345`, `1234567890123456`, `12345678901234567890123`, `9007199254740993`,
	`true`, `false`, `null`, `tru`, `nul`, `truex`, `"a"`, `"a`, `"\"\\\/\b\f\n\r\t"`, `"A"`,
	`"\u001f"`, `"\u001F"`, `"\u0008"`, `"é"`, `"é"`, `"😀"`, `"😀"`, `"\ud83d"`,
	`"\ude00"`, `"\ud83dA"`, `"\ud83dx"`, `"\ud83d😀"`, `"\u12"`, `"\x"`, "\"\x01\"",
	"\"\xff\"", "\"a\xc3\"", "\"\xed\xa0\x80\"", "\xff", `{"a":1,"a":2}`, `{"a":1,"a":2}`,
	`{"😀":1,"😀":2}`, `{"b":1,"a":2}`, `{"a":1,"b":2}`, `{"":1}`, `{"｡":1,"😀":2}`,
	`{"😀":1,"｡":2}`, `{"a":1,}`, `[1,]`, `[,1]`, `{,}`, `{"a" 1}`, `{"a":}`, `{1:2}`, `[[[[]]]]`,
	`{"a":{"b":[1,{"c":2}]}}`, `{"a":1,"b":2,"c":{"d":1}}`, `{"a":1} {"b":2}`, `{"a":1} x`, `{} `, ` {}`,
	"{\n}", `[ 1 ]`, `{"a" :1}`, `{"a":1,"b"}`, `{"a":1,"b":[[[`, `[[[[[`, "[\"\xff\",[[[[[]]]]]]",
	`[{"a":1,"a":2},[[[[[]]]]]]`, `[{"a":1,"b":2,"c":3,"d":4,"e":5}]`, `{"k":"v","s":"t"}`, `" "`,
	"\" \"", `"<>&"`, `"<"`, `{"a":[]}`, `{"a":{}}`, `[1e1000,"x"]`, `[0.000001,1e-7,1e21,1e20]`,
	`[100,1.5,-2.25,5e-324,1.7976931348623157e308]`, "\ufeff{}", `[1 2]`, `"\u0000"`, `{"a":"b"}garbage`,
}

func TestReadAgreesWithTheStepsItReplaced(t *testing.T) {
	for _, c := range handCases {
		for _, b := range bounds {
			agree(t, []byte(c), b[0], b[1])
		}
	}
}

// corpus is every JSON text the conformance suite holds, a line per value, with variants of each: indented,
// re-encoded by encoding/json, with \/ and \u escapes, and cut short.
func corpus(t testing.TB) [][]byte {
	var out [][]byte
	err := filepath.WalkDir(filepath.Join("..", "conformance"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".json") || strings.HasSuffix(p, ".jsonl")) {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if strings.HasSuffix(p, ".json") {
			b, err := io.ReadAll(f)
			if err != nil {
				return err
			}
			var c bytes.Buffer
			if json.Compact(&c, b) == nil {
				out = append(out, c.Bytes())
			}
			return nil
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<24)
		for sc.Scan() {
			out = append(out, bytes.Clone(sc.Bytes()))
		}
		return sc.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func variants(raw []byte) [][]byte {
	out := [][]byte{raw}
	var ind bytes.Buffer
	if json.Indent(&ind, raw, "", " ") == nil {
		out = append(out, ind.Bytes())
	}
	var v any
	if json.Unmarshal(raw, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			out = append(out, b)
		}
	}
	out = append(out, bytes.ReplaceAll(raw, []byte("/"), []byte(`\/`)))
	out = append(out, bytes.ReplaceAll(raw, []byte("é"), []byte(`é`)))
	for _, cut := range []int{len(raw) / 3, len(raw) / 2, len(raw) - 1} {
		if cut > 0 {
			out = append(out, raw[:cut])
		}
	}
	return out
}

func TestReadAgreesOnTheConformanceSuite(t *testing.T) {
	n := 0
	for _, raw := range corpus(t) {
		for _, v := range variants(raw) {
			for _, b := range bounds {
				agree(t, v, b[0], b[1])
			}
			n++
		}
	}
	if n < 1000 {
		t.Fatalf("only %d inputs: the corpus went missing", n)
	}
}

func FuzzRead(f *testing.F) {
	for _, c := range handCases {
		f.Add([]byte(c), 0, 0)
		f.Add([]byte(c), 3, 2)
	}
	f.Fuzz(func(t *testing.T, raw []byte, depth, keys int) {
		if depth < 0 || keys < 0 || depth > 200 || keys > 200 || (depth == 0) != (keys == 0) {
			return
		}
		agree(t, raw, depth, keys)
	})
}
