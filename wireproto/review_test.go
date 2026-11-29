package wireproto

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/internal/protogen"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

// TestDecodeRefusesAnOversizedMessage: Decode bounds a message by MaxFrame itself, not only the stream
// Reader, so a caller handed a message some other way cannot be made to decode and copy a shallow
// object holding one huge string or array.
func TestDecodeRefusesAnOversizedMessage(t *testing.T) {
	lim := validate.Defaults()
	lim.EncodedUpdate = 1 << 12
	for name, v := range map[string]map[string]any{
		"a huge string": {"text": strings.Repeat("x", int(MaxFrame(lim)))},
		"a huge array":  {"a": make([]any, MaxFrame(lim)/2)},
	} {
		if a, ok := v["a"].([]any); ok {
			for i := range a {
				a[i] = true
			}
		}
		b, err := Encode(v)
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(b)) <= MaxFrame(lim) {
			t.Fatalf("%s: %d bytes, not over %d", name, len(b), MaxFrame(lim))
		}
		if _, err := Decode(b, lim); !errors.Is(err, ErrBounds) {
			t.Errorf("%s: Decode: %v, want ErrBounds", name, err)
		}
		if _, err := ToJSON(b, lim); !errors.Is(err, ErrBounds) {
			t.Errorf("%s: ToJSON: %v, want ErrBounds", name, err)
		}
	}
	ok, err := Encode(map[string]any{"text": strings.Repeat("x", 100)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(ok, lim); err != nil {
		t.Fatalf("a message within the bound: %v", err)
	}
}

// TestMaxFrameOfZeroLimitsIsTheDefaults: zero limits mean the defaults everywhere else in the package.
func TestMaxFrameOfZeroLimitsIsTheDefaults(t *testing.T) {
	if got, want := MaxFrame(validate.Limits{}), MaxFrame(validate.Defaults()); got != want || got == 0 {
		t.Fatalf("MaxFrame of zero limits is %d, of the defaults %d", got, want)
	}
}

// older is the numbering as a reader that predates the last few names holds it: every field up to last.
func older(t *testing.T, last uint32) table {
	t.Helper()
	n, err := protogen.Parse(schema.Fields)
	if err != nil {
		t.Fatal(err)
	}
	var kept protogen.Numbering
	for _, f := range n {
		if f.Number <= last {
			kept = append(kept, f)
		}
	}
	return newTable(kept)
}

// TestEncodesForAnOlderReader: after names are added, a reader whose numbering ends before them refuses
// a message that holds them by number (§23.3); EncodeFor writes them by name for it, and the reader
// decodes the same value.
func TestEncodesForAnOlderReader(t *testing.T) {
	if err := tables(); err != nil {
		t.Fatal(err)
	}
	last := LastField()
	old := older(t, last-3) // the reader predates the last three names
	var newer []string
	for name, num := range current.numbers {
		if num > last-3 {
			newer = append(newer, name)
		}
	}
	if len(newer) != 3 {
		t.Fatalf("names after field %d: %v", last-3, newer)
	}
	v := map[string]any{"seq": "1", "inner": map[string]any{newer[0]: "a", "text": "t"}, newer[1]: []any{map[string]any{newer[2]: true}}}
	lim := validate.Defaults()

	b, err := Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decode(b, lim, old); err == nil {
		t.Fatal("the older reader read names it cannot name by number")
	}
	for _, target := range []uint32{last - 3, last - 2} {
		b, err := EncodeFor(v, target)
		if err != nil {
			t.Fatal(err)
		}
		reader := older(t, target)
		got, err := decode(b, lim, reader)
		if err != nil {
			t.Fatalf("a reader up to %d: %v", target, err)
		}
		if !reflect.DeepEqual(got, v) {
			t.Fatalf("a reader up to %d decoded %v, want %v", target, got, v)
		}
		if got, err := Decode(b, lim); err != nil || !reflect.DeepEqual(got, v) {
			t.Fatalf("the current reader: %v, %v", got, err)
		}
	}
	if b1, _ := EncodeFor(v, last); !reflect.DeepEqual(b1, b) {
		t.Fatal("encoding for the current numbering differs from Encode")
	}
	if b0, _ := EncodeFor(v, 0); !reflect.DeepEqual(b0, b) {
		t.Fatal("EncodeFor with no target differs from Encode")
	}
}
