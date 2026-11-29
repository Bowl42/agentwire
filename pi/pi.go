// Package pi is the pi codec (spec/codecs.md §5). It decodes pi's RPC mode (the records a client and pi
// exchanged) and its session files into neutral logs.
//
// This is the first slice, verified against a real pi 1.6.1 driven by a synthetic model (tools/pislice). It
// maps the system, user, assistant and tool-result messages pi's RPC events and session entries carry (the
// same objects in both forms), the steps and turns they make, tool runs, and context edits. Lines it does
// not map are kept as raw updates; branches of the session tree are not decoded yet, and a file holding
// them is labelled partial.
package pi

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/validate"
)

// Name is the codec's name in neutral logs.
const Name = "pi"

// Version is this codec's version, written into log headers.
const Version = "0.1.0"

// Codec decodes pi sessions into neutral logs.
type Codec struct {
	// Namespace is the log store namespace the decoded log belongs to (spec/neutral.md §2.1); Name when empty.
	Namespace string
	// Limits bound the input and what the codec keeps (validate.Defaults when zero).
	Limits validate.Limits
	// Profile names a pi version and configuration the host vouches for (spec/codecs.md §5.5).
	Profile string
}

// profiles are the pi versions and configurations verified like the slice (spec/codecs.md §5.5).
var profiles = map[string]bool{"pi-coding-agent@1.6.1": true}

// limits are the Limits given, checked, or the defaults; it also refuses an unknown profile.
func (c Codec) limits() (validate.Limits, error) {
	if c.Profile != "" && !profiles[c.Profile] {
		return validate.Limits{}, fmt.Errorf("pi: unknown compatibility profile %q", c.Profile)
	}
	if c.Limits == (validate.Limits{}) {
		return validate.Defaults(), nil
	}
	if err := c.Limits.CheckBounds(); err != nil {
		return validate.Limits{}, fmt.Errorf("pi: limits: %w", err)
	}
	return c.Limits, nil
}

// Line is one RPC record as the client saw it: Dir "in" for what the client wrote, "out" for what pi wrote.
type Line struct {
	Dir  string          `json:"dir"`
	Line json.RawMessage `json:"line"`
}

type obj = native.Obj

var (
	str  = native.Str
	list = native.List
	o    = native.O
)

// origins maps pi's api names to modelwire dialects (spec/codecs.md §5.6).
var origins = map[string]string{"anthropic-messages": "anthropic.messages"}

func origin(api string) string {
	if d, ok := origins[api]; ok {
		return d
	}
	return "pi:" + api
}

// target is what a session entry stored, for context edits (spec/codecs.md §5.5).
type target struct {
	kind   string   // message, toolCall or assistant
	id     string   // the entity
	blocks []string // an assistant message's block entities
	calls  []string // an assistant message's tool calls
	result obj      // a tool result as the model received it
}

type builder struct {
	c      Codec
	lim    validate.Limits
	log    *native.Log
	source string

	session string
	partial bool
	started bool // a message was seen
	leading bool // the first message was pi's system message
	at      string

	// The replayed system prompt and tools (spec/codecs.md §5.1).
	contents []string
	sections []string
	section  map[string]string
	tools    []string
	tool     map[string]obj

	seen map[string]int // role and timestamp -> messages with them so far

	turn   string
	last   string // the last assistant message's stopReason
	inputs []any
	live   *liveMessage // the assistant message being streamed

	entries map[string]target       // entry id -> what it stored
	digests map[[32]byte]*objTarget // message object -> what it gave (live, for get_entries)
	pending []obj                   // live context edits waiting for their target
}

type liveMessage struct {
	id      string
	started map[int]string // block index -> chunk kind opened
	blocks  map[int]bool   // every block index started, tool calls included
}

func newBuilder(c Codec, lim validate.Limits, source string) *builder {
	return &builder{c: c, lim: lim, log: native.NewLog(lim), source: source, section: map[string]string{},
		tool: map[string]obj{}, seen: map[string]int{}, entries: map[string]target{},
		digests: map[[32]byte]*objTarget{}}
}

func (b *builder) add(u obj) { b.log.Add(u, native.Meta{At: b.at, TurnID: b.turn}) }

