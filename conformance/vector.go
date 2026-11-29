// Package conformance holds agentwire's synthetic conformance vectors and the harness that runs a
// reducer against them (spec/neutral.md §22). It contains no reducer.
package conformance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// Vector is one conformance vector (see README.md).
type Vector struct {
	Name        string            `json:"-"`
	Description string            `json:"description"`
	Spec        []string          `json:"spec"`
	Log         []json.RawMessage `json:"log"`
	// LogLines is the log as raw lines, for logs that hold lines that are not one JSON value; Load turns
	// it into Log without checking it.
	LogLines []string `json:"logLines,omitempty"`
	// Limits overrides bounds (validate.Limits field names) for this vector.
	Limits map[string]int64 `json:"limits,omitempty"`
	// CheckpointEquivalence asks the harness to fold the log truncated at its first checkpoint, from that
	// checkpoint, and to expect the same whole result as the full fold.
	CheckpointEquivalence bool   `json:"checkpointEquivalence,omitempty"`
	Expect                Expect `json:"expect"`
}

// Expect is what a reducer must produce from a vector's log.
type Expect struct {
	State         json.RawMessage `json:"state,omitempty"`
	Projection    json.RawMessage `json:"projection,omitempty"`
	Losses        []Loss          `json:"losses"`
	Authoritative *bool           `json:"authoritative,omitempty"`
	// SchemaInvalidEntries lists entries (1-based, after the header) that break the schema on purpose,
	// to test that a reducer rejects them as the spec says.
	SchemaInvalidEntries []int `json:"schemaInvalidEntries,omitempty"`
}

// Loss is a loss record as vectors compare it.
type Loss struct {
	Kind  string            `json:"kind"`
	Refs  []json.RawMessage `json:"refs,omitempty"`
	Count *int64            `json:"count,omitempty"`
}

// Result is what a reducer returns for a log.
type Result struct {
	State         json.RawMessage
	Projection    json.RawMessage
	Losses        []Loss
	Authoritative bool
}

// Reducer folds a log (header first, then entries) into state, projection and losses, under the given
// bound overrides (validate.Limits field names; nil for the defaults).
type Reducer interface {
	Fold(log []json.RawMessage, limits map[string]int64) (Result, error)
}

var registered Reducer

// Register sets the reducer the conformance tests run.
func Register(r Reducer) { registered = r }

// maxVectorBytes bounds one vector file; vectors are small by design.
const maxVectorBytes = 1 << 20

// Load reads every vector in dir, sorted by name.
func Load(dir string) ([]Vector, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var vs []Vector
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if info.Size() > maxVectorBytes {
			return nil, fmt.Errorf("%s: %d bytes, over the %d-byte bound", p, info.Size(), maxVectorBytes)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var v Vector
		if err := json.Unmarshal(b, &v); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		// A log is JSON Lines: each entry is one compact line, as a store writes it (logLines are
		// given exactly as written).
		for i, e := range v.Log {
			var b bytes.Buffer
			if err := json.Compact(&b, e); err == nil {
				v.Log[i] = b.Bytes()
			}
		}
		if v.LogLines != nil {
			v.Log = nil
			for _, l := range v.LogLines {
				v.Log = append(v.Log, json.RawMessage(l))
			}
		}
		if len(v.Log) == 0 {
			return nil, fmt.Errorf("%s: empty log", p)
		}
		v.Name = filepath.Base(p[:len(p)-len(".json")])
		vs = append(vs, v)
	}
	return vs, nil
}
