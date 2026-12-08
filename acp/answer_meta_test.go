package acp

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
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

// TestUnknownAgentwireMetaKept: members of _meta.agentwire the decoder does not read stay a leftover.
func TestUnknownAgentwireMetaKept(t *testing.T) {
	in := []Message{
		{From: "agent", Message: json.RawMessage(`{"jsonrpc":"2.0","id":"e-1","method":"elicitation/create","params":{"sessionId":"s1","mode":"form","message":"m","requestedSchema":{"type":"object","properties":{"q":{"type":"string"}}}}}`)},
		{From: "client", Message: json.RawMessage(`{"jsonrpc":"2.0","id":"e-1","result":{"action":"accept","content":{"q":"a"},"_meta":{"agentwire":{"notes":{"q":"n"},"future":1},"other":2}}}`)},
	}
	log, err := Codec{}.Decode(in)
	if err != nil {
		t.Fatal(err)
	}
	a := entryOf(t, log, func(u map[string]any) bool { return u["answer"] != nil })
	if a == nil {
		t.Fatal("no answer")
	}
	b, _ := json.Marshal(a)
	for _, want := range []string{`"future":1`, `"other":2`, `"notes":{"q":"n"}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lost: %s", want, b)
		}
	}
	// And encoded again, the client's result holds all of it.
	out, err := Codec{}.Encode(log)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := json.Marshal(out[len(out)-1].Message)
	for _, want := range []string{`"future":1`, `"other":2`, `"notes":{"q":"n"}`} {
		if !strings.Contains(string(r), want) {
			t.Errorf("%s lost on encoding: %s", want, r)
		}
	}
}

// TestOptionEffectTravelsInMeta: an option's effect, which ACP's options lack, goes in the option's
// _meta.agentwire and comes back on decoding.
func TestOptionEffectTravelsInMeta(t *testing.T) {
	b, err := os.ReadFile("../conformance/codecs/acp/permission-request.json")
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
	for i, e := range log[1:] {
		x := obj_(t, e)
		u := x["update"].(map[string]any)
		if p, ok := u["permission"].(map[string]any); ok {
			opts := p["options"].([]any)
			opts[0].(map[string]any)["effect"] = "allow_modified"
			log[i+1], _ = json.Marshal(x)
		}
	}
	out, err := Codec{}.Encode(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range out {
		if strings.Contains(string(m.Message), `"effect"`) && !strings.Contains(string(m.Message), `"agentwire":{"effect":"allow_modified"}`) {
			t.Fatalf("effect sent outside _meta.agentwire: %s", m.Message)
		}
	}
	back, err := Codec{}.Decode(out)
	if err != nil {
		t.Fatal(err)
	}
	r := entryOf(t, back, func(u map[string]any) bool { return u["permission"] != nil })
	if r == nil {
		t.Fatal("the request did not come back as a request")
	}
	opt := r["update"].(map[string]any)["permission"].(map[string]any)["options"].([]any)[0].(map[string]any)
	if opt["effect"] != "allow_modified" {
		t.Fatalf("the effect did not come back: %v", opt)
	}
	if _, ok := opt["_meta"]; ok {
		t.Fatalf("the effect also kept as _meta: %v", opt)
	}
}

// TestUnknownEffectInMetaKept: an effect in _meta.agentwire that is none of the three is not taken for
// the option's; it stays a leftover.
func TestUnknownEffectInMetaKept(t *testing.T) {
	opts := optionsIn([]any{map[string]any{"optionId": "x", "name": "X", "kind": "allow_once",
		"_meta": map[string]any{"agentwire": map[string]any{"effect": "send_twice"}}}})
	o := opts[0].(map[string]any)
	if _, ok := o["effect"]; ok {
		t.Fatalf("an unknown effect was taken: %v", o)
	}
	if _, ok := o["_meta"]; !ok {
		t.Fatalf("the unknown effect was dropped: %v", o)
	}
}
