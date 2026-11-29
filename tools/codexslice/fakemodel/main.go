// Command fakemodel is a synthetic OpenAI Responses API for driving a real Codex in tests without an account
// (AGENTS.md: never drive a real agent with a real account). It answers every request from a fixed script,
// streamed as server-sent events, and holds no credentials.
//
// The script: a prompt containing SLICE gets an encrypted reasoning item with a summary, a short text and a
// shell call through the shell tool the request offers; a request whose input ends with that call's output
// gets a closing text; anything else (auxiliary requests) gets "ok".
//
// With a second argument, each request body received is appended to that file, one per line. The bodies hold
// the agent's own instructions; they stay in the capture and only their structure reaches a fixture.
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

type item map[string]any

var (
	counter  atomic.Int64
	requests *os.File
	mu       sync.Mutex
)

func main() {
	addr := "127.0.0.1:8098"
	if len(os.Args) > 1 {
		addr = os.Args[1]
	}
	if len(os.Args) > 2 {
		f, err := os.OpenFile(os.Args[2], os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			log.Fatal(err)
		}
		requests = f
	}
	http.HandleFunc("/v1/responses", responses)
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("fakemodel: unhandled %s %s", r.Method, r.URL.Path)
		http.Error(w, `{"error":{"message":"not found"}}`, http.StatusNotFound)
	})
	log.Printf("fakemodel: listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}

type request struct {
	Model string            `json:"model"`
	Tools []json.RawMessage `json:"tools"`
	Input []json.RawMessage `json:"input"`
}

func responses(w http.ResponseWriter, r *http.Request) {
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
	n := counter.Add(1)
	id := fmt.Sprintf("resp_slice_%02d", n)
	out := script(req, n)
	log.Printf("fakemodel: %s tools=%d input=%d -> %s (%d items)", req.Model, len(req.Tools), len(req.Input), id, len(out))
	w.Header().Set("Content-Type", "text/event-stream")
	f, _ := w.(http.Flusher)
	seq := 0
	send := func(v map[string]any) {
		v["sequence_number"] = seq
		seq++
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v["type"], b)
		if f != nil {
			f.Flush()
		}
	}
	send(map[string]any{"type": "response.created", "response": map[string]any{"id": id, "status": "in_progress", "output": []any{}}})
	for i, it := range out {
		added := map[string]any{}
		for k, v := range it {
			added[k] = v
		}
		switch it["type"] {
		case "message":
			added["content"] = []any{}
		case "reasoning":
			added["summary"] = []any{}
		}
		added["status"] = "in_progress"
		send(map[string]any{"type": "response.output_item.added", "output_index": i, "item": added})
		switch it["type"] {
		case "reasoning":
			for si, s := range it["summary"].([]any) {
				text := s.(map[string]any)["text"].(string)
				send(map[string]any{"type": "response.reasoning_summary_part.added", "item_id": it["id"], "output_index": i,
					"summary_index": si, "part": map[string]any{"type": "summary_text", "text": ""}})
				for _, p := range split(text) {
					send(map[string]any{"type": "response.reasoning_summary_text.delta", "item_id": it["id"], "output_index": i,
						"summary_index": si, "delta": p})
				}
				send(map[string]any{"type": "response.reasoning_summary_text.done", "item_id": it["id"], "output_index": i,
					"summary_index": si, "text": text})
			}
		case "message":
			text := it["content"].([]any)[0].(map[string]any)["text"].(string)
			for _, p := range split(text) {
				send(map[string]any{"type": "response.output_text.delta", "item_id": it["id"], "output_index": i,
					"content_index": 0, "delta": p})
			}
		case "function_call":
			for _, p := range split(it["arguments"].(string)) {
				send(map[string]any{"type": "response.function_call_arguments.delta", "item_id": it["id"], "output_index": i,
					"delta": p})
			}
		}
		done := map[string]any{}
		for k, v := range it {
			done[k] = v
		}
		done["status"] = "completed"
		send(map[string]any{"type": "response.output_item.done", "output_index": i, "item": done})
	}
	send(map[string]any{"type": "response.completed", "response": map[string]any{"id": id, "status": "completed",
		"usage": map[string]any{"input_tokens": 100, "input_tokens_details": map[string]any{"cached_tokens": 0},
			"output_tokens": 20, "output_tokens_details": map[string]any{"reasoning_tokens": 5}, "total_tokens": 120}}})
}

// split cuts text into a few pieces, so that the client sees real deltas.
func split(s string) []string {
	if len(s) < 4 {
		return []string{s}
	}
	third := len(s) / 3
	return []string{s[:third], s[third : 2*third], s[2*third:]}
}

// shellCall builds a call to the shell tool the request offers, with its own argument shape.
func shellCall(tools []json.RawMessage, cmd string) (string, string) {
	names := map[string]bool{}
	for _, t := range tools {
		var x struct {
			Name string `json:"name"`
		}
		json.Unmarshal(t, &x)
		names[x.Name] = true
	}
	var args any
	name := ""
	switch {
	case names["exec_command"]:
		name, args = "exec_command", map[string]any{"cmd": cmd}
	case names["shell_command"]:
		name, args = "shell_command", map[string]any{"command": cmd}
	default:
		name, args = "shell", map[string]any{"command": []string{"bash", "-lc", cmd}}
	}
	b, _ := json.Marshal(args)
	return name, string(b)
}

func script(req request, n int64) []item {
	last := ""
	if len(req.Input) > 0 {
		last = string(req.Input[len(req.Input)-1])
	}
	all := ""
	for _, in := range req.Input {
		all += string(in)
	}
	msg := func(text string) item {
		return item{"type": "message", "id": fmt.Sprintf("msg_slice_%02d", n), "role": "assistant",
			"content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}}
	}
	switch {
	case strings.Contains(all, `"function_call_output"`):
		return []item{msg("The file now says hello.")}
	case strings.Contains(last, "SLICE") && len(req.Tools) > 0:
		name, args := shellCall(req.Tools, "echo hello > greeting.txt")
		return []item{
			{"type": "reasoning", "id": fmt.Sprintf("rs_slice_%02d", n),
				"summary":           []any{map[string]any{"type": "summary_text", "text": "Writing a greeting with echo."}},
				"encrypted_content": "c3ludGhldGljLWVuY3J5cHRlZC1yZWFzb25pbmc="},
			msg("Let me write it."),
			{"type": "function_call", "id": fmt.Sprintf("fc_slice_%02d", n), "call_id": "call_slice_01", "name": name,
				"arguments": args},
		}
	}
	return []item{msg("ok")}
}
