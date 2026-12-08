// Package acp is the ACP codec (spec/codecs.md §2): ACP in decodes an ACP connection, both sides, into a
// neutral log; ACP out encodes a neutral log back into the connection's messages.
//
// Verified against a real ACP agent (agy acp 1.5.18) driven by a synthetic model (tools/acpslice). It maps
// prompt requests and their responses (turns and user messages), message chunks, tool calls, permission and
// elicitation requests with their answers, plans, usage, commands, modes, configuration and session info.
// Messages that set up the connection or a session, and anything it does not map, are kept whole as raw
// updates that ACP out writes back unchanged, so the round trip (codecs.md §2.3) holds for the whole
// connection.
package acp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"strings"
	"unicode/utf8"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

// Name is the codec's name in neutral logs (native.codec, extra, raw).
const Name = "acp"

// Version is this codec's version, written into the log header.
const Version = "0.2.0"

type obj = native.Obj

var (
	str  = native.Str
	list = native.List
	o    = native.O
)

var chunkKinds = map[string]bool{"user_message_chunk": true, "agent_message_chunk": true, "agent_thought_chunk": true}

// noHistory are the ACP updates whose neutral counterparts have no effect on the model history
// (spec/neutral.md §16.1).
var noHistory = map[string]bool{"plan": true, "plan_update": true, "plan_removed": true,
	"available_commands_update": true, "current_mode_update": true, "config_option_update": true,
	"session_info_update": true, "usage_update": true, "notice": true}

// passThrough are the ACP updates whose neutral counterparts have the same name and shape (spec/neutral.md
// §3.7); one that does not fit the neutral shape is kept raw.
var passThrough = map[string]bool{"plan": true, "usage_update": true, "available_commands_update": true,
	"current_mode_update": true, "config_option_update": true, "session_info_update": true}

// messageKind is the neutral update that patches the message a chunk belongs to.
var messageKind = map[string]string{"user_message_chunk": "user_message", "agent_message_chunk": "agent_message",
	"agent_thought_chunk": "agent_thought"}

// unreported is what verified agents send their model without reporting it over ACP, by agentInfo name and
// version (spec/codecs.md §2.2). Other agents get no statement.
var unreported = map[[2]string][]any{
	{"Antigravity ACP Server", "1.5.18"}: {"injected_context", "system_prompt", "tool_definitions"},
}

// Message is one message of an ACP connection with the side that sent it: From "agent" or "client".
type Message struct {
	From    string          `json:"from"`
	Message json.RawMessage `json:"message"`
}

// Codec converts between ACP connections and neutral logs.
type Codec struct {
	// Namespace is the log store namespace the decoded log belongs to (spec/neutral.md §2.1).
	Namespace string
	// Limits bound the input (validate.Defaults when zero).
	Limits validate.Limits
}

func (c Codec) limits() (validate.Limits, error) {
	if c.Limits == (validate.Limits{}) {
		return validate.Defaults(), nil
	}
	if err := c.Limits.CheckBounds(); err != nil {
		return validate.Limits{}, fmt.Errorf("acp: limits: %w", err)
	}
	return c.Limits, nil
}

// nativeID forms the persistent id of a native id (spec/neutral.md §2.3): n:<id> where it fits, else derived.
// long reports a derived one, whose native id the entity keeps.
func nativeID(kind, id string) (string, bool, error) {
	if s := "n:" + id; validate.Id(s) == nil {
		return s, false, nil
	}
	if id == "" || !utf8.ValidString(id) {
		return "", false, fmt.Errorf("invalid id %q", id)
	}
	return fold.DeriveID(Name, kind, id), true, nil
}

func digest(v any) string {
	c, err := jcs.Value(v)
	if err != nil {
		return ""
	}
	s := sha256.Sum256(c)
	return hex.EncodeToString(s[:])
}

// rpcKey is a JSON-RPC id as a map key (numbers and strings stay distinct).
func rpcKey(v any) string { return string(native.Encode(v)) }

