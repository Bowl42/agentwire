// Command fakemodel is a synthetic Anthropic Messages API for driving a real Claude Code in tests without
// an account (AGENTS.md: never drive a real agent with a real account). It answers every request from a
// fixed script, streaming or not, and holds no credentials.
//
// The script: a prompt containing SLICE gets thinking, two text blocks and a Bash tool call in one response;
// a request whose last message carries a tool result gets a closing text; anything else (auxiliary
// requests) gets "ok".
//
// With a second argument, each request body received is appended to that file, one per line. The bodies
// hold the agent's own prompt; they stay in the capture and only their structure reaches a fixture.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
)

type block map[string]any

var counter atomic.Int64

var (
	requests *os.File
	mu       sync.Mutex
)

func main() {
	addr := "127.0.0.1:8099"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	http.HandleFunc("/v1/messages/count_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"input_tokens":12}`)
	})
	if len(os.Args) > 2 {
		f, err := os.OpenFile(os.Args[2], os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			log.Fatal(err)
		}
		requests = f
	}
	http.HandleFunc("/v1/messages", messages)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("fakemodel: unhandled %s %s", r.Method, r.URL.Path)
		http.Error(w, `{"type":"error","error":{"type":"not_found_error","message":"not found"}}`, http.StatusNotFound)
	})
	log.Printf("fakemodel: listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}

type request struct {
	Model    string            `json:"model"`
	Stream   bool              `json:"stream"`
	Tools    []json.RawMessage `json:"tools"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

func messages(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if requests != nil {
		mu.Lock()
		requests.Write(append(body, '\n'))
		mu.Unlock()
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	content, stop := script(req)
	n := counter.Add(1)
	id := fmt.Sprintf("msg_slice_%02d", n)
	log.Printf("fakemodel: %s stream=%v tools=%d messages=%d -> %s (%s)", req.Model, req.Stream, len(req.Tools), len(req.Messages), id, stop)
	if !req.Stream {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": id, "type": "message", "role": "assistant", "model": req.Model,
			"content": content, "stop_reason": stop, "stop_sequence": nil,
			"usage": map[string]any{"input_tokens": 100, "output_tokens": 20}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	f, _ := w.(http.Flusher)
	send := func(event string, data any) {
		b, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if f != nil {
			f.Flush()
		}
	}
	send("message_start", map[string]any{"type": "message_start", "message": map[string]any{"id": id, "type": "message",
		"role": "assistant", "model": req.Model, "content": []any{}, "stop_reason": nil, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 100, "output_tokens": 1}}})
	for i, b := range content {
		switch b["type"] {
		case "thinking":
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i,
				"content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
			for _, piece := range split(b["thinking"].(string)) {
				send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i,
					"delta": map[string]any{"type": "thinking_delta", "thinking": piece}})
			}
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i,
				"delta": map[string]any{"type": "signature_delta", "signature": b["signature"]}})
		case "text":
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i,
				"content_block": map[string]any{"type": "text", "text": ""}})
			for _, piece := range split(b["text"].(string)) {
				send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i,
					"delta": map[string]any{"type": "text_delta", "text": piece}})
			}
		case "tool_use":
			send("content_block_start", map[string]any{"type": "content_block_start", "index": i,
				"content_block": map[string]any{"type": "tool_use", "id": b["id"], "name": b["name"], "input": map[string]any{}}})
			in, _ := json.Marshal(b["input"])
			for _, piece := range split(string(in)) {
				send("content_block_delta", map[string]any{"type": "content_block_delta", "index": i,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": piece}})
			}
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": i})
	}
	send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": map[string]any{"output_tokens": 20}})
	send("message_stop", map[string]any{"type": "message_stop"})
}

// split cuts text into a few pieces, so that the client sees real deltas.
func split(s string) []string {
	if len(s) < 4 {
		return []string{s}
	}
	third := len(s) / 3
	return []string{s[:third], s[third : 2*third], s[2*third:]}
}

func script(req request) ([]block, string) {
	if len(req.Messages) == 0 {
		return []block{{"type": "text", "text": "ok"}}, "end_turn"
	}
	last := req.Messages[len(req.Messages)-1]
	raw := string(last.Content)
	switch {
	case strings.Contains(raw, `"tool_result"`):
		return []block{{"type": "text", "text": "The file now says hello."}}, "end_turn"
	case strings.Contains(raw, "SLICE") && len(req.Tools) > 0:
		return []block{
			{"type": "thinking", "thinking": "The user wants a greeting printed; I will write it with echo.", "signature": "c3ludGhldGljLXNpZ25hdHVyZQ=="},
			{"type": "text", "text": "Let me run that."},
			{"type": "text", "text": "It writes one file."},
			{"type": "tool_use", "id": "toolu_slice_01", "name": "Bash", "input": map[string]any{"command": "echo hello > greeting.txt", "description": "Write hello to a file"}},
		}, "tool_use"
	}
	return []block{{"type": "text", "text": "ok"}}, "end_turn"
}
