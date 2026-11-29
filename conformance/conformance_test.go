package conformance

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

const schemaBase = "https://github.com/Bowl42/agentwire/schema/"

func compile(t *testing.T) func(def string) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	for _, f := range []string{"modelwire-neutral.schema.json", "agentwire.schema.json"} {
		r, err := os.Open(filepath.Join("..", "schema", f))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(r)
		r.Close()
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if err := c.AddResource(schemaBase+f, doc); err != nil {
			t.Fatal(err)
		}
	}
	return func(def string) *jsonschema.Schema {
		s, err := c.Compile(schemaBase + "agentwire.schema.json#/$defs/" + def)
		if err != nil {
			t.Fatalf("compile %s: %v", def, err)
		}
		return s
	}
}

func load(t *testing.T) []Vector {
	t.Helper()
	vs, err := Load("vectors")
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) == 0 {
		t.Fatal("no vectors")
	}
	return vs
}

func validate(t *testing.T, s *jsonschema.Schema, raw json.RawMessage, what string) {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if err := s.Validate(v); err != nil {
		t.Errorf("%s: %v", what, err)
	}
}

func valid(t *testing.T, s *jsonschema.Schema, raw json.RawMessage) bool {
	t.Helper()
	if _, err := jcs.Canonicalize(raw); err != nil {
		return false // not I-JSON (duplicate names, invalid UTF-8, a trailing value): no schema can accept it
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	return err == nil && s.Validate(v) == nil
}

// TestVectorsMatchSchema keeps the vectors and the schema in step: a vector that the schema rejects
// tests nothing a conforming writer could produce.
func TestVectorsMatchSchema(t *testing.T) {
	schema := compile(t)
	header, entry, state, projection := schema("Header"), schema("Entry"), schema("State_"), schema("Projection")
	for _, v := range load(t) {
		t.Run(v.Name, func(t *testing.T) {
			validate(t, header, v.Log[0], "header")
			invalid := map[int]bool{}
			for _, n := range v.Expect.SchemaInvalidEntries {
				invalid[n] = true
			}
			for i, e := range v.Log[1:] {
				what := "entry " + strconv.Itoa(i+1)
				if invalid[i+1] {
					if valid(t, entry, e) {
						t.Errorf("%s: listed as schema-invalid, but the schema accepts it", what)
					}
					continue
				}
				validate(t, entry, e, what)
			}
			if v.Expect.State != nil {
				validate(t, state, v.Expect.State, "expect.state")
			}
			// A projection expectation may list only some fields (README.md); validate full ones.
			if p := v.Expect.Projection; p != nil && bytes.Contains(p, []byte(`"messages"`)) {
				validate(t, projection, p, "expect.projection")
			}
		})
	}
}

// TestReducer runs every vector through the registered reducer. It fails until a reducer exists.
func TestReducer(t *testing.T) {
	for _, v := range load(t) {
		t.Run(v.Name, func(t *testing.T) {
			if registered == nil {
				t.Fatal("no reducer registered (conformance.Register); the vectors come before the reducers")
			}
			got, err := registered.Fold(v.Log, v.Limits)
			if err != nil {
				t.Fatalf("fold: %v", err)
			}
			check(t, v, got)
			if v.CheckpointEquivalence {
				checkEquivalence(t, v, got)
			}
		})
	}
}

func check(t *testing.T, v Vector, got Result) {
	t.Helper()
	wantAuth := v.Expect.Authoritative == nil || *v.Expect.Authoritative
	if got.Authoritative != wantAuth {
		t.Errorf("authoritative = %v, want %v", got.Authoritative, wantAuth)
	}
	if v.Expect.State != nil {
		checkState(t, got.State, v.Expect.State)
	}
	if v.Expect.Projection != nil {
		want, have := members(t, v.Expect.Projection), members(t, got.Projection)
		for k, w := range want {
			if string(w) == "null" {
				// null in an expectation: the field must be absent (README.md).
				if _, ok := have[k]; ok {
					t.Errorf("projection.%s = %s, want absent", k, have[k])
				}
				continue
			}
			if !Equal(have[k], w) {
				t.Errorf("projection.%s:\n got %s\nwant %s", k, have[k], w)
			}
		}
	}
	if len(got.Losses) != len(v.Expect.Losses) {
		t.Fatalf("losses: got %d, want %d (%v)", len(got.Losses), len(v.Expect.Losses), got.Losses)
	}
	for i, w := range v.Expect.Losses {
		g := got.Losses[i]
		if g.Kind != w.Kind {
			t.Errorf("loss %d kind = %q, want %q", i, g.Kind, w.Kind)
		}
		if w.Refs != nil && !Equal(mustMarshal(t, g.Refs), mustMarshal(t, w.Refs)) {
			t.Errorf("loss %d refs = %s, want %s", i, g.Refs, w.Refs)
		}
		if w.Count != nil && (g.Count == nil || *g.Count != *w.Count) {
			t.Errorf("loss %d count = %v, want %d", i, g.Count, *w.Count)
		}
	}
}

// checkState compares the session in full, and each entity kind the expectation lists in full.
func checkState(t *testing.T, got, want json.RawMessage) {
	t.Helper()
	g, w := members(t, got), members(t, want)
	if !Equal(g["session"], w["session"]) {
		t.Errorf("state.session:\n got %s\nwant %s", g["session"], w["session"])
	}
	ge, we := members(t, g["entities"]), members(t, w["entities"])
	for kind, wk := range we {
		gk := ge[kind]
		if gk == nil {
			gk = json.RawMessage(`{}`)
		}
		if !Equal(gk, wk) {
			t.Errorf("state.entities.%s:\n got %s\nwant %s", kind, gk, wk)
		}
	}
}

func members(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	m := map[string]json.RawMessage{}
	if len(raw) == 0 {
		return m
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %v: %s", err, raw)
	}
	return m
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// checkEquivalence folds the log as a store holding it from its first checkpoint on would keep it (a
// header with truncatedBefore, the entries after the checkpoint's asOfSeq) and expects the same whole
// result as the full fold (spec/neutral.md §20.6).
func checkEquivalence(t *testing.T, v Vector, full Result) {
	t.Helper()
	var asOf uint64
	found := false
	for _, raw := range v.Log[1:] {
		var e struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
				AsOfSeq       string `json:"asOfSeq"`
			} `json:"update"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Update.SessionUpdate == "checkpoint" {
			asOf, _ = strconv.ParseUint(e.Update.AsOfSeq, 10, 64)
			found = true
			break
		}
	}
	if !found {
		t.Fatal("checkpointEquivalence without a checkpoint")
	}
	header := members(t, v.Log[0])
	header["truncatedBefore"] = mustMarshal(t, strconv.FormatUint(asOf+1, 10))
	log := []json.RawMessage{mustMarshal(t, header)}
	for _, raw := range v.Log[1:] {
		var e struct {
			Seq string `json:"seq"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if s, err := strconv.ParseUint(e.Seq, 10, 64); err == nil && s > asOf {
			log = append(log, raw)
		}
	}
	got, err := registered.Fold(log, v.Limits)
	if err != nil {
		t.Fatalf("fold from the checkpoint: %v", err)
	}
	if got.Authoritative != full.Authoritative {
		t.Errorf("from the checkpoint: authoritative = %v, full fold %v", got.Authoritative, full.Authoritative)
	}
	if !Equal(got.State, full.State) {
		t.Errorf("from the checkpoint, state:\n got %s\nfull %s", got.State, full.State)
	}
	if !Equal(got.Projection, full.Projection) {
		t.Errorf("from the checkpoint, projection:\n got %s\nfull %s", got.Projection, full.Projection)
	}
	if !Equal(mustMarshal(t, got.Losses), mustMarshal(t, full.Losses)) {
		t.Errorf("from the checkpoint, losses:\n got %s\nfull %s", mustMarshal(t, got.Losses), mustMarshal(t, full.Losses))
	}
}