func (b *builder) raw(typ string, data any, affects bool) {
	b.log.Add(obj{"sessionUpdate": "raw", "codec": Name, "type": typ, "data": data},
		native.Meta{At: b.at, TurnID: b.turn, NoHistory: !affects})
}

func (b *builder) loss(kind, detail string, refs ...obj) {
	u := obj{"sessionUpdate": "loss", "kind": kind, "detail": detail}
	if len(refs) > 0 {
		var rs []any
		for _, r := range refs {
			rs = append(rs, r)
		}
		u["refs"] = rs
	}
	b.add(u)
}

func (b *builder) result() ([]json.RawMessage, error) {
	if b.session == "" {
		return nil, errors.New("pi: no session id")
	}
	h := obj{"agentwire": 1, "namespace": b.namespace(), "sessionId": nativeID("session", b.session), "codec": Name,
		"codecVersion": Version, "source": b.source, "history": "exact"}
	if b.partial {
		h["history"] = "partial"
	}
	if b.leading && profiles[b.c.Profile] {
		// The host vouches for its pi, and the log holds the leading system message: the system messages
		// give the prompt and tools it sends (spec/codecs.md §5.5).
		h["unreported"] = []any{}
	}
	log, err := b.log.With(h)
	if err != nil {
		return nil, fmt.Errorf("pi: %w", err)
	}
	return log, nil
}

func (b *builder) namespace() string {
	if b.c.Namespace == "" {
		return Name
	}
	return b.c.Namespace
}

func nativeID(kind, id string) string {
	if s := "n:" + id; validate.Id(s) == nil {
		return s
	}
	return fold.DeriveID(Name, kind, id)
}

// messageID derives a message's id (spec/codecs.md §5.1): session, role, timestamp, ordinal among the log's
// earlier messages with that role and timestamp, wherever they stand.
func (b *builder) messageID(m obj) string {
	role := str(m["role"])
	ts := fmt.Sprint(m["timestamp"])
	key := role + "\x00" + ts
	n := b.seen[key]
	b.seen[key] = n + 1
	b.bound()
	return fold.DeriveID(Name, "message", b.session, role, ts, n)
}

// objTarget is what the messages with one object gave; more than one makes the object ambiguous.
type objTarget struct {
	t        target
	n        int
	reported bool
}

// bound checks what identity tracking keeps against the tombstone bound.
func (b *builder) bound() {
	if int64(len(b.seen)+len(b.entries)+len(b.digests)) > b.lim.Tombstones {
		b.log.Fail(errors.New("identity records over the tombstone bound"))
	}
}

func blockID(message string, index int) string { return fold.DeriveID(Name, "message", message, index) }

func stepID(session, message string) string { return fold.DeriveID(Name, "step", session, message) }

func digest(m obj) [32]byte {
	c, err := jcs.Value(m)
	if err != nil {
		return sha256.Sum256(native.Encode(m))
	}
	return sha256.Sum256(c)
}

// remember records what a message gave, by its entry id where known, and by its object for a later
// get_entries; both within the tombstone bound.
func (b *builder) remember(entry string, m obj, t target) {
	if entry != "" {
		b.entries[entry] = t
	}
	if d := b.digests[digest(m)]; d != nil {
		d.n++ // identical objects: get_entries cannot tell them apart
	} else {
		b.digests[digest(m)] = &objTarget{t: t, n: 1}
	}
	b.bound()
}

