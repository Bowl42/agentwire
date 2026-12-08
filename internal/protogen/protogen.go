// Package protogen keeps the protobuf field numbers of the neutral form's member names
// (schema/agentwire.fields) and renders the .proto they define (schema/agentwire.proto), as
// spec/neutral.md §23 states: numbers are pinned once given, new names are appended, names the schemas
// drop stay numbered and are reserved, and no number ever changes.
package protogen

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Field is one numbered member name. A removed one is a name the schemas no longer define: its number
// stays its own, reserved.
type Field struct {
	Number  uint32
	Name    string
	Removed bool
}

// Numbering is the numbering file's fields, in the file's order: by number.
type Numbering []Field

// First is the first number a name gets; 1 is Object's other members, those without a number.
const First = 2

// Max is protobuf's highest field number.
const Max = 1<<29 - 1

// reservedByProtobuf is the range protobuf keeps for itself.
func reservedByProtobuf(n uint32) bool { return n >= 19000 && n <= 19999 }

var nameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Parse reads a numbering file: comment lines starting with #, and lines "<number> <name>" or
// "<number> <name> removed", numbers strictly increasing.
func Parse(b []byte) (Numbering, error) {
	var out Numbering
	names := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for line := 1; sc.Scan(); line++ {
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		f := strings.Fields(t)
		if len(f) < 2 || len(f) > 3 || len(f) == 3 && f[2] != "removed" {
			return nil, fmt.Errorf("line %d: want \"<number> <name> [removed]\"", line)
		}
		n, err := strconv.ParseUint(f[0], 10, 32)
		if err != nil || n < First || n > Max || reservedByProtobuf(uint32(n)) {
			return nil, fmt.Errorf("line %d: %q is not a usable field number", line, f[0])
		}
		if len(out) > 0 && uint32(n) <= out[len(out)-1].Number {
			return nil, fmt.Errorf("line %d: number %d does not follow %d", line, n, out[len(out)-1].Number)
		}
		if !nameRE.MatchString(f[1]) {
			return nil, fmt.Errorf("line %d: %q is not a member name the mapping numbers", line, f[1])
		}
		if names[f[1]] {
			return nil, fmt.Errorf("line %d: %s is numbered twice", line, f[1])
		}
		names[f[1]] = true
		out = append(out, Field{uint32(n), f[1], len(f) == 3})
	}
	return out, sc.Err()
}

const header = `# Protobuf field numbers of the neutral form's member names (spec/neutral.md §23).
# Kept by tools/protogen: run "go run ./tools/protogen" after changing the schemas. A number, once given,
# never changes and is never given to another name. New names are appended; a name the schemas drop stays,
# marked removed, and its number is reserved. Numbers 2-15, one byte on the wire, went to the names most
# frequent in the captured fixtures' logs when the file was begun.
`

