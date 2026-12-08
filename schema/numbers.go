package schema

// CompareNumbers compares two JSON numbers by value, as the validator reads them: json.Number by its text,
// Go numbers as fmt prints them. It returns -1, 0 or 1, and false where either is not a number the
// validator reads (§3.1's limits on exponents apply), without expanding the numbers.
func CompareNumbers(a, b any) (int, bool) {
	x, ok := decimalOf(a)
	if !ok || typeOf(a) != tNumber {
		return 0, false
	}
	y, ok := decimalOf(b)
	if !ok || typeOf(b) != tNumber {
		return 0, false
	}
	return x.cmp(y), true
}

// IsNumber reports whether v is a JSON number the validator reads.
func IsNumber(v any) bool {
	_, ok := decimalOf(v)
	return ok && typeOf(v) == tNumber
}

// IsInteger reports whether v is a JSON number with no fraction (1.0 and 1e2 are integers).
func IsInteger(v any) bool { return typeOf(v) == tNumber && isInteger(v) }

// cmp orders two decimals by value.
func (a decimal) cmp(b decimal) int {
	sign := func(d decimal) int {
		switch {
		case d.zero:
			return 0
		case d.neg:
			return -1
		}
		return 1
	}
	sa, sb := sign(a), sign(b)
	if sa != sb || sa == 0 {
		return cmp(int64(sa), int64(sb))
	}
	// Same sign, both non-zero: compare magnitudes, then apply the sign.
	oa, ob := a.exp+int64(a.significant()), b.exp+int64(b.significant()) // digits before the point
	m := 0
	switch {
	case oa != ob:
		m = cmp(oa, ob)
	default:
		for j := 0; m == 0; j++ {
			ea, eb := j >= a.significant(), j >= b.significant()
			switch {
			case ea && eb:
				return 0
			case ea:
				m = -1
			case eb:
				m = 1
			default:
				m = cmp(int64(a.digit(a.first+j)), int64(b.digit(b.first+j)))
			}
		}
	}
	return m * sa
}
