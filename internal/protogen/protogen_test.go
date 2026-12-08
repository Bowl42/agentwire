package protogen

import (
	"bytes"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/schema"
)

func TestParseRefuses(t *testing.T) {
	for name, file := range map[string]string{
		"a number twice":          "2 a\n2 b\n",
		"a name twice":            "2 a\n3 a\n",
		"numbers out of order":    "3 a\n2 b\n",
		"field 1":                 "1 a\n",
		"protobuf's range":        "19000 a\n",
		"over protobuf's maximum": "536870912 a\n",
		"a name it cannot number": "2 a-b\n",
		"a third word":            "2 a gone\n",
		"no name":                 "2\n",
	} {
		if _, err := Parse([]byte(file)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	n, err := Parse([]byte("# c\n\n2 a\n5 b removed\n"))
	if err != nil || !reflect.DeepEqual(n, Numbering{{2, "a", false}, {5, "b", true}}) {
		t.Fatalf("%v, %v", n, err)
	}
	if again, err := Parse(n.Format()); err != nil || !reflect.DeepEqual(again, n) {
		t.Fatalf("Format does not read back: %v, %v", again, err)
	}
}

// TestUpdateNeverRenumbers checks what a schema change does to the numbering: kept names keep their
// numbers, dropped ones stay as removed, a returning one is live again under its number, and new ones
// follow the last number, past protobuf's own range.
func TestUpdateNeverRenumbers(t *testing.T) {
	old := Numbering{{2, "b", false}, {3, "a", false}, {18999, "c", true}}
	got := Update(old, []string{"a", "c", "d", "e"})
	want := Numbering{{2, "b", true}, {3, "a", false}, {18999, "c", false}, {20000, "d", false}, {20001, "e", false}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
	if err := Compatible(old, got); err != nil {
		t.Fatal(err)
	}
}

func TestCompatibleFindsRenumbering(t *testing.T) {
	old := Numbering{{2, "a", false}, {3, "b", false}}
	for name, n := range map[string]Numbering{
		"a name renumbered": {{2, "a", false}, {4, "b", false}},
		"two names swapped": {{2, "b", false}, {3, "a", false}},
		"a name dropped":    {{2, "a", false}},
		"a number reused":   {{2, "a", false}, {3, "c", false}, {4, "b", false}},
	} {
		if Compatible(old, n) == nil {
			t.Errorf("%s: compatible", name)
		}
	}
}

func TestCheckFindsCollisions(t *testing.T) {
	// A member named other_members is prefixed and keeps its own JSON name; one named otherMembers would
	// share Object's field 1's JSON name, whatever its identifier.
	if err := Check(Update(nil, []string{"other_members"})); err != nil {
		t.Errorf("other_members: %v", err)
	}
	for _, names := range [][]string{{"otherMembers"}, {"a", "A"}, {"x_a_b", "a_b", "aB"}} {
		if Check(Update(nil, names)) == nil {
			t.Errorf("%v: no collision found", names)
		}
	}
	if err := Check(Update(nil, []string{"toolCall", "tool_call", "mimeType", "mime_type"})); err != nil {
		t.Errorf("names told apart by x_: %v", err)
	}
}

// TestCommittedNumberingIsCurrent checks schema/agentwire.fields numbers every name the schemas declare,
// marks the others removed, and the .proto is the one it renders: a schema change without running
// tools/protogen fails here.
func TestCommittedNumberingIsCurrent(t *testing.T) {
	n, err := Parse(schema.Fields)
	if err != nil {
		t.Fatal(err)
	}
	names, err := Names(schema.Agentwire, schema.Modelwire)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(Update(n, names), n) {
		t.Error("schema/agentwire.fields is behind the schemas: run go run ./tools/protogen")
	}
	if err := Check(n); err != nil {
		t.Error(err)
	}
	if !bytes.Equal(Proto(n), schema.Proto) {
		t.Error("schema/agentwire.proto is not what schema/agentwire.fields renders: run go run ./tools/protogen")
	}
	if !strings.Contains(string(schema.Proto), "Value seq = 5 [json_name = \"seq\"];") {
		t.Error("seq is no longer field 5")
	}
}

// TestNumbersNeverChanged checks the committed numbering against every version of it git holds: a
// renumbering fails here even after it is committed.
func TestNumbersNeverChanged(t *testing.T) {
	n, err := Parse(schema.Fields)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := History("schema/agentwire.fields")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) == 0 {
		t.Skip("no git history of the numbering here")
	}
	for _, v := range vs {
		if err := Compatible(v.Numbering, n); err != nil {
			t.Errorf("against %s: %v", v.Commit, err)
		}
	}
}

// TestIdentifiersNeverChange: a name's .proto identifier is part of the code other languages generate,
// so a name added later whose JSON name collides with an earlier one's takes the prefix, and the earlier
// identifier stays (§23.4).
func TestIdentifiersNeverChange(t *testing.T) {
	old := Update(nil, []string{"expires_at"})
	n := Update(old, []string{"expires_at", "expiresAt"})
	if id := idents(n); id["expires_at"] != "expires_at" || id["expiresAt"] != "x_expiresAt" {
		t.Fatalf("identifiers %v: the earlier name must keep its own", id)
	}
	if err := Check(n); err != nil {
		t.Fatal(err)
	}
	cur, err := Parse(schema.Fields)
	if err != nil {
		t.Fatal(err)
	}
	now := idents(cur)
	vs, err := History("schema/agentwire.fields")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) == 0 {
		t.Skip("no git history of the numbering here")
	}
	for _, v := range vs {
		for name, id := range idents(v.Numbering) {
			if now[name] != id {
				t.Errorf("%s was %s at %s, is %s", name, id, v.Commit[:7], now[name])
			}
		}
	}
}

// TestProtoIdentifiersAsCommitted holds the .proto itself to every version of it git has: each field
// number keeps the identifier it was committed with.
func TestProtoIdentifiersAsCommitted(t *testing.T) {
	out, err := exec.Command("git", "log", "--format=%H", "--", ":/schema/agentwire.proto").Output()
	if err != nil || len(out) == 0 {
		t.Skip("no git history of the .proto here")
	}
	field := regexp.MustCompile(`(?m)^  Value (\w+) = (\d+) `)
	now := map[string]string{}
	for _, m := range field.FindAllStringSubmatch(string(schema.Proto), -1) {
		now[m[2]] = m[1]
	}
	for _, c := range strings.Fields(string(out)) {
		b, err := exec.Command("git", "show", c+":schema/agentwire.proto").Output()
		if err != nil {
			continue
		}
		for _, m := range field.FindAllStringSubmatch(string(b), -1) {
			if id, ok := now[m[2]]; ok && id != m[1] {
				t.Errorf("field %s was %s at %s, is %s", m[2], m[1], c[:7], id)
			}
		}
	}
}
