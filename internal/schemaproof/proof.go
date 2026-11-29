// Package schemaproof proves that one JSON Schema accepts nothing another rejects, for the schemas
// agentwire generates: a reader that validated a value against the first need not validate it against
// the second. It is sound and incomplete: Sub answers true only with a proof, false whenever it cannot
// find one.
//
// A schema is read as the conjunction of its keywords, its $ref and its allOf members. Dropping a
// constraint from the narrower schema only widens it, so the prover may ignore any keyword there; every
// assertion of the wider schema must be implied, and one it does not know fails the proof. format and
// contentEncoding are annotations, as the validator agentwire uses treats them (draft 2020-12 without
// format or content assertion).
package schemaproof

import (
	"fmt"
	"reflect"
	"strings"
)

// Docs are schema documents by the name $refs use for them ("agentwire.schema.json").
type Docs map[string]any

// Ref is a schema in a document: its file and a JSON pointer ("/$defs/Content").
type Ref struct{ File, Pointer string }

// Prover proves inclusions between schemas of Docs.
type Prover struct {
	docs      Docs
	open      map[string]int  // proofs in progress, with the instance depth each began at
	expanding map[string]bool // $refs being flattened
}

// New returns a Prover over docs.
func New(docs Docs) *Prover {
	return &Prover{docs: docs, open: map[string]int{}, expanding: map[string]bool{}}
}

// Sub reports whether every value valid against c is valid against o.
func (p *Prover) Sub(c, o Ref) bool {
	cn, err := p.at(c)
	if err != nil {
		return false
	}
	on, err := p.at(o)
	if err != nil {
		return false
	}
	return p.sub(p.conjuncts(cn), on, 0)
}

// Member reports whether, in every object valid against c that has member name, the member is valid
// against o.
func (p *Prover) Member(c Ref, name string, o Ref) bool {
	cn, err := p.at(c)
	if err != nil {
		return false
	}
	on, err := p.at(o)
	if err != nil {
		return false
	}
	for _, alt := range p.alternatives(p.conjuncts(cn)) {
		if !p.member(alt, name, on, 0) {
			return false
		}
	}
	return true
}

// node is a schema and the document its $refs resolve in.
type node struct {
	file string
	s    any
}

func (p *Prover) at(r Ref) (node, error) {
	var s any = p.docs[r.File]
	if s == nil {
		return node{}, fmt.Errorf("schemaproof: no document %s", r.File)
	}
	for _, t := range strings.Split(strings.TrimPrefix(r.Pointer, "/"), "/") {
		if t == "" {
			continue
		}
		t = strings.ReplaceAll(strings.ReplaceAll(t, "~1", "/"), "~0", "~")
		m, ok := s.(map[string]any)
		if !ok {
			return node{}, fmt.Errorf("schemaproof: %s#%s: not found", r.File, r.Pointer)
		}
		if s, ok = m[t]; !ok {
			return node{}, fmt.Errorf("schemaproof: %s#%s: not found", r.File, r.Pointer)
		}
	}
	return node{r.File, s}, nil
}

func (p *Prover) resolve(from node, ref string) (node, bool) {
	file, ptr, _ := strings.Cut(ref, "#")
	if file == "" {
		file = from.file
	}
	n, err := p.at(Ref{file, ptr})
	return n, err == nil
}

// annotation reports keywords that assert nothing.
func annotation(k string) bool {
	switch k {
	case "description", "title", "examples", "$comment", "default", "format", "contentEncoding",
		"contentMediaType", "deprecated", "readOnly", "writeOnly", "$schema", "$id", "$defs":
		return true
	}
	return strings.HasPrefix(k, "x-")
}

// conj is one schema object stripped of $ref and allOf, which conjuncts lifts out; unsat marks false.
type conj struct {
	file  string
	m     map[string]any
	unsat bool
	id    string // the schema object it came from, for recognising a question already being asked
}

