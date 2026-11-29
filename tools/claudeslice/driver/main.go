// Command driver runs a real Claude Code against the fake model (../fakemodel) in stream-json mode, for one
// turn: it sends a prompt, allows the one permission request, and records every line in both directions,
// then copies the session's transcript. It is meant to run in a throwaway container (../run.sh).
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// promptUUID is the synthetic uuid the driver gives its prompt, to see whether the transcript keeps it.
const promptUUID = "00000000-0000-4000-8000-000000000001"

type line struct {
	Dir  string          `json:"dir"` // "in": written to Claude Code; "out": read from it
	Line json.RawMessage `json:"line"`
}

func main() {
	out := os.Args[1]
	cmd := exec.Command("claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--include-partial-messages", "--permission-prompt-tool", "stdio", "--model", "claude-sonnet-4-5")
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	rec, _ := os.Create(filepath.Join(out, "stream.jsonl"))
	defer rec.Close()
	var mu sync.Mutex
	write := func(dir string, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		l, _ := json.Marshal(line{Dir: dir, Line: b})
		rec.Write(append(l, '\n'))
	}
	send := func(v any) {
		b, _ := json.Marshal(v)
		write("in", b)
		stdin.Write(append(b, '\n'))
	}
	send(map[string]any{"type": "user", "parent_tool_use_id": nil, "session_id": "", "uuid": promptUUID,
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "SLICE: print hello with echo"}}}})
	done := make(chan struct{})
	var session string
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			b := append([]byte{}, sc.Bytes()...)
			write("out", b)
			var m struct {
				Type      string `json:"type"`
				SessionID string `json:"session_id"`
				RequestID string `json:"request_id"`
				Request   struct {
					Subtype string          `json:"subtype"`
					Input   json.RawMessage `json:"input"`
				} `json:"request"`
			}
			if json.Unmarshal(b, &m) != nil {
				continue
			}
			if m.SessionID != "" {
				session = m.SessionID
			}
			switch {
			case m.Type == "control_request" && m.Request.Subtype == "can_use_tool":
				send(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success",
					"request_id": m.RequestID, "response": map[string]any{"behavior": "allow", "updatedInput": m.Request.Input}}})
			case m.Type == "result":
				stdin.Close()
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(180 * time.Second):
		cmd.Process.Kill()
		log.Fatal("driver: timed out")
	}
	cmd.Wait()
	if session == "" {
		log.Fatal("driver: no session id")
	}
	matches, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude", "projects", "*", session+".jsonl"))
	if len(matches) != 1 {
		log.Fatalf("driver: transcript for %s: %v", session, matches)
	}
	src, _ := os.Open(matches[0])
	defer src.Close()
	dst, _ := os.Create(filepath.Join(out, "transcript.jsonl"))
	defer dst.Close()
	io.Copy(dst, src)
	fmt.Println("driver: session", session)
}
