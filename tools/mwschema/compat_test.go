package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/modelwire/neutral"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

var committed = filepath.Join("..", "..", "schema", "modelwire-neutral.schema.json")

// TestCommittedSchemaIsCurrent catches serialization drift: a modelwire change to an embedded type's JSON
// (spec/neutral.md §21.2) makes the committed schema stale, and agentwire must review it.
func TestCommittedSchemaIsCurrent(t *testing.T) {
	want, err := Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(committed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is not what the pinned modelwire types give; run `go run . %s` and review the diff", committed, committed)
	}
}

func compile(t *testing.T, def string) *jsonschema.Schema {
	t.Helper()
	b, err := Encode()
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	const id = "https://github.com/Bowl42/agentwire/schema/modelwire-neutral.schema.json"
	if err := c.AddResource(id, doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(id + "#/$defs/" + def)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func intp(i int) *int { return &i }

// samples are values of the embedded types with every field agentwire relies on set.
var samples = map[string]any{
	"Part": neutral.Part{Type: neutral.PartText, Text: "hello",
		Citations: []neutral.Citation{{Type: "url", URL: "https://example.com/doc", Start: intp(0), End: intp(5)}},
		Cache:     &neutral.Cache{TTL: "5m"}, Signature: "sig", Origin: "anthropic.messages", ID: "p1", Group: "g1"},
	"Message": neutral.Message{Role: neutral.RoleAssistant, Parts: []neutral.Part{
		{Type: neutral.PartReasoning, Reasoning: &neutral.Reasoning{Text: "think", Encrypted: "enc"}},
		{Type: neutral.PartToolCall, ToolCall: &neutral.ToolCall{ID: "c1", Name: "read", Arguments: json.RawMessage(`{"path":"a.txt"}`)}},
		{Type: neutral.PartImage, Media: &neutral.Media{MIMEType: "image/png", Data: []byte{0x89, 0x50}}},
	}},
	"Delta":      neutral.Delta{Text: "more", Signature: "s2", Citation: &neutral.Citation{Type: "url", URL: "https://example.com"}},
	"ToolResult": neutral.ToolResult{CallID: "c1", Name: "read", Content: []neutral.Part{{Type: neutral.PartText, Text: "file"}}, IsError: true},
	"Usage": neutral.Usage{InputTokens: 9007199254740993, OutputTokens: 7, CacheReadTokens: 3,
		CacheWriteTokens: map[string]int{"5m": 2}, ReasoningTokens: 1, InputByModality: map[string]int{"image": 4},
		Units: map[string]neutral.Decimal{"images_out": "1.5"}, Cost: &neutral.Cost{Amount: "0.0123", Currency: "USD"},
		Reported: neutral.UsageInputTokens | neutral.UsageOutputTokens, InputSplit: true},
	"Cost":       neutral.Cost{Amount: "1.00", Currency: "USD"},
	"Error":      neutral.Error{Kind: neutral.ErrRateLimit, Status: 429, Message: "slow down", Code: "rate_limited", RetryAfter: 2 * time.Second},
	"StopReason": neutral.StopToolCall,
}

// TestSamplesMatchSchema marshals the pinned Go types and validates the JSON against the schema, so the
// schema describes what modelwire actually writes, and checks that the JSON reads back to the same JSON.
func TestSamplesMatchSchema(t *testing.T) {
	for def, v := range samples {
		t.Run(def, func(t *testing.T) {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if err := compile(t, def).Validate(doc); err != nil {
				t.Fatalf("%s: %v\n%s", def, err, b)
			}
			back := newOf(v)
			if err := json.Unmarshal(b, back); err != nil {
				t.Fatal(err)
			}
			again, err := json.Marshal(back)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(again, b) {
				t.Fatalf("round trip changed the JSON:\n%s\n%s", b, again)
			}
		})
	}
}

func newOf(v any) any {
	switch v.(type) {
	case neutral.Part:
		return new(neutral.Part)
	case neutral.Message:
		return new(neutral.Message)
	case neutral.Delta:
		return new(neutral.Delta)
	case neutral.ToolResult:
		return new(neutral.ToolResult)
	case neutral.Usage:
		return new(neutral.Usage)
	case neutral.Cost:
		return new(neutral.Cost)
	case neutral.Error:
		return new(neutral.Error)
	case neutral.StopReason:
		return new(neutral.StopReason)
	}
	panic("no sample type")
}
