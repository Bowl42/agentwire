package claudecode

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestEditedInputIsKeptApartFromTheModels checks spec/neutral.md §7 and §9.1 on the fixture with its
// permission answer edited: the request carries what Claude Code asked about, the tool call keeps the
// model's input, the answer's input becomes what was dispatched, and the history is rebuilt from the
// model's input.
func TestEditedInputIsKeptApartFromTheModels(t *testing.T) {
	edited := map[string]any{"command": "echo edited", "description": "an edit the user approved"}
	lines := streamLines(t)
	var asked any
	for i, l := range lines {
		var m map[string]any
		if err := json.Unmarshal(l.Line, &m); err != nil {
			t.Fatal(err)
		}
		if req, _ := m["request"].(map[string]any); m["type"] == "control_request" && req["subtype"] == "can_use_tool" {
			asked = req["input"]
		}
		resp, _ := m["response"].(map[string]any)
		inner, _ := resp["response"].(map[string]any)
		if m["type"] == "control_response" && inner["behavior"] == "allow" {
			inner["updatedInput"] = edited
			b, _ := json.Marshal(m)
			lines[i].Line = b
		}
	}
	if asked == nil {
		t.Fatal("no permission request in the fixture")
	}
	log, err := Codec{}.DecodeStream(lines)
	if err != nil {
		t.Fatal(err)
	}
	_, state, proj := folded(t, log)
	ents, _ := state["entities"].(map[string]any)
	var call, req map[string]any
	for _, c := range ents["toolCall"].(map[string]any) {
		call = c.(map[string]any)
	}
	for _, r := range ents["request"].(map[string]any) {
		req = r.(map[string]any)
	}
	if !reflect.DeepEqual(req["presentedInput"], asked) {
		t.Errorf("presentedInput %v, want what Claude Code asked about, %v", req["presentedInput"], asked)
	}
	if !reflect.DeepEqual(call["dispatchedInput"], edited) {
		t.Errorf("dispatchedInput %v, want the approved edit", call["dispatchedInput"])
	}
	if reflect.DeepEqual(call["input"], edited) || call["input"] == nil {
		t.Errorf("input %v: it must stay what the model emitted", call["input"])
	}
	if proj["complete"] != true {
		t.Fatalf("projection incomplete: %v", proj["reasons"])
	}
	b, _ := json.Marshal(proj["messages"])
	if strings.Contains(string(b), "echo edited") {
		t.Error("the history holds the dispatched input, not the model's")
	}
}