func cp(m obj) obj {
	out := obj{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Decode is ACP in: a connection's messages, both sides, in order, become a neutral log of one session
// (header first). Each message is checked before it is decoded: within the native-event bound, I-JSON, one
// object within the depth and key bounds.
func (c Codec) Decode(in []Message) ([]json.RawMessage, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, err
	}
	d := &decoder{lim: lim, log: native.NewLog(lim), ids: map[string]bool{}, texts: map[string]hash.Hash{}, tools: map[string]obj{}, seenIDs: map[string]bool{}, clientReqs: map[string]string{},
		agentReqs: map[string]*agentReq{}, agentOther: map[string]string{}, ordinals: map[string]int{}}
	var total int64
	for i, msg := range in {
		if total += int64(len(msg.Message)); total > lim.MemoryBudget {
			return nil, errors.New("acp: connection over the memory budget")
		}
		m, err := native.Parse(msg.Message, lim)
		if err != nil {
			return nil, fmt.Errorf("acp: message %d: %w", i, err)
		}
		if msg.From != "agent" && msg.From != "client" {
			return nil, fmt.Errorf("acp: message %d from %q", i, msg.From)
		}
		if err := d.message(msg.From, m); err != nil {
			return nil, fmt.Errorf("acp: message %d: %w", i, err)
		}
		if err := d.log.Err(); err != nil {
			return nil, fmt.Errorf("acp: message %d: %w", i, err)
		}
		if int64(len(d.clientReqs)+len(d.agentReqs)+len(d.agentOther)) > lim.LiveEntities {
			return nil, fmt.Errorf("acp: message %d: pending requests over the live-entity bound", i)
		}
	}
	if d.replaying {
		d.endReplay() // the input ended inside a replay
	}
	if d.session == "" {
		return nil, errors.New("acp: no session")
	}
	sessionID, _, err := nativeID("session", d.session)
	if err != nil {
		return nil, fmt.Errorf("acp: session id: %w", err)
	}
	ns := c.Namespace
	if ns == "" {
		ns = Name
	}
	h := obj{"agentwire": 1, "namespace": ns, "sessionId": sessionID, "codec": Name, "codecVersion": Version,
		"source": "live", "history": "partial"}
	if u, ok := unreported[[2]string{d.agentName, d.agentVersion}]; ok {
		h["unreported"] = u
	}
	log, err := d.log.With(h)
	if err != nil {
		return nil, fmt.Errorf("acp: %w", err)
	}
	return log, nil
}

type decoder struct {
	lim validate.Limits
	log *native.Log

	session                 string
	agentName, agentVersion string

	clientReqs map[string]string    // the client's pending requests: JSON-RPC id -> method
	agentReqs  map[string]*agentReq // the agent's pending requests: JSON-RPC id -> the request
	agentOther map[string]string    // the agent's other pending requests: JSON-RPC id -> method
	ordinals   map[string]int       // requests per subject

	turns     int    // turns so far
	turn      string // the open turn
	promptID  string // the JSON-RPC id of the open turn's prompt request
	messages  int    // messages in the open turn
	spoke     bool   // the agent wrote in the open turn
	replaying bool   // a session/load is replaying history
	history   bool   // a turn was decoded: a replay may repeat it

	ids     map[string]bool      // the conversation entities written (turns, messages, tool calls), for replays
	texts   map[string]hash.Hash // each message's content so far, chunk boundaries aside
	tools   map[string]obj       // each tool call's fields, merged
	unknown bool                 // an update that may affect history was kept raw
	shadow  *decoder             // a replay after history, decoded apart to compare with the log
	held    []obj                // the replay's messages, until the comparison decides their history effect
	heldN   int64                // their bytes, reserved against the memory budget

	seenIDs  map[string]bool // neutral message ids already announced with their native identity
	prevKind string          // the update variant of the last message chunk without an id
	current  string          // the neutral id of the open message without an id
}

type agentReq struct {
	id, kind, digest string
}

func (d *decoder) add(u obj, noHistory bool) {
	d.log.Add(u, native.Meta{TurnID: d.turn, NoHistory: noHistory})
	d.track(u)
}

// track records the conversation entities an update names, as a replay would name them: the prompt's user
// message by its turn, since its id is the client's live and is not replayed (spec/codecs.md §2.1).
func (d *decoder) track(u obj) {
	key := ""
	switch str(u["sessionUpdate"]) {
	case "turn_update":
		key = "turn:" + str(u["turnId"])
	case "user_message", "user_message_chunk":
		key = "user@" + d.turn
	case "agent_message", "agent_message_chunk", "agent_thought", "agent_thought_chunk":
		key = "message:" + str(u["messageId"])
	case "tool_call_update":
		key = "toolCall:" + str(u["toolCallId"])
	default:
		return
	}
	d.ids[key] = true
	if int64(len(d.ids)) > d.lim.Tombstones {
		d.log.Fail(errors.New("conversation entities over the tombstone bound"))
	}
	// What the entity says, normalized: a message's content as one text, a tool call's fields merged.
	if strings.HasPrefix(key, "toolCall:") {
		m := d.tools[key]
		if m == nil {
			m = obj{}
			d.tools[key] = m
		}
		for _, f := range []string{"title", "kind", "status", "input", "rawOutput", "content", "locations"} {
			if v, ok := u[f]; ok {
				m[f] = v
			}
		}
		return
	}
	var entries []any
	switch c := u["content"].(type) {
	case []any:
		entries = c
	case obj:
		entries = []any{c}
	}
	if len(entries) == 0 {
		return
	}
	h := d.texts[key]
	if h == nil {
		h = sha256.New()
		d.texts[key] = h
	}
	for _, e := range entries {
		p := o(o(e)["part"])
		switch {
		case p["type"] == "text":
			h.Write([]byte(str(p["text"])))
		case p["type"] == "reasoning":
			h.Write([]byte(str(o(p["reasoning"])["text"])))
		default:
			h.Write(native.Encode(e)) // other content compares whole
		}
	}
}

// repeats reports whether a decoded replay (r) says nothing the log (d) does not: no unknown update, only
// entities the log holds, the same content for each message, and for each tool call the values the log
// holds for every field the replay states.
func (d *decoder) repeats(r *decoder) bool {
	if r.log.Err() != nil || r.unknown {
		return false
	}
	for k := range r.ids {
		if !d.ids[k] {
			return false
		}
	}
	for k, h := range r.texts {
		mine := d.texts[k]
		if mine == nil || string(mine.Sum(nil)) != string(h.Sum(nil)) {
			return false
		}
	}
	for k, fields := range r.tools {
		mine := d.tools[k]
		for f, v := range fields {
			if mine == nil || string(native.Encode(obj{"v": mine[f]})) != string(native.Encode(obj{"v": v})) {
				return false
			}
		}
	}
	return true
}

// startReplay begins a session/load replay. After history, the replay is decoded apart and compared with
// the log when it ends (spec/codecs.md §2.2).
func (d *decoder) startReplay() {
	d.replaying = true
	if d.history {
		d.shadow = &decoder{lim: d.lim, log: native.NewLog(d.lim), session: d.session, ids: map[string]bool{}, texts: map[string]hash.Hash{}, tools: map[string]obj{},
			seenIDs: map[string]bool{}, clientReqs: map[string]string{}, agentReqs: map[string]*agentReq{},
			agentOther: map[string]string{}, ordinals: map[string]int{}}
	}
}

// replayed holds one replayed update after history, decoding it apart.
func (d *decoder) replayed(m obj) {
	n := int64(len(native.Encode(m)))
	d.log.Reserve(n)
	d.heldN += n
	d.held = append(d.held, m)
	if err := d.shadow.update(o(o(m["params"])["update"]), o(m["params"]), m); err != nil {
		d.shadow.log.Fail(err)
	}
}

// endReplay decides the held replay: one whose every entity the log holds repeats it and adds nothing; any
// other is kept with its history effect unknown, and its reconciliation reported unresolved.
func (d *decoder) endReplay() {
	d.replaying = false
	if d.shadow == nil {
		d.closeReplayTurn()
		return
	}
	d.shadow.closeReplayTurn()
	held := d.repeats(d.shadow)
	d.log.Release(d.heldN)
	for _, m := range d.held {
		d.log.Add(obj{"sessionUpdate": "raw", "codec": Name, "type": "jsonrpc", "data": obj{"from": "agent", "message": m}},
			native.Meta{NoHistory: held})
	}
	if !held {
		d.log.Add(obj{"sessionUpdate": "loss", "kind": "unreconciled",
			"detail": "a session/load replay holding history this log does not hold"}, native.Meta{})
	}
	d.shadow, d.held, d.heldN = nil, nil, 0
}

// harmless are the methods known to leave the conversation alone (spec/codecs.md §2.2): connection and
// session setup, settings, and the client's file and terminal services. Their messages are kept raw without
// a history effect; any other method's may affect it.
var harmless = map[string]bool{"initialize": true, "authenticate": true, "logout": true, "session/new": true,
	"session/load": true, "session/resume": true, "session/list": true, "session/close": true, "session/set_mode": true,
	"session/set_model": true, "session/set_config_option": true, "session/cancel": true,
	"fs/read_text_file": true, "fs/write_text_file": true, "terminal/create": true, "terminal/output": true,
	"terminal/wait_for_exit": true, "terminal/kill": true, "terminal/release": true}

// raw keeps a whole message, written back unchanged, followed by the updates read from it (derived).
// affects says whether it may change the model history: only known-harmless messages say it does not.
func (d *decoder) raw(from string, m obj, affects bool, derived ...obj) {
	data := obj{"from": from, "message": m}
	if len(derived) > 0 {
		data["derived"] = len(derived)
	}
	d.add(obj{"sessionUpdate": "raw", "codec": Name, "type": "jsonrpc", "data": data}, !affects)
	for _, u := range derived {
		d.add(u, noHistory[str(u["sessionUpdate"])])
	}
}

func (d *decoder) setSession(sid string) error {
	if sid == "" {
		return nil
	}
	if d.session == "" {
		d.session = sid
	} else if sid != d.session {
		return fmt.Errorf("session %q in a log of session %q", sid, d.session)
	}
	return nil
}

// standard reports a message that holds only JSON-RPC's own members, which the codec writes back.
func standard(m obj) bool {
	if m["jsonrpc"] != "2.0" {
		return false
	}
	for k := range m {
		switch k {
		case "jsonrpc", "id", "method", "params", "result", "error":
		default:
			return false
		}
	}
	return true
}

func (d *decoder) message(from string, m obj) error {
	method, hasID := str(m["method"]), m["id"] != nil
	p := o(m["params"])
	if err := d.setSession(str(p["sessionId"])); err != nil {
		return err
	}
	if !standard(m) {
		d.raw(from, m, true) // a message the codec cannot read as standard may hold anything
		return nil
	}
	switch {
	case from == "client" && method != "" && hasID:
		d.clientReqs[rpcKey(m["id"])] = method
		switch method {
		case "session/prompt":
			return d.prompt(m, p)
		case "session/load":
			d.startReplay()
		}
		d.raw(from, m, !harmless[method])
	case from == "agent" && method == "" && hasID:
		key := rpcKey(m["id"])
		method := d.clientReqs[key]
		delete(d.clientReqs, key)
		return d.response(method, m)
	case from == "agent" && method == "session/update" && !hasID:
		if d.replaying && d.shadow != nil {
			d.replayed(m)
			return nil
		}
		return d.update(o(p["update"]), p, m)
	case from == "agent" && hasID && (method == "session/request_permission" || method == "elicitation/create"):
		return d.agentRequest(method, m, p)
	case from == "client" && method == "" && hasID:
		key := rpcKey(m["id"])
		if r := d.agentReqs[key]; r != nil {
			delete(d.agentReqs, key)
			return d.answer(r, m)
		}
		asked := d.agentOther[key]
		delete(d.agentOther, key)
		d.raw(from, m, !harmless[asked])
	case from == "client" && method == "session/cancel" && d.turn != "":
		d.raw(from, m, false, obj{"sessionUpdate": "turn_update", "turnId": d.turn, "cancellation": obj{"by": "client"}})
	default:
		if from == "agent" && hasID {
			d.agentOther[rpcKey(m["id"])] = method // its answer is as harmless as it is
		}
		d.raw(from, m, !harmless[method]) // written back unchanged
	}
	return nil
}

// openTurn starts a turn.
func (d *decoder) openTurn() {
	d.turns++
	d.turn = fold.DeriveID(Name, "turn", d.session, d.turns)
	d.messages, d.spoke, d.current, d.prevKind = 0, false, "", ""
}

// prompt applies a session/prompt request: a turn and its user message (spec/codecs.md §2.2).
func (d *decoder) prompt(m, p obj) error {
	d.openTurn()
	d.history = true
	d.promptID = rpcKey(m["id"])
	var mid string
	nat := obj{"codec": Name}
	if raw, ok := p["messageId"].(string); ok {
		id, long, err := nativeID("message", raw)
		if err != nil {
			return err
		}
		mid = id
		if long {
			nat["id"] = raw
		}
	} else {
		mid = fold.DeriveID(Name, "message", d.session, d.turns, 0)
		nat["idAbsent"] = true
	}
	d.messages = 1
	var content []any
	for _, b := range list(p["prompt"]) {
		e, err := contentEntry(o(b), false)
		if err != nil {
			return err
		}
		content = append(content, e)
	}
	d.add(obj{"sessionUpdate": "turn_update", "turnId": d.turn, "status": "running", "promptMessageId": mid,
		"native": obj{"codec": Name, "correlation": m["id"]}}, false)
	u := obj{"sessionUpdate": "user_message", "messageId": mid, "content": content, "delivery": "prompt",
		"deliveryState": "delivered", "source": "user"}
	if len(nat) > 1 {
		u["native"] = nat
	}
	if ex := others(p, "sessionId", "messageId", "prompt"); len(ex) > 0 {
		u["extra"] = obj{Name: ex}
	}
	d.seenIDs[mid] = true
	d.add(u, false)
	return nil
}

// others are the members of m outside known, kept in extra so ACP out writes them back.
func others(m obj, known ...string) obj {
	k := map[string]bool{}
	for _, x := range known {
		k[x] = true
	}
	out := obj{}
	for key, v := range m {
		if !k[key] {
			out[key] = v
		}
	}
	return out
}

// response applies the agent's response to a request of the client's.
func (d *decoder) response(method string, m obj) error {
	r := o(m["result"])
	switch method {
	case "session/prompt":
		if rpcKey(m["id"]) != d.promptID || d.turn == "" {
			d.raw("agent", m, true)
			return nil
		}
		u := obj{"sessionUpdate": "turn_update", "turnId": d.turn, "status": "completed"}
		ex := obj{}
		if e := o(m["error"]); e != nil {
			u["stopReason"] = "error"
			ei := obj{"message": str(e["message"])}
			if code, ok := e["code"]; ok {
				ei["code"] = fmt.Sprint(code)
			}
			if data, ok := e["data"]; ok {
				ei["data"] = data
			}
			u["error"] = ei
			ex["error"] = e // written back as it came
		} else {
			u["stopReason"] = str(r["stopReason"])
			if us := o(r["usage"]); us != nil {
				u["usage"] = usage(us)
			}
			for k, v := range others(r, "stopReason") {
				ex[k] = v
			}
		}
		if len(ex) > 0 {
			u["extra"] = obj{Name: ex}
		}
		d.add(u, false)
		d.turn, d.promptID, d.current, d.prevKind = "", "", "", ""
	case "initialize":
		var derived []obj
		if ai := o(r["agentInfo"]); ai != nil {
			d.agentName, d.agentVersion = str(ai["name"]), str(ai["version"])
			if u := (obj{"sessionUpdate": "session_info_update", "agent": ai}); schema.ValidClosed("Update", native.Encode(u)) {
				derived = append(derived, u)
			}
		}
		d.raw("agent", m, false, derived...)
	case "session/new", "session/load", "session/resume":
		if err := d.setSession(str(r["sessionId"])); err != nil {
			return err
		}
		if method == "session/load" {
			d.endReplay()
		}
		var derived []obj
		if mode := str(o(r["modes"])["currentModeId"]); mode != "" {
			derived = append(derived, obj{"sessionUpdate": "current_mode_update", "currentModeId": mode})
		}
		if co, ok := r["configOptions"]; ok {
			if u := (obj{"sessionUpdate": "config_option_update", "configOptions": co}); schema.ValidClosed("Update", native.Encode(u)) {
				derived = append(derived, u)
			}
		}
		d.raw("agent", m, false, derived...)
	default:
		d.raw("agent", m, !harmless[method])
	}
	return nil
}

// usage maps a prompt response's usage (unstable) to the turn's (spec/codecs.md §2.2).
func usage(u obj) obj {
	out := obj{}
	for from, to := range map[string]string{"inputTokens": "input_tokens", "outputTokens": "output_tokens",
		"cachedReadTokens": "cache_read_tokens", "thoughtTokens": "reasoning_tokens"} {
		if n, ok := u[from].(json.Number); ok && (n.String() != "0" || to == "input_tokens" || to == "output_tokens") {
			out[to] = n
		}
	}
	return out
}

func (d *decoder) closeReplayTurn() {
	if d.turn != "" && d.promptID == "" {
		d.add(obj{"sessionUpdate": "turn_update", "turnId": d.turn, "status": "completed"}, false)
		d.turn = ""
	}
}

// update applies a session/update notification.
func (d *decoder) update(u, params, m obj) error {
	kind := str(u["sessionUpdate"])
	switch {
	case chunkKinds[kind]:
		if kind == "user_message_chunk" && d.promptID == "" && (d.turn == "" || d.spoke) {
			// In a replay, the user's message starts the next turn (spec/codecs.md §2.1).
			d.closeReplayTurn()
			d.openTurn()
			d.add(obj{"sessionUpdate": "turn_update", "turnId": d.turn, "status": "running"}, false)
		}
		if kind != "user_message_chunk" {
			d.spoke = true
		}
		return d.chunk(kind, u, params)
	case kind == "tool_call" || kind == "tool_call_update":
		d.current, d.prevKind, d.spoke = "", "", true
		t, err := d.toolCall(u, kind)
		if err != nil {
			return err
		}
		if t == nil {
			d.keepUpdate(kind, u, params, m, true) // a tool call that does not fit: its effect unknown
			return nil
		}
		if ps := others(params, "sessionId", "update"); len(ps) > 0 {
			t["extra"].(obj)[Name].(obj)["@params"] = ps // every other params member, written back in place
		}
		d.add(t, false)
	case passThrough[kind]:
		if kind == "plan" {
			d.current, d.prevKind = "", ""
		}
		valid := schema.ValidClosed("Update", native.Encode(u))
		if _, ok := params["_meta"]; !ok && valid {
			d.add(cp(u), noHistory[kind])
			return nil
		}
		// Harmless only if the update itself is the known one; unfamiliar fields may mean more.
		d.keepUpdate(kind, u, params, m, !(noHistory[kind] && valid))
	default:
		d.keepUpdate(kind, u, params, m, !noHistory[kind])
	}
	return nil
}

// keepUpdate keeps a session update this codec does not map, or one that does not fit its neutral shape,
// whole (spec/neutral.md §15).
func (d *decoder) keepUpdate(kind string, u, params, m obj, affects bool) {
	d.prevKind = ""
	if affects {
		d.unknown = true // kept whole, in either form: what it says is not known
	}
	if _, ok := params["_meta"]; ok || len(params) != 2 {
		d.add(obj{"sessionUpdate": "raw", "codec": Name, "type": "jsonrpc", "data": obj{"from": "agent", "message": m}},
			!affects)
		return
	}
	d.add(obj{"sessionUpdate": "raw", "codec": Name, "type": kind, "data": u}, !affects)
}

// toolCall maps a tool_call, tool_call_update or a request's toolCall to a tool call patch (spec/codecs.md
// §2.2); nil where it does not fit the neutral shape.
func (d *decoder) toolCall(u obj, variant string) (obj, error) {
	raw := str(u["toolCallId"])
	id, long, err := nativeID("toolCall", raw)
	if err != nil {
		return nil, err
	}
	t := obj{"sessionUpdate": "tool_call_update", "toolCallId": id}
	if long {
		t["native"] = obj{"codec": Name, "id": raw}
	}
	ex := obj{}
	if variant != "" {
		ex["@variant"] = variant
	}
	for k, v := range u {
		switch k {
		case "sessionUpdate":
			if variant == "" {
				ex[k] = v // a request's toolCall that names one: kept as it came
			}
		case "toolCallId":
		case "title", "kind", "status", "locations", "rawOutput":
			t[k] = v
		case "rawInput":
			t["input"] = v
		case "content":
			var items []any
			for _, x := range list(v) {
				item, ok, err := toolContent(o(x))
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, nil
				}
				items = append(items, item)
			}
			t["content"] = items
		default:
			ex[k] = v // fields ACP does not define (spec/codecs.md §2.2)
		}
	}
	t["extra"] = obj{Name: ex}
	if !schema.ValidClosed("Update", native.Encode(t)) {
		return nil, nil
	}
	return t, nil
}

