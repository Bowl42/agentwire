package schemaproof

import (
	"encoding/json"
	"testing"

	"github.com/Bowl42/agentwire/schema"
)

func toy(t *testing.T, defs string) *Prover {
	t.Helper()
	var d any
	if err := json.Unmarshal([]byte(`{"$defs":`+defs+`}`), &d); err != nil {
		t.Fatal(err)
	}
	return New(Docs{"t.json": d})
}

func def(name string) Ref { return Ref{"t.json", "/$defs/" + name} }

// TestProves checks inclusions that hold are proven and, above all, that ones that fail are not.
func TestProves(t *testing.T) {
	p := toy(t, `{
		"short": {"type": "string", "maxLength": 3},
		"str": {"type": "string"},
		"num": {"type": "number"},
		"int": {"type": "integer"},
		"closed": {"type": "object", "properties": {"a": {"$ref": "#/$defs/short"}}, "required": ["a"], "additionalProperties": false},
		"open": {"type": "object", "properties": {"a": {"$ref": "#/$defs/str"}}, "required": ["a"]},
		"openShort": {"type": "object", "properties": {"a": {"$ref": "#/$defs/short"}}, "required": ["a"]},
		"aOrB": {"oneOf": [{"type": "object", "required": ["a"]}, {"type": "object", "required": ["b"]}]},
		"aOnly": {"type": "object", "properties": {"a": {"const": 1}}, "required": ["a"], "additionalProperties": false},
		"aAndMaybeB": {"type": "object", "properties": {"a": {"const": 1}, "b": {}}, "required": ["a"]},
		"kinds": {"oneOf": [
			{"type": "object", "properties": {"k": {"const": "x"}, "v": {"type": "string"}}, "required": ["k"]},
			{"type": "object", "properties": {"k": {"const": "y"}, "v": {"type": "number"}}, "required": ["k"]}]},
		"kindX": {"type": "object", "properties": {"k": {"const": "x"}, "v": {"type": "string"}}, "required": ["k"], "additionalProperties": false},
		"kindXNum": {"type": "object", "properties": {"k": {"const": "x"}, "v": {"type": "number"}}, "required": ["k"], "additionalProperties": false},
		"list": {"type": "object", "properties": {"next": {"$ref": "#/$defs/list"}, "v": {"type": "string"}}},
		"closedList": {"type": "object", "properties": {"next": {"$ref": "#/$defs/closedList"}, "v": {"$ref": "#/$defs/short"}}, "additionalProperties": false},
		"loop": {"allOf": [{"$ref": "#/$defs/loop"}]},
		"selfAny": {"anyOf": [{"$ref": "#/$defs/selfAny"}]},
		"cond": {"type": "object", "if": {"properties": {"k": {"const": "x"}}, "required": ["k"]}, "then": {"required": ["v"]}},
		"kY": {"type": "object", "properties": {"k": {"const": "y"}}, "required": ["k"]},
		"kXNoV": {"type": "object", "properties": {"k": {"const": "x"}}, "required": ["k"], "additionalProperties": false},
		"kXV": {"type": "object", "properties": {"k": {"const": "x"}, "v": {}}, "required": ["k", "v"]},
		"not": {"not": {"type": "string"}},
		"strs": {"type": "array", "items": {"$ref": "#/$defs/str"}},
		"shorts": {"type": "array", "items": {"$ref": "#/$defs/short"}},
		"anyStr": {"anyOf": [{"$ref": "#/$defs/short"}, {"type": "null"}]},
		"strOrNull": {"anyOf": [{"type": "string"}, {"type": "null"}]},
		"noObject": {"type": "object", "required": ["a"], "properties": {"a": false}},
		"noObjectUntyped": {"required": ["a"], "properties": {"a": false}}
	}`)
	cases := []struct {
		c, o string
		want bool
	}{
		{"short", "str", true}, {"str", "short", false},
		{"int", "num", true}, {"num", "int", false},
		{"closed", "open", true}, {"open", "closed", false}, {"openShort", "closed", false},
		{"aOnly", "aOrB", true}, {"aAndMaybeB", "aOrB", false},
		{"kindX", "kinds", true}, {"kindXNum", "kinds", false},
		{"closedList", "list", true}, {"list", "closedList", false},
		{"loop", "str", false}, {"str", "loop", false}, {"str", "selfAny", false},
		{"kY", "cond", true}, {"kXV", "cond", true}, {"kXNoV", "cond", false},
		{"str", "not", false},
		{"shorts", "strs", true}, {"strs", "shorts", false},
		{"anyStr", "strOrNull", true}, {"strOrNull", "anyStr", false},
		{"noObject", "str", true}, {"noObjectUntyped", "str", false},
	}
	for _, c := range cases {
		if got := p.Sub(def(c.c), def(c.o)); got != c.want {
			t.Errorf("Sub(%s, %s) = %v, want %v", c.c, c.o, got, c.want)
		}
	}
	if !p.Member(def("closed"), "a", def("short")) || p.Member(def("open"), "a", def("short")) {
		t.Error("Member: the member's schema is not followed")
	}
	if !p.Member(def("aOnly"), "b", def("int")) {
		t.Error("Member: a member a closed object cannot have is unconstrained")
	}
}

// TestFormatIsAnnotation checks what the prover assumes of the validator: format asserts nothing.
func TestFormatIsAnnotation(t *testing.T) {
	if !schema.ValidValue("Time", "not a time") {
		t.Fatal("the validator asserts format; the prover must treat it as an assertion")
	}
}
