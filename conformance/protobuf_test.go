package conformance

import (
	"encoding/json"
	"testing"

	bounds "github.com/Bowl42/agentwire/validate"
	"github.com/Bowl42/agentwire/wireproto"
)

// TestReducerOverProtobuf runs every vector with its log carried in the protobuf encoding (spec/neutral.md
// §23): each line converted to its message and back to JSON, as a reader of the protobuf wire hands the
// reducer. Lines the encoding cannot carry (not I-JSON, not an object, over a bound), which vectors hold
// to test refusal, stay as they are: the reader refuses their frames the same way. The vectors' expected
// results must hold unchanged.
func TestReducerOverProtobuf(t *testing.T) {
	converted := 0
	for _, v := range load(t) {
		t.Run(v.Name, func(t *testing.T) {
			lim, err := bounds.WithOverrides(v.Limits)
			if err != nil {
				t.Fatal(err)
			}
			log := make([]json.RawMessage, len(v.Log))
			for i, line := range v.Log {
				log[i] = line
				msg, err := wireproto.FromJSON(line, lim)
				if err != nil {
					continue
				}
				if log[i], err = wireproto.ToJSON(msg, lim); err != nil {
					t.Fatalf("line %d: %v", i, err)
				}
				converted++
			}
			got, err := registered.Fold(log, v.Limits)
			if err != nil {
				t.Fatalf("fold: %v", err)
			}
			check(t, v, got)
		})
	}
	t.Logf("%d lines through protobuf", converted)
	if converted < 500 {
		t.Fatalf("only %d lines went through protobuf", converted)
	}
}
