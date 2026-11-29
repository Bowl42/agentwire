package conformance

import "encoding/json"

// ACPCodec is the ACP codec as the codec vectors exercise it: ACP in (Decode) and ACP out (Encode). Messages
// are {from, message} envelopes: the side that sent each (agent or client) and the JSON-RPC message.
type ACPCodec interface {
	// Decode turns a connection's messages into a neutral log (header first).
	Decode(in []json.RawMessage) ([]json.RawMessage, error)
	// Encode serves a neutral log as a connection's messages.
	Encode(log []json.RawMessage) ([]json.RawMessage, error)
}

// RolloutCodec decodes a Codex rollout, read in batches that end at the given line indexes. At each
// index in idleFlushes the reader sees the end of a growing file (it flushes held items) before reading on.
type RolloutCodec interface {
	DecodeRollout(lines []json.RawMessage, splits, idleFlushes []int) ([]json.RawMessage, error)
}

var (
	acpCodec     ACPCodec
	rolloutCodec RolloutCodec
)

// RegisterACP sets the ACP codec the codec vectors run.
func RegisterACP(c ACPCodec) { acpCodec = c }

// RegisterRollout sets the Codex rollout codec the codec vectors run.
func RegisterRollout(c RolloutCodec) { rolloutCodec = c }
