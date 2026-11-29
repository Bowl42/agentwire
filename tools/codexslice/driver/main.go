// Command driver runs a real Codex app-server against the fake model (../fakemodel) for one turn: it starts
// a thread and a turn, steers the turn while the command approval is pending, accepts the approval, and
// records every message in both directions, then copies the thread's rollout file. It is meant to run in a
// throwaway container (../run.sh).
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

// Synthetic ids the driver gives its messages, to see whether app-server items and the rollout keep them.
const (
	promptID = "00000000-0000-4000-8000-0000000000c1"
	steerID  = "00000000-0000-4000-8000-0000000000c2"
)

type line struct {
	Dir  string          `json:"dir"` // "in": written to the app-server; "out": read from it
	Line json.RawMessage `json:"line"`
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func main() {
	out := os.Args[1]
	cmd := exec.Command("codex", "app-server")
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	rec, _ := os.Create(filepath.Join(out, "appserver.jsonl"))
	defer rec.Close()
	var mu sync.Mutex
	write := func(dir string, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		l, _ := json.Marshal(line{Dir: dir, Line: b})
		rec.Write(append(l, '\n'))
	}
	send := func(v map[string]any) {
		b, _ := json.Marshal(v)
		write("in", b)
		stdin.Write(append(b, '\n'))
	}
	msgs := make(chan message, 1024)
	go func() {
		defer close(msgs)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			b := append([]byte{}, sc.Bytes()...)
			write("out", b)
			var m message
			if json.Unmarshal(b, &m) == nil {
				msgs <- m
			}
		}
	}()
	timeout := time.After(180 * time.Second)
	next := func() message {
		select {
		case m, ok := <-msgs:
			if !ok {
				log.Fatal("driver: app-server closed its output")
			}
			return m
		case <-timeout:
			cmd.Process.Kill()
			log.Fatal("driver: timed out")
		}
		return message{}
	}
	// await reads until the response to request id; server requests and notifications in between go to on.
	var on func(m message)
	await := func(id int) message {
		for {
			m := next()
			if m.Method == "" && string(m.ID) == fmt.Sprint(id) {
				if m.Error != nil {
					log.Fatalf("driver: request %d failed: %s", id, m.Error)
				}
				return m
			}
			if on != nil {
				on(m)
			}
		}
	}
	send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{
		"clientInfo":   map[string]any{"name": "agentwire-slice", "version": "0.0.0"},
		"capabilities": map[string]any{"experimentalApi": true}}})
	await(1)
	send(map[string]any{"method": "initialized"})
	send(map[string]any{"id": 2, "method": "thread/start", "params": map[string]any{
		"cwd": "/work", "approvalPolicy": "untrusted", "sandbox": "danger-full-access", "model": "slice-model"}})
	var started struct {
		Thread struct {
			ID   string `json:"id"`
			Path string `json:"path"`
		} `json:"thread"`
	}
	json.Unmarshal(await(2).Result, &started)
	send(map[string]any{"id": 3, "method": "turn/start", "params": map[string]any{"threadId": started.Thread.ID,
		"clientUserMessageId": promptID,
		"input":               []any{map[string]any{"type": "text", "text": "SLICE: write hello to a file", "text_elements": []any{}}}}})
	var turn struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	json.Unmarshal(await(3).Result, &turn)
	done := false
	steered := false
	on = func(m message) {
		switch {
		case m.Method == "item/commandExecution/requestApproval" && m.ID != nil:
			if !steered {
				steered = true
				// Steer while the approval is pending: the turn is running and waits on us.
				send(map[string]any{"id": 4, "method": "turn/steer", "params": map[string]any{"threadId": started.Thread.ID,
					"expectedTurnId": turn.Turn.ID, "clientUserMessageId": steerID,
					"input": []any{map[string]any{"type": "text", "text": "Keep the file short.", "text_elements": []any{}}}}})
			}
			send(map[string]any{"id": json.RawMessage(m.ID), "result": map[string]any{"decision": "accept"}})
		case m.Method == "turn/completed":
			done = true
		case m.ID != nil && m.Method != "":
			log.Printf("driver: unanswered server request %s", m.Method)
		}
	}
	for !done {
		on(next())
	}
	stdin.Close()
	cmd.Wait()
	path := started.Thread.Path
	if path == "" {
		matches, _ := filepath.Glob(filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "*", "*", "*", "rollout-*"+started.Thread.ID+".jsonl"))
		if len(matches) == 1 {
			path = matches[0]
		}
	}
	src, err := os.Open(path)
	if err != nil {
		log.Fatalf("driver: rollout for %s: %v", started.Thread.ID, err)
	}
	defer src.Close()
	dst, _ := os.Create(filepath.Join(out, "rollout.jsonl"))
	defer dst.Close()
	io.Copy(dst, src)
	fmt.Println("driver: thread", started.Thread.ID, "rollout", path)
}
