// Package wireproto converts the neutral form between its canonical JSON and its protobuf wire encoding
// (spec/neutral.md §23, schema/agentwire.proto). The conversion is lossless: a JSON object encoded and
// decoded again is the same value, member for member, numbers by their text. The reducer reads JSON;
// a reader of the protobuf form converts each message back first.
package wireproto

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/internal/protogen"
	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

// Field numbers of the Object, Member, Value and Array messages.
const (
	fOthers = 1 // Object: members without a number

	fName  = 1 // Member
	fValue = 2

	fString  = 1 // Value
	fInteger = 2
	fNumber  = 3
	fBoolean = 4
	fNull    = 5
	fObject  = 6
	fArray   = 7

	fValues = 1 // Array
)

const (
	wireVarint = 0
	wireBytes  = 2
)

// table is a numbering as the encoder and decoder use it.
type table struct {
	numbers map[string]uint32 // live names
	names   map[uint32]string // every name ever numbered, removed ones too
	last    uint32            // the highest number given
}

func newTable(n protogen.Numbering) table {
	t := table{numbers: map[string]uint32{}, names: map[uint32]string{}}
	for _, f := range n {
		t.names[f.Number] = f.Name
		if !f.Removed {
			t.numbers[f.Name] = f.Number
		}
		t.last = max(t.last, f.Number)
	}
	return t
}

var (
	tablesOnce sync.Once
	current    table // schema/agentwire.fields
	tablesErr  error
)

func tables() error {
	tablesOnce.Do(func() {
		n, err := protogen.Parse(schema.Fields)
		if err != nil {
			tablesErr = fmt.Errorf("wireproto: %w", err)
			return
		}
		current = newTable(n)
	})
	return tablesErr
}

// LastField is the highest field number this version's numbering gives. A reader states it to writers,
// which encode for it with EncodeFor: numbers are given in increasing order and never change
// (spec/neutral.md §23.4), so a reader's numbering is every number up to its LastField.
func LastField() uint32 {
	if tables() != nil {
		return 0
	}
	return current.last
}

func limits(lim validate.Limits) (validate.Limits, error) {
	if lim == (validate.Limits{}) {
		return validate.Defaults(), nil
	}
	if err := lim.CheckBounds(); err != nil {
		return validate.Limits{}, fmt.Errorf("wireproto: limits: %w", err)
	}
	return lim, nil
}

// Encode returns the Object message of a JSON object decoded as jcs.Read decodes one: map[string]any,
// []any, string, json.Number, bool and nil.
func Encode(v map[string]any) ([]byte, error) { return AppendFor(nil, v, 0) }

// Append appends the Object message of a JSON object to b.
func Append(b []byte, v map[string]any) ([]byte, error) { return AppendFor(b, v, 0) }

// EncodeFor returns the Object message of v for a reader whose numbering ends at field lastField (its
// LastField): members whose names were numbered after it are written in other_members, by name, which
// every reader reads (spec/neutral.md §23.4). lastField 0 is this version's numbering, as Encode.
func EncodeFor(v map[string]any, lastField uint32) ([]byte, error) {
	return AppendFor(nil, v, lastField)
}

// AppendFor appends the Object message of v for a reader whose numbering ends at lastField to b.
func AppendFor(b []byte, v map[string]any, lastField uint32) ([]byte, error) {
	if err := tables(); err != nil {
		return nil, err
	}
	e := encoder{b: b, last: lastField}
	if err := e.object(v); err != nil {
		return nil, err
	}
	return e.b, nil
}

type encoder struct {
	b    []byte
	last uint32   // the reader's last field number; 0 for all of this version's
	keys []string // a stack the members of the objects being written are ordered on
}

// number is the field number a member name is written with for the reader, 0 for none.
func (e *encoder) number(name string) uint32 {
	n := current.numbers[name]
	if e.last != 0 && n > e.last {
		return 0
	}
	return n
}

func (e *encoder) tag(num uint32, wire uint64) {
	e.b = binary.AppendUvarint(e.b, uint64(num)<<3|wire)
}