// message applies one message object, from a message_end or a message entry (the same objects).
func (b *builder) message(m obj, entry string, order []string) {
	if !b.started {
		b.started, b.leading = true, m["role"] == "system"
	}
	nat := func(u obj) {
		if entry != "" {
			u["native"] = obj{"codec": Name, "id": entry}
		}
	}
	switch str(m["role"]) {
	case "system":
		b.systemMessage(m, order)
	case "user":
		id := b.messageID(m)
		u := obj{"sessionUpdate": "user_message", "messageId": id, "content": b.content(id, m["content"]),
			"deliveryState": "delivered", "source": "user"}
		if b.turn == "" {
			b.turn = fold.DeriveID(Name, "turn", b.session, id)
			b.add(obj{"sessionUpdate": "turn_update", "turnId": b.turn, "status": "running", "promptMessageId": id})
			u["delivery"] = "prompt"
		} else {
			u["delivery"] = "steer" // a user message inside a run was steered in (spec/codecs.md §5.4)
		}
		nat(u)
		b.add(u)
		b.input(obj{"ref": obj{"kind": "message", "id": id}})
		b.remember(entry, m, target{kind: "message", id: id})
	case "assistant":
		b.assistant(m, entry)
	case "toolResult":
		id := nativeID("toolCall", str(m["toolCallId"]))
		status := "completed"
		if m["isError"] == true {
			status = "failed"
		}
		res := obj{"call_id": str(m["toolCallId"]), "content": parts(list(m["content"]), "")}
		if m["isError"] == true {
			res["is_error"] = true
		}
		u := obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": status, "result": res,
			"resultDelivery": "delivered"}
		if d, ok := m["durationMs"].(json.Number); ok {
			u["durationMs"] = d
		}
		b.add(u)
		b.input(obj{"ref": obj{"kind": "toolCall", "id": id}})
		b.remember(entry, m, target{kind: "toolCall", id: id, result: res})
	default:
		b.raw("message/"+str(m["role"]), m, true) // custom, bashExecution, summaries: not mapped yet
	}
}

// input queues a HistoryRef for the next step's inputs, within the list-entry bound.
func (b *builder) input(ref obj) {
	b.inputs = append(b.inputs, ref)
	if int64(len(b.inputs)) > b.lim.ListEntries {
		b.log.Fail(fmt.Errorf("%d inputs before one step, over the list-entry bound", len(b.inputs)))
	}
}

// content maps a user message's content to content entries; text and images map, anything else is kept
// raw with a loss.
func (b *builder) content(message string, c any) []any {
	if s, ok := c.(string); ok {
		return []any{obj{"kind": "part", "part": obj{"type": "text", "text": s}}}
	}
	var out []any
	for _, p := range parts(list(c), "") {
		out = append(out, obj{"kind": "part", "part": p})
	}
	for _, x := range list(c) {
		if t := str(o(x)["type"]); t != "text" && t != "image" {
			b.raw("content", x, true)
			b.loss("dropped", "content of type "+t+" is not mapped", obj{"kind": "message", "id": message})
		}
	}
	return out
}

// parts maps pi content blocks to modelwire Parts (spec/codecs.md §5.6); tool calls are left out (they are
// entities of their own).
func parts(blocks []any, api string) []any {
	var out []any
	for _, x := range blocks {
		blk := o(x)
		switch str(blk["type"]) {
		case "text":
			p := obj{"type": "text", "text": str(blk["text"])}
			if s := str(blk["textSignature"]); s != "" {
				p["signature"], p["origin"] = s, origin(api)
			}
			out = append(out, p)
		case "thinking":
			r := obj{"text": str(blk["thinking"])}
			p := obj{"type": "reasoning", "reasoning": r}
			if s := str(blk["thinkingSignature"]); s != "" {
				if blk["redacted"] == true {
					r["encrypted"] = s
				} else {
					p["signature"] = s
				}
				p["origin"] = origin(api)
			}
			out = append(out, p)
		case "image":
			out = append(out, obj{"type": "image", "media": obj{"mime_type": str(blk["mimeType"]), "data": str(blk["data"])}})
		}
	}
	return out
}

