package conformance

import (
	"bytes"
	"encoding/json"
	"math/big"
)

// Equal reports whether two JSON documents are the same value: objects compare by members whatever their
// order, and numbers by exact decimal value (never through float64, so counts beyond 2^53 stay exact).
// Invalid JSON equals nothing.
func Equal(a, b json.RawMessage) bool {
	x, ok1 := decode(a)
	y, ok2 := decode(b)
	return ok1 && ok2 && same(x, y)
}

func decode(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil || d.More() {
		return nil, false
	}
	return v, true
}

func same(x, y any) bool {
	switch a := x.(type) {
	case map[string]any:
		b, ok := y.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			w, ok := b[k]
			if !ok || !same(v, w) {
				return false
			}
		}
		return true
	case []any:
		b, ok := y.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !same(a[i], b[i]) {
				return false
			}
		}
		return true
	case json.Number:
		b, ok := y.(json.Number)
		if !ok {
			return false
		}
		r, ok1 := new(big.Rat).SetString(string(a))
		s, ok2 := new(big.Rat).SetString(string(b))
		return ok1 && ok2 && r.Cmp(s) == 0
	default:
		return x == y
	}
}
