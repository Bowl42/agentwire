package fold

import (
	"strings"
	"testing"
)

// TestOwnNamesHoldNoSlash keeps the space spec/neutral.md §3.6 reserves for extensions free: no update
// type or feature agentwire defines contains "/", so no extension's owner/name can collide with one.
func TestOwnNamesHoldNoSlash(t *testing.T) {
	for name := range updateDefs() {
		if strings.Contains(name, "/") {
			t.Errorf("update type %q contains /", name)
		}
	}
	for name := range knownFeatures {
		if strings.Contains(name, "/") {
			t.Errorf("feature %q contains /", name)
		}
	}
}

func TestExtensionNames(t *testing.T) {
	for name, want := range map[string]bool{
		"acme/audit_mark": true, "example.org/review-note": true, "a/b": true, "x1/y.z-w_v": true,
		"future_update": false, "Acme/mark": false, "acme/Mark": false, "acme/": false, "/mark": false,
		"acme/mark/sub": false, "acme mark/x": false, "": false,
	} {
		if got := extensionName(name); got != want {
			t.Errorf("extensionName(%q) = %v, want %v", name, got, want)
		}
	}
}