// conjuncts flattens a schema into the conjunction it denotes.
func (p *Prover) conjuncts(n node) []conj {
	switch s := n.s.(type) {
	case bool:
		if s {
			return nil
		}
		return []conj{{unsat: true}}
	case map[string]any:
		var out []conj
		rest := map[string]any{}
		for k, v := range s {
			switch {
			case k == "$ref":
				t, ok := p.resolve(n, v.(string))
				if !ok || p.expanding[v.(string)+"@"+n.file] {
					// Unresolved, or a cycle that descends into no member: unknown, which fails a proof
					// on the wider side and widens the narrower.
					return []conj{{m: map[string]any{"$unknown": v}}}
				}
				p.expanding[v.(string)+"@"+n.file] = true
				out = append(out, p.conjuncts(t)...)
				delete(p.expanding, v.(string)+"@"+n.file)
			case k == "allOf":
				for _, x := range v.([]any) {
					out = append(out, p.conjuncts(node{n.file, x})...)
				}
			case !annotation(k):
				rest[k] = v
			}
		}
		if len(rest) > 0 {
			out = append(out, conj{file: n.file, m: rest, id: fmt.Sprintf("%p", s)})
		}
		return out
	}
	return []conj{{m: map[string]any{"$malformed": n.s}}}
}

const maxAlternatives = 256

// alternatives rewrites a conjunction holding anyOf or oneOf into a disjunction of conjunctions without
// them (oneOf read as anyOf: wider, so sound on the narrower side). Unsatisfiable alternatives are left
// out; an empty one admits every value.
func (p *Prover) alternatives(cs []conj) [][]conj {
	alts := [][]conj{nil}
	for _, c := range cs {
		if c.unsat {
			return nil
		}
		var branches []any
		for _, k := range []string{"anyOf", "oneOf"} {
			if b, ok := c.m[k].([]any); ok {
				if branches != nil { // both: take one, dropping the other widens
					continue
				}
				branches = b
			}
		}
		if branches == nil {
			for i := range alts {
				alts[i] = append(append([]conj(nil), alts[i]...), c)
			}
			continue
		}
		base := conj{file: c.file, m: map[string]any{}, id: c.id + "-"}
		for k, v := range c.m {
			if k != "anyOf" && k != "oneOf" {
				base.m[k] = v
			}
		}
		var next [][]conj
		for _, a := range alts {
			for _, b := range branches {
				x := append(append([]conj(nil), a...), base)
				next = append(next, x)
				next[len(next)-1] = append(next[len(next)-1], p.conjuncts(node{c.file, b})...)
			}
		}
		alts = nil
		for _, a := range next {
			alts = append(alts, p.alternatives(a)...) // branches may hold further disjunctions
			if len(alts) > maxAlternatives {
				return [][]conj{{{m: map[string]any{"$toowide": true}}}}
			}
		}
	}
	var out [][]conj
	for _, a := range alts {
		if !unsatisfiable(a) {
			out = append(out, a)
		}
	}
	return out
}

// unsatisfiable reports conjunctions no value meets: one holding false, admitting no type, or requiring a
// member it forbids.
func unsatisfiable(a []conj) bool {
	for _, c := range a {
		if c.unsat {
			return true
		}
	}
	if len(typesOf(a)) == 0 {
		return true
	}
	if !typesOf(a)["object"] {
		return false
	}
	for _, c := range a {
		for _, r := range list(c.m["required"]) {
			if name := r.(string); forbids(a, name) || some(a, func(d conj) bool {
				props, _ := d.m["properties"].(map[string]any)
				return props[name] == false
			}) {
				return len(typesOf(a)) == 1 // only objects: required applies
			}
		}
	}
	return false
}

// sub reports whether the conjunction cs implies schema o, for an instance depth levels below the root.
func (p *Prover) sub(cs []conj, o node, depth int) bool {
	key := fmt.Sprintf("%p|%v", o.s, ids(cs))
	if at, ok := p.open[key]; ok {
		// The same question for a proper part of the instance: by induction on the instance's depth it may
		// be assumed. At the same depth it would be circular.
		return depth > at
	}
	p.open[key] = depth
	defer delete(p.open, key)
	for _, alt := range p.alternatives(cs) {
		for _, oc := range p.conjuncts(o) {
			if oc.unsat || !p.implies(alt, oc, depth) {
				return false
			}
		}
	}
	return true
}

func ids(cs []conj) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.id
		if c.id == "" {
			out[i] = fmt.Sprintf("%v", c.m) // made up here: its content is its identity
		}
	}
	return out
}