// toolContent maps one ACP tool call content item.
func toolContent(x obj) (obj, bool, error) {
	switch x["type"] {
	case "content":
		e, err := contentEntry(o(x["content"]), false)
		if err != nil {
			return nil, false, err
		}
		if len(x) != 2 {
			return nil, false, nil
		}
		return obj{"type": "content", "content": e}, true, nil
	case "diff":
		return cp(x), true, nil
	case "terminal":
		id, _, err := nativeID("terminal", str(x["terminalId"]))
		if err != nil {
			return nil, false, err
		}
		return obj{"type": "terminal", "terminalId": id}, len(x) == 2, nil
	}
	return nil, false, nil
}

// agentRequest applies session/request_permission or elicitation/create (spec/codecs.md §2.2).
func (d *decoder) agentRequest(method string, m, p obj) error {
	ex := obj{}
	switch method {
	case "session/request_permission":
		tc := o(p["toolCall"])
		t, err := d.toolCall(tc, "")
		if err != nil {
			return err
		}
		if t == nil {
			d.raw("agent", m, true)
			return nil
		}
		t["extra"].(obj)[Name].(obj)["@inRequest"] = true
		d.add(t, false)
		call := t["toolCallId"].(string)
		d.ordinals[call]++
		if int64(len(d.ordinals)) > d.lim.Tombstones {
			d.log.Fail(errors.New("request subjects over the tombstone bound"))
		}
		rid := fold.DeriveID(Name, "request", d.session, "permission", call, d.ordinals[call])
		u := obj{"sessionUpdate": "request_update", "requestId": rid, "type": "permission", "revision": 1,
			"status": "pending", "toolCallId": call, "permission": obj{"options": optionsIn(list(p["options"])),
				"subject": obj{"type": "tool_call", "toolCallId": call}}, "native": obj{"codec": Name, "correlation": m["id"]}}
		dg := ""
		if in, ok := tc["rawInput"]; ok {
			dg = digest(in)
			u["inputDigest"] = dg
		}
		for k, v := range others(p, "sessionId", "toolCall", "options") {
			ex[k] = v
		}
		if len(ex) > 0 {
			u["extra"] = obj{Name: ex}
		}
		if !schema.ValidClosed("Update", native.Encode(u)) {
			d.raw("agent", m, true)
			return nil
		}
		d.agentReqs[rpcKey(m["id"])] = &agentReq{id: rid, kind: "permission", digest: dg}
		d.add(u, false)
	case "elicitation/create":
		subject := str(p["toolCallId"])
		d.ordinals["elicitation:"+subject]++
		if int64(len(d.ordinals)) > d.lim.Tombstones {
			d.log.Fail(errors.New("request subjects over the tombstone bound"))
		}
		rid := fold.DeriveID(Name, "request", d.session, "elicitation", subject, d.ordinals["elicitation:"+subject])
		q := obj{"message": str(p["message"]), "mode": str(p["mode"])}
		if s, ok := p["requestedSchema"]; ok {
			q["schema"] = s
		}
		if url, ok := p["url"]; ok {
			q["url"] = url
		}
		u := obj{"sessionUpdate": "request_update", "requestId": rid, "type": "question", "revision": 1,
			"status": "pending", "question": q, "native": obj{"codec": Name, "correlation": m["id"]}}
		if subject != "" {
			call, _, err := nativeID("toolCall", subject)
			if err != nil {
				return err
			}
			u["toolCallId"] = call
		}
		for k, v := range others(p, "sessionId", "toolCallId", "message", "mode", "requestedSchema", "url") {
			ex[k] = v
		}
		if len(ex) > 0 {
			u["extra"] = obj{Name: ex}
		}
		if !schema.ValidClosed("Update", native.Encode(u)) {
			d.raw("agent", m, true)
			return nil
		}
		d.agentReqs[rpcKey(m["id"])] = &agentReq{id: rid, kind: "question"}
		d.add(u, false)
	}
	return nil
}