// assistant applies a final assistant message: its step, with the inputs before it, its blocks, and the
// step's end (spec/codecs.md §5.1, §5.5).
func (b *builder) assistant(m obj, entry string) {
	var id string
	if b.live != nil {
		id = b.live.id // the id its message_start took
		b.live = nil
	} else {
		id = b.messageID(m)
		b.openStep(id, m)
	}
	sid := stepID(b.session, id)
	api := str(m["api"])
	var output []any
	var blocks, calls []string
	for i, x := range list(m["content"]) {
		blk := o(x)
		switch str(blk["type"]) {
		case "toolCall":
			cid := nativeID("toolCall", str(blk["id"]))
			mp := obj{"type": "tool_call", "tool_call": obj{"id": str(blk["id"]), "name": str(blk["name"]), "arguments": nil},
				"origin": origin(api)}
			u := obj{"sessionUpdate": "tool_call_update", "toolCallId": cid, "name": str(blk["name"]), "stepId": sid,
				"status": "pending", "input": blk["arguments"], "modelPart": mp}
			toolDetail(u, str(blk["name"]), o(blk["arguments"]))
			if blk["argumentsError"] != nil {
				u["status"] = "failed"
				u["extra"] = obj{Name: obj{"argumentsError": blk["argumentsError"]}}
			}
			b.add(u)
			output = append(output, obj{"ref": obj{"kind": "toolCall", "id": cid}})
			calls = append(calls, cid)
		case "text", "thinking":
			kind := "agent_message"
			if blk["type"] == "thinking" {
				kind = "agent_thought"
			}
			bid := blockID(id, i)
			b.add(obj{"sessionUpdate": kind, "messageId": bid, "stepId": sid, "status": "final", "content": []any{
				obj{"kind": "part", "part": parts([]any{blk}, api)[0]}}})
			output = append(output, obj{"ref": obj{"kind": "message", "id": bid}})
			blocks = append(blocks, bid)
		default:
			b.raw("content", blk, true)
		}
	}
	stop := str(m["stopReason"])
	u := obj{"sessionUpdate": "step_update", "stepId": sid, "status": "completed", "output": output,
		"stopReason": stepStop(stop), "stopDetail": stop}
	if us := usage(o(m["usage"])); us != nil {
		u["usage"] = us
	}
	if entry != "" {
		u["native"] = obj{"codec": Name, "id": entry}
	}
	b.add(u)
	b.remember(entry, m, target{kind: "assistant", id: sid, blocks: blocks, calls: calls})
	b.last = stop
}

// openStep starts the step of an assistant message, with the inputs since the last one.
func (b *builder) openStep(id string, m obj) {
	u := obj{"sessionUpdate": "step_update", "stepId": stepID(b.session, id), "status": "running"}
	if b.turn != "" {
		u["turnId"] = b.turn
	}
	if r := str(m["responseId"]); r != "" {
		u["responseId"] = r
	}
	if model := str(m["model"]); model != "" {
		u["model"] = model
	}
	if len(b.inputs) > 0 {
		u["inputs"] = b.inputs
		b.inputs = nil
	}
	b.add(u)
}

func stepStop(pi string) string {
	switch pi {
	case "stop":
		return "end"
	case "toolUse":
		return "tool_call"
	case "length":
		return "max_tokens"
	}
	return "other"
}

// turnStop is a turn's stop reason from its last assistant message (spec/codecs.md §5.2).
func turnStop(pi string) string {
	switch pi {
	case "stop", "":
		return "end_turn"
	case "length":
		return "max_tokens"
	case "error":
		return "error"
	case "aborted":
		return "cancelled"
	}
	return pi
}

// endTurn completes the open turn.
func (b *builder) endTurn(stop string) {
	if b.turn == "" {
		return
	}
	b.add(obj{"sessionUpdate": "turn_update", "turnId": b.turn, "status": "completed", "stopReason": stop})
	b.turn = ""
}

func usage(u obj) obj {
	if u == nil {
		return nil
	}
	n := func(k string) int64 {
		x, _ := u[k].(json.Number)
		v, _ := x.Int64()
		return v
	}
	out := obj{"input_tokens": n("input") + n("cacheRead") + n("cacheWrite"), "output_tokens": n("output")}
	if c := n("cacheRead"); c > 0 {
		out["cache_read_tokens"] = c
	}
	if r := n("reasoning"); r > 0 {
		out["reasoning_tokens"] = r
	}
	return out
}

