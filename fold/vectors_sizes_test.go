package fold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

// At the end of every conformance vector, the folder's incremental size accounting equals the full
// canonical measure (§20.7), so the bounds behave as if every size were computed whole.
func TestVectorSizesExact(t *testing.T) {
	paths, err := filepath.Glob("../conformance/vectors/*.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no vectors: %v", err)
	}
	for _, p := range paths {
		var v struct {
			Log      []json.RawMessage `json:"log"`
			LogLines []string          `json:"logLines"`
			Limits   map[string]int64  `json:"limits"`
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		lines := v.Log
		if v.LogLines != nil {
			lines = nil
			for _, l := range v.LogLines {
				lines = append(lines, json.RawMessage(l))
			}
		}
		lim, err := validate.WithOverrides(v.Limits)
		if err != nil {
			t.Fatal(err)
		}
		f, err := New(compact(lines[0]), lim)
		if err != nil {
			continue // a vector whose header is refused
		}
		for _, e := range lines[1:] {
			f.Feed(compact(e))
		}
		f.End()
		if err := checkSizes(f); err != nil {
			t.Errorf("%s: %v", filepath.Base(p), err)
		}
	}
}

func compact(raw json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw // a line meant to be unreadable
	}
	b, _ := json.Marshal(v)
	return b
}