// answer applies the client's response to a request of the agent's (spec/neutral.md §9.3: ACP has no
// acknowledgement, so the request is answered at submission).
func (d *decoder) answer(r *agentReq, m obj) error {
	u := obj{"sessionUpdate": "request_update", "requestId": r.id}
	ex := obj{}
	if e := o(m["error"]); e != nil {
		u["status"] = "cancelled"
		ex["error"] = e
		u["extra"] = obj{Name: ex}
		d.add(u, false)
		return nil
	}
	res := o(m["result"])
	a := obj{"revision": 1, "acknowledged": false}
	if meta := o(res["_meta"]); o(meta["agentwire"]) != nil {
		// What our encoder carried for the answer comes back to it; everything else in _meta, unknown
		// members of _meta.agentwire included, stays a leftover.
		mine := o(meta["agentwire"])
		left := obj{}
		for k, v := range mine {
			if isAnswerOnly(k) {
				a[k] = v
			} else {
				left[k] = v
			}
		}
		rest := obj{}
		for k, v := range meta {
			if k != "agentwire" {
				rest[k] = v
			}
		}
		if len(left) > 0 {
			rest["agentwire"] = left
		}
		res = copyWithout(res, "_meta")
		if len(rest) > 0 {
			res["_meta"] = rest
		}
	}
	switch r.kind {
	case "permission":
		out := o(res["outcome"])
		a["outcome"] = str(out["outcome"])
		if opt, ok := out["optionId"]; ok {
			a["optionId"] = opt
		}
		if r.digest != "" {
			a["inputDigest"] = r.digest
		}
		if more := others(out, "outcome", "optionId"); len(more) > 0 {
			ex["outcome"] = more
		}
		for k, v := range others(res, "outcome") {
			ex[k] = v
		}
	case "question":
		a["action"] = str(res["action"])
		if c, ok := res["content"]; ok {
			a["content"] = c
		}
		for k, v := range others(res, "action", "content") {
			ex[k] = v
		}
	}
	u["status"], u["answer"], u["answeredBy"] = "answered", a, "user"
	if len(ex) > 0 {
		u["extra"] = obj{Name: ex}
	}
	if !schema.ValidClosed("Update", native.Encode(u)) {
		d.raw("client", m, true)
		return nil
	}
	d.add(u, false)
	return nil
}