// toolDetail fills a tool call's kind and detail from pi's built-in tools (spec/codecs.md §5.3).
func toolDetail(u obj, name string, in obj) {
	switch name {
	case "bash", "powershell":
		u["kind"], u["detail"] = "execute", obj{"type": "command", "command": str(in["command"])}
	case "read":
		d := obj{"type": "read", "path": str(in["path"])}
		if v, ok := in["offset"].(json.Number); ok {
			d["line"] = v
		}
		if v, ok := in["limit"].(json.Number); ok {
			d["limit"] = v
		}
		u["kind"], u["detail"] = "read", d
	case "edit", "write":
		u["kind"], u["detail"] = "edit", obj{"type": "file_change"}
	case "grep":
		u["kind"], u["detail"] = "search", obj{"type": "search", "scope": "content", "query": str(in["pattern"])}
	case "find":
		u["kind"], u["detail"] = "search", obj{"type": "search", "scope": "files", "query": str(in["pattern"])}
	case "ls":
		u["kind"], u["detail"] = "read", obj{"type": "tool"}
	default:
		u["kind"], u["detail"] = "other", obj{"type": "tool"}
	}
}

// systemMessage replays a system message into the prompt and tools (spec/codecs.md §5.1): the leading one
// declares content, sections and tools; later ones add content, replace or remove sections and change the
// tools.
func (b *builder) systemMessage(m obj, order []string) {
	switch c := m["content"].(type) {
	case string:
		if c != "" {
			b.contents = append(b.contents, c)
		}
	case []any:
		var s []string
		for _, x := range c {
			s = append(s, str(o(x)["text"]))
		}
		if t := strings.Join(s, ""); t != "" {
			b.contents = append(b.contents, t)
		}
	}
	if secs := o(m["sections"]); secs != nil {
		for _, k := range order {
			v := secs[k]
			if _, known := b.section[k]; !known && v != nil {
				b.sections = append(b.sections, k)
			}
			if v == nil {
				delete(b.section, k)
				b.sections = without(b.sections, k)
			} else {
				b.section[k] = str(v)
			}
		}
	}
	for _, t := range list(m["toolsRemoved"]) {
		name := str(o(t)["name"])
		delete(b.tool, name)
		b.tools = without(b.tools, name)
	}
	for _, t := range list(m["toolsAdded"]) {
		name := str(o(t)["name"])
		if _, known := b.tool[name]; !known {
			b.tools = append(b.tools, name)
		}
		ti := obj{"name": name, "inputSchema": o(t)["parameters"]}
		if d := str(o(t)["description"]); d != "" {
			ti["description"] = d
		}
		b.tool[name] = ti
	}
	text := append([]string{}, b.contents...)
	for _, k := range b.sections {
		text = append(text, b.section[k])
	}
	tools := []any{} // always the whole current list, [] once the last is removed
	for _, n := range b.tools {
		tools = append(tools, b.tool[n])
	}
	if int64(len(b.sections)+len(b.tools)) > b.lim.ListEntries {
		b.log.Fail(errors.New("system sections and tools over the list-entry bound"))
	}
	u := obj{"sessionUpdate": "session_info_update", "systemPrompt": obj{"mode": "override",
		"content": []any{obj{"kind": "part", "part": obj{"type": "text", "text": strings.Join(text, "\n\n")}}}}}
	u["tools"] = tools
	b.add(u)
}

// keysAt returns, in written order, the keys of the object at path in a JSON document; decoding into a map
// loses that order, and pi renders a system message's sections in it.
func keysAt(raw []byte, path ...string) []string {
	for _, p := range path {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return nil
		}
		raw = m[p]
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return keys
		}
		keys = append(keys, fmt.Sprint(t))
		var skip json.RawMessage
		if d.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

