package schema

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The validator this package replaced is kept here as the oracle: the compiled validator must agree with
// it on every value and definition the tests reach.

type oracle struct{ c *jsonschema.Compiler }

func newOracle(t testing.TB) *oracle {
	c := jsonschema.NewCompiler()
	for name, b := range map[string][]byte{openFile: Agentwire, closedFile: Closed, "modelwire-neutral.schema.json": Modelwire} {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.AddResource(Base+name, doc); err != nil {
			t.Fatal(err)
		}
	}
	return &oracle{c}
}

func (o *oracle) valid(t testing.TB, k defKey, v any) bool {
	s, err := o.c.Compile(Base + k.file + "#/$defs/" + k.path)
	if err != nil {
		t.Fatal(err)
	}
	return s.Validate(v) == nil
}

// allDefs is every definition of the three schemas, sorted.
func allDefs(t testing.TB) []defKey {
	once.Do(setup)
	if initErr != nil {
		t.Fatal(initErr)
	}
	var out []defKey
	for k := range defs {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].file+out[i].path < out[j].file+out[j].path })
	return out
}

func mine(t testing.TB, k defKey, v any) bool {
	d, err := def(k.file, k.path)
	if err != nil {
		t.Fatal(err)
	}
	return d.Valid(v)
}

// corpus is every distinct JSON value of the conformance suite, nested ones included.
func corpus(t testing.TB) []any {
	seen := map[string]bool{}
	var out []any
	var add func(v any)
	add = func(v any) {
		c, err := jcs.Value(v)
		if err != nil || seen[string(c)] {
			return
		}
		seen[string(c)] = true
		out = append(out, v)
		switch x := v.(type) {
		case map[string]any:
			for _, y := range x {
				add(y)
			}
		case []any:
			for _, y := range x {
				add(y)
			}
		}
	}
	err := filepath.WalkDir(filepath.Join("..", "conformance"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".json") || strings.HasSuffix(p, ".jsonl")) {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, raw := range append(bytes.Split(b, []byte("\n")), b) {
			if v, _, err := jcs.Read(raw, 0, 0); err == nil {
				add(v)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// natural are the definitions a value is meant for, by its members.
func natural(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	var out []string
	if s, ok := m["sessionUpdate"].(string); ok {
		out = append(out, "Update", "Update_"+s)
	}
	if _, ok := m["update"]; ok {
		out = append(out, "Entry")
	}
	if _, ok := m["agentwire"]; ok {
		out = append(out, "Header")
	}
	if _, ok := m["kind"]; ok {
		out = append(out, "Content", "ToolCallContent")
	}
	if _, ok := m["type"]; ok {
		out = append(out, "Detail", "ToolCallContent", "Part")
	}
	if _, ok := m["entities"]; ok {
		out = append(out, "State_", "CheckpointState")
	}
	if _, ok := m["messages"]; ok {
		out = append(out, "Projection")
	}
	return out
}

// pool holds, by member name, values the suite gives that member, for grafting.
type pool struct {
	keys   []string
	values map[string][]any
}

func newPool(values []any) *pool {
	p := &pool{values: map[string][]any{}}
	for _, v := range values {
		if m, ok := v.(map[string]any); ok {
			for k, y := range m {
				if len(p.values[k]) < 50 {
					p.values[k] = append(p.values[k], y)
				}
			}
		}
	}
	for k := range p.values {
		p.keys = append(p.keys, k)
	}
	sort.Strings(p.keys)
	return p
}

// mutate returns v with one change at a random place: a member dropped, added with an edge value or
// grafted with a value the suite gives a member of that name elsewhere, a value replaced, a string
// lengthened, an array grown or emptied.
func mutate(r *rand.Rand, p *pool, v any) any {
	edges := []any{nil, true, false, json.Number("0"), json.Number("-1"), json.Number("1.5"), json.Number("1.0"),
		json.Number("1e2"), json.Number("-0"), json.Number("1e400"), json.Number("123456789012345678901234567890"),
		"", "x", strings.Repeat("é", 256), strings.Repeat("a", 1280), "n:id", "d:" + strings.Repeat("a", 32),
		"\x01", "18446744073709551615", "0", map[string]any{}, []any{}, map[string]any{"unknown": json.Number("1")}}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x)+1)
		var keys []string
		for k, y := range x {
			out[k] = y
			keys = append(keys, k)
		}
		sort.Strings(keys)
		switch op := r.IntN(5); {
		case op == 4:
			k := p.keys[r.IntN(len(p.keys))]
			out[k] = p.values[k][r.IntN(len(p.values[k]))]
		case op == 0 && len(keys) > 0:
			delete(out, keys[r.IntN(len(keys))])
		case op == 1:
			out[[]string{"unknownField", "extra", "type", "kind", "status", "id"}[r.IntN(6)]] = edges[r.IntN(len(edges))]
		case len(keys) > 0:
			k := keys[r.IntN(len(keys))]
			if op == 2 {
				out[k] = mutate(r, p, x[k])
			} else {
				out[k] = edges[r.IntN(len(edges))]
			}
		}
		return out
	case []any:
		out := append([]any(nil), x...)
		switch {
		case len(out) == 0 || r.IntN(4) == 0:
			return append(out, edges[r.IntN(len(edges))])
		case r.IntN(3) == 0:
			return []any{}
		}
		i := r.IntN(len(out))
		out[i] = mutate(r, p, out[i])
		return out
	case string:
		if r.IntN(2) == 0 {
			return x + strings.Repeat("y", 300)
		}
	}
	return edges[r.IntN(len(edges))]
}

// TestAgreesWithTheOracle compares the validators on the suite's values and mutations of them: each
// against the definitions it is meant for and a sample of all others, closed and open.
func TestAgreesWithTheOracle(t *testing.T) {
	o := newOracle(t)
	ds := allDefs(t)
	values := corpus(t)
	p := newPool(values)
	r := rand.New(rand.NewPCG(1, 2))
	compared, valid, fails := 0, 0, 0
	check := func(k defKey, v any) {
		compared++
		want := o.valid(t, k, v)
		if want {
			valid++
		}
		d, _ := def(k.file, k.path)
		// explain must find a failure for every invalid value and none for a valid one: Check's fallback
		// for a failure explain cannot find must never be needed.
		if (d.n.explain(v, "") == nil) != want {
			if fails++; fails <= 20 {
				t.Errorf("%s#%s: explain and the oracle disagree", k.file, k.path)
			}
		}
		if got := mine(t, k, v); got != want {
			if fails++; fails <= 20 {
				b, _ := json.Marshal(v)
				t.Errorf("%s#%s: %v, oracle %v, on %.400s", k.file, k.path, got, want, b)
			}
		}
	}
	sample, chain, perDef := 24, 5, 200
	if testing.Short() {
		sample, chain, perDef = 4, 2, 20
	}
	for _, v := range values {
		variants := []any{v}
		for i := 0; i < chain; i++ {
			variants = append(variants, mutate(r, p, variants[len(variants)-1]))
		}
		// Grafts of the members oneOf branches tell apart, with every value the suite gives them, so that
		// values two branches accept are reached; checked against the definitions v is meant for.
		if m, ok := v.(map[string]any); ok && len(natural(v)) > 0 {
			for _, k := range []string{"content", "delta", "kind", "type", "part", "link", "text", "data", "action"} {
				for _, y := range p.values[k] {
					g := map[string]any{k: y}
					for n, z := range m {
						if n != k {
							g[n] = z
						}
					}
					for _, name := range natural(v) {
						for _, file := range []string{openFile, closedFile, "modelwire-neutral.schema.json"} {
							if _, ok := defs[defKey{file, name}]; ok {
								check(defKey{file, name}, g)
							}
						}
					}
				}
			}
		}
		for _, x := range variants {
			for _, name := range natural(v) {
				for _, file := range []string{openFile, closedFile, "modelwire-neutral.schema.json"} {
					if _, ok := defs[defKey{file, name}]; ok {
						check(defKey{file, name}, x)
					}
				}
			}
			for i := 0; i < sample; i++ {
				check(ds[r.IntN(len(ds))], x)
			}
		}
	}
	for _, k := range ds { // every definition against a slice of the values
		for i := 0; i < perDef; i++ {
			check(k, values[r.IntN(len(values))])
		}
	}
	t.Logf("%d values, %d comparisons, %d valid", len(values), compared, valid)
	if valid < compared/20 || valid == compared {
		t.Fatalf("%d of %d valid: the comparisons do not reach both outcomes", valid, compared)
	}
}

// TestNumbersAsTheOracleReadsThem covers the number rules where a decimal reading could differ from the
// oracle's exact rationals: integers written with fractions and exponents, -0, minimums at their edge,
// and constants.
func TestNumbersAsTheOracleReadsThem(t *testing.T) {
	o := newOracle(t)
	nums := []string{"0", "-0", "0.0", "-0.0", "1", "1.0", "1.00", "10e-1", "0.1e1", "1e0", "1E+0", "100e-2", "0.5",
		"-1", "-0.5", "-1e-9", "1e-9", "0.999999999999999999999", "1.000000000000000000001", "1e2", "1.5e1",
		"12e-1", "9223372036854775807", "9223372036854775808", "18446744073709551616", "1e19", "1e20", "1e400",
		"-1e400", "1e-400", "123456789012345678901234567890", "0e5", "0e-5", "2", "3.0e0",
		// Where the oracle's exact rationals give out: past 10^±1000000 net of the fraction, or an exponent
		// past int64, it reads no number.
		"1e1000000", "1e1000001", "1.0e1000001", "1.00e1000001", "10e-1000000", "1e-1000000", "1e-1000001",
		"-1e1000001", "0e1000001", "0.0e-1000001", "0e9223372036854775807", "0e9223372036854775808",
		"1e9223372036854775807", "1e-9223372036854775808", "1e-9223372036854775809"}
	paths := []defKey{{openFile, "Header"}, {openFile, "Seq"}, {"modelwire-neutral.schema.json", "Usage"},
		{openFile, "Usage"}, {openFile, "TerminalPatch"}, {openFile, "Truncated"}, {openFile, "ContentMeta"}}
	for _, n := range nums {
		num := json.Number(n)
		for _, k := range paths {
			for _, v := range []any{num, map[string]any{"agentwire": num, "namespace": "n", "sessionId": "n:s", "history": "exact"},
				map[string]any{"used": num, "size": num, "input_tokens": num, "exitCode": num, "originalBytes": num,
					"width": num, "height": num}} {
				if got, want := mine(t, k, v), o.valid(t, k, v); got != want {
					b, _ := json.Marshal(v)
					t.Errorf("%s#%s on %s: %v, oracle %v", k.file, k.path, b, got, want)
				}
			}
		}
	}
}

// TestValidatesWithoutAllocating checks the point of compiling: validating real entries allocates
// nothing.
func TestValidatesWithoutAllocating(t *testing.T) {
	if raceDetector {
		t.Skip("the race detector makes sync.Pool, and so regexp, allocate")
	}
	var entries []any
	for _, v := range corpus(t) {
		if m, ok := v.(map[string]any); ok && m["update"] != nil && m["seq"] != nil {
			entries = append(entries, v) // vectors also hold entries invalid on purpose: Valid reads both
		}
	}
	if len(entries) < 100 {
		t.Fatalf("only %d entries", len(entries))
	}
	closed, open := MustClosedDef("Entry"), MustOpenDef("Entry")
	allocs := testing.AllocsPerRun(10, func() {
		for _, e := range entries {
			closed.Valid(e)
			if open.Valid(e) && open.Check(e) != nil { // a valid value is checked without allocating too
				t.Fatal("Check refuses what Valid accepts")
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("%v allocations validating %d entries", allocs, len(entries))
	}
}

// FuzzAgreesWithTheOracle compares the validators on any JSON value and any definition.
func FuzzAgreesWithTheOracle(f *testing.F) {
	for i, v := range corpus(f) {
		if i%7 == 0 {
			b, _ := json.Marshal(v)
			f.Add(b, uint16(i))
		}
	}
	o := newOracle(f)
	ds := allDefs(f)
	f.Fuzz(func(t *testing.T, raw []byte, which uint16) {
		v, _, err := jcs.Read(raw, 64, 1024)
		if err != nil || hugeExponent(raw) {
			return
		}
		k := ds[int(which)%len(ds)]
		if got, want := mine(t, k, v), o.valid(t, k, v); got != want {
			t.Fatalf("%s#%s on %s: %v, oracle %v", k.file, k.path, raw, got, want)
		}
	})
}

// hugeExponent reports a number with an exponent of more than three digits, which the oracle expands
// into a rational of up to a million digits: too slow to fuzz. TestNumbersAsTheOracleReadsThem covers
// such numbers.
func hugeExponent(raw []byte) bool {
	for i := 0; i < len(raw); i++ {
		if raw[i] == 'e' || raw[i] == 'E' {
			j := i + 1
			if j < len(raw) && (raw[j] == '+' || raw[j] == '-') {
				j++
			}
			n := 0
			for j < len(raw) && raw[j] >= '0' && raw[j] <= '9' {
				j++
				n++
			}
			if n > 3 {
				return true
			}
		}
	}
	return false
}

// TestOneOfCountsMatches reaches what the suite's values do not by themselves: a value two branches of a
// oneOf accept. A chunk with both a content entry and a delta matches both branches of Chunk, so
// neither validator accepts it, while each half alone is valid.
func TestOneOfCountsMatches(t *testing.T) {
	o := newOracle(t)
	var content, delta any
	for _, v := range corpus(t) {
		if content == nil && o.valid(t, defKey{openFile, "Content"}, v) {
			content = v
		}
		if delta == nil && o.valid(t, defKey{"modelwire-neutral.schema.json", "Delta"}, v) {
			if m, ok := v.(map[string]any); ok && len(m) > 0 {
				delta = v
			}
		}
	}
	if content == nil || delta == nil {
		t.Fatal("no content entry or delta in the suite")
	}
	base := map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "n:m"}
	with := func(kv ...any) map[string]any {
		m := map[string]any{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	cases := []struct {
		v    map[string]any
		want bool
	}{
		{with("content", content), true},
		{with("delta", delta), true},
		{with("content", content, "delta", delta), false},
	}
	for _, def := range []string{"Update_agent_message_chunk", "Chunk"} {
		k := defKey{openFile, def}
		for _, c := range cases {
			want := o.valid(t, k, c.v)
			if want != c.want {
				t.Fatalf("%s: the oracle says %v of %v: the case is not what it means to be", def, want, c.v)
			}
			if got := mine(t, k, c.v); got != want {
				t.Errorf("%s on %v: %v, oracle %v", def, c.v, got, want)
			}
		}
	}
}