// implies reports whether a conjunction without disjunctions implies one schema object.
func (p *Prover) implies(a []conj, o conj, depth int) bool {
	types := typesOf(a)
	only := func(t string) bool { // a admits no value of type t
		for x := range typeSet(t) {
			if types[x] {
				return false
			}
		}
		return true
	}
	for k, v := range o.m {
		var ok bool
		switch k {
		case "type":
			ok = subset(types, typeSet(v))
		case "const":
			ok = some(a, func(c conj) bool { x, has := c.m["const"]; return has && reflect.DeepEqual(x, v) })
		case "enum":
			ok = some(a, func(c conj) bool {
				if x, has := c.m["const"]; has {
					return contains(v.([]any), x)
				}
				e, has := c.m["enum"].([]any)
				return has && all(e, func(x any) bool { return contains(v.([]any), x) })
			})
		case "maxLength", "maxItems", "maximum", "maxProperties":
			ok = only(typeOfBound[k]) || some(a, func(c conj) bool { x, has := num(c.m[k]); return has && x <= mustNum(v) })
		case "minLength", "minItems", "minimum", "minProperties":
			ok = only(typeOfBound[k]) || some(a, func(c conj) bool { x, has := num(c.m[k]); return has && x >= mustNum(v) })
		case "pattern":
			ok = only("string") || some(a, func(c conj) bool { return c.m["pattern"] == v })
		case "required":
			ok = only("object") || all(v.([]any), func(r any) bool { return requires(a, r.(string)) })
		case "properties":
			ok = true
			for name, s := range v.(map[string]any) {
				if !p.member(a, name, node{o.file, s}, depth) {
					ok = false
					break
				}
			}
		case "additionalProperties":
			ok = v == true || only("object") || p.othersWithin(a, o.m["properties"], node{o.file, v}, depth)
		case "items":
			ok = only("array") || p.sub(p.itemsOf(a), node{o.file, v}, depth+1)
		case "anyOf":
			ok = someBranch(v, func(b any) bool { return p.sub(a, node{o.file, b}, depth) })
		case "oneOf":
			branches := v.([]any)
			for i, b := range branches {
				if !p.sub(a, node{o.file, b}, depth) {
					continue
				}
				ok = true
				for j, other := range branches {
					if j != i && !p.excludes(a, node{o.file, other}) {
						ok = false
						break
					}
				}
				if ok {
					break
				}
			}
		case "if":
			ok = p.conditional(a, o, depth)
		case "then", "else":
			ok = true // with if
		default:
			ok = false // an assertion the prover does not know
		}
		if !ok {
			return false
		}
	}
	return true
}

var typeOfBound = map[string]string{"maxLength": "string", "minLength": "string", "maxItems": "array",
	"minItems": "array", "maximum": "number", "minimum": "number", "maxProperties": "object", "minProperties": "object"}

// conditional proves if/then/else: either both outcomes hold, or a decides the condition.
func (p *Prover) conditional(a []conj, o conj, depth int) bool {
	holds := func(k string) bool {
		s, has := o.m[k]
		return !has || p.sub(a, node{o.file, s}, depth)
	}
	cond := node{o.file, o.m["if"]}
	switch {
	case holds("then") && holds("else"):
		return true
	case p.excludes(a, cond):
		return holds("else")
	case p.sub(a, cond, depth):
		return holds("then")
	}
	return false
}

// member reports whether, in an object valid against a with member name, the member is valid against o.
func (p *Prover) member(a []conj, name string, o node, depth int) bool {
	if !typesOf(a)["object"] {
		return true
	}
	var of []conj
	for _, c := range a {
		props, _ := c.m["properties"].(map[string]any)
		if s, has := props[name]; has {
			of = append(of, p.conjuncts(node{c.file, s})...)
			continue
		}
		if _, pat := c.m["patternProperties"]; pat {
			continue
		}
		switch ap := c.m["additionalProperties"].(type) {
		case bool:
			if !ap {
				return true // the member cannot be there
			}
		case map[string]any:
			of = append(of, p.conjuncts(node{c.file, ap})...)
		}
	}
	return p.sub(of, o, depth+1)
}

// excludes reports whether no value is valid against both a and o.
func (p *Prover) excludes(a []conj, o node) bool {
	for _, alt := range p.alternatives(p.conjuncts(o)) {
		if !p.disjoint(a, alt) {
			return false
		}
	}
	return true
}

