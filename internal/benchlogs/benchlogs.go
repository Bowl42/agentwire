// Package benchlogs builds the realistic neutral logs the benchmarks run on: the four captured fixtures,
// decoded by their codecs and scaled up with fresh ids per copy, and two synthetic shapes, a large-text log
// and a log of many small chunks. Benchmarks only: building them reads the fixtures from the repository.
package benchlogs

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Bowl42/agentwire/acp"
	"github.com/Bowl42/agentwire/claudecode"
	"github.com/Bowl42/agentwire/codex"
	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/pi"
	"github.com/Bowl42/agentwire/validate"
)

// Dataset is one neutral log: its header and entries as JSON, and the same entries decoded.
type Dataset struct {
	Name    string
	Header  json.RawMessage
	Entries []json.RawMessage
	Values  []map[string]any
}

// Log is the dataset as a log: header first.
func (d Dataset) Log() []json.RawMessage { return append([]json.RawMessage{d.Header}, d.Entries...) }

// target is the JSON size a fixture is scaled up to.
const target = 8 << 20

// Root is the repository root, relative to the directory the benchmark runs in.
var Root = "../"

func fixtures() string { return Root + "conformance/codecs/" }

func lines(path string) [][]byte {
	f, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	var out [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<26)
	for sc.Scan() {
		out = append(out, append([]byte{}, sc.Bytes()...))
	}
	return out
}

// Datasets builds the benchmark logs: the four captured fixtures, decoded by their codecs and scaled up,
// and two synthetic shapes, a large-text log and a log of many small chunks.
func Datasets() []Dataset {
	var out []Dataset
	add := func(name string, log []json.RawMessage, err error) {
		if err != nil {
			panic(fmt.Sprintf("%s: %v", name, err))
		}
		out = append(out, scale(name, log))
	}
	{
		var in []claudecode.Line
		for _, l := range lines(fixtures() + "claude-code/turn-tool-permission/stream.jsonl") {
			var x claudecode.Line
			json.Unmarshal(l, &x)
			in = append(in, x)
		}
		log, err := claudecode.Codec{}.DecodeStream(in)
		add("claude-code", log, err)
	}
	{
		var in []json.RawMessage
		for _, l := range lines(fixtures() + "codex/turn-approval-steer/rollout.jsonl") {
			in = append(in, l)
		}
		log, err := codex.Codec{}.DecodeRollout(in)
		add("codex", log, err)
	}
	{
		var in []json.RawMessage
		for _, l := range lines(fixtures() + "pi/turn-tool-context-edit/session.jsonl") {
			in = append(in, l)
		}
		log, err := pi.Codec{Profile: "pi-coding-agent@1.6.1"}.DecodeSession(in)
		add("pi", log, err)
	}
	{
		var in []acp.Message
		for _, l := range lines(fixtures() + "acp/slice-turn/acp.jsonl") {
			var x acp.Message
			json.Unmarshal(l, &x)
			in = append(in, x)
		}
		log, err := acp.Codec{}.Decode(in)
		add("acp", log, err)
	}
	out = append(out, finish("large-text", largeText()), finish("small-chunks", smallChunks()))
	return out
}

// scale repeats a log's entries until it reaches the target size, giving every copy its own ids, so the
// fold sees new entities, not the same ones again.
func scale(name string, log []json.RawMessage) Dataset {
	var vals []map[string]any
	for _, e := range log[1:] {
		v, _ := native.Decode(e)
		vals = append(vals, v.(map[string]any))
	}
	ids := map[string]bool{}
	var collect func(v any)
	collect = func(v any) {
		switch x := v.(type) {
		case string:
			if (strings.HasPrefix(x, "n:") || strings.HasPrefix(x, "d:")) && validate.Id(x) == nil {
				ids[x] = true
			}
		case map[string]any:
			for _, y := range x {
				collect(y)
			}
		case []any:
			for _, y := range x {
				collect(y)
			}
		}
	}
	for _, v := range vals {
		collect(v["update"])
		collect(v["turnId"])
	}
	size := 0
	for _, e := range log[1:] {
		size += len(e)
	}
	copies := target/size + 1
	var entries []map[string]any
	for k := 0; k < copies; k++ {
		remap := func(s string) string {
			if !ids[s] || k == 0 {
				return s
			}
			if strings.HasPrefix(s, "d:") {
				return fold.DeriveID("wirebench", s, k)
			}
			return s + "~" + strconv.Itoa(k)
		}
		for _, v := range vals {
			c := rewrite(v, remap).(map[string]any)
			entries = append(entries, c)
		}
	}
	return finish(name, append([]json.RawMessage{log[0]}, encodeAll(entries)...))
}