func without(l []string, s string) []string {
	out := l[:0]
	for _, x := range l {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

// contextEdit applies a context_edit to what its target entry stored (spec/codecs.md §5.5).
func (b *builder) contextEdit(e obj) bool {
	t, ok := b.entries[str(e["targetId"])]
	if !ok {
		return false
	}
	rep, isNull := e["replacement"], e["replacement"] == nil
	repContent := o(rep)["content"]
	if s, ok := repContent.(string); ok {
		repContent = []any{obj{"type": "text", "text": s}}
	}
	switch t.kind {
	case "message":
		if isNull {
			b.add(obj{"sessionUpdate": "user_message", "messageId": t.id, "retracted": obj{"reason": "context_edit"}})
		} else {
			var cc []any
			for _, p := range parts(list(repContent), "") {
				cc = append(cc, obj{"kind": "part", "part": p})
			}
			// The latest edit wins: a replacement after a deletion brings the message back.
			b.add(obj{"sessionUpdate": "user_message", "messageId": t.id, "contextContent": cc, "retracted": nil})
		}
	case "toolCall":
		if isNull {
			// Dropped from context after it was delivered (neutral.md §7.5).
			b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": t.id, "contextOmitted": true})
		} else {
			// The original result with its content replaced: its call id, error flag and the rest stay.
			cr := obj{}
			for k, v := range t.result {
				cr[k] = v
			}
			cr["content"] = parts(list(repContent), "")
			// The latest edit wins: a replacement after a deletion brings the result back.
			b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": t.id, "contextResult": cr, "contextOmitted": false})
		}
	case "assistant":
		if isNull {
			// All the message made leaves the context: its blocks and its tool calls.
			for _, id := range t.blocks {
				b.add(obj{"sessionUpdate": "agent_message", "messageId": id, "retracted": obj{"reason": "context_edit"}})
			}
			for _, id := range t.calls {
				b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "retracted": obj{"reason": "context_edit"}})
			}
		} else {
			b.raw("context_edit", e, true)
			b.loss("dropped", "a replacement of an assistant message is not mapped yet", obj{"kind": "step", "id": t.id})
		}
	}
	return true
}

func parse(raw []byte, lim validate.Limits, i int) (obj, error) {
	m, err := native.Parse(raw, lim)
	if err != nil {
		return nil, fmt.Errorf("pi: line %d: %w", i, err)
	}
	return m, nil
}

// DecodeSession decodes a session file (spec/codecs.md §5.5): its header, then its entries in file order.
// Branches of the session tree are not decoded yet: a file that forks is labelled partial.
func (c Codec) DecodeSession(lines []json.RawMessage) ([]json.RawMessage, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, err
	}
	b := newBuilder(c, lim, "transcript")
	var total int64
	prev := ""
	for i, raw := range lines {
		if total += int64(len(raw)); total > lim.MemoryBudget {
			return nil, errors.New("pi: session over the memory budget")
		}
		e, err := parse(raw, lim, i)
		if err != nil {
			return nil, err
		}
		if e["type"] == "session" {
			if i != 0 {
				return nil, fmt.Errorf("pi: line %d: a second session header", i)
			}
			b.session = str(e["id"])
			u := obj{"sessionUpdate": "session_info_update", "agent": obj{"name": Name}}
			if cwd := str(e["cwd"]); cwd != "" {
				u["cwd"] = cwd
			}
			b.add(u)
			continue
		}
		if b.session == "" {
			return nil, errors.New("pi: a session file that does not start with its header")
		}
		if p := str(e["parentId"]); prev != "" && p != prev {
			b.partial = true // a fork in the tree: branches are not decoded yet
		}
		prev = str(e["id"])
		b.at = str(e["timestamp"])
		b.entry(e, raw)
		if err := b.log.Err(); err != nil {
			return nil, fmt.Errorf("pi: line %d: %w", i, err)
		}
	}
	return b.result()
}

// entry applies one session entry.
func (b *builder) entry(e obj, raw []byte) {
	switch e["type"] {
	case "message":
		m := o(e["message"])
		b.message(m, str(e["id"]), keysAt(raw, "message", "sections"))
		if m["role"] == "assistant" && m["stopReason"] != "toolUse" {
			b.endTurn(turnStop(str(m["stopReason"]))) // the run's final message (spec/codecs.md §5.2)
		}
	case "context_edit":
		if !b.contextEdit(e) {
			b.raw("context_edit", e, true)
			b.loss("unreconciled", "a context edit of an entry this log does not hold")
		}
	case "model_change":
		b.add(obj{"sessionUpdate": "config_option_update", "configOptions": []any{obj{"id": "model", "name": "Model",
			"category": "model", "type": "select", "currentValue": str(e["provider"]) + "/" + str(e["modelId"])}}})
	case "thinking_level_change":
		b.add(obj{"sessionUpdate": "config_option_update", "configOptions": []any{obj{"id": "thinking", "name": "Thinking",
			"category": "thought_level", "type": "select", "currentValue": str(e["thinkingLevel"])}}})
	case "session_info":
		if n := str(e["name"]); n != "" {
			b.add(obj{"sessionUpdate": "session_info_update", "title": n})
		} else {
			b.raw("session_info", e, false)
		}
	case "label", "custom", "usage":
		b.raw(str(e["type"]), e, false) // not model context (spec/codecs.md §5.5)
	case "compaction":
		b.partial = true // compaction is not mapped yet
		b.raw("compaction", e, true)
	default:
		b.raw(str(e["type"]), e, true) // custom messages, branch summaries: not mapped yet
	}
}

