// Package schema embeds agentwire's JSON Schemas (see README.md) and compiles them into validators that
// check decoded values without allocating, so that codecs and reducers check input against the same
// definitions the spec generates.
package schema

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Base is the URL prefix of the schemas' $ids.
const Base = "https://github.com/Bowl42/agentwire/schema/"

var (
	//go:embed agentwire.schema.json
	Agentwire []byte
	//go:embed agentwire.closed.schema.json
	Closed []byte
	//go:embed modelwire-neutral.schema.json
	Modelwire []byte
	// Fields is the protobuf field numbering of member names (spec/neutral.md §23).
	//go:embed agentwire.fields
	Fields []byte
	// Proto is the protobuf mapping's .proto, generated from Fields.
	//go:embed agentwire.proto
	Proto []byte
)

const (
	openFile   = "agentwire.schema.json"
	closedFile = "agentwire.closed.schema.json"
)

var (
	once    sync.Once
	comp    *compiler
	initErr error
	defs    map[defKey]*Validator // every $defs entry, compiled at setup: read without a lock
	mu      sync.Mutex
	deeper  = map[defKey]*Validator{} // paths below a definition, compiled on first use
)

// defKey names a compiled definition without building a string for each lookup.
type defKey struct{ file, path string }

func setup() {
	comp, initErr = newCompiler(map[string][]byte{openFile: Agentwire, closedFile: Closed,
		"modelwire-neutral.schema.json": Modelwire})
	if initErr != nil {
		return
	}
	defs = map[defKey]*Validator{}
	for _, file := range []string{openFile, closedFile, "modelwire-neutral.schema.json"} {
		ds, _ := comp.docs[file].(map[string]any)["$defs"].(map[string]any)
		for name := range ds {
			n, err := comp.at(file, "/$defs/"+escape(name))
			if err != nil {
				initErr = err
				return
			}
			defs[defKey{file, name}] = &Validator{n}
		}
	}
}

// Validator checks decoded JSON values against one compiled definition.
type Validator struct{ n *node }

// Valid reports whether a decoded JSON value (objects as map[string]any, arrays as []any, numbers as
// json.Number) is valid. It does not allocate.
func (v *Validator) Valid(x any) bool { return v != nil && v.n.valid(x) }

func def(file, path string) (*Validator, error) {
	once.Do(setup)
	if initErr != nil {
		return nil, initErr
	}
	k := defKey{file, path}
	if v, ok := defs[k]; ok {
		return v, nil
	}
	mu.Lock()
	defer mu.Unlock()
	if v, ok := deeper[k]; ok {
		return v, nil
	}
	n, err := comp.at(file, "/$defs/"+path)
	if err != nil {
		return nil, err
	}
	v := &Validator{n}
	deeper[k] = v
	return v, nil
}

// OpenDef returns the definition #/$defs/<path> of agentwire.schema.json; path may go deeper
// ("ToolCallPatch/properties/name").
func OpenDef(path string) (*Validator, error) { return def(openFile, path) }

// ClosedDef returns the definition at path of the closed schema, which rejects unknown fields
// (spec/neutral.md §16.4).
func ClosedDef(path string) (*Validator, error) { return def(closedFile, path) }

// MustOpenDef is OpenDef for definitions a caller names as constants: it panics if there is none.
func MustOpenDef(path string) *Validator {
	v, err := OpenDef(path)
	if err != nil {
		panic(fmt.Sprintf("schema: %s: %v", path, err))
	}
	return v
}

// MustClosedDef is ClosedDef for definitions a caller names as constants.
func MustClosedDef(path string) *Validator {
	v, err := ClosedDef(path)
	if err != nil {
		panic(fmt.Sprintf("schema: %s: %v", path, err))
	}
	return v
}

// decode reads one JSON value, numbers as json.Number.
func decode(raw []byte) (any, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false
	}
	return v, true
}

// Valid reports whether raw is valid against the definition at path.
func Valid(path string, raw json.RawMessage) bool {
	v, ok := decode(raw)
	return ok && ValidValue(path, v)
}

// ValidClosed reports whether raw is valid against the definition at path of the closed schema, which
// rejects unknown fields (spec/neutral.md §16.4).
func ValidClosed(path string, raw json.RawMessage) bool {
	v, ok := decode(raw)
	return ok && ValidClosedValue(path, v)
}

// ValidValue reports whether an already decoded JSON value (objects as map[string]any, arrays as []any,
// numbers as json.Number) is valid against the definition at path of the open schema.
func ValidValue(path string, v any) bool {
	d, err := OpenDef(path)
	return err == nil && d.Valid(v)
}

// ValidClosedValue is ValidValue against the closed schema (spec/neutral.md §16.4).
func ValidClosedValue(path string, v any) bool {
	d, err := ClosedDef(path)
	return err == nil && d.Valid(v)
}

// Classes returns, for an entity kind's patch schema (<Kind>Patch), each field's class
// (x-agentwire-class: identity, link, set-once, patchable, clearable).
func Classes(patchDef string) (map[string]string, error) {
	var doc struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Class string `json:"x-agentwire-class"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(Agentwire, &doc); err != nil {
		return nil, err
	}
	d, ok := doc.Defs[patchDef]
	if !ok {
		return nil, fmt.Errorf("no definition %s", patchDef)
	}
	out := map[string]string{}
	for name, p := range d.Properties {
		if p.Class != "" {
			out[name] = p.Class
		}
	}
	return out, nil
}
