package acp

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestAnswerFieldsTravelInMeta: an answer's fields ACP has no place for (here a note) are written into
// the client's result under _meta.agentwire (codecs.md §2), and read back from there, so a log keeps them
// through ACP.
func TestAnswerFieldsTravelInMeta(t *testing.T) {
	b, err := os.ReadFile("../conformance/codecs/acp/elicitation.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ In []Message }
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	log, err := Codec{}.Decode(v.In)
	if err != nil {
		t.Fatal(err)
	}
	note := map[string]any{"q": "a remark beside the choice"}
	for i, e := range log[1:] {
		x := obj_(t, e)
		u := x["update"].(map[string]any)
		if a, ok := u["answer"].(map[string]any); ok {
			a["notes"] = note
			log[i+1], _ = json.Marshal(x)
		}
	}
	out, err := Codec{}.Encode(log)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range out {
		res, _ := obj_(t, m.Message)["result"].(map[string]any)
		meta, _ := res["_meta"].(map[string]any)
		if aw, ok := meta["agentwire"].(map[string]any); ok {
			found = reflect.DeepEqual(aw["notes"], note)
		}
	}
	if !found {
		t.Fatalf("no result carries the note in _meta.agentwire: %v", out)
	}
	back, err := Codec{}.Decode(out)
	if err != nil {
		t.Fatal(err)
	}
	a := entryOf(t, back, func(u map[string]any) bool { return u["answer"] != nil })
	ans := a["update"].(map[string]any)["answer"].(map[string]any)
	if !reflect.DeepEqual(ans["notes"], note) {
		t.Fatalf("the note did not come back: %v", ans)
	}
	if ex, ok := a["update"].(map[string]any)["extra"]; ok {
		t.Fatalf("the note was also kept as a leftover: %v", ex)
	}
}