func rewrite(v any, f func(string) string) any {
	switch x := v.(type) {
	case string:
		return f(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, y := range x {
			out[k] = rewrite(y, f)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			out[i] = rewrite(y, f)
		}
		return out
	}
	return v
}

func encodeAll(vals []map[string]any) []json.RawMessage {
	out := make([]json.RawMessage, len(vals))
	for i, v := range vals {
		v["seq"] = strconv.Itoa(i + 1)
		out[i] = native.Encode(v)
	}
	return out
}

// finish renumbers a log's entries and keeps both forms.
func finish(name string, log []json.RawMessage) Dataset {
	d := Dataset{Name: name, Header: log[0]}
	for i, e := range log[1:] {
		v, err := native.Decode(e)
		if err != nil {
			panic(err)
		}
		m := v.(map[string]any)
		m["seq"] = strconv.Itoa(i + 1)
		d.Values = append(d.Values, m)
		d.Entries = append(d.Entries, native.Encode(m))
	}
	return d
}

const header = `{"agentwire":1,"namespace":"bench","sessionId":"n:bench","history":"exact"}`

// words is synthetic prose: varied enough that compression is not trivial.
func words(n int, seed int) string {
	vocab := strings.Fields("the a codec reads each line of the log and folds entries into state while the model " +
		"answers with text that names files functions errors tests results and plans for the next step")
	var b strings.Builder
	x := uint32(seed*2654435761 + 1)
	for b.Len() < n {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b.WriteString(vocab[int(x)%len(vocab)])
		b.WriteByte(' ')
	}
	return b.String()[:n]
}

// largeText is 20 turns, each answered with one 256 KiB message.
func largeText() []json.RawMessage {
	log := []json.RawMessage{json.RawMessage(header)}
	add := func(s string) { log = append(log, json.RawMessage(`{"seq":"0","update":`+s+`}`)) }
	for t := 1; t <= 20; t++ {
		turn, user, step, msg := fmt.Sprintf("n:t%d", t), fmt.Sprintf("n:u%d", t), fmt.Sprintf("n:s%d", t), fmt.Sprintf("n:a%d", t)
		text, _ := json.Marshal(words(256<<10, t))
		ask, _ := json.Marshal(words(200, -t))
		add(`{"sessionUpdate":"turn_update","turnId":"` + turn + `","status":"running","promptMessageId":"` + user + `"}`)
		add(`{"sessionUpdate":"user_message","messageId":"` + user + `","content":[{"kind":"part","part":{"type":"text","text":` + string(ask) + `}}],"delivery":"prompt","deliveryState":"delivered"}`)
		add(`{"sessionUpdate":"step_update","stepId":"` + step + `","turnId":"` + turn + `","status":"running"}`)
		add(`{"sessionUpdate":"agent_message","messageId":"` + msg + `","stepId":"` + step + `","status":"final","content":[{"kind":"part","part":{"type":"text","text":` + string(text) + `}}]}`)
		add(`{"sessionUpdate":"step_update","stepId":"` + step + `","status":"completed","output":[{"ref":{"kind":"message","id":"` + msg + `"}}]}`)
		add(`{"sessionUpdate":"turn_update","turnId":"` + turn + `","status":"completed","stopReason":"end_turn"}`)
	}
	return log
}

// smallChunks is one long streamed answer: 200,000 deltas of 8 bytes.
func smallChunks() []json.RawMessage {
	log := []json.RawMessage{json.RawMessage(header)}
	add := func(s string) { log = append(log, json.RawMessage(`{"seq":"0","turnId":"n:t1","update":`+s+`}`)) }
	add(`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"running","promptMessageId":"n:u1"}`)
	add(`{"sessionUpdate":"user_message","messageId":"n:u1","content":[{"kind":"part","part":{"type":"text","text":"go"}}],"delivery":"prompt","deliveryState":"delivered"}`)
	add(`{"sessionUpdate":"step_update","stepId":"n:s1","turnId":"n:t1","status":"running"}`)
	add(`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","content":{"kind":"part","part":{"type":"text","text":""}}}`)
	text := words(200000*8, 7)
	for i := 0; i < 200000; i++ {
		d, _ := json.Marshal(text[i*8 : i*8+8])
		add(`{"sessionUpdate":"agent_message_chunk","messageId":"n:a1","delta":{"text":` + string(d) + `}}`)
	}
	add(`{"sessionUpdate":"step_update","stepId":"n:s1","status":"completed","output":[{"ref":{"kind":"message","id":"n:a1"}}]}`)
	add(`{"sessionUpdate":"turn_update","turnId":"n:t1","status":"completed","stopReason":"end_turn"}`)
	return log
}

// JSONBytes is the dataset's JSON form as stored: one entry per line, header first.
func (d Dataset) JSONBytes() []byte {
	var b bytes.Buffer
	b.Write(d.Header)
	b.WriteByte('\n')
	for _, e := range d.Entries {
		b.Write(e)
		b.WriteByte('\n')
	}
	return b.Bytes()
}