// sized writes a length-delimited body: one byte is kept for the length, and the body moved if its
// length takes more.
func (e *encoder) sized(f func() error) error {
	start := len(e.b)
	e.b = append(e.b, 0)
	if err := f(); err != nil {
		return err
	}
	n := len(e.b) - start - 1
	if n < 0x80 {
		e.b[start] = byte(n)
		return nil
	}
	var l [binary.MaxVarintLen64]byte
	size := binary.PutUvarint(l[:], uint64(n))
	e.b = append(e.b, l[:size-1]...)
	copy(e.b[start+size:], e.b[start+1:start+1+n])
	copy(e.b[start:], l[:size])
	return nil
}

// object writes an object's members as protobuf writes a message's fields, in field-number order: those
// without a number first (field 1), by name, then the numbered ones.
func (e *encoder) object(m map[string]any) error {
	base := len(e.keys)
	for k := range m {
		e.keys = append(e.keys, k)
	}
	keys := e.keys[base:]
	slices.SortFunc(keys, func(a, b string) int {
		na, nb := e.number(a), e.number(b)
		if na != nb {
			return int(na) - int(nb)
		}
		return strings.Compare(a, b)
	})
	for _, k := range keys {
		v := m[k]
		if n := e.number(k); n != 0 {
			e.tag(n, wireBytes)
			if err := e.sized(func() error { return e.value(v) }); err != nil {
				return err
			}
			continue
		}
		if !utf8.ValidString(k) {
			return errors.New("wireproto: a member name is not UTF-8")
		}
		e.tag(fOthers, wireBytes)
		err := e.sized(func() error {
			if k != "" { // proto3 leaves an empty string out
				e.tag(fName, wireBytes)
				e.b = binary.AppendUvarint(e.b, uint64(len(k)))
				e.b = append(e.b, k...)
			}
			e.tag(fValue, wireBytes)
			return e.sized(func() error { return e.value(v) })
		})
		if err != nil {
			return err
		}
	}
	e.keys = e.keys[:base]
	return nil
}

func (e *encoder) value(v any) error {
	switch x := v.(type) {
	case string:
		if !utf8.ValidString(x) {
			return errors.New("wireproto: a string is not UTF-8")
		}
		e.tag(fString, wireBytes)
		e.b = binary.AppendUvarint(e.b, uint64(len(x)))
		e.b = append(e.b, x...)
	case json.Number:
		s := string(x)
		if i, ok := integer(s); ok {
			e.tag(fInteger, wireVarint)
			e.b = binary.AppendUvarint(e.b, uint64(i<<1^(i>>63)))
			return nil
		}
		if !number(s) {
			return fmt.Errorf("wireproto: %q is not a JSON number", s)
		}
		e.tag(fNumber, wireBytes)
		e.b = binary.AppendUvarint(e.b, uint64(len(s)))
		e.b = append(e.b, s...)
	case bool:
		e.tag(fBoolean, wireVarint)
		if x {
			e.b = append(e.b, 1)
		} else {
			e.b = append(e.b, 0)
		}
	case nil:
		e.tag(fNull, wireVarint)
		e.b = append(e.b, 0)
	case map[string]any:
		e.tag(fObject, wireBytes)
		return e.sized(func() error { return e.object(x) })
	case []any:
		e.tag(fArray, wireBytes)
		return e.sized(func() error {
			for _, y := range x {
				e.tag(fValues, wireBytes)
				if err := e.sized(func() error { return e.value(y) }); err != nil {
					return err
				}
			}
			return nil
		})
	default:
		return fmt.Errorf("wireproto: a %T is not a decoded JSON value", v)
	}
	return nil
}

// integer reports whether a number's text is the decimal form of an int64, which is written as one.
func integer(s string) (int64, bool) {
	i, err := strconv.ParseInt(s, 10, 64)
	return i, err == nil && strconv.FormatInt(i, 10) == s
}