// DecodeRPC decodes an RPC session (spec/codecs.md §5.1): the records the client and pi exchanged, in the
// order they happened.
func (c Codec) DecodeRPC(lines []Line) ([]json.RawMessage, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, err
	}
	b := newBuilder(c, lim, "live")
	var total int64
	// First reading: the session id, which ids need from the first message on. No decoded line is kept.
	for i, l := range lines {
		if total += int64(len(l.Line)); total > lim.MemoryBudget {
			return nil, errors.New("pi: session over the memory budget")
		}
		m, err := parse(l.Line, lim, i)
		if err != nil {
			return nil, err
		}
		if m["type"] == "response" && m["command"] == "get_state" {
			id := str(o(m["data"])["sessionId"])
			if b.session != "" && id != b.session {
				return nil, fmt.Errorf("pi: line %d: session %s in a log of session %s", i, id, b.session)
			}
			b.session = id
		}
	}
	if b.session == "" {
		return nil, errors.New("pi: no get_state response names the session")
	}
	for i, l := range lines {
		m, _ := parse(l.Line, lim, i)
		if l.Dir == "out" {
			b.record(m, l.Line)
		}
		if err := b.log.Err(); err != nil {
			return nil, fmt.Errorf("pi: line %d: %w", i, err)
		}
	}
	for _, e := range b.pending {
		b.raw("context_edit", e, true)
		b.loss("unreconciled", "a context edit whose target no get_entries response named")
	}
	return b.result()
}

// record applies one record pi wrote.
func (b *builder) record(m obj, raw []byte) {
	switch m["type"] {
	case "response":
		if m["command"] == "get_entries" && m["success"] == true {
			b.entriesResponse(list(o(m["data"])["entries"]))
		}
	case "message_start":
		if msg := o(m["message"]); msg["role"] == "assistant" {
			id := b.messageID(msg)
			b.live = &liveMessage{id: id, started: map[int]string{}, blocks: map[int]bool{}}
			b.openStep(id, msg)
		}
	case "message_update":
		b.update(o(m["assistantMessageEvent"]))
	case "message_end":
		b.message(o(m["message"]), "", keysAt(raw, "message", "sections"))
	case "tool_execution_start":
		b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": nativeID("toolCall", str(m["toolCallId"])),
			"status": "in_progress"})
	case "tool_execution_end":
		u := obj{"sessionUpdate": "tool_call_update", "toolCallId": nativeID("toolCall", str(m["toolCallId"])),
			"status": "completed", "rawOutput": m["result"]}
		if m["isError"] == true {
			u["status"] = "failed"
		}
		if d, ok := m["durationMs"].(json.Number); ok {
			u["durationMs"] = d
		}
		if sc := o(o(m["result"])["structuredContent"]); sc != nil && m["toolName"] == "bash" {
			d := obj{"type": "command"}
			if x, ok := sc["exit_code"].(json.Number); ok {
				d["exitCode"] = x
			}
			if out := str(sc["output"]); out != "" {
				d["output"] = out
			}
			if sc["truncated"] == true {
				u["truncated"] = []any{obj{"field": "detail.output"}}
			}
			u["detail"] = d
		}
		b.add(u)
	case "entry_appended":
		e := o(m["entry"])
		if e["type"] == "context_edit" {
			if !b.contextEdit(e) {
				if len(b.pending) == 0 {
					// Until the edit is applied the projection cannot show it (spec/codecs.md §5.1).
					b.add(obj{"sessionUpdate": "session_info_update", "incomplete": true})
				}
				b.pending = append(b.pending, e)
				if int64(len(b.pending)) > b.lim.ListEntries {
					b.log.Fail(errors.New("context edits waiting for get_entries over the list-entry bound"))
				}
			}
			return
		}
		b.raw("entry_appended", e, true)
	case "agent_settled":
		stop := turnStop(b.last)
		if m["aborted"] == true {
			stop = "cancelled"
		}
		b.endTurn(stop)
		b.add(obj{"sessionUpdate": "state_update", "state": obj{"state": "idle"}})
	case "extension_error":
		b.add(obj{"sessionUpdate": "error", "message": str(m["error"]), "data": m})
	case "agent_start", "agent_end", "turn_start", "turn_end", "tool_execution_update":
		// runs and pi's turns are read from their messages; partial tool output is display
	case "thinking_level_changed":
		b.add(obj{"sessionUpdate": "config_option_update", "configOptions": []any{obj{"id": "thinking", "name": "Thinking",
			"category": "thought_level", "type": "select", "currentValue": str(m["level"])}}})
	default:
		b.raw(str(m["type"]), m, true) // not mapped yet: may affect history
	}
}

