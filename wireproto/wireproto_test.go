package wireproto

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/validate"
)

// texts is every JSON text of the conformance suite: each vector and fixture file whole, and each line
// of a line-per-value file.
func texts(t testing.TB) map[string][]byte {
	out := map[string][]byte{}
	err := filepath.WalkDir(filepath.Join("..", "conformance"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		switch {
		case strings.HasSuffix(p, ".json"):
			out[p] = b
		case strings.HasSuffix(p, ".jsonl"):
			sc := bufio.NewScanner(bytes.NewReader(b))
			sc.Buffer(nil, 1<<26)
			for i := 1; sc.Scan(); i++ {
				if len(bytes.TrimSpace(sc.Bytes())) > 0 {
					out[p+":"+itoa(i)] = bytes.Clone(sc.Bytes())
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }

// huge are limits that let whole conformance files through.
var huge = validate.Limits{}

func init() {
	huge = validate.Defaults()
	huge.EncodedUpdate = 1 << 26
}

func read(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	v, _, err := jcs.Read(raw, 0, 0)
	if err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("not an object: %s", raw)
	}
	return m
}

// roundTrip checks that v encodes and decodes to itself, that encoding is deterministic, and that the
// JSON a message converts back to is the same value again.
func roundTrip(t *testing.T, what string, v map[string]any) []byte {
	t.Helper()
	b, err := Encode(v)
	if err != nil {
		t.Fatalf("%s: encode: %v", what, err)
	}
	if again, _ := Encode(v); !bytes.Equal(b, again) {
		t.Fatalf("%s: two encodings differ", what)
	}
	got, err := Decode(b, huge)
	if err != nil {
		t.Fatalf("%s: decode: %v", what, err)
	}
	if !reflect.DeepEqual(got, v) {
		t.Fatalf("%s: decoded\n%v\nwant\n%v", what, got, v)
	}
	j, err := ToJSON(b, huge)
	if err != nil {
		t.Fatalf("%s: to JSON: %v", what, err)
	}
	back, _, err := jcs.Read(j, 0, 0)
	if err != nil || !reflect.DeepEqual(back, v) {
		t.Fatalf("%s: JSON %s does not hold the value (%v)", what, j, err)
	}
	return b
}

// TestRoundTripsTheConformanceSuite holds the claim of §23 on every vector and fixture: logs, expected
// states and projections, native transcripts with members no schema names, at whatever depth.
func TestRoundTripsTheConformanceSuite(t *testing.T) {
	n := 0
	for name, raw := range texts(t) {
		v, _, err := jcs.Read(raw, 0, 0)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var objects []map[string]any
		var collect func(any)
		collect = func(v any) {
			switch x := v.(type) {
			case map[string]any:
				objects = append(objects, x)
				for _, y := range x {
					collect(y)
				}
			case []any:
				for _, y := range x {
					collect(y)
				}
			}
		}
		collect(v)
		for _, o := range objects {
			roundTrip(t, name, o)
			n++
		}
		if m, ok := v.(map[string]any); ok {
			msg, err := FromJSON(raw, huge)
			if err != nil {
				t.Fatalf("%s: from JSON: %v", name, err)
			}
			if j, err := ToJSON(msg, huge); err != nil || !reflect.DeepEqual(read(t, j), m) {
				t.Fatalf("%s: through protobuf and back: %v", name, err)
			}
		}
	}
	if n < 5000 {
		t.Fatalf("only %d objects: the suite went missing", n)
	}
}

// TestRoundTripsEdges holds the claim where a mapping would lose something: numbers JSON writes in ways
// an int64 or a double cannot keep, names without a number at every depth, names that look like numbered
// ones, empty names and containers, and characters JSON escapes.
func TestRoundTripsEdges(t *testing.T) {
	for _, raw := range []string{
		`{"seq":"18446744073709551615","n":[0,-0,1,-1,1.0,1e2,1E+2,0.1,-0.0,5e-324,1.7976931348623157e308]}`,
		`{"big":[9223372036854775807,-9223372036854775808,9223372036854775808,-9223372036854775809,123456789012345678901234567890,1e400,-1e400,1e-400]}`,
		`{"sessionUpdate":"agent_message","messageId":"n:1","unknownTop":{"unknownNested":[{"text":"t","x":{"y":{"z":null}}}]},"content":[{"kind":"part","part":{"type":"text","text":"hi","notInAnySchema":true}}]}`,
		`{"":1,"Seq":2,"seq ":3,"SEQ":"4","é":5,"😀":6,"a\u0000b":7," ":8}`,
		`{"o":{},"a":[],"aa":[[],[[]],{}],"s":"","t":true,"f":false,"z":null}`,
		`{"text":"\"\\\/\b\f\n\r\t\u0001\u001f\u007f  <>&😀"}`,
		`{"extra":{"codec":{"field":[1,{"extra":{}}]}},"other_members":1,"x_tool_call":2,"tool_call":3,"toolCall":4}`,
	} {
		roundTrip(t, raw, read(t, []byte(raw)))
	}
	deep := strings.Repeat(`{"a":[`, 31) + strings.Repeat(`]}`, 31)
	roundTrip(t, "deep", read(t, []byte(deep)))
}

// TestNumbersKeepTheirText checks big integers and other numbers keep their exact text, not a double's.
func TestNumbersKeepTheirText(t *testing.T) {
	v := read(t, []byte(`{"a":123456789012345678901234567890,"b":-0,"c":1.50,"d":9223372036854775807}`))
	b, _ := Encode(v)
	got, err := Decode(b, huge)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"a": "123456789012345678901234567890", "b": "-0", "c": "1.50", "d": "9223372036854775807"} {
		if got[k] != json.Number(want) {
			t.Errorf("%s: %v, want %s", k, got[k], want)
		}
	}
}

// msg builds protobuf bytes for the rejection cases.
type msg []byte

func (m msg) bytes(num uint64, body []byte) msg {
	m = binary.AppendUvarint(m, num<<3|2)
	m = binary.AppendUvarint(m, uint64(len(body)))
	return append(m, body...)
}

func (m msg) varint(num, x uint64) msg {
	m = binary.AppendUvarint(m, num<<3)
	return binary.AppendUvarint(m, x)
}

func str(s string) msg { return msg(nil).bytes(fString, []byte(s)) }

func member(name string, v msg) msg { return msg(nil).bytes(fName, []byte(name)).bytes(fValue, v) }

// TestDecodeRejects checks every input JSON cannot hold, or the .proto does not describe, is refused.
func TestDecodeRejects(t *testing.T) {
	if err := tables(); err != nil {
		t.Fatal(err)
	}
	seq, text := uint64(current.numbers["seq"]), uint64(current.numbers["text"])
	deep := str("x")
	for i := 0; i < 70; i++ {
		deep = msg(nil).bytes(fObject, msg(nil).bytes(text, deep))
	}
	wide := msg(nil)
	for i := 0; i < 1025; i++ {
		wide = wide.bytes(fOthers, member(strings.Repeat("k", 1+i/26)+string(rune('a'+i%26)), str("")))
	}
	cases := map[string]msg{
		"a field repeated":             msg(nil).bytes(seq, str("1")).bytes(seq, str("2")),
		"a name by number and by name": msg(nil).bytes(seq, str("1")).bytes(fOthers, member("seq", str("2"))),
		"a name twice by name":         msg(nil).bytes(fOthers, member("x", str("1"))).bytes(fOthers, member("x", str("2"))),
		"an unknown field number":      msg(nil).bytes(100000, str("1")),
		"a field number 0":             msg(nil).bytes(0, str("1")),
		"a value without a kind":       msg(nil).bytes(seq, nil),
		"a value with two kinds":       msg(nil).bytes(seq, str("1").varint(fBoolean, 1)),
		"a string not UTF-8":           msg(nil).bytes(seq, str("\xff")),
		"a name not UTF-8":             msg(nil).bytes(fOthers, member("\xff", str(""))),
		"a member without a value":     msg(nil).bytes(fOthers, msg(nil).bytes(fName, []byte("x"))),
		"a member with another field":  msg(nil).bytes(fOthers, member("x", str("")).varint(3, 1)),
		"a number not JSON":            msg(nil).bytes(seq, msg(nil).bytes(fNumber, []byte("01"))),
		"a number NaN":                 msg(nil).bytes(seq, msg(nil).bytes(fNumber, []byte("NaN"))),
		"an empty number":              msg(nil).bytes(seq, msg(nil).bytes(fNumber, nil)),
		"a boolean 2":                  msg(nil).bytes(seq, msg(nil).varint(fBoolean, 2)),
		"a null 1":                     msg(nil).bytes(seq, msg(nil).varint(fNull, 1)),
		"a string as a varint":         msg(nil).bytes(seq, msg(nil).varint(fString, 1)),
		"an object field as a varint":  msg(nil).varint(seq, 1),
		"a fixed64 field":              append(binary.AppendUvarint(nil, seq<<3|1), 0, 0, 0, 0, 0, 0, 0, 0),
		"a group":                      binary.AppendUvarint(nil, seq<<3|3),
		"a length past the end":        binary.AppendUvarint(binary.AppendUvarint(nil, seq<<3|2), 5),
		"a truncated varint":           {0x80},
		"an array of another field":    msg(nil).bytes(seq, msg(nil).bytes(fArray, msg(nil).bytes(2, str("")))),
		"nesting over the bound":       msg(nil).bytes(text, deep),
		"members over the bound":       wide,
	}
	for name, b := range cases {
		if v, err := Decode(b, validate.Defaults()); err == nil {
			t.Errorf("%s: accepted as %v", name, v)
		}
	}
	for _, name := range []string{"nesting over the bound", "members over the bound"} {
		if _, err := Decode(cases[name], validate.Defaults()); !errors.Is(err, ErrBounds) {
			t.Errorf("%s: %v, want ErrBounds", name, err)
		}
	}
}

// TestDecodeAcceptsOtherEncodings checks what protobuf encoders may write differently from Encode decodes
// to the same value: a numbered name given by name, an empty name left out or written, fields in another
// order, an integer written as number text, and an overlong varint.
func TestDecodeAcceptsOtherEncodings(t *testing.T) {
	if err := tables(); err != nil {
		t.Fatal(err)
	}
	seq, text := uint64(current.numbers["seq"]), uint64(current.numbers["text"])
	cases := map[string]struct {
		b    msg
		want string
	}{
		"by name":          {msg(nil).bytes(fOthers, member("seq", str("1"))), `{"seq":"1"}`},
		"empty name out":   {msg(nil).bytes(fOthers, msg(nil).bytes(fValue, str("v"))), `{"":"v"}`},
		"empty name in":    {msg(nil).bytes(fOthers, member("", str("v"))), `{"":"v"}`},
		"value then name":  {msg(nil).bytes(fOthers, msg(nil).bytes(fValue, str("v")).bytes(fName, []byte("n"))), `{"n":"v"}`},
		"numbers reversed": {msg(nil).bytes(text, str("t")).bytes(seq, str("1")), `{"seq":"1","text":"t"}`},
		"integer as text":  {msg(nil).bytes(text, msg(nil).bytes(fNumber, []byte("7"))), `{"text":7}`},
		"overlong varint":  {msg(nil).bytes(text, append(binary.AppendUvarint(nil, fInteger<<3), 0x82, 0x80, 0x00)), `{"text":1}`},
	}
	for name, c := range cases {
		got, err := Decode(c.b, validate.Defaults())
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var want map[string]any
		d := json.NewDecoder(strings.NewReader(c.want))
		d.UseNumber()
		d.Decode(&want)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

// TestProtobufWithinMaxFrame backs MaxFrame: on the suite and on the shapes that cost protobuf most
// against JSON (many small values, empty names, deep nesting, long bodies deep down), an object's message
// is at most twice its JSON and 16 bytes per level of nesting.
func TestProtobufWithinMaxFrame(t *testing.T) {
	check := func(what string, raw []byte) {
		t.Helper()
		b, err := FromJSON(raw, huge)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if max := 2*len(raw) + 16*depth(read(t, raw)); len(b) > max {
			t.Errorf("%s: %d bytes of protobuf for %d of JSON, over %d", what, len(b), len(raw), max)
		}
	}
	for name, raw := range texts(t) {
		var c bytes.Buffer
		if json.Compact(&c, raw) == nil && bytes.HasPrefix(c.Bytes(), []byte("{")) {
			check(name, c.Bytes())
		}
	}
	long := `"` + strings.Repeat("x", 70000) + `"`
	for what, raw := range map[string]string{
		"zeros":         `{"a":[` + strings.Repeat(`0,`, 999) + `0]}`,
		"nulls":         `{"a":[` + strings.Repeat(`null,`, 999) + `null]}`,
		"trues":         `{"a":[` + strings.Repeat(`true,`, 999) + `true]}`,
		"empty strings": `{"a":[` + strings.Repeat(`"",`, 999) + `""]}`,
		"empty arrays":  `{"a":[` + strings.Repeat(`[],`, 999) + `[]]}`,
		"empty objects": `{"a":[` + strings.Repeat(`{},`, 999) + `{}]}`,
		"nested":        `{"a":` + strings.Repeat(`[`, 63) + strings.Repeat(`]`, 63) + `}`,
		"nested long":   `{"a":` + strings.Repeat(`[`, 62) + long + strings.Repeat(`]`, 62) + `}`,
		"objects long":  strings.Repeat(`{"":`, 63) + long + strings.Repeat(`}`, 63),
		"named objects": strings.Repeat(`{"text":`, 63) + `{}` + strings.Repeat(`}`, 63),
		"empty names":   `{"":{"":{"":0}}}`,
		"big integers":  `{"a":[` + strings.Repeat(`-9223372036854775808,`, 99) + `0]}`,
		"empty":         `{}`,
	} {
		check(what, []byte(raw))
	}
}

// depth is a value's nesting: 1 for an object of scalars.
func depth(v any) int {
	d := 0
	switch x := v.(type) {
	case map[string]any:
		for _, y := range x {
			d = max(d, depth(y))
		}
		return d + 1
	case []any:
		for _, y := range x {
			d = max(d, depth(y))
		}
		return d + 1
	}
	return 0
}

func TestStream(t *testing.T) {
	var s []byte
	msgs := [][]byte{{}, bytes.Repeat([]byte{7}, 300), {1}}
	for _, m := range msgs {
		s = AppendFrame(s, m)
	}
	r := NewReader(bytes.NewReader(s), 300)
	for _, want := range msgs {
		got, err := r.Next()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("got %v, %v", got, err)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("at the end: %v", err)
	}
	if _, err := NewReader(bytes.NewReader(s), 299).Next(); err != nil {
		t.Fatalf("first frame: %v", err)
	}
	r = NewReader(bytes.NewReader(s), 299)
	r.Next()
	if _, err := r.Next(); err == nil {
		t.Fatal("a frame over the bound was read")
	}
	r = NewReader(bytes.NewReader(AppendFrame(nil, []byte{1, 2, 3})[:3]), 300)
	if _, err := r.Next(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("a cut frame: %v", err)
	}
}

// FuzzDecode checks Decode refuses or reads any input without panicking, and that what it reads encodes
// to a message that decodes to the same value.
func FuzzDecode(f *testing.F) {
	for _, raw := range []string{`{"seq":"1","update":{"sessionUpdate":"x","a":[1,1.5,"s",null,true,{}]}}`, `{"":{"":[]}}`} {
		b, _ := FromJSON([]byte(raw), validate.Defaults())
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		v, err := Decode(b, validate.Defaults())
		if err != nil {
			return
		}
		again, err := Encode(v)
		if err != nil {
			t.Fatalf("decoded %v, which does not encode: %v", v, err)
		}
		w, err := Decode(again, validate.Defaults())
		if err != nil || !reflect.DeepEqual(v, w) {
			t.Fatalf("%v encoded and decoded to %v (%v)", v, w, err)
		}
	})
}
