package fold_test

import (
	"encoding/json"
	"testing"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/validate"
)

// TestEntityTimes: an entity takes createdAt from the entry that created it and updatedAt from the latest
// entry that updated it, each its at (spec/neutral.md §3.2); an entry without at sets neither, and one
// rejected whole updates nothing.
func TestEntityTimes(t *testing.T) {
	log := []json.RawMessage{
		json.RawMessage(strictHeader),
		json.RawMessage(`{"seq":"1","at":"2026-12-08T10:00:00Z","update":{"sessionUpdate":"agent_message","messageId":"n:m1","content":[]}}`),
		json.RawMessage(`{"seq":"2","at":"2026-12-08T10:00:05.5Z","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m1","content":{"kind":"part","part":{"type":"text","text":"a"}}}}`),
		json.RawMessage(`{"seq":"3","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m1","delta":{"text":"b"}}}`),
		json.RawMessage(`{"seq":"4","at":"2026-12-08T10:09:00Z","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m1","content":{"kind":"part","part":{"type":"text","text":"c"}},"delta":{"text":"d"}}}`),
		json.RawMessage(`{"seq":"5","update":{"sessionUpdate":"agent_message","messageId":"n:m2","content":[]}}`),
	}
	r, err := fold.Fold(log, validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Entities struct {
			Message map[string]map[string]any `json:"message"`
		} `json:"entities"`
	}
	if err := json.Unmarshal(r.State, &st); err != nil {
		t.Fatal(err)
	}
	m1, m2 := st.Entities.Message["n:m1"], st.Entities.Message["n:m2"]
	if m1["createdAt"] != "2026-12-08T10:00:00Z" || m1["updatedAt"] != "2026-12-08T10:00:05.5Z" {
		t.Errorf("n:m1: createdAt %v, updatedAt %v", m1["createdAt"], m1["updatedAt"])
	}
	if _, ok := m2["createdAt"]; ok {
		t.Errorf("n:m2 has createdAt from an entry without at: %v", m2)
	}
	if _, ok := m2["updatedAt"]; ok {
		t.Errorf("n:m2 has updatedAt from an entry without at: %v", m2)
	}
}