// update applies a streaming event of the assistant message being written (spec/codecs.md §5.1).
func (b *builder) update(e obj) {
	if b.live == nil {
		return
	}
	i := 0
	if n, ok := e["contentIndex"].(json.Number); ok {
		v, _ := n.Int64()
		i = int(v)
	}
	sid := stepID(b.session, b.live.id)
	if t := str(e["type"]); strings.HasSuffix(t, "_start") {
		b.live.blocks[i] = true
		if int64(len(b.live.blocks)) > b.lim.ListEntries {
			b.log.Fail(fmt.Errorf("a message streaming %d blocks, over the list-entry bound", len(b.live.blocks)))
		}
	}
	switch e["type"] {
	case "thinking_start", "text_start":
		kind, part := "agent_message_chunk", obj{"type": "text", "text": ""}
		if e["type"] == "thinking_start" {
			kind, part = "agent_thought_chunk", obj{"type": "reasoning", "reasoning": obj{"text": ""}}
		}
		b.live.started[i] = kind
		b.add(obj{"sessionUpdate": kind, "messageId": blockID(b.live.id, i), "content": obj{"kind": "part", "part": part}})
	case "thinking_delta", "text_delta":
		if kind := b.live.started[i]; kind != "" && str(e["delta"]) != "" {
			b.add(obj{"sessionUpdate": kind, "messageId": blockID(b.live.id, i), "delta": obj{"text": str(e["delta"])}})
		}
	case "toolcall_start":
		b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": nativeID("toolCall", str(e["id"])),
			"name": str(e["toolName"]), "stepId": sid, "status": "pending"})
	}
}

// entriesResponse maps a get_entries response's entries to what their messages gave, records their entry
// ids, and resolves waiting context edits.
func (b *builder) entriesResponse(entries []any) {
	for _, x := range entries {
		e := o(x)
		if e["type"] != "message" {
			continue
		}
		d := b.digests[digest(o(e["message"]))]
		if d == nil {
			continue
		}
		if d.n > 1 {
			// Several messages carried this very object: which entry is which cannot be shown.
			if !d.reported {
				d.reported = true
				b.loss("unreconciled", "identical message objects: their entry ids cannot be told apart")
			}
			continue
		}
		t := d.t
		id := str(e["id"])
		if _, seen := b.entries[id]; seen {
			continue
		}
		b.entries[id] = t
		b.bound()
		nat := obj{"codec": Name, "id": id}
		switch t.kind {
		case "message":
			b.add(obj{"sessionUpdate": "user_message", "messageId": t.id, "native": nat})
		case "assistant":
			b.add(obj{"sessionUpdate": "step_update", "stepId": t.id, "native": nat})
		}
	}
	waiting := b.pending
	b.pending = nil
	for _, e := range waiting {
		if !b.contextEdit(e) {
			b.pending = append(b.pending, e)
		}
	}
	if len(waiting) > 0 && len(b.pending) == 0 {
		b.add(obj{"sessionUpdate": "session_info_update", "incomplete": false}) // every waiting edit applied
	}
}
