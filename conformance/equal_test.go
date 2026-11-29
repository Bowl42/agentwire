package conformance

import (
	"encoding/json"
	"testing"
)

// TestEqualKeepsLargeIntegers guards the comparison itself: through float64, these two counts are equal.
func TestEqualKeepsLargeIntegers(t *testing.T) {
	a, b := json.RawMessage(`{"n":9007199254740993}`), json.RawMessage(`{"n":9007199254740992}`)
	if Equal(a, b) {
		t.Fatal("2^53+1 equals 2^53: numbers went through float64")
	}
	if !Equal(json.RawMessage(`{"a":1,"b":[1.0,"x"]}`), json.RawMessage(`{"b":[1,"x"],"a":1.00}`)) {
		t.Fatal("equal values with other key order or number spelling compare unequal")
	}
	if Equal(json.RawMessage(`{"a":[]}`), json.RawMessage(`{}`)) {
		t.Fatal("present-but-empty equals absent")
	}
}