// chunk applies a message chunk (spec/codecs.md §2.2).
func (d *decoder) chunk(kind string, u, params obj) error {
	var mid string
	nat := obj{"codec": Name}
	if raw, ok := u["messageId"].(string); ok {
		id, long, err := nativeID("message", raw)
		if err != nil {
			return err
		}
		mid = id
		if long {
			nat["id"] = raw
		}
		d.prevKind = ""
	} else {
		// ACP v1 makes messageId optional. A new message starts where the variant changes, after a tool
		// call or plan, and with a new turn (spec/codecs.md §2.1); its id is derived from the session, the
		// turn and its ordinal in the turn.
		if kind != d.prevKind || d.current == "" {
			d.current = fold.DeriveID(Name, "message", d.session, d.turns, d.messages)
			d.messages++
		}
		d.prevKind = kind
		mid = d.current
		nat["idAbsent"] = true
	}
	if !d.seenIDs[mid] && len(nat) > 1 {
		d.add(obj{"sessionUpdate": messageKind[kind], "messageId": mid, "native": nat}, false)
	}
	d.seenIDs[mid] = true
	if int64(len(d.seenIDs)) > d.lim.Tombstones {
		d.log.Fail(errors.New("message ids over the tombstone bound"))
	}
	block, ok := u["content"].(obj)
	if !ok {
		return errors.New("chunk without a content block")
	}
	entry, err := contentEntry(block, kind == "agent_thought_chunk")
	if err != nil {
		return err
	}
	c := obj{"sessionUpdate": kind, "messageId": mid, "content": entry}
	extra := others(u, "sessionUpdate", "messageId", "content")
	if ps := others(params, "sessionId", "update"); len(ps) > 0 {
		extra["@params"] = ps // every other params member, written back in place
	}
	if len(extra) > 0 {
		c["extra"] = obj{Name: extra}
	}
	d.add(c, false)
	return nil
}

