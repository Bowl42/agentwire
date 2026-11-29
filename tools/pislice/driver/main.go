// Command driver runs a real pi in RPC mode against the fake model (../fakemodel) for one prompt: it reads
// the session's state, sends the prompt, waits until pi settles, reads the session's entries, and records
// every record in both directions, then copies the session file. It is meant to run in a throwaway
// container (../run.sh).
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

type line struct {
	Dir  string          `json:"dir"` // "in": written to pi; "out": read from it
	Line json.RawMessage `json:"line"`
}

type record struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

func main() {
	out := os.Args[1]
	cmd := exec.Command("pi", "--mode", "rpc", "--provider", "slice", "--model", "slice-model", "--thinking", "low")
	cmd.Stderr = os.Stderr
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		log.Fatal(err)
	}
	rec, _ := os.Create(filepath.Join(out, "rpc.jsonl"))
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
	recs := make(chan record, 1024)
	go func() {
		defer close(recs)
		r := bufio.NewReader(stdout)
		for {
			b, err := r.ReadBytes('\n') // split on LF only (docs/rpc.md, framing)
			if len(b) > 0 {
				b = append([]byte{}, b[:len(b)-1]...)
				write("out", b)
				var x record
				if json.Unmarshal(b, &x) == nil {
					recs <- x
				}
			}
			if err != nil {
				return
			}
		}
	}()
	timeout := time.After(180 * time.Second)
	next := func() record {
		select {
		case x, ok := <-recs:
			if !ok {
				log.Fatal("driver: pi closed its output")
			}
			return x
		case <-timeout:
			cmd.Process.Kill()
			log.Fatal("driver: timed out")
		}
		return record{}
	}
	await := func(id string) record {
		for {
			if x := next(); x.Type == "response" && x.ID == id {
				if !x.Success {
					log.Fatalf("driver: %s failed: %s", id, x.Data)
				}
				return x
			}
		}
	}
	send(map[string]any{"id": "state", "type": "get_state"})
	var state struct {
		SessionFile string `json:"sessionFile"`
		SessionID   string `json:"sessionId"`
	}
	json.Unmarshal(await("state").Data, &state)
	send(map[string]any{"id": "prompt", "type": "prompt", "message": "SLICE: write hello to a file"})
	await("prompt")
	for x := next(); x.Type != "agent_settled"; x = next() {
	}
	send(map[string]any{"id": "entries", "type": "get_entries"})
	await("entries")
	stdin.Close()
	cmd.Wait()
	src, err := os.Open(state.SessionFile)
	if err != nil {
		log.Fatalf("driver: session file %q: %v", state.SessionFile, err)
	}
	defer src.Close()
	dst, _ := os.Create(filepath.Join(out, "session.jsonl"))
	defer dst.Close()
	io.Copy(dst, src)
	fmt.Println("driver: session", state.SessionID, "file", state.SessionFile)
}
