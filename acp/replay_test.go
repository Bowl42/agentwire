package acp

import (
	"testing"
)

func replayChunk(kind, text string) Message {
	return agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"` + kind +
		`","content":{"type":"text","text":"` + text + `"}}}}`)
}

func liveThenReplay(replay ...Message) []Message {
	in := []Message{
		clientMsg(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s1","prompt":[{"type":"text","text":"hi"}]}}`),
		replayChunk("agent_message_chunk", "hello"),
		agentMsg(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`),
		clientMsg(`{"jsonrpc":"2.0","id":2,"method":"session/load","params":{"sessionId":"s1","cwd":"/w","mcpServers":[]}}`),
	}
	in = append(in, replay...)
	return append(in, agentMsg(`{"jsonrpc":"2.0","id":2,"result":{}}`))
}

// The same ids do not prove the same history: a replay whose content differs from the log's is not taken
// for a repetition.
func TestReplayWithChangedContent(t *testing.T) {
	log, err := Codec{}.Decode(liveThenReplay(replayChunk("user_message_chunk", "hi"), replayChunk("agent_message_chunk", "goodbye")))
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "unreconciled") {
		t.Error("a replay with other content was taken for a repetition")
	}
}

// A replay holding an update the codec does not know is not a known repetition either.
func TestReplayWithUnknownUpdate(t *testing.T) {
	log, err := Codec{}.Decode(liveThenReplay(replayChunk("user_message_chunk", "hi"), replayChunk("agent_message_chunk", "hello"),
		agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"future_update","x":1}}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "unreconciled") {
		t.Error("a replay with an unknown update was taken for a repetition")
	}
}

// An unknown update carried with params members beyond sessionId and update is kept as its whole envelope;
// it is unknown all the same.
func TestReplayWithUnknownEnvelope(t *testing.T) {
	log, err := Codec{}.Decode(liveThenReplay(replayChunk("user_message_chunk", "hi"), replayChunk("agent_message_chunk", "hello"),
		agentMsg(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","_meta":{"k":1},"update":{"sessionUpdate":"future_update","x":1}}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if !hasLoss(t, log, "unreconciled") {
		t.Error("a replay with an unknown update in a whole envelope was taken for a repetition")
	}
}

// The same content in other chunks is still a repetition.
func TestReplayRechunked(t *testing.T) {
	log, err := Codec{}.Decode(liveThenReplay(replayChunk("user_message_chunk", "hi"), replayChunk("agent_message_chunk", "hel"),
		replayChunk("agent_message_chunk", "lo")))
	if err != nil {
		t.Fatal(err)
	}
	if hasLoss(t, log, "unreconciled") {
		t.Error("a rechunked repetition was reported")
	}
}
