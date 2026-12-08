package schema

import (
	"encoding/json"
	"testing"
)

func TestCompareNumbers(t *testing.T) {
	n := func(s string) json.Number { return json.Number(s) }
	for _, c := range []struct {
		a, b any
		want int
	}{
		{n("1"), n("1.0"), 0}, {n("2"), n("2.0e0"), 0}, {n("100"), n("1e2"), 0}, {n("-0"), n("0"), 0},
		{n("1"), n("2"), -1}, {n("10"), n("9"), 1}, {n("0.5"), n("0.25"), 1}, {n("-1"), n("-2"), 1}, {n("-0.1"), n("0"), -1},
		{n("18446744073709551616"), n("18446744073709551615"), 1}, {n("1e1000"), n("9e999"), 1}, {n("123"), n("1234"), -1},
		{n("1.25"), n("1.2"), 1}, {1, n("1"), 0}, {1.5, n("1.5"), 0}, {int64(3), 2.5, 1},
	} {
		got, ok := CompareNumbers(c.a, c.b)
		if !ok || got != c.want {
			t.Errorf("CompareNumbers(%v, %v) = %d, %v; want %d", c.a, c.b, got, ok, c.want)
		}
	}
	for _, bad := range []any{"1", nil, true, n("x"), n("1e1000001")} {
		if _, ok := CompareNumbers(bad, n("1")); ok {
			t.Errorf("CompareNumbers(%v, 1) compared", bad)
		}
	}
	if !IsInteger(n("2.0")) || IsInteger(n("2.5")) || IsInteger("2") || !IsInteger(3) {
		t.Error("IsInteger")
	}
}
