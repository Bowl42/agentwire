package jcs

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestVectors checks the canonical forms against conformance/jcs/vectors.json, which a separate Python
// implementation (tools/conformance/jcs.py) wrote, so the two cannot drift apart.
func TestVectors(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "conformance", "jcs", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vs []struct {
		Name, Input, Canonical string
		InputBase64            []byte `json:"inputBase64"`
		Rejected               bool
	}
	if err := json.Unmarshal(b, &vs); err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Rejected {
			if got, err := Canonicalize(v.InputBase64); err == nil {
				t.Errorf("%s: accepted (%s), want rejected: not I-JSON", v.Name, got)
			}
			continue
		}
		got, err := Canonicalize([]byte(v.Input))
		if err != nil {
			t.Errorf("%s: %v", v.Name, err)
			continue
		}
		if string(got) != v.Canonical {
			t.Errorf("%s: got %s, want %s", v.Name, got, v.Canonical)
		}
	}
}

func TestRejectsTrailingValue(t *testing.T) {
	if _, err := Canonicalize([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Fatal("trailing value accepted")
	}
}

// TestDistinctInputsCanShareADigest holds what spec/neutral.md §9.3 says of input digests: numbers no
// double holds exactly canonicalize to their nearest double, so inputs differing only there have one
// canonical form and one digest.
func TestDistinctInputsCanShareADigest(t *testing.T) {
	for _, pair := range [][2]string{
		{`{"path":"a.txt","offset":9007199254740993}`, `{"path":"a.txt","offset":9007199254740992}`},
		{`{"path":"a.txt","offset":123456789012345678901}`, `{"path":"a.txt","offset":123456789012345680000}`},
	} {
		var sums [2][32]byte
		for i, raw := range pair {
			v, _, err := Read([]byte(raw), 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			if sums[i], _, err = Digest(v); err != nil {
				t.Fatal(err)
			}
		}
		if sums[0] != sums[1] {
			t.Errorf("%s and %s have different digests", pair[0], pair[1])
		}
	}
}