// disjoint reports whether two conjunctions without disjunctions admit no common value: their types
// differ, their constants differ, or, among objects, one requires a member the other forbids or both
// require a member with different constant values.
func (p *Prover) disjoint(a, b []conj) bool {
	ta, tb := typesOf(a), typesOf(b)
	common := false
	for t := range ta {
		if tb[t] {
			common = true
		}
	}
	if !common {
		return true
	}
	if x, ok := constOf(a); ok {
		if y, ok := constOf(b); ok && !reflect.DeepEqual(x, y) {
			return true
		}
	}
	if len(ta) == 1 && ta["object"] || len(tb) == 1 && tb["object"] {
		for _, pair := range [][2][]conj{{a, b}, {b, a}} {
			x, y := pair[0], pair[1]
			for _, c := range y {
				for _, r := range list(c.m["required"]) {
					name := r.(string)
					if forbids(x, name) {
						return true
					}
					if requires(x, name) {
						cx, okx := constOf(p.memberConj(x, name))
						cy, oky := constOf(p.memberConj(y, name))
						if okx && oky && !reflect.DeepEqual(cx, cy) {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func (p *Prover) memberConj(a []conj, name string) []conj {
	var out []conj
	for _, c := range a {
		props, _ := c.m["properties"].(map[string]any)
		if s, has := props[name]; has {
			out = append(out, p.conjuncts(node{c.file, s})...)
		}
	}
	return out
}

// Types are sets of atoms: JSON's types, with numbers split into integers and the rest, so that number
// and integer compare exactly.
var allTypes = []string{"null", "boolean", "object", "array", "string", "integer", "fraction"}

// typesOf is the set of type atoms a conjunction admits.
func typesOf(a []conj) map[string]bool {
	out := map[string]bool{}
	for _, t := range allTypes {
		out[t] = true
	}
	for _, c := range a {
		var set map[string]bool
		if t, has := c.m["type"]; has {
			set = typeSet(t)
		} else if x, has := c.m["const"]; has {
			set = map[string]bool{jsonType(x): true}
		} else {
			continue
		}
		for t := range out {
			if !set[t] {
				delete(out, t)
			}
		}
	}
	return out
}

func typeSet(v any) map[string]bool {
	out := map[string]bool{}
	add := func(t string) {
		if t == "number" {
			out["integer"], out["fraction"] = true, true
			return
		}
		out[t] = true
	}
	switch t := v.(type) {
	case string:
		add(t)
	case []any:
		for _, x := range t {
			add(x.(string))
		}
	}
	return out
}

func jsonType(x any) string {
	switch x := x.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		if x == float64(int64(x)) {
			return "integer"
		}
	}
	return "fraction"
}

func subset(a, b map[string]bool) bool {
	for t := range a {
		if !b[t] {
			return false
		}
	}
	return true
}

func constOf(a []conj) (any, bool) {
	for _, c := range a {
		if x, has := c.m["const"]; has {
			return x, true
		}
	}
	return nil, false
}

func requires(a []conj, name string) bool {
	return some(a, func(c conj) bool { return contains(list(c.m["required"]), name) })
}

func forbids(a []conj, name string) bool {
	return some(a, func(c conj) bool {
		props, _ := c.m["properties"].(map[string]any)
		_, declared := props[name]
		_, pat := c.m["patternProperties"]
		return !declared && !pat && c.m["additionalProperties"] == false
	})
}

// othersWithin reports whether, in an object valid against a, every member not named in props is valid
// against s: some conjunct of a constrains every member it does not name by its additionalProperties,
// which s admits (or which is false), and each member it names but props does not is valid against s.
func (p *Prover) othersWithin(a []conj, props any, s node, depth int) bool {
	named, _ := props.(map[string]any)
	for _, c := range a {
		if c.m["patternProperties"] != nil {
			continue
		}
		var rest bool
		switch ap := c.m["additionalProperties"].(type) {
		case bool:
			rest = !ap
		case map[string]any:
			rest = p.sub(p.conjuncts(node{c.file, ap}), s, depth+1)
		}
		if !rest {
			continue
		}
		own, _ := c.m["properties"].(map[string]any)
		ok := true
		for name := range own {
			if _, in := named[name]; !in && !p.member(a, name, s, depth) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func (p *Prover) itemsOf(a []conj) []conj {
	var out []conj
	for _, c := range a {
		if s, has := c.m["items"]; has {
			out = append(out, p.conjuncts(node{c.file, s})...)
		}
	}
	return out
}

func some(a []conj, f func(conj) bool) bool {
	for _, c := range a {
		if f(c) {
			return true
		}
	}
	return false
}

func all(xs []any, f func(any) bool) bool {
	for _, x := range xs {
		if !f(x) {
			return false
		}
	}
	return true
}

func someBranch(v any, f func(any) bool) bool {
	for _, b := range v.([]any) {
		if f(b) {
			return true
		}
	}
	return false
}

func contains(xs []any, x any) bool {
	for _, y := range xs {
		if reflect.DeepEqual(x, y) {
			return true
		}
	}
	return false
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func num(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func mustNum(v any) float64 {
	f, _ := v.(float64)
	return f
}
