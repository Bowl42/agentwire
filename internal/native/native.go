// Package native holds what the codecs share: reading a native line at the boundary, and writing neutral log
// entries within the bounds (spec/neutral.md §20.4, spec/codecs.md §3.9).
package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/validate"
)

// Obj is a decoded JSON object.
type Obj = map[string]any

// Parse checks one native line at the boundary and decodes it: within the native-event bound, I-JSON, one
// JSON object, within the JSON depth and object-key bounds. Numbers stay json.Number.
func Parse(raw []byte, lim validate.Limits) (Obj, error) {
	if int64(len(raw)) > lim.NativeEvent {
		return nil, errors.New("over the native-event bound")
	}
	if err := jcs.Check(raw); err != nil {
		return nil, err
	}
	v, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	m, ok := v.(Obj)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	if err := shape(m, 1, lim); err != nil {
		return nil, err
	}
	return m, nil
}

func shape(v any, depth int, lim validate.Limits) error {
	if int64(depth) > lim.JSONDepth {
		return errors.New("over the JSON depth bound")
	}
	switch x := v.(type) {
	case Obj:
		if int64(len(x)) > lim.ObjectKeys {
			return fmt.Errorf("an object with %d keys, over the object-key bound", len(x))
		}
		for _, y := range x {
			if err := shape(y, depth+1, lim); err != nil {
				return err
			}
		}
	case []any:
		for _, y := range x {
			if err := shape(y, depth+1, lim); err != nil {
				return err
			}
		}
	}
	return nil
}

// Decode decodes exactly one JSON value, keeping numbers as json.Number.
func Decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON value")
	}
	return v, nil
}

// Encode renders a value as compact JSON, without HTML escaping.
func Encode(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

// ToObj renders a Go value through JSON as a decoded object.
func ToObj(v any) Obj {
	o, _ := Decode(Encode(v))
	m, _ := o.(Obj)
	return m
}

// Meta is what an entry carries beside its update.
type Meta struct {
	At        string // the agent's time, RFC 3339
	TurnID    string
	NoHistory bool // affectsHistory: false
}

// Log writes the entries of one log, each encoded as it is written, within the encoded-update bound and,
// with all entries before it, the memory budget. Over a bound it records the error and writes nothing more.
type Log struct {
	lim      validate.Limits
	out      []json.RawMessage
	size     int64
	reserved int64 // bytes held elsewhere until they are written as entries
	err      error
}

// NewLog starts a log under the given limits.
func NewLog(lim validate.Limits) *Log { return &Log{lim: lim} }

// Add writes one entry.
func (l *Log) Add(u Obj, m Meta) {
	if l.err != nil {
		return
	}
	e := Obj{"seq": strconv.Itoa(len(l.out) + 1), "update": u}
	if m.At != "" {
		e["at"] = m.At
	}
	if m.TurnID != "" {
		e["turnId"] = m.TurnID
	}
	if m.NoHistory {
		e["affectsHistory"] = false
	}
	raw := Encode(e)
	if int64(len(raw)) > l.lim.EncodedUpdate {
		l.err = fmt.Errorf("an entry of %d bytes, over the encoded-update bound", len(raw))
		return
	}
	if l.size += int64(len(raw)); l.size+l.reserved > l.lim.MemoryBudget {
		l.err = errors.New("the log over the memory budget")
		return
	}
	l.out = append(l.out, raw)
}

// Reserve counts n bytes a codec holds before writing them against the memory budget, with the entries
// written; over it the log fails. Release returns them when they are written or dropped.
func (l *Log) Reserve(n int64) {
	l.reserved += n
	if l.err == nil && l.size+l.reserved > l.lim.MemoryBudget {
		l.err = errors.New("held input and the log over the memory budget")
	}
}

// Release returns n reserved bytes.
func (l *Log) Release(n int64) { l.reserved -= n }

// Fail records an error if none is recorded yet.
func (l *Log) Fail(err error) {
	if l.err == nil {
		l.err = err
	}
}

// Err is the first bound exceeded or failure recorded.
func (l *Log) Err() error { return l.err }

// With returns the log under a header, or the error recorded. The header counts like an entry: within the
// encoded-update bound, and within the memory budget with the entries.
func (l *Log) With(header Obj) ([]json.RawMessage, error) {
	if l.err != nil {
		return nil, l.err
	}
	h := Encode(header)
	if int64(len(h)) > l.lim.EncodedUpdate {
		return nil, fmt.Errorf("a header of %d bytes, over the encoded-update bound", len(h))
	}
	if l.size+l.reserved+int64(len(h)) > l.lim.MemoryBudget {
		return nil, errors.New("the log with its header over the memory budget")
	}
	return append([]json.RawMessage{h}, l.out...), nil
}

// Str is v as a string, or "".
func Str(v any) string {
	s, _ := v.(string)
	return s
}

// List is v as a list, or nil.
func List(v any) []any {
	l, _ := v.([]any)
	return l
}

// O is v as an object, or nil.
func O(v any) Obj {
	m, _ := v.(Obj)
	return m
}
