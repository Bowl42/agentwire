// Command driver runs a real ACP agent (agy acp) against the fake model (../fakemodel) as an ACP client:
// it initializes, opens a session, sends one prompt, answers the agent's permission and question requests,
// then loads the session again to record its replay. It records every message in both directions. It is
// meant to run in a throwaway container (../run.sh).
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

type line struct {
	From    string          `json:"from"` // "client": written to the agent; "agent": read from it
	Message json.RawMessage `json:"message"`
}

type msg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func main() {
	out := os.Args[1]
	cmd := exec.Command("agy", "acp", "--disable-telemetry")
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	rec, _ := os.Create(filepath.Join(out, "acp.jsonl"))
	defer rec.Close()
	var mu sync.Mutex
	write := func(from string, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		l, _ := json.Marshal(line{From: from, Message: b})
		rec.Write(append(l, '\n'))
	}
	send := func(v any) {
		b, _ := json.Marshal(v)
		write("client", b)
		stdin.Write(append(b, '\n'))
	}
	msgs := make(chan msg, 1024)
	go func() {
		defer close(msgs)
		r := bufio.NewReader(stdout)
		for {
			b, err := r.ReadBytes('\n')
			if len(b) > 1 {
				b = b[:len(b)-1]
				write("agent", append([]byte{}, b...))
				var m msg
				if json.Unmarshal(b, &m) == nil {
					msgs <- m
				}
			}
			if err != nil {
				return
			}
		}
	}()
	timeout := time.After(180 * time.Second)
	answer := func(m msg) {
		switch m.Method {
		case "session/request_permission":
			var p struct {
				Options []struct {
					OptionID string `json:"optionId"`
					Kind     string `json:"kind"`
				} `json:"options"`
			}
			json.Unmarshal(m.Params, &p)
			opt := ""
			for _, o := range p.Options {
				if o.Kind == "allow_once" && opt == "" {
					opt = o.OptionID
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": opt}}})
		case "elicitation/create":
			var p struct {
				RequestedSchema struct {
					Properties map[string]struct {
						Type  string   `json:"type"`
						Enum  []string `json:"enum"`
						OneOf []struct {
							Const string `json:"const"`
						} `json:"oneOf"`
						Items struct {
							Enum []string `json:"enum"`
						} `json:"items"`
					} `json:"properties"`
				} `json:"requestedSchema"`
			}
			json.Unmarshal(m.Params, &p)
			content := map[string]any{}
			for k, s := range p.RequestedSchema.Properties {
				switch {
				case len(s.Enum) > 0:
					content[k] = s.Enum[0]
				case len(s.OneOf) > 0:
					content[k] = s.OneOf[0].Const
				case s.Type == "array" && len(s.Items.Enum) > 0:
					content[k] = []string{s.Items.Enum[0]}
				case s.Type == "boolean":
					content[k] = true
				default:
					content[k] = "Yes"
				}
			}
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"action": "accept", "content": content}})
		default:
			send(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
		}
	}
	await := func(id string) msg {
		for {
			select {
			case m, ok := <-msgs:
				if !ok {
					log.Fatal("driver: the agent closed its output")
				}
				if m.Method == "" && string(m.ID) == id {
					if m.Error != nil {
						log.Fatalf("driver: request %s failed: %s", id, m.Error)
					}
					return m
				}
				if m.Method != "" && m.ID != nil {
					answer(m)
				}
			case <-timeout:
				cmd.Process.Kill()
				log.Fatal("driver: timed out")
			}
		}
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1,
		"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false,
			"elicitation": map[string]any{"form": map[string]any{}}},
		"clientInfo": map[string]any{"name": "agentwire-slice", "version": "0.0.0"}}})
	await("1")
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": "/work", "mcpServers": []any{}}})
	var started struct {
		SessionID string `json:"sessionId"`
	}
	json.Unmarshal(await("2").Result, &started)
	send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{
		"sessionId": started.SessionID, "messageId": "00000000-0000-4000-8000-0000000000e1",
		"prompt": []any{map[string]any{"type": "text", "text": "SLICE: write hello to a file"}}}})
	await("3")
	send(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/load", "params": map[string]any{
		"sessionId": started.SessionID, "cwd": "/work", "mcpServers": []any{}}})
	await("4")
	time.Sleep(time.Second) // replayed updates may trail the response
	stdin.Close()
	cmd.Process.Kill()
	cmd.Wait()
	fmt.Println("driver: session", started.SessionID)
}