// number reports whether s is a number as RFC 8259 writes one.
func number(s string) bool {
	i := 0
	if i < len(s) && s[i] == '-' {
		i++
	}
	digits := func() int {
		n := 0
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
			n++
		}
		return n
	}
	switch {
	case i >= len(s):
		return false
	case s[i] == '0':
		i++
	case s[i] >= '1' && s[i] <= '9':
		digits()
	default:
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		if digits() == 0 {
			return false
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == len(s)
}

// Decode reads an Object message back into the JSON object it encodes, within lim's bounds
// (validate.Defaults when zero): the message within MaxFrame, nesting and members per object within
// theirs. It accepts what protobuf accepts of the .proto, except what JSON
// cannot hold: two members of one name (a field repeated, or a name given both by number and in
// other_members), a Value with no kind or more than one, a field number it cannot name, a string that
// is not UTF-8, a number that is not a JSON number, and wire types the .proto does not use.
func Decode(b []byte, lim validate.Limits) (map[string]any, error) {
	if err := tables(); err != nil {
		return nil, err
	}
	return decode(b, lim, current)
}

func decode(b []byte, lim validate.Limits, t table) (map[string]any, error) {
	lim, err := limits(lim)
	if err != nil {
		return nil, err
	}
	if max := MaxFrame(lim); int64(len(b)) > max {
		return nil, fmt.Errorf("%w: a %d-byte message, over %d", ErrBounds, len(b), max)
	}
	d := decoder{maxDepth: int(lim.JSONDepth), maxKeys: int(lim.ObjectKeys), names: t.names}
	return d.object(b, 1)
}

// ErrBounds is the error Decode returns for a message longer than MaxFrame, or an object nested
// deeper, or with more members, than the bounds allow.
var ErrBounds = errors.New("wireproto: value over its nesting or member bound")

type decoder struct {
	maxDepth, maxKeys int
	names             map[uint32]string
}

// field reads one field's tag and its varint or length-delimited body.
func field(b []byte) (num uint32, wire uint64, x uint64, body []byte, rest []byte, err error) {
	t, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, 0, nil, nil, errors.New("wireproto: bad tag")
	}
	b = b[n:]
	num, wire = uint32(t>>3), t&7
	if t>>3 == 0 || t>>3 > protogen.Max {
		return 0, 0, 0, nil, nil, fmt.Errorf("wireproto: field number %d", t>>3)
	}
	switch wire {
	case wireVarint:
		x, n = binary.Uvarint(b)
		if n <= 0 {
			return 0, 0, 0, nil, nil, errors.New("wireproto: bad varint")
		}
		return num, wire, x, nil, b[n:], nil
	case wireBytes:
		l, n := binary.Uvarint(b)
		if n <= 0 || l > uint64(len(b)-n) {
			return 0, 0, 0, nil, nil, errors.New("wireproto: bad length")
		}
		return num, wire, 0, b[n : n+int(l)], b[n+int(l):], nil
	}
	return 0, 0, 0, nil, nil, fmt.Errorf("wireproto: wire type %d, which the .proto does not use", wire)
}

