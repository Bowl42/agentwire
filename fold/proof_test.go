package fold

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/internal/schemaproof"
	"github.com/Bowl42/agentwire/schema"
)

// wholeChecks are the updates whose handler validates the whole update against its open definition.
var wholeChecks = []string{"state_update", "config_option_update", "current_mode_update", "available_commands_update",
	"usage_update", "plan", "plan_update", "plan_entry_update", "plan_entry_removed", "tool_call_content_chunk",
	"terminal_output_chunk"}

// TestValidUpdatesPassTheChecksTheyAreSpared proves what lets apply spare a handler its own checks once
// the update passed its closed definition, or failed that and passed its open one: every check skipped
// passes for every such update. Were the schemas regenerated so that one did not, a value apply accepted
// could reach the reducer unchecked.
func TestValidUpdatesPassTheChecksTheyAreSpared(t *testing.T) {
	docs := schemaproof.Docs{}
	for name, b := range map[string][]byte{"agentwire.schema.json": schema.Agentwire,
		"agentwire.closed.schema.json": schema.Closed, "modelwire-neutral.schema.json": schema.Modelwire,
		"proof.json": proofDefs()} {
		var d any
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		docs[name] = d
	}
	p := schemaproof.New(docs)
	open := func(path string) schemaproof.Ref {
		return schemaproof.Ref{File: "agentwire.schema.json", Pointer: "/$defs/" + path}
	}
	valid := func(name string) []schemaproof.Ref { // the two ways an update is valid
		return []schemaproof.Ref{{File: "agentwire.closed.schema.json", Pointer: "/$defs/Update_" + name}, open("Update_" + name)}
	}
	proofs := 0
	prove := func(what string, ok bool) {
		t.Helper()
		proofs++
		if !ok {
			t.Errorf("not proven: %s", what)
		}
	}
	for _, name := range wholeChecks {
		for _, v := range valid(name) {
			prove(v.File+" "+name, p.Sub(v, open("Update_"+name)))
		}
	}
	// chunk rejects an update with both content and delta or neither before checking either: an update
	// that reaches a check lacks the other field.
	for name := range chunkOf {
		for _, v := range valid(name) {
			without := func(field string) schemaproof.Ref {
				return schemaproof.Ref{File: "proof.json", Pointer: "/$defs/" + v.File + " " + name + " without " + field}
			}
			prove(v.File+" "+name+" content", p.Member(without("delta"), "content", open("Content")))
			prove(v.File+" "+name+" delta", p.Member(without("content"), "delta", schemaproof.Ref{File: "modelwire-neutral.schema.json", Pointer: "/$defs/Delta"}))
		}
	}
	prove("a delta alone is a Chunk", p.Sub(schemaproof.Ref{File: "proof.json", Pointer: "/$defs/deltaOnly"}, open("Chunk")))
	patches := map[string]string{"session_info_update": "SessionPatch", "plan_update": "PlanPatch"}
	for name, k := range kindOf {
		patches[name] = k.patch
	}
	for name, patch := range patches {
		for field, class := range classesOf(patch) {
			if class == "identity" || field == "sessionUpdate" || field == "correction" {
				continue // patch does not check these
			}
			for _, v := range valid(name) {
				prove(v.File+" "+name+"."+field, p.Member(v, field, open(patch+"/properties/"+field)))
			}
		}
	}
	if proofs < 100 {
		t.Fatalf("only %d proofs: the tables went missing", proofs)
	}
}

// proofDefs are the schemas the proof states its premises in: each chunk update, closed and open, without
// one of its two fields; and an object holding a delta alone, the form chunk checks a delta in.
func proofDefs() []byte {
	defs := map[string]any{"deltaOnly": map[string]any{"type": "object", "required": []string{"delta"},
		"properties":           map[string]any{"delta": map[string]any{"$ref": "modelwire-neutral.schema.json#/$defs/Delta"}},
		"additionalProperties": false}}
	for name := range chunkOf {
		for _, file := range []string{"agentwire.closed.schema.json", "agentwire.schema.json"} {
			for _, field := range []string{"content", "delta"} {
				defs[file+" "+name+" without "+field] = map[string]any{"allOf": []any{
					map[string]any{"$ref": file + "#/$defs/Update_" + name},
					map[string]any{"properties": map[string]any{field: false}}}}
			}
		}
	}
	b, err := json.Marshal(map[string]any{"$defs": defs})
	if err != nil {
		panic(err)
	}
	return b
}

// TestSparedChecksPassOnRealUpdates checks the proven claim against the validator itself, on every update
// the conformance suite holds and on each with an unknown field added (valid then only by the open
// definition): an update apply finds valid passes each check it spares.
func TestSparedChecksPassOnRealUpdates(t *testing.T) {
	var updates []obj
	var collect func(v any)
	collect = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if _, ok := x["sessionUpdate"].(string); ok {
				updates = append(updates, x)
			}
			for _, y := range x {
				collect(y)
			}
		case []any:
			for _, y := range x {
				collect(y)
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
		for _, line := range bytes.Split(b, []byte("\n")) {
			if v, err := decode(line); err == nil {
				collect(v)
			}
		}
		if v, err := decode(b); err == nil {
			collect(v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	spared := 0
	for _, u := range updates {
		for _, x := range []obj{u, with(u, "unknownField", true)} {
			name := str(x["sessionUpdate"])
			def := "Update_" + name
			if !schema.ValidClosedValue(def, x) && !schema.ValidValue(def, x) {
				continue
			}
			check := func(path string, v any) {
				t.Helper()
				spared++
				if !schema.ValidValue(path, v) {
					t.Errorf("%s: valid, but fails the spared check %s: %v", name, path, x)
				}
			}
			if slices.Contains(wholeChecks, name) {
				check(def, x)
			}
			if _, ok := chunkOf[name]; ok {
				c, hasC := x["content"]
				d, hasD := x["delta"]
				switch {
				case hasC && !hasD:
					check("Content", c)
				case hasD && !hasC:
					check("Chunk", obj{"delta": d})
				}
			}
			patch := map[string]string{"session_info_update": "SessionPatch", "plan_update": "PlanPatch"}[name]
			if k, ok := kindOf[name]; ok {
				patch = k.patch
			}
			if patch != "" {
				for field, class := range classesOf(patch) {
					if v, ok := x[field]; ok && class != "identity" && field != "sessionUpdate" && field != "correction" {
						check(patch+"/properties/"+field, v)
					}
				}
			}
		}
	}
	if spared < 200 {
		t.Fatalf("only %d spared checks seen: the corpus went missing", spared)
	}
}

func with(u obj, k string, v any) obj {
	out := obj{k: v}
	for n, x := range u {
		out[n] = x
	}
	return out
}
