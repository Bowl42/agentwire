package conformance

import (
	"encoding/json"

	"github.com/Bowl42/agentwire/acp"
)

// The ACP codec (package acp) runs the ACP codec vectors, whose messages are {from, message} envelopes.
func init() { RegisterACP(acpAdapter{acp.Codec{Namespace: "test"}}) }

type acpAdapter struct{ c acp.Codec }

func (a acpAdapter) Decode(in []json.RawMessage) ([]json.RawMessage, error) {
	msgs := make([]acp.Message, len(in))
	for i, raw := range in {
		if err := json.Unmarshal(raw, &msgs[i]); err != nil {
			return nil, err
		}
	}
	return a.c.Decode(msgs)
}

func (a acpAdapter) Encode(log []json.RawMessage) ([]json.RawMessage, error) {
	msgs, err := a.c.Encode(log)
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, len(msgs))
	for i, m := range msgs {
		out[i], _ = json.Marshal(m)
	}
	return out, nil
}