func (d *decoder) object(b []byte, depth int) (map[string]any, error) {
	if depth > d.maxDepth {
		return nil, ErrBounds
	}
	m := map[string]any{}
	for len(b) > 0 {
		num, wire, _, body, rest, err := field(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if wire != wireBytes {
			return nil, fmt.Errorf("wireproto: object field %d is not length-delimited", num)
		}
		var name string
		var v any
		if num == fOthers {
			name, v, err = d.member(body, depth)
		} else {
			var ok bool
			if name, ok = d.names[num]; !ok {
				return nil, fmt.Errorf("wireproto: field %d has no name in this version's numbering", num)
			}
			v, err = d.value(body, depth)
		}
		if err != nil {
			return nil, err
		}
		if _, dup := m[name]; dup {
			return nil, fmt.Errorf("wireproto: two members named %q", name)
		}
		m[name] = v
		if len(m) > d.maxKeys {
			return nil, ErrBounds
		}
	}
	return m, nil
}

func (d *decoder) member(b []byte, depth int) (string, any, error) {
	var name string
	var v any
	haveName, haveValue := false, false
	for len(b) > 0 {
		num, wire, _, body, rest, err := field(b)
		if err != nil {
			return "", nil, err
		}
		b = rest
		switch {
		case num == fName && wire == wireBytes && !haveName:
			if !utf8.Valid(body) {
				return "", nil, errors.New("wireproto: a member name is not UTF-8")
			}
			name, haveName = string(body), true
		case num == fValue && wire == wireBytes && !haveValue:
			if v, err = d.value(body, depth); err != nil {
				return "", nil, err
			}
			haveValue = true
		default:
			return "", nil, fmt.Errorf("wireproto: member field %d", num)
		}
	}
	if !haveValue {
		return "", nil, errors.New("wireproto: a member without a value")
	}
	return name, v, nil // a name left out is empty, as proto3 writes ""
}

// value reads a Value inside a container depth levels deep.
func (d *decoder) value(b []byte, depth int) (any, error) {
	num, wire, x, body, rest, err := field(b)
	if err != nil {
		return nil, err
	}
	if len(rest) > 0 {
		return nil, errors.New("wireproto: a value with more than one kind")
	}
	switch {
	case num == fString && wire == wireBytes:
		if !utf8.Valid(body) {
			return nil, errors.New("wireproto: a string is not UTF-8")
		}
		return string(body), nil
	case num == fInteger && wire == wireVarint:
		return json.Number(strconv.FormatInt(int64(x>>1)^-int64(x&1), 10)), nil
	case num == fNumber && wire == wireBytes:
		if !number(string(body)) {
			return nil, fmt.Errorf("wireproto: %q is not a JSON number", body)
		}
		return json.Number(body), nil
	case num == fBoolean && wire == wireVarint && x <= 1:
		return x == 1, nil
	case num == fNull && wire == wireVarint && x == 0:
		return nil, nil
	case num == fObject && wire == wireBytes:
		return d.object(body, depth+1)
	case num == fArray && wire == wireBytes:
		return d.array(body, depth+1)
	}
	return nil, fmt.Errorf("wireproto: value field %d of wire type %d", num, wire)
}

func (d *decoder) array(b []byte, depth int) ([]any, error) {
	if depth > d.maxDepth {
		return nil, ErrBounds
	}
	out := []any{}
	for len(b) > 0 {
		num, wire, _, body, rest, err := field(b)
		if err != nil {
			return nil, err
		}
		if num != fValues || wire != wireBytes {
			return nil, fmt.Errorf("wireproto: array field %d", num)
		}
		b = rest
		v, err := d.value(body, depth)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// FromJSON converts one JSON line of a log, its header or an entry, to its Object message. The line is
// read as the reducer reads one: within the encoded-update bound, I-JSON, within the nesting and member
// bounds, a JSON object.
func FromJSON(raw []byte, lim validate.Limits) ([]byte, error) {
	lim, err := limits(lim)
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > lim.EncodedUpdate {
		return nil, errors.New("wireproto: a line over the encoded-update bound")
	}
	v, _, err := jcs.Read(raw, int(lim.JSONDepth), int(lim.ObjectKeys))
	if err != nil {
		return nil, fmt.Errorf("wireproto: %w", err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("wireproto: a line that is not a JSON object")
	}
	return Encode(m)
}

// ToJSON converts an Object message back to a JSON line, written as the codecs write lines: members
// sorted, numbers as their text.
func ToJSON(msg []byte, lim validate.Limits) ([]byte, error) {
	m, err := Decode(msg, lim)
	if err != nil {
		return nil, err
	}
	return native.Encode(m), nil
}

// MaxFrame is the bound on one message of a stream for limits lim: the protobuf form of an object is at
// most twice its JSON form and 16 bytes per level of nesting, the tags and lengths a level adds beyond
// two of JSON's brackets (TestProtobufWithinMaxFrame).
// Zero limits are the defaults, as elsewhere in the package.
func MaxFrame(lim validate.Limits) int64 {
	if lim == (validate.Limits{}) {
		lim = validate.Defaults()
	}
	return 2*lim.EncodedUpdate + 16*lim.JSONDepth
}

// AppendFrame appends a message to a stream, preceded by its length as a varint.
func AppendFrame(b, msg []byte) []byte {
	b = binary.AppendUvarint(b, uint64(len(msg)))
	return append(b, msg...)
}

// Reader reads the messages of a stream.
type Reader struct {
	r   *bufio.Reader
	max int64
}

// NewReader returns a Reader of r that refuses a message longer than max bytes (MaxFrame).
func NewReader(r io.Reader, max int64) *Reader { return &Reader{bufio.NewReader(r), max} }

// Next returns the next message; io.EOF at the end of the stream, io.ErrUnexpectedEOF in a message.
func (r *Reader) Next() ([]byte, error) {
	n, err := binary.ReadUvarint(r.r)
	if err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		return nil, fmt.Errorf("wireproto: frame length: %w", err)
	}
	if n > uint64(r.max) {
		return nil, fmt.Errorf("wireproto: a %d-byte message, over the %d-byte bound", n, r.max)
	}
	msg := make([]byte, n)
	if _, err := io.ReadFull(r.r, msg); err != nil {
		return nil, fmt.Errorf("wireproto: frame: %w", io.ErrUnexpectedEOF)
	}
	return msg, nil
}
