package validate

import (
	"strings"
	"testing"
)

func TestSeq(t *testing.T) {
	for _, s := range []string{"0", "1", "42", "18446744073709551615"} {
		if err := Seq(s); err != nil {
			t.Errorf("Seq(%q) = %v, want nil", s, err)
		}
	}
	// The schema's pattern allows 20 digits; the range above uint64 is this package's to reject.
	for _, s := range []string{"", "01", "18446744073709551616", "99999999999999999999", "-1", "1.0", "123456789012345678901"} {
		if err := Seq(s); err == nil {
			t.Errorf("Seq(%q) = nil, want an error", s)
		}
	}
}

func TestId(t *testing.T) {
	good := []string{"n:a", "n:" + strings.Repeat("é", 100), "d:" + strings.Repeat("a2", 16)}
	for _, s := range good {
		if err := Id(s); err != nil {
			t.Errorf("Id(%q) = %v", s, err)
		}
	}
	bad := []string{
		"", "plan", "n:", "x:abc",
		"n:" + strings.Repeat("é", 101), // 202 bytes: within 200 characters, over 200 bytes
		"n:a\x01b", "n:\xff",
		"d:x", "d:" + strings.Repeat("A", 32), "d:" + strings.Repeat("a", 33), "d:" + strings.Repeat("1", 32),
	}
	for _, s := range bad {
		if err := Id(s); err == nil {
			t.Errorf("Id(%q) = nil, want an error", s)
		}
	}
}

func TestDefaultsAreWithinHardLimits(t *testing.T) {
	if err := Defaults().Check(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRejectsMediaTooLargeForAnUpdate(t *testing.T) {
	l := Defaults()
	l.InlineMedia = 16 * mib
	if err := l.Check(); err == nil || !strings.Contains(err.Error(), "EncodedUpdate") {
		t.Fatalf("Check() = %v, want the media/update relation error", err)
	}
}

func TestCheckRejectsAboveHardLimit(t *testing.T) {
	l := Defaults()
	l.JSONDepth = 129
	if err := l.Check(); err == nil {
		t.Fatal("Check() = nil, want an error")
	}
}

func TestWithOverrides(t *testing.T) {
	l, err := WithOverrides(map[string]int64{"LiveEntities": 2})
	if err != nil || l.LiveEntities != 2 || l.TextPart != Defaults().TextPart {
		t.Fatalf("WithOverrides = %+v, %v", l, err)
	}
	if _, err := WithOverrides(map[string]int64{"NoSuchBound": 1}); err == nil {
		t.Fatal("an unknown bound was accepted")
	}
	if _, err := WithOverrides(map[string]int64{"JSONDepth": 0}); err == nil {
		t.Fatal("a bound below 1 was accepted")
	}
}
