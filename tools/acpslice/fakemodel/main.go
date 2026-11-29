// Command fakemodel is a synthetic Gemini API (streamGenerateContent with server-sent events) for driving a
// real ACP agent in tests without an account (AGENTS.md: never drive a real agent with a real account). It
// answers every request from a fixed script and holds no credentials.
//
// The script, for requests that offer tools: a prompt containing SLICE gets a thought, text, a plan
// (update_steps) and a shell command (run_command); once the command's result is back it gets a question
// (ask_question); once the answer is back, a closing text. Requests without tools (auxiliary ones, such as
// a title) get a short text.
//
// With a second argument, each request body received is appended to that file, one per line. The bodies
// hold the agent's own instructions; they stay in the capture and only their structure reaches a fixture.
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
)

type part = map[string]any

var (
	requests *os.File
	mu       sync.Mutex
)

func main() {
	addr := "127.0.0.1:8096"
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
	http.HandleFunc("/", generate)
	log.Printf("fakemodel: listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}

type request struct {
	Contents []struct {
		Role  string            `json:"role"`
		Parts []json.RawMessage `json:"parts"`
	} `json:"contents"`
	Tools []json.RawMessage `json:"tools"`
}

func generate(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if requests != nil {
		mu.Lock()
		rec, _ := json.Marshal(map[string]any{"path": r.URL.Path, "body": json.RawMessage(body)})
		requests.Write(append(rec, '\n'))
		mu.Unlock()
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	parts := script(req)
	log.Printf("fakemodel: %s tools=%d contents=%d -> %d parts", r.URL.Path, len(req.Tools), len(req.Contents), len(parts))
	w.Header().Set("Content-Type", "text/event-stream")
	f, _ := w.(http.Flusher)
	send := func(ps []part, final bool) {
		c := map[string]any{"content": map[string]any{"role": "model", "parts": ps}}
		ev := map[string]any{"candidates": []any{c}, "responseId": "resp_acp_slice"}
		if final {
			c["finishReason"] = "STOP"
			ev["usageMetadata"] = map[string]any{"promptTokenCount": 100, "candidatesTokenCount": 20, "totalTokenCount": 120}
		}
		b, _ := json.Marshal(ev)
		fmt.Fprintf(w, "data: %s\n\n", b)
		if f != nil {
			f.Flush()
		}
	}
	for i, p := range parts {
		if t, ok := p["text"].(string); ok && len(t) > 6 {
			// Text and thoughts arrive in two pieces, so the client sees real deltas.
			first := map[string]any{}
			for k, v := range p {
				first[k] = v
			}
			first["text"] = t[:len(t)/2]
			delete(first, "thoughtSignature")
			send([]part{first}, false)
			rest := map[string]any{}
			for k, v := range p {
				rest[k] = v
			}
			rest["text"] = t[len(t)/2:]
			send([]part{rest}, i == len(parts)-1)
			continue
		}
		send([]part{p}, i == len(parts)-1)
	}
}

func script(req request) []part {
	if len(req.Tools) == 0 {
		return []part{{"text": "Slice"}}
	}
	var last string
	all := ""
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			all += string(p)
		}
	}
	if n := len(req.Contents); n > 0 {
		for _, p := range req.Contents[n-1].Parts {
			last += string(p)
		}
	}
	switch {
	case strings.Contains(last, `"functionResponse"`) && strings.Contains(last, `"ask_question"`):
		return []part{{"text": "The file now says hello."}}
	case strings.Contains(last, `"functionResponse"`) && strings.Contains(last, `"run_command"`):
		return []part{{"functionCall": map[string]any{"name": "ask_question", "args": map[string]any{
			"questions": []any{map[string]any{"question": "Keep the file?", "options": []any{"Yes", "No"}}}}}}}
	case strings.Contains(all, "SLICE"):
		return []part{
			{"text": "The user wants a greeting written; a shell command will do.", "thought": true,
				"thoughtSignature": "c3ludGhldGljLXNpZ25hdHVyZQ=="},
			{"text": "Writing it now."},
			{"functionCall": map[string]any{"name": "update_steps", "args": map[string]any{"steps": []any{
				map[string]any{"title": "Write the file", "status": "in_progress"},
				map[string]any{"title": "Confirm with the user", "status": "pending"}}}}},
			{"functionCall": map[string]any{"name": "run_command", "args": map[string]any{
				"CommandLine": "echo hello > greeting.txt", "WaitMsBeforeAsync": 5000, "toolSummary": "Write the greeting"}}},
		}
	}
	return []part{{"text": "ok"}}
}