// contentEntry maps one ACP content block to a content entry (spec/neutral.md §6.1). Fields it does not
// map stay in the entry's extra, so ACP out writes the block back as it came.
func contentEntry(b obj, thought bool) (obj, error) {
	typ, _ := b["type"].(string)
	extra := obj{}
	keep := func(known ...string) {
		k := map[string]bool{"type": true}
		for _, x := range known {
			k[x] = true
		}
		for key, v := range b {
			if !k[key] {
				extra[key] = v
			}
		}
	}
	var entry obj
	switch typ {
	case "text":
		keep("text", "annotations")
		part := obj{"type": "text", "text": b["text"]}
		if thought {
			part = obj{"type": "reasoning", "reasoning": obj{"text": b["text"]}}
		}
		entry = obj{"kind": "part", "part": part}
		if a, ok := b["annotations"]; ok {
			entry["meta"] = obj{"annotations": a}
		}
	case "image", "audio":
		keep("data", "mimeType", "uri", "annotations")
		entry = obj{"kind": "part", "part": obj{"type": typ, "media": obj{"mime_type": b["mimeType"], "data": b["data"]}}}
		meta := obj{}
		if u, ok := b["uri"]; ok {
			meta["uri"] = u
		}
		if a, ok := b["annotations"]; ok {
			meta["annotations"] = a
		}
		if len(meta) > 0 {
			entry["meta"] = meta
		}
	case "resource_link":
		keep("uri", "name", "title", "description", "mimeType", "size", "annotations")
		link := obj{}
		for _, k := range []string{"uri", "name", "title", "description", "mimeType", "size", "annotations"} {
			if v, ok := b[k]; ok {
				link[k] = v
			}
		}
		entry = obj{"kind": "resource_link", "link": link}
	case "resource":
		keep("resource", "annotations")
		r, ok := b["resource"].(obj)
		if !ok {
			return nil, errors.New("resource block without a resource")
		}
		media := obj{}
		meta := obj{"uri": r["uri"]}
		if mt, ok := r["mimeType"]; ok {
			media["mime_type"] = mt
		}
		switch {
		case r["text"] != nil:
			media["data"] = base64.StdEncoding.EncodeToString([]byte(r["text"].(string)))
			meta["embedded"] = "text"
		case r["blob"] != nil:
			media["data"] = r["blob"]
			meta["embedded"] = "blob"
		default:
			return nil, errors.New("resource without text or blob")
		}
		if a, ok := b["annotations"]; ok {
			meta["annotations"] = a
		}
		for k, v := range r {
			switch k {
			case "uri", "mimeType", "text", "blob":
			default:
				extra["resource."+k] = v
			}
		}
		entry = obj{"kind": "part", "part": obj{"type": "document", "media": media}, "meta": meta}
	default:
		return nil, fmt.Errorf("unknown content block type %q", typ)
	}
	if len(extra) > 0 {
		entry["extra"] = obj{Name: extra}
	}
	return entry, nil
}

// contentBlock writes a content entry back as the ACP block it came from (spec/neutral.md §6.1).
func contentBlock(entry obj) (obj, error) {
	b := obj{}
	meta, _ := entry["meta"].(obj)
	switch entry["kind"] {
	case "part":
		p, _ := entry["part"].(obj)
		switch p["type"] {
		case "text":
			b["type"], b["text"] = "text", p["text"]
		case "reasoning":
			r, _ := p["reasoning"].(obj)
			b["type"], b["text"] = "text", r["text"]
		case "image", "audio":
			m, _ := p["media"].(obj)
			b["type"], b["mimeType"], b["data"] = p["type"], m["mime_type"], m["data"]
			if u, ok := meta["uri"]; ok {
				b["uri"] = u
			}
		case "document", "file":
			m, _ := p["media"].(obj)
			r := obj{"uri": meta["uri"]}
			if mt, ok := m["mime_type"]; ok {
				r["mimeType"] = mt
			}
			if meta["embedded"] == "text" {
				data, err := base64.StdEncoding.DecodeString(fmt.Sprint(m["data"]))
				if err != nil {
					return nil, err
				}
				r["text"] = string(data)
			} else {
				r["blob"] = m["data"]
			}
			b["type"], b["resource"] = "resource", r
		default:
			return nil, fmt.Errorf("a %v Part has no ACP block", p["type"])
		}
		if a, ok := meta["annotations"]; ok {
			b["annotations"] = a
		}
	case "resource_link":
		b["type"] = "resource_link"
		link, _ := entry["link"].(obj)
		for k, v := range link {
			if k != "extra" {
				b[k] = v
			}
		}
	default:
		return nil, fmt.Errorf("content entry of kind %v", entry["kind"])
	}
	if ex, ok := entry["extra"].(obj); ok {
		if mine, ok := ex[Name].(obj); ok {
			for k, v := range mine {
				if strings.HasPrefix(k, "resource.") {
					if r, ok := b["resource"].(obj); ok {
						r[strings.TrimPrefix(k, "resource.")] = v
					}
					continue
				}
				b[k] = v
			}
		}
	}
	return b, nil
}

