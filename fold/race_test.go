package fold

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

// TestConcurrentFolders folds many logs at once, over different entity kinds, so that `go test -race`
// finds any state shared between folders (spec/neutral.md §22: reducers are independent values).
func TestConcurrentFolders(t *testing.T) {
	updates := []string{
		`{"sessionUpdate":"user_message","messageId":"n:m%d","content":[{"kind":"part","part":{"type":"text","text":"x"}}]}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"n:c%d","status":"pending","input":{"a":1}}`,
		`{"sessionUpdate":"plan_update","planId":"n:p%d","type":"items","entries":[]}`,
		`{"sessionUpdate":"compaction_update","compactionId":"n:k%d","status":"in_progress"}`,
		`{"sessionUpdate":"step_update","stepId":"n:s%d","status":"pending"}`,
		`{"sessionUpdate":"request_update","requestId":"n:r%d","type":"question","revision":1,"status":"pending"}`,
	}
	var wg sync.WaitGroup
	for g := 0; g < 24; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			log := []json.RawMessage{json.RawMessage(`{"agentwire":1,"namespace":"t","sessionId":"n:s","history":"exact"}`)}
			for i := 0; i < 6; i++ {
				u := fmt.Sprintf(updates[(g+i)%len(updates)], g*10+i)
				log = append(log, json.RawMessage(fmt.Sprintf(`{"seq":"%d","update":%s}`, i+1, u)))
			}
			if _, err := Fold(log, validate.Defaults()); err != nil {
				t.Error(err)
			}
		}(g)
	}
	wg.Wait()
}