// Format writes a numbering file.
func (n Numbering) Format() []byte {
	var b bytes.Buffer
	b.WriteString(header)
	for _, f := range n {
		fmt.Fprintf(&b, "%d %s", f.Number, f.Name)
		if f.Removed {
			b.WriteString(" removed")
		}
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// Others is Object's field for members without a number.
const Others = "other_members"

// Check reports what would make the .proto invalid: two fields of Object with one identifier or one
// default or set JSON name, counting other_members.
func Check(n Numbering) error {
	id := idents(n)
	const structural = "Object's field 1"
	// protoc compares identifiers, default JSON names and set JSON names, each among their own kind; case
	// is ignored, so that no two differ in case alone.
	spaces := []struct {
		what string
		key  func(Field) string
		seen map[string]string
	}{
		{"identifier", func(f Field) string { return id[f.Name] }, map[string]string{strings.ToLower(Others): structural}},
		{"default JSON name", func(f Field) string { return camel(id[f.Name]) }, map[string]string{strings.ToLower(camel(Others)): structural}},
		{"JSON name", func(f Field) string { return f.Name }, map[string]string{strings.ToLower(camel(Others)): structural}},
	}
	var errs []error
	for _, f := range n {
		for _, sp := range spaces {
			k := strings.ToLower(sp.key(f))
			if other, ok := sp.seen[k]; ok && other != f.Name {
				errs = append(errs, fmt.Errorf("%s and %s have one %s in the .proto, %q", other, f.Name, sp.what, k))
			}
			sp.seen[k] = f.Name
		}
	}
	return errors.Join(errs...)
}

// Names returns every member name the schema documents declare under properties, sorted.
func Names(docs ...[]byte) ([]string, error) {
	set := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if p, ok := x["properties"].(map[string]any); ok {
				for k := range p {
					set[k] = true
				}
			}
			for _, y := range x {
				walk(y)
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	for _, d := range docs {
		var v any
		if err := json.Unmarshal(d, &v); err != nil {
			return nil, err
		}
		walk(v)
	}
	out := make([]string, 0, len(set))
	for k := range set {
		if !nameRE.MatchString(k) {
			return nil, fmt.Errorf("the schemas declare %q, which the mapping cannot number", k)
		}
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

// Update numbers names: every field of n keeps its number; a field whose name is not among names is
// marked removed, and one that is, live again; names n lacks are appended in order, after n's last number.
func Update(n Numbering, names []string) Numbering {
	want := map[string]bool{}
	for _, name := range names {
		want[name] = true
	}
	out := make(Numbering, 0, len(n)+len(names))
	have := map[string]bool{}
	next := uint32(First)
	for _, f := range n {
		f.Removed = !want[f.Name]
		out = append(out, f)
		have[f.Name] = true
		next = f.Number + 1
	}
	for _, name := range names {
		if have[name] {
			continue
		}
		for reservedByProtobuf(next) {
			next++
		}
		out = append(out, Field{Number: next, Name: name})
		next++
	}
	return out
}

// Compatible reports a renumbering: a name of old missing from n, or numbered differently, or a number of
// old given to another name.
func Compatible(old, n Numbering) error {
	byName, byNumber := map[string]uint32{}, map[uint32]string{}
	for _, f := range n {
		byName[f.Name], byNumber[f.Number] = f.Number, f.Name
	}
	var errs []error
	for _, f := range old {
		switch num, ok := byName[f.Name]; {
		case !ok:
			errs = append(errs, fmt.Errorf("%s (%d) is gone: a removed name stays, marked removed", f.Name, f.Number))
		case num != f.Number:
			errs = append(errs, fmt.Errorf("%s was %d, is %d: numbers never change", f.Name, f.Number, num))
		}
		if name, ok := byNumber[f.Number]; ok && name != f.Name {
			errs = append(errs, fmt.Errorf("%d was %s, is %s: numbers are never reused", f.Number, f.Name, name))
		}
	}
	return errors.Join(errs...)
}

// Proto renders the .proto of the mapping.
func Proto(n Numbering) []byte {
	var b bytes.Buffer
	b.WriteString(`// Code generated by tools/protogen from schema/agentwire.fields. DO NOT EDIT.

// The protobuf wire encoding of agentwire's neutral form (spec/neutral.md §23). JSON stays the canonical
// form; this is a lossless encoding of the same values. A log is a stream of Object messages, each
// preceded by its length as a varint: the header, then the entries.
syntax = "proto3";

package agentwire.v1;

// A JSON object. A member whose name has a field number below is that field; any other member is in
// other_members, by name. Fields are written in field-number order, other members by name.
message Object {
  repeated Member other_members = 1;
`)
	var reserved []Field
	id := idents(n)
	for _, f := range n {
		if f.Removed {
			reserved = append(reserved, f)
			continue
		}
		fmt.Fprintf(&b, "  Value %s = %d [json_name = %q];\n", id[f.Name], f.Number, f.Name)
	}
	for _, f := range reserved {
		fmt.Fprintf(&b, "  reserved %d; // %s\n", f.Number, f.Name)
	}
	b.WriteString(`}

// A member of an object whose name has no field number.
message Member {
  string name = 1;
  Value value = 2;
}

// A JSON value: exactly one of these is set.
message Value {
  oneof kind {
    string string = 1;
    // An integer whose JSON text is the decimal form of an int64.
    sint64 integer = 2;
    // Any other number, as its JSON text.
    string number = 3;
    bool boolean = 4;
    NullValue null = 5;
    Object object = 6;
    Array array = 7;
  }
}

enum NullValue {
  NULL_VALUE = 0;
}

message Array {
  repeated Value values = 1;
}
`)
	return b.Bytes()
}

// idents names each field in the .proto: its member name, except where names' default JSON names collide
// (toolCall and tool_call), or one collides with other_members. Of colliding names the one numbered first
// keeps its name and every later one is prefixed with x_, so an identifier, which code other languages
// generate depends on, never changes once given (§23.4). The JSON name of every field is set to its
// member name.
func idents(n Numbering) map[string]string {
	first := map[string]uint32{}
	for _, f := range n {
		c := strings.ToLower(camel(f.Name))
		if at, ok := first[c]; !ok || f.Number < at {
			first[c] = f.Number
		}
	}
	others := strings.ToLower(camel(Others))
	out := map[string]string{}
	for _, f := range n {
		c := strings.ToLower(camel(f.Name))
		out[f.Name] = f.Name
		if c == others || first[c] != f.Number {
			out[f.Name] = "x_" + f.Name
		}
	}
	return out
}

// camel is protobuf's default JSON name of a field: underscores dropped, the letter after each one upper
// case.
func camel(s string) string {
	var b strings.Builder
	up := false
	for _, r := range s {
		if r == '_' {
			up = true
			continue
		}
		if up && r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		up = false
		b.WriteRune(r)
	}
	return b.String()
}

// Version is a numbering file as a commit holds it.
type Version struct {
	Commit    string
	Numbering Numbering
}

// History returns every version of the numbering file at path, relative to the repository's root, that
// git's history holds, newest first: none outside a git work tree.
func History(path string) ([]Version, error) {
	if out, err := exec.Command("git", "rev-parse", "--is-inside-work-tree").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		return nil, nil
	}
	out, err := exec.Command("git", "log", "--format=%H", "--", ":/"+path).Output()
	if err != nil {
		return nil, fmt.Errorf("git log %s: %w", path, err)
	}
	var vs []Version
	for _, c := range strings.Fields(string(out)) {
		b, err := exec.Command("git", "show", c+":"+path).Output()
		if err != nil {
			continue // the commit deleted it
		}
		n, err := Parse(b)
		if err != nil {
			return nil, fmt.Errorf("%s at %s: %w", path, c, err)
		}
		vs = append(vs, Version{c, n})
	}
	return vs, nil
}
