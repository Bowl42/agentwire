package fold

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

// At the end of every conformance vector, the folder's incremental size accounting equals the full
// canonical measure (§20.7), so the bounds behave as if every size were computed whole.
func TestVectorSizesExact(t *testing.T) { vectorSizes(t, false) }

// TestVectorSizesExactWithTimes folds every vector again with an at on every entry, of varying length, so
// that createdAt and updatedAt are set and replaced throughout: sizes stay exact (§3.2, §20.7).
func TestVectorSizesExactWithTimes(t *testing.T) { vectorSizes(t, true) }

func vectorSizes(t *testing.T, times bool) {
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
		for i, e := range lines[1:] {
			if times {
				e = withAt(e, i)
			}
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

// withAt gives an entry an at whose length varies with i: the fraction of a second has 0 to 9 digits.
func withAt(raw json.RawMessage, i int) json.RawMessage {
	var v map[string]any
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return raw
	}
	at := "2026-12-08T10:00:" + fmt.Sprintf("%02d", i%60)
	if d := i % 10; d > 0 {
		at += "." + strings.Repeat("1", d)
	}
	v["at"] = at + "Z"
	b, _ := json.Marshal(v)
	return b
}