// Loss is what EncodeReport could not write: the entry's seq, a loss kind and why.
type Loss struct {
	Seq    string `json:"seq"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

// EncodeReport is ACP out for any log: a neutral log's entries become the connection's messages, in log
// order, each on the side that sent it (spec/codecs.md §2.3: the stream, not folded state). What has no
// ACP place is reported as a loss, never dropped silently.
func (c Codec) EncodeReport(log []json.RawMessage) ([]Message, []Loss, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, nil, err
	}
	if len(log) == 0 {
		return nil, nil, errors.New("acp: empty log")
	}
	entry := func(raw []byte) (obj, error) { // the same boundary checks as a native line, and the entry bound
		if int64(len(raw)) > lim.EncodedUpdate {
			return nil, errors.New("over the encoded-update bound")
		}
		return native.Parse(raw, lim)
	}
	hv, err := entry(log[0])
	if err != nil {
		return nil, nil, fmt.Errorf("acp: header: %w", err)
	}
	sid := str(o(hv)["sessionId"])
	if !strings.HasPrefix(sid, "n:") {
		return nil, nil, fmt.Errorf("acp: session id %q has no native form", sid)
	}
	e := &encoder{lim: lim, session: strings.TrimPrefix(sid, "n:"), native: map[string]obj{}, turns: map[string]any{},
		requests: map[string]obj{}}
	for i, raw := range log[1:] {
		ev, err := entry(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("acp: entry %d: %w", i+1, err)
		}
		e.seq = str(ev["seq"])
		if err := e.entry(o(ev["update"])); err != nil {
			return nil, nil, fmt.Errorf("acp: entry %d: %w", i+1, err)
		}
		if e.err != nil {
			return nil, nil, fmt.Errorf("acp: entry %d: %w", i+1, e.err)
		}
	}
	return e.out, e.losses, nil
}

// Encode is the strict round trip (spec/codecs.md §2.3): it writes a log ACP in decoded, unmodified, back
// as the connection it came from, and fails where EncodeReport would report a loss.
func (c Codec) Encode(log []json.RawMessage) ([]Message, error) {
	out, losses, err := c.EncodeReport(log)
	if err != nil {
		return nil, err
	}
	if len(losses) > 0 {
		return nil, fmt.Errorf("acp: entry %s: %s (%d entries not written)", losses[0].Seq, losses[0].Detail, len(losses))
	}
	return out, nil
}

type encoder struct {
	lim      validate.Limits
	err      error  // the first bound exceeded
	size     int64  // bytes written
	seq      string // the entry being written
	losses   []Loss
	session  string
	out      []Message
	skip     int            // entries derived from a raw message written whole
	native   map[string]obj // message id -> its native identity
	turns    map[string]any // turn id -> its prompt request's JSON-RPC id
	prompt   obj            // a running turn whose prompt request waits for its user message
	held     obj            // a tool call update carried by the next permission request
	requests map[string]obj // request id -> {id: JSON-RPC id, type}
}

func (e *encoder) lose(kind, detail string) {
	e.losses = append(e.losses, Loss{Seq: e.seq, Kind: kind, Detail: detail})
}

func (e *encoder) emit(from string, m obj) {
	b := native.Encode(m)
	if e.size += int64(len(b)); e.size > e.lim.MemoryBudget && e.err == nil {
		e.err = errors.New("the messages written over the memory budget")
	}
	e.out = append(e.out, Message{From: from, Message: b})
	if n := len(e.native) + len(e.turns) + len(e.requests); int64(n) > e.lim.Tombstones && e.err == nil {
		e.err = fmt.Errorf("%d tracked identities, over the tombstone bound", n)
	}
}

func (e *encoder) notify(update, params obj) {
	params["sessionId"] = e.session
	params["update"] = update
	e.emit("agent", obj{"jsonrpc": "2.0", "method": "session/update", "params": params})
}

// acpExtra is what ACP in kept of an update in extra.acp.
func acpExtra(u obj) obj { return o(o(u["extra"])[Name]) }

func (e *encoder) entry(u obj) error {
	if e.skip > 0 {
		e.skip--
		return nil
	}
	kind := str(u["sessionUpdate"])
	switch {
	case kind == "raw" && u["codec"] == Name && u["type"] == "jsonrpc":
		data := o(u["data"])
		if n, ok := data["derived"].(json.Number); ok {
			k, _ := n.Int64()
			e.skip = int(k)
		}
		e.emit(str(data["from"]), o(data["message"]))
	case kind == "raw" && u["codec"] == Name:
		e.notify(o(u["data"]), obj{})
	case kind == "turn_update":
		return e.turn(u)
	case kind == "user_message" || kind == "agent_message" || kind == "agent_thought":
		id := str(u["messageId"])
		if n := o(u["native"]); n != nil {
			e.native[id] = n
		}
		switch {
		case kind == "user_message" && u["delivery"] == "prompt" && e.prompt != nil:
			return e.promptRequest(u)
		case kind == "user_message" && u["content"] != nil && u["delivery"] != "prompt":
			e.lose("dropped", "a user message delivered other than as a prompt is not encoded by this codec")
		case kind == "user_message" && u["delivery"] == "prompt":
			e.lose("dropped", "a prompt without its turn's request")
		}
	case chunkKinds[kind]:
		params := obj{}
		update, err := encodeChunk(kind, u, e.native, params)
		if err != nil {
			return err
		}
		e.notify(update, params)
	case kind == "tool_call_update":
		t, params, err := toolCallObject(u)
		if err != nil {
			return err
		}
		if acpExtra(u)["@inRequest"] == true {
			e.held = t
			return nil
		}
		variant := str(acpExtra(u)["@variant"])
		if variant == "" {
			variant = "tool_call_update"
		}
		update := obj{"sessionUpdate": variant}
		for k, v := range t {
			update[k] = v
		}
		e.notify(update, params)
	case kind == "request_update":
		return e.request(u)
	case passThrough[kind]:
		update := cp(u)
		e.notify(update, obj{})
	case kind == "step_update", kind == "hook_update", kind == "checkpoint", kind == "loss", kind == "injected_context_update":
		e.lose("dropped", kind+" has no ACP place") // spec/codecs.md §2.3
	default:
		e.lose("dropped", kind+" is not encoded by this codec")
	}
	return nil
}

// turn writes a turn's end as the response to its prompt request; a running turn with a prompt request
// waits for its user message.
func (e *encoder) turn(u obj) error {
	id := str(u["turnId"])
	if u["status"] == "running" {
		if corr, ok := o(u["native"])["correlation"]; ok {
			e.turns[id] = corr
			e.prompt = obj{"turnId": id, "id": corr}
		}
		return nil
	}
	corr, ok := e.turns[id]
	if u["status"] != "completed" || !ok {
		return nil // a cancellation, or a turn without a prompt request (a replay)
	}
	ex := acpExtra(u)
	if errObj, ok := ex["error"]; ok {
		e.emit("agent", obj{"jsonrpc": "2.0", "id": corr, "error": errObj})
		return nil
	}
	res := obj{"stopReason": u["stopReason"]}
	for k, v := range ex {
		res[k] = v
	}
	e.emit("agent", obj{"jsonrpc": "2.0", "id": corr, "result": res})
	return nil
}

// promptRequest writes the client's session/prompt from its turn and user message.
func (e *encoder) promptRequest(u obj) error {
	p := obj{"sessionId": e.session}
	id := str(u["messageId"])
	switch n := e.native[id]; {
	case n["idAbsent"] == true:
	case n["id"] != nil:
		p["messageId"] = n["id"]
	case strings.HasPrefix(id, "n:"):
		p["messageId"] = strings.TrimPrefix(id, "n:")
	default:
		p["messageId"] = id
	}
	var blocks []any
	for _, x := range list(u["content"]) {
		b, err := contentBlock(o(x))
		if err != nil {
			return err
		}
		blocks = append(blocks, b)
	}
	p["prompt"] = blocks
	for k, v := range acpExtra(u) {
		p[k] = v
	}
	e.emit("client", obj{"jsonrpc": "2.0", "id": e.prompt["id"], "method": "session/prompt", "params": p})
	e.prompt = nil
	return nil
}

// toolCallObject writes a tool call patch back as the ACP tool call fields, and the params members ACP in
// kept beside it.
func toolCallObject(u obj) (obj, obj, error) {
	t := obj{}
	id := str(u["toolCallId"])
	if n := o(u["native"]); n["id"] != nil {
		t["toolCallId"] = n["id"]
	} else {
		t["toolCallId"] = strings.TrimPrefix(id, "n:")
	}
	for _, k := range []string{"title", "kind", "status", "locations", "rawOutput"} {
		if v, ok := u[k]; ok {
			t[k] = v
		}
	}
	if v, ok := u["input"]; ok {
		t["rawInput"] = v
	}
	if items, ok := u["content"]; ok {
		var out []any
		for _, x := range list(items) {
			item := cp(o(x))
			switch item["type"] {
			case "content":
				b, err := contentBlock(o(item["content"]))
				if err != nil {
					return nil, nil, err
				}
				item["content"] = b
			case "terminal":
				item["terminalId"] = strings.TrimPrefix(str(item["terminalId"]), "n:")
			}
			out = append(out, item)
		}
		t["content"] = out
	}
	params := obj{}
	for k, v := range acpExtra(u) {
		switch k {
		case "@variant", "@inRequest":
		case "@params":
			for pk, pv := range o(v) {
				params[pk] = pv
			}
		default:
			t[k] = v
		}
	}
	return t, params, nil
}

// request writes a request of the agent's, and the client's answer to it.
func (e *encoder) request(u obj) error {
	id := str(u["requestId"])
	ex := acpExtra(u)
	switch u["status"] {
	case "pending":
		corr := o(u["native"])["correlation"]
		e.requests[id] = obj{"id": corr, "type": u["type"]}
		p := obj{"sessionId": e.session}
		method := "session/request_permission"
		if u["type"] == "question" {
			method = "elicitation/create"
			q := o(u["question"])
			p["message"], p["mode"] = q["message"], q["mode"]
			if s, ok := q["schema"]; ok {
				p["requestedSchema"] = s
			}
			if url, ok := q["url"]; ok {
				p["url"] = url
			}
			if call := str(u["toolCallId"]); call != "" {
				p["toolCallId"] = strings.TrimPrefix(call, "n:")
			}
		} else {
			p["toolCall"] = e.held
			p["options"] = optionsOut(list(o(u["permission"])["options"]))
			e.held = nil
		}
		for k, v := range ex {
			p[k] = v
		}
		e.emit("agent", obj{"jsonrpc": "2.0", "id": corr, "method": method, "params": p})
	case "answered", "cancelled":
		r := e.requests[id]
		if r == nil {
			e.lose("dropped", "an answer to a request this log did not ask")
			return nil
		}
		delete(e.requests, id)
		if errObj, ok := ex["error"]; ok {
			e.emit("client", obj{"jsonrpc": "2.0", "id": r["id"], "error": errObj})
			return nil
		}
		a := o(u["answer"])
		res := obj{}
		if r["type"] == "question" {
			res["action"] = a["action"]
			if c, ok := a["content"]; ok {
				res["content"] = c
			}
		} else {
			out := obj{"outcome": a["outcome"]}
			if opt, ok := a["optionId"]; ok {
				out["optionId"] = opt
			}
			for k, v := range o(ex["outcome"]) {
				out[k] = v
			}
			res["outcome"] = out
		}
		for k, v := range ex {
			if k != "outcome" {
				res[k] = v
			}
		}
		if mine := answerMeta(a); len(mine) > 0 {
			meta := obj{}
			for k, v := range o(res["_meta"]) {
				meta[k] = v
			}
			merged := obj{}
			for k, v := range o(meta["agentwire"]) { // members kept from the decoded _meta.agentwire
				merged[k] = v
			}
			for k, v := range mine {
				merged[k] = v
			}
			meta["agentwire"] = merged
			res["_meta"] = meta
		}
		e.emit("client", obj{"jsonrpc": "2.0", "id": r["id"], "result": res})
	}
	return nil
}

// answerOnly are an answer's fields ACP has no place for, carried in the result's _meta.agentwire
// (codecs.md §2).
var answerOnly = []string{"message", "updatedInput", "rules", "interrupt", "notes"}

func isAnswerOnly(k string) bool {
	for _, x := range answerOnly {
		if x == k {
			return true
		}
	}
	return false
}

func answerMeta(a obj) obj {
	out := obj{}
	for _, k := range answerOnly {
		if v, ok := a[k]; ok {
			out[k] = v
		}
	}
	return out
}

func encodeChunk(kind string, u obj, nat map[string]obj, params obj) (obj, error) {
	id := str(u["messageId"])
	update := obj{"sessionUpdate": kind}
	n := nat[id]
	switch {
	case n["idAbsent"] == true:
	case n["id"] != nil:
		raw, ok := n["id"].(string)
		if !ok {
			return nil, fmt.Errorf("message %s: its native id was kept only as a digest", id)
		}
		update["messageId"] = raw
	case strings.HasPrefix(id, "n:"):
		update["messageId"] = strings.TrimPrefix(id, "n:")
	default:
		update["messageId"] = id // from another codec: the opaque id (spec/codecs.md §2.3)
	}
	entry, ok := u["content"].(obj)
	if !ok {
		return nil, errors.New("only chunks with a content entry are encoded")
	}
	block, err := contentBlock(entry)
	if err != nil {
		return nil, err
	}
	update["content"] = block
	for k, v := range acpExtra(u) {
		if k == "@params" {
			for pk, pv := range o(v) {
				params[pk] = pv
			}
			continue
		}
		update[k] = v
	}
	return update, nil
}

func copyWithout(m obj, drop string) obj {
	out := obj{}
	for k, v := range m {
		if k != drop {
			out[k] = v
		}
	}
	return out
}

// optionsOut writes options for ACP: an option's effect, which ACP's options lack, goes in its
// _meta.agentwire (codecs.md §2).
func optionsOut(opts []any) []any {
	out := make([]any, len(opts))
	for i, x := range opts {
		m := o(x)
		eff, ok := m["effect"]
		if !ok {
			out[i] = x
			continue
		}
		c := copyWithout(m, "effect")
		meta := obj{}
		for k, v := range o(m["_meta"]) {
			meta[k] = v
		}
		aw := obj{}
		for k, v := range o(meta["agentwire"]) {
			aw[k] = v
		}
		aw["effect"] = eff
		meta["agentwire"] = aw
		c["_meta"] = meta
		out[i] = c
	}
	return out
}

// optionsIn reads options from ACP: an effect our encoder carried in _meta.agentwire comes back to the
// option.
func optionsIn(opts []any) []any {
	out := make([]any, len(opts))
	for i, x := range opts {
		m := o(x)
		aw := o(o(m["_meta"])["agentwire"])
		eff, ok := aw["effect"]
		switch eff {
		case "allow", "reject", "allow_modified":
		default:
			ok = false // not ours to read: it stays a leftover
		}
		if !ok {
			out[i] = x
			continue
		}
		c := copyWithout(m, "_meta")
		c["effect"] = eff
		rest := copyWithout(o(m["_meta"]), "agentwire")
		if left := copyWithout(aw, "effect"); len(left) > 0 {
			rest["agentwire"] = left
		}
		if len(rest) > 0 {
			c["_meta"] = rest
		}
		out[i] = c
	}
	return out
}
