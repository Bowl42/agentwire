// Package claudecode is the Claude Code codec (spec/codecs.md §3). It decodes Claude Code's stream-json
// protocol (stdout, and the lines a host wrote to stdin) and its session transcript into neutral logs.
//
// This is the first slice, verified against a real Claude Code 2.1.332 driven by a synthetic model
// (tools/claudeslice). It maps one turn's prompt, steps, thinking, text, tool calls with their results,
// permission requests with their answers, the session's init and the turn's result, transcript attachments
// of known injected types as injected context, and the context Claude Code is known to add unreported (header
// unreported, per version). Other lines are kept as
// raw updates: those known to have no effect on the model history say so, the others leave the projection
// incomplete. Subagent lines (parent_tool_use_id set) and compaction are not mapped yet; a log holding
// them is labelled partial.
package claudecode

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/validate"
	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/anthropic"
	"github.com/Bowl42/modelwire/neutral"
)

// Name is the codec's name in neutral logs.
const Name = "claude-code"

// Version is this codec's version, written into log headers.
const Version = "0.1.0"

// Codec decodes Claude Code sessions into neutral logs.
type Codec struct {
	// Namespace is the log store namespace the decoded log belongs to (spec/neutral.md §2.1); Name when empty.
	Namespace string
	// Limits bound the input and what the codec keeps (validate.Defaults when zero; spec/codecs.md §3.9).
	Limits validate.Limits
}

// limits are the Limits given, checked, or the defaults when none are given.
func (c Codec) limits() (validate.Limits, error) {
	if c.Limits == (validate.Limits{}) {
		return validate.Defaults(), nil
	}
	if err := c.Limits.CheckBounds(); err != nil {
		return validate.Limits{}, fmt.Errorf("claudecode: limits: %w", err)
	}
	return c.Limits, nil
}

// Line is one line of a stream-json session as a host saw it: Dir "out" for what Claude Code wrote to
// stdout, "in" for what the host wrote to its stdin.
type Line struct {
	Dir  string          `json:"dir"`
	Line json.RawMessage `json:"line"`
}

type obj = native.Obj

// Ids (spec/codecs.md §3.1). Derived ids take the inputs codecs.md lists, in order.
func turnID(session, promptUUID string) string {
	return fold.DeriveID(Name, "turn", session, promptUUID)
}
func stepID(responseID string) string { return fold.DeriveID(Name, "step", responseID, 1) }
func blockID(responseID string, index int) string {
	return fold.DeriveID(Name, "message", responseID, 1, index)
}
func requestID(session, toolUseID string, ordinal int) string {
	return fold.DeriveID(Name, "request", session, toolUseID, ordinal)
}

// nativeID is n:<id> where the id fits, else derived from it (spec/neutral.md §2.3).
func nativeID(kind, id string) string {
	if s := "n:" + id; validate.Id(s) == nil {
		return s
	}
	return fold.DeriveID(Name, kind, id)
}

// unreported is what each Claude Code version is known to add to the model's input without reporting it, in
// either form, with its evidence in spec/codecs.md §3.6. Versions not listed get no statement.
var unreported = map[string][]string{
	"2.1.332": {"injected_context", "system_prompt", "tool_definitions"},
}

// injectedTypes are the transcript attachment types known to be context Claude Code adds to the model's
// input (spec/codecs.md §3.7); notInjected are those observed to add nothing.
var (
	injectedTypes = map[string]bool{"environment": true, "model": true, "date": true, "total_tokens_reminder": true,
		"deferred_tools_delta": true, "agent_listing_delta": true, "skill_listing": true, "remote_session_change": true}
	notInjected = map[string]bool{"session_context": true, "prompt_snapshot": true}
)

// builder collects the neutral entries of one session, encoded as they are written, within the bounds of
// spec/codecs.md §3.9.
type builder struct {
	source     string
	lim        validate.Limits
	session    string
	version    string          // the Claude Code version the lines name
	out        *native.Log     // entries written, within the bounds
	closed     map[string]bool // responses whose steps ended, within the duplicate window
	closedOrd  []string
	exhausted  bool              // ended responses were forgotten
	isolated   map[string]string // tool-use id -> the id its call got in an isolated step, never forgotten
	skipping   string            // a repeated response whose stream events are skipped (reported at its message_start)
	unverified int               // steps opened since, that may repeat a forgotten response
	turn       string
	partial    bool
	steps      map[string]*step // by response id
	order      []*step          // steps in the order they opened
	live       *step            // the step whose stream events are arriving
	open       int              // the index of the stream block open in live, or -1
	openType   string           // its native block type
	inputs     []any            // HistoryRefs that enter before the next step
	requests   map[string]*request
	ordinals   map[string]int      // permission requests per tool use
	frags      map[string]seenFrag // fragments by uuid, within the duplicate window
	fragOrder  []string            // their uuids, oldest first
}

type step struct {
	id       string
	response string
	epoch    int // >0: opened after ended responses were forgotten, under ids of its own
	stop     obj // the completion a fragment announced, applied once its response has ended
	settled  bool
	written  bool                                 // output written
	blocks   int                                  // fragments seen (the index of the next one)
	decoder  *dialect.EventDecoder[neutral.Event] // stream events of this response
	index    map[int]*block                       // block index -> entity
}

// block is one content block of a response: its entity, and whether an authoritative fragment gave it whole.
type block struct {
	kind   string // message or toolCall
	update string // the update that names it: agent_message, agent_thought or tool_call_update
	id     string
	whole  bool
}

// setBlock records a block of the step, within the list-entry bound of its output.
func (b *builder) setBlock(s *step, index int, x *block) {
	s.index[index] = x
	if err := b.tracked(); err != nil {
		b.fail(err)
	}
	if int64(len(s.index)) > b.lim.ListEntries {
		b.fail(fmt.Errorf("a response with %d blocks, over the list-entry bound", len(s.index)))
	}
}

// isolatedCall is the id of a tool call in a step opened after ended responses were forgotten.
func isolatedCall(toolUse string, epoch int) string {
	return fold.DeriveID(Name, "toolCall", toolUse, "unverified", epoch)
}

// callID is the id of a tool call a step makes: its native id, or in an isolated step an id of its own,
// remembered so its result and requests reach the same call. A mapping is never forgotten: a result that
// missed it would fall back to the native id, which may name an earlier call. Mappings count once each,
// against the tombstone bound, and over it the decode fails.
func (b *builder) callID(s *step, toolUse string) string {
	if s == nil || s.epoch == 0 {
		return nativeID("toolCall", toolUse)
	}
	id := isolatedCall(toolUse, s.epoch)
	if _, known := b.isolated[toolUse]; !known {
		if int64(len(b.isolated)) >= b.lim.Tombstones {
			b.fail(fmt.Errorf("%d isolated tool calls, over the tombstone bound", len(b.isolated)+1))
		}
	}
	b.isolated[toolUse] = id
	return id
}

// refCallID is the id of the call a tool result or request names by its tool-use id.
func (b *builder) refCallID(toolUse string) string {
	if id, ok := b.isolated[toolUse]; ok {
		return id
	}
	return nativeID("toolCall", toolUse)
}

// blockID is the id of the step's block at index: derived from the response, and for a step opened after
// ended responses were forgotten also from its epoch, so it never names an ended step's block.
func (s *step) blockID(index int) string {
	if s.epoch == 0 {
		return blockID(s.response, index)
	}
	return fold.DeriveID(Name, "message", s.response, 1, index, "unverified", s.epoch)
}

// output is the step's blocks in index order (spec/codecs.md §3.2), written once when the response ends.
func (s *step) output() []any {
	idx := make([]int, 0, len(s.index))
	for i := range s.index {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	out := make([]any, 0, len(idx))
	for _, i := range idx {
		out = append(out, obj{"ref": obj{"kind": s.index[i].kind, "id": s.index[i].id}})
	}
	return out
}

// end writes the step's output with u, the update that ends it, once. A step whose response has ended is no
// longer tracked; its response id is remembered within the duplicate window, so a late fragment is
// recognized.
func (b *builder) end(s *step, u obj) {
	if !s.written {
		u["output"] = s.output()
		s.written = true
	}
	b.add(u)
	if u["status"] != "completed" {
		return
	}
	delete(b.steps, s.response)
	for i, x := range b.order {
		if x == s {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
	b.closed[s.response] = true
	b.closedOrd = append(b.closedOrd, s.response)
	if int64(len(b.closedOrd)) > b.lim.Tombstones {
		delete(b.closed, b.closedOrd[0])
		b.closedOrd = b.closedOrd[1:]
		if !b.exhausted {
			// From here a late fragment cannot be told from a new response (spec/codecs.md §3.9).
			b.exhausted, b.partial = true, true
			b.add(obj{"sessionUpdate": "loss", "kind": "resource_exhausted",
				"detail": "ended responses over the tombstone bound: a late fragment can no longer be told from a new response"})
		}
	}
}

type request struct {
	id     string
	digest string
	input  any
	callID string // the tool call it asks about
}

func newBuilder(source string, lim validate.Limits) *builder {
	return &builder{source: source, lim: lim, out: native.NewLog(lim), isolated: map[string]string{}, open: -1, closed: map[string]bool{}, frags: map[string]seenFrag{}, steps: map[string]*step{}, requests: map[string]*request{}, ordinals: map[string]int{}}
}

func (b *builder) add(u obj) { b.entry(u, true) }

// entry writes one entry, encoded as it is written within the bounds (internal/native).
func (b *builder) entry(u obj, affects bool) {
	b.out.Add(u, native.Meta{TurnID: b.turn, NoHistory: !affects})
}

// fail records the first bound exceeded.
func (b *builder) fail(err error) { b.out.Fail(err) }

func (b *builder) raw(typ string, data any, affects bool) {
	b.entry(obj{"sessionUpdate": "raw", "codec": Name, "type": typ, "data": data}, affects)
}

// live counts what the builder tracks against the live-entity bound.
func (b *builder) tracked() error {
	n := len(b.steps) + len(b.requests) + len(b.ordinals)
	for _, s := range b.steps {
		n += len(s.index) // the blocks of a step not ended yet (spec/codecs.md §3.9)
	}
	if int64(n) > b.lim.LiveEntities {
		return fmt.Errorf("%d tracked steps, blocks and requests, over the live-entity bound", n)
	}
	return nil
}

// log renders the collected updates as a neutral log.
func (b *builder) log(namespace string) ([]json.RawMessage, error) {
	if b.session == "" {
		return nil, errors.New("claudecode: no session id")
	}
	history := "exact"
	if b.partial {
		history = "partial"
	}
	if namespace == "" {
		namespace = Name
	}
	header := obj{"agentwire": 1, "namespace": namespace, "sessionId": nativeID("session", b.session),
		"codec": Name, "codecVersion": Version, "source": b.source, "history": history}
	if u, ok := unreported[b.version]; ok {
		header["unreported"] = u
	}
	log, err := b.out.With(header)
	if err != nil {
		return nil, fmt.Errorf("claudecode: %w", err)
	}
	return log, nil
}

// prompt opens a turn with its prompt (spec/neutral.md §5.1).
func (b *builder) prompt(uuid string, message json.RawMessage) error {
	content, err := userContent(message)
	if err != nil {
		return err
	}
	if b.turn != "" && b.source == "transcript" {
		// The transcript has no result line: a turn ends where the next prompt begins (spec/codecs.md §3.7).
		b.add(obj{"sessionUpdate": "turn_update", "turnId": b.turn, "status": "completed"})
	}
	b.turn = turnID(b.session, uuid)
	b.add(obj{"sessionUpdate": "turn_update", "turnId": b.turn, "status": "running", "promptMessageId": nativeID("message", uuid)})
	b.add(obj{"sessionUpdate": "user_message", "messageId": nativeID("message", uuid), "content": content,
		"delivery": "prompt", "deliveryState": "delivered", "source": "user"})
	return nil
}

// userContent decodes a user MessageParam with modelwire and returns its user Parts as content entries.
func userContent(message json.RawMessage) ([]any, error) {
	ms, err := anthropic.Messages.DecodeMessages([][]byte{message})
	if err != nil {
		return nil, err
	}
	var out []any
	for _, m := range ms.Messages {
		if m.Role != neutral.RoleUser {
			continue
		}
		for _, p := range m.Parts {
			out = append(out, obj{"kind": "part", "part": toObj(p)})
		}
	}
	return out, nil
}

// stepFor returns the step of a model response, opening it (with the inputs waiting for it) when new.
func (b *builder) stepFor(responseID, model string) *step {
	s := b.steps[responseID]
	if s != nil {
		return s
	}
	s = &step{id: stepID(responseID), response: responseID, index: map[int]*block{}}
	if b.exhausted {
		// The response may be one already ended and forgotten, even with a message_start: its step, blocks
		// and tool calls get ids of their own, so nothing ended is reopened or replaced.
		b.unverified++
		s.epoch = b.unverified
		s.id = fold.DeriveID(Name, "step", responseID, 1, "unverified", s.epoch)
	}
	b.steps[responseID] = s
	if err := b.tracked(); err != nil {
		b.fail(err)
	}
	b.order = append(b.order, s)
	u := obj{"sessionUpdate": "step_update", "stepId": s.id, "responseId": responseID, "attempt": 1, "status": "running"}
	if b.turn != "" {
		u["turnId"] = b.turn
	}
	if model != "" {
		u["model"] = model
	}
	if len(b.inputs) > 0 {
		u["inputs"] = b.inputs
		b.inputs = nil
	}
	b.add(u)
	return s
}

// fragment applies one assistant message holding one content block: the block's authoritative snapshot
// (spec/codecs.md §3.8). index is the block's index in its response.
func (b *builder) fragment(message json.RawMessage, index int) error {
	r, err := anthropic.Messages.DecodeResponse(nil, message)
	if err != nil {
		return err
	}
	if len(r.Parts) != 1 {
		return fmt.Errorf("an assistant line with %d content blocks", len(r.Parts))
	}
	s := b.stepFor(r.ID, r.Model)
	p := r.Parts[0]
	switch p.Type {
	case neutral.PartToolCall:
		tc := p.ToolCall
		id := b.callID(s, tc.ID)
		var input any
		if len(tc.Arguments) > 0 {
			input, _ = decode(tc.Arguments)
		}
		mp := toObj(neutral.Part{Type: neutral.PartToolCall, ToolCall: &neutral.ToolCall{ID: tc.ID, Name: tc.Name,
			Namespace: tc.Namespace}, Origin: p.Origin, Signature: p.Signature, ID: p.ID, Group: p.Group})
		mp["tool_call"].(obj)["arguments"] = nil
		u := obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "name": tc.Name, "stepId": s.id,
			"status": "pending", "input": input, "modelPart": mp}
		detail(u, tc.Name, input)
		b.add(u)
		b.setBlock(s, index, &block{kind: "toolCall", update: "tool_call_update", id: id, whole: true})
	case neutral.PartReasoning, neutral.PartText:
		kind := "agent_message"
		if p.Type == neutral.PartReasoning {
			kind = "agent_thought"
		}
		id := s.blockID(index)
		b.add(obj{"sessionUpdate": kind, "messageId": id, "stepId": s.id, "status": "final",
			"content": []any{obj{"kind": "part", "part": toObj(p)}}})
		b.setBlock(s, index, &block{kind: "message", update: kind, id: id, whole: true})
	default:
		b.raw("assistant", obj{"part": toObj(p)}, true)
	}
	if r.StopReason != "" && !s.settled {
		// Every fragment of a transcript response repeats the stop reason (observed); the step completes
		// once its last fragment is in.
		s.stop = obj{"sessionUpdate": "step_update", "stepId": s.id, "status": "completed",
			"stopReason": string(r.StopReason), "stopDetail": r.StopDetail}
	}
	return nil
}

// settle completes the steps whose responses have ended: all but the response the current line belongs to.
func (b *builder) settle(current string) {
	for _, s := range append([]*step(nil), b.order...) {
		if s.stop != nil && s.response != current {
			b.end(s, s.stop)
			s.stop = nil
			s.settled = true
		}
	}
}

// truncated ends a response the input stopped inside (spec/codecs.md §3.8, Ending): its decoder is ended,
// the step and the blocks no fragment gave whole are marked incomplete, and the loss is recorded. The step
// keeps its status: only Claude Code's own report completes it.
func (b *builder) truncated(s *step) {
	detail := "the input ended inside the response"
	if err := s.decoder.End(); err != nil {
		detail += ": " + err.Error()
	}
	s.decoder, b.live = nil, nil
	b.end(s, obj{"sessionUpdate": "step_update", "stepId": s.id, "incomplete": true})
	idx := make([]int, 0, len(s.index))
	for i := range s.index {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		x := s.index[i]
		if x.whole {
			continue
		}
		field := "messageId"
		if x.kind == "toolCall" {
			field = "toolCallId"
		}
		b.add(obj{"sessionUpdate": x.update, field: x.id, "incomplete": true})
	}
	b.add(obj{"sessionUpdate": "loss", "kind": "unreadable", "refs": []any{obj{"kind": "step", "id": s.id}},
		"detail": detail})
}

// finish writes, at the input's end, the output of steps whose end the input did not show.
func (b *builder) finish() {
	for _, s := range b.order {
		if !s.written && len(s.index) > 0 {
			b.end(s, obj{"sessionUpdate": "step_update", "stepId": s.id})
		}
	}
}

// detail fills a tool call's detail from the input of a tool whose schema the codec knows
// (spec/codecs.md §3.4).
func detail(u obj, name string, input any) {
	in, _ := input.(obj)
	switch name {
	case "Bash":
		u["kind"] = "execute"
		d := obj{"type": "command", "command": in["command"]}
		if bg, ok := in["run_in_background"].(bool); ok {
			d["background"] = bg
		}
		u["detail"] = d
		if t, ok := in["description"].(string); ok {
			u["title"] = t
		}
	default:
		u["kind"] = "other"
		u["detail"] = obj{"type": "tool"}
	}
}

// user applies a user line (spec/codecs.md §3.2, §3.8). Without tool results it is a prompt. Otherwise it is
// what Claude Code sent the model before its next response: its segments, in order, become that step's
// inputs. Tool segments give their calls' results; each user segment is a user message whose id is the
// line's uuid for the first and derived from it and the segment's index for the others.
func (b *builder) user(uuid string, message json.RawMessage, toolUseResult any) error {
	if uuid == "" {
		return errors.New("a user line without a uuid: its message cannot be identified")
	}
	ms, err := anthropic.Messages.DecodeMessages([][]byte{message})
	if err != nil {
		return err
	}
	tools := false
	for _, m := range ms.Messages {
		tools = tools || m.Role == neutral.RoleTool
	}
	if !tools {
		return b.prompt(uuid, message)
	}
	users := 0
	for i, m := range ms.Messages {
		if m.Role != neutral.RoleTool {
			id := nativeID("message", uuid)
			if users > 0 {
				id = fold.DeriveID(Name, "message", uuid, i)
			}
			users++
			var content []any
			for _, p := range m.Parts {
				content = append(content, obj{"kind": "part", "part": toObj(p)})
			}
			b.add(obj{"sessionUpdate": "user_message", "messageId": id, "content": content,
				"deliveryState": "delivered"})
			b.input(obj{"ref": obj{"kind": "message", "id": id}})
			continue
		}
		for _, p := range m.Parts {
			if p.Type != neutral.PartToolResult {
				continue
			}
			tr := p.ToolResult
			id := b.refCallID(tr.CallID)
			status := "completed"
			if tr.IsError {
				status = "failed"
			}
			u := obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": status, "result": toObj(*tr),
				"resultDelivery": "delivered"}
			if toolUseResult != nil {
				u["rawOutput"] = toolUseResult
				if r, ok := toolUseResult.(obj); ok {
					d := obj{}
					for _, k := range []string{"stdout", "stderr"} {
						if v, ok := r[k].(string); ok {
							d[k] = v
						}
					}
					if len(d) > 0 {
						u["detail"] = d
					}
				}
			}
			b.add(u)
			b.input(obj{"ref": obj{"kind": "toolCall", "id": id}})
			delete(b.ordinals, tr.CallID) // its result is in: no more requests about it
		}
	}
	return nil
}

// input queues a HistoryRef for the next step's inputs, within the list-entry bound.
func (b *builder) input(ref obj) {
	b.inputs = append(b.inputs, ref)
	if int64(len(b.inputs)) > b.lim.ListEntries {
		b.fail(fmt.Errorf("%d inputs before one step, over the list-entry bound", len(b.inputs)))
	}
}

// permission records a can_use_tool control request (spec/codecs.md §3.2).
func (b *builder) permission(correlation string, req obj) {
	toolUse, _ := req["tool_use_id"].(string)
	b.ordinals[toolUse]++
	id := requestID(b.session, toolUse, b.ordinals[toolUse])
	digest := inputDigest(req["input"])
	b.requests[correlation] = &request{id: id, digest: digest, input: req["input"], callID: b.refCallID(toolUse)}
	if err := b.tracked(); err != nil {
		b.fail(err)
	}
	options := []any{obj{"optionId": "allow", "name": "Allow", "kind": "allow_once"}}
	perm := obj{"options": nil}
	if sugg := list(req["permission_suggestions"]); len(sugg) > 0 {
		options = append(options, obj{"optionId": "allow_always", "name": "Always allow", "kind": "allow_always"})
		var rules []any
		for _, s := range sugg {
			rules = append(rules, obj{"optionId": "allow_always", "kind": "PermissionUpdate", "value": s})
		}
		perm["rules"] = rules
	}
	options = append(options, obj{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		obj{"optionId": "deny_stop", "name": "Deny and stop", "kind": "reject_once"})
	perm["options"] = options
	if d, ok := req["description"].(string); ok {
		perm["title"] = d
	}
	if r, ok := req["decision_reason"].(string); ok {
		perm["reason"] = r
	}
	if p, ok := req["blocked_path"].(string); ok && p != "" {
		perm["paths"] = []any{p}
	}
	perm["subject"] = obj{"type": "tool_call", "toolCallId": b.refCallID(toolUse)}
	u := obj{"sessionUpdate": "request_update", "requestId": id, "type": "permission", "revision": 1,
		"status": "pending", "toolCallId": b.refCallID(toolUse), "inputDigest": digest, "permission": perm,
		"native": obj{"codec": Name, "correlation": correlation}}
	if in, ok := req["input"]; ok {
		u["presentedInput"] = in // what Claude Code asks about, after any hook rewrote it
	}
	b.add(u)
}

// answer records the host's control_response to a permission request. Claude Code acknowledges nothing,
// so the request is answered at submission (spec/neutral.md §9.3).
func (b *builder) answer(resp obj) {
	correlation, _ := resp["request_id"].(string)
	r := b.requests[correlation]
	if r == nil {
		return
	}
	pr, _ := resp["response"].(obj)
	a := obj{"revision": 1, "inputDigest": r.digest, "acknowledged": false, "outcome": "selected"}
	switch pr["behavior"] {
	case "allow":
		a["optionId"] = "allow"
		if ups := list(pr["updatedPermissions"]); len(ups) > 0 {
			a["optionId"] = "allow_always"
			var rules []any
			for _, x := range ups {
				rules = append(rules, obj{"optionId": "allow_always", "kind": "PermissionUpdate", "value": x})
			}
			a["rules"] = rules
		}
		if ui, ok := pr["updatedInput"]; ok {
			a["updatedInput"] = ui
		}
	default:
		a["optionId"] = "deny"
		if pr["interrupt"] == true {
			a["optionId"] = "deny_stop"
			a["interrupt"] = true
		}
		if m, ok := pr["message"].(string); ok {
			a["message"] = m
		}
	}
	b.add(obj{"sessionUpdate": "request_update", "requestId": r.id, "status": "answered", "answer": a, "answeredBy": "user"})
	if ui, ok := a["updatedInput"]; ok {
		// Claude Code runs an allowed call with the answer's input (spec/neutral.md §7, §9.1).
		b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": r.callID, "dispatchedInput": ui})
	}
	delete(b.requests, correlation)
}

func inputDigest(input any) string {
	c, err := jcs.Value(input)
	if err != nil {
		return ""
	}
	s := sha256.Sum256(c)
	return hex.EncodeToString(s[:])
}

// init maps system/init to the session's info and settings (spec/codecs.md §3.2).
func (b *builder) init(m obj) {
	u := obj{"sessionUpdate": "session_info_update", "agent": obj{"name": Name, "version": m["claude_code_version"]}}
	if cwd, ok := m["cwd"].(string); ok {
		u["cwd"] = cwd
	}
	var tools []any
	for _, t := range list(m["tools"]) {
		tools = append(tools, obj{"name": t})
	}
	if len(tools) > 0 {
		u["tools"] = tools
	}
	b.add(u)
	var opts []any
	if model, ok := m["model"].(string); ok {
		opts = append(opts, obj{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": model})
	}
	if mode, ok := m["permissionMode"].(string); ok {
		opts = append(opts, obj{"id": "mode", "name": "Permission mode", "category": "mode", "type": "select", "currentValue": mode})
	}
	if len(opts) > 0 {
		b.add(obj{"sessionUpdate": "config_option_update", "configOptions": opts})
	}
}

// DecodeStream decodes a stream-json session (spec/codecs.md §3.2): the lines Claude Code wrote and the
// lines the host wrote, in the order they happened.
func (c Codec) DecodeStream(lines []Line) ([]json.RawMessage, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, err
	}
	b := newBuilder("live", lim)
	var total int64
	// First reading: the session and version, which ids and the header need before the host's prompt
	// (it comes before Claude Code names the session). No decoded line is kept.
	for i, l := range lines {
		if total += int64(len(l.Line)); total > lim.MemoryBudget {
			return nil, errors.New("claudecode: session over the memory budget")
		}
		m, err := native.Parse(l.Line, lim)
		if err != nil {
			return nil, fmt.Errorf("claudecode: line %d: %w", i, err)
		}
		if sid := str(m["session_id"]); sid != "" && b.session == "" {
			b.session = sid
		}
		if v := str(m["claude_code_version"]); v != "" && b.version == "" {
			b.version = v
		}
	}
	for i, l := range lines {
		m, _ := native.Parse(l.Line, lim) // checked above
		if sid := str(m["session_id"]); sid != "" && sid != b.session {
			return nil, fmt.Errorf("claudecode: line %d belongs to session %s, the log to %s", i, sid, b.session)
		}
		if err := b.streamLine(l.Dir, m); err != nil {
			return nil, fmt.Errorf("claudecode: line %d: %w", i, err)
		}
		if err := b.out.Err(); err != nil {
			return nil, fmt.Errorf("claudecode: line %d: %w", i, err)
		}
	}
	if b.live != nil {
		b.truncated(b.live)
	}
	b.settle("")
	b.finish()
	return b.log(c.Namespace)
}

func (b *builder) streamLine(dir string, m obj) error {
	typ, _ := m["type"].(string)
	if p, ok := m["parent_tool_use_id"].(string); ok && p != "" {
		b.partial = true // subagent lines are not mapped in this slice
		b.raw(typ, m, true)
		return nil
	}
	if typ != "assistant" && typ != "stream_event" {
		b.settle("")
	}
	if dir == "in" {
		switch typ {
		case "user":
			return b.user(str(m["uuid"]), mustRaw(m["message"]), nil)
		case "control_response":
			if r, ok := m["response"].(obj); ok {
				b.answer(r)
			}
			return nil
		case "control_request":
			if req, _ := m["request"].(obj); req["subtype"] == "interrupt" && b.live != nil {
				b.truncated(b.live) // an interrupt ends the response being streamed (spec/codecs.md §3.8)
			}
			return nil
		}
		return nil // other host lines do not change the conversation
	}
	switch typ {
	case "system":
		switch m["subtype"] {
		case "init":
			b.init(m)
		case "status", "thinking_tokens":
			b.raw("system/"+str(m["subtype"]), m, false)
		case "compact_boundary":
			b.partial = true // compaction is not mapped yet (spec/codecs.md §3.6)
			b.raw("system/compact_boundary", m, true)
		default:
			b.raw("system/"+str(m["subtype"]), m, true)
		}
	case "stream_event":
		return b.streamEvent(m)
	case "assistant":
		if b.replayed(m) {
			return nil
		}
		msg := mustRaw(m["message"])
		id, typ := responseIDOf(m["message"]), blockType(m["message"])
		if b.late(id) {
			return nil
		}
		s := b.stepFor(id, "")
		// The index is the stream block open when the fragment arrives, of the same type (spec/codecs.md
		// §3.2). Anything else is only the fragment's position, which is not evidence.
		idx := s.blocks
		if b.live == s && b.open >= 0 && b.openType == typ {
			idx = b.open
		} else {
			b.partial = true
		}
		s.blocks++
		b.remember(m, idx)
		return b.fragment(msg, idx)
	case "user":
		if m["isReplay"] == true {
			return nil // the prompt already recorded, same id
		}
		return b.user(str(m["uuid"]), mustRaw(m["message"]), m["tool_use_result"])
	case "control_request":
		req, _ := m["request"].(obj)
		if req["subtype"] == "can_use_tool" {
			b.permission(str(m["request_id"]), req)
			return nil
		}
		b.raw("control_request", m, false)
	case "result":
		if b.live != nil {
			b.truncated(b.live) // the turn ended inside a response
		}
		b.result(m)
	case "command_lifecycle":
		b.raw(typ, m, false) // a queued command's progress; its prompt arrives as a user line
	default:
		b.raw(typ, m, true)
	}
	return nil
}

// streamEvent feeds one raw Anthropic stream event to the response's decoder (spec/codecs.md §3.8) and
// applies the neutral events it yields: chunks and deltas, opened tool calls and the step's stop reason.
func (b *builder) streamEvent(m obj) error {
	ev, _ := m["event"].(obj)
	raw := mustRaw(ev)
	switch ev["type"] {
	case "content_block_start":
		cb, _ := ev["content_block"].(obj)
		n, err := strconv.Atoi(fmt.Sprint(ev["index"]))
		if err != nil || n < 0 {
			return fmt.Errorf("a content block with index %v", ev["index"])
		}
		b.open, b.openType = n, str(cb["type"])
	case "content_block_stop", "message_start", "message_stop":
		b.open, b.openType = -1, ""
	}
	if ev["type"] == "message_start" {
		if b.live != nil {
			b.truncated(b.live) // a new response began before the last one ended
		}
		msg, _ := ev["message"].(obj)
		b.skipping = ""
		if b.late(str(msg["id"])) {
			b.skipping = str(msg["id"]) // a response that already ended, again: reported once, its events skipped
			return nil
		}
		s := b.stepFor(str(msg["id"]), str(msg["model"]))
		d, err := anthropic.Messages.NewEventDecoder(dialect.WithMaxEvent(int(b.lim.NativeEvent)))
		if err != nil {
			return err
		}
		s.decoder = d
		b.live = s
	}
	s := b.live
	if s == nil && b.skipping != "" {
		if ev["type"] == "message_stop" {
			b.skipping = ""
		}
		return nil
	}
	if s == nil {
		// A line for a response already over (ended or cut off): invalid input (spec/codecs.md §3.8).
		b.add(obj{"sessionUpdate": "loss", "kind": "invalid", "detail": "a stream event outside a response"})
		return nil
	}
	events, err := s.decoder.Feed("", raw)
	if err != nil {
		return err
	}
	for _, e := range events {
		switch e.Type {
		case neutral.EventPartStart:
			p := e.Part
			switch p.Type {
			case neutral.PartText, neutral.PartReasoning:
				kind := "agent_message_chunk"
				if p.Type == neutral.PartReasoning {
					kind = "agent_thought_chunk"
				}
				id := s.blockID(e.Index)
				update := "agent_message"
				if p.Type == neutral.PartReasoning {
					update = "agent_thought"
				}
				b.setBlock(s, e.Index, &block{kind: "message", update: update, id: id})
				b.add(obj{"sessionUpdate": kind, "messageId": id, "content": obj{"kind": "part", "part": toObj(*p)}})
			case neutral.PartToolCall:
				id := b.callID(s, p.ToolCall.ID)
				b.setBlock(s, e.Index, &block{kind: "toolCall", update: "tool_call_update", id: id})
				mp := toObj(neutral.Part{Type: neutral.PartToolCall, ToolCall: &neutral.ToolCall{ID: p.ToolCall.ID,
					Name: p.ToolCall.Name, Namespace: p.ToolCall.Namespace}, Origin: p.Origin})
				mp["tool_call"].(obj)["arguments"] = nil
				b.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "name": p.ToolCall.Name, "stepId": s.id,
					"status": "pending", "modelPart": mp})
			}
		case neutral.EventDelta:
			x, ok := s.index[e.Index]
			if !ok || x.kind != "message" || e.Delta == nil {
				continue // tool arguments stream as text; the call's input comes whole with its fragment
			}
			d := obj{}
			if e.Delta.Text != "" {
				d["text"] = e.Delta.Text
			}
			if e.Delta.Signature != "" {
				d["signature"] = e.Delta.Signature
			}
			if len(d) == 0 {
				continue
			}
			b.add(obj{"sessionUpdate": x.update + "_chunk", "messageId": x.id, "delta": d})
		case neutral.EventEnd:
			if e.Response != nil && e.Response.StopReason != "" {
				s.settled, s.stop = true, nil
				b.end(s, obj{"sessionUpdate": "step_update", "stepId": s.id, "status": "completed",
					"stopReason": string(e.Response.StopReason), "stopDetail": e.Response.StopDetail})
			}
			if err := s.decoder.End(); err != nil {
				return err
			}
			s.decoder = nil
			b.live = nil
		}
	}
	return nil
}

// seenFrag is an applied fragment: the digest of its message's canonical form and the entity it gave.
type seenFrag struct {
	digest   [32]byte
	kind, id string
}

func fragDigest(message any) [32]byte {
	c, err := jcs.Value(message)
	if err != nil {
		return sha256.Sum256(mustRaw(message))
	}
	return sha256.Sum256(c)
}

// replayed reports whether an assistant line repeats a fragment applied within the duplicate window
// (spec/codecs.md §3.8, Fragments). An identical replay is skipped; one with other content is skipped and
// reported as a conflict, and the first stays.
func (b *builder) replayed(m obj) bool {
	uuid := str(m["uuid"])
	f, ok := b.frags[uuid]
	if uuid == "" || !ok {
		return false
	}
	if f.digest != fragDigest(m["message"]) {
		b.add(obj{"sessionUpdate": "loss", "kind": "conflict", "refs": []any{obj{"kind": f.kind, "id": f.id}},
			"detail": "a fragment replayed with other content"})
	}
	return true
}

// remember records an applied fragment, forgetting the oldest beyond the duplicate window.
func (b *builder) remember(m obj, index int) {
	uuid := str(m["uuid"])
	if uuid == "" {
		return
	}
	f := seenFrag{digest: fragDigest(m["message"]), kind: "message", id: blockID(responseIDOf(m["message"]), index)}
	if s := b.steps[responseIDOf(m["message"])]; s != nil {
		f.id = s.blockID(index)
	}
	if t := blockType(m["message"]); t == "tool_use" || t == "server_tool_use" {
		c, _ := list(m["message"].(obj)["content"])[0].(obj)
		f.kind, f.id = "toolCall", nativeID("toolCall", str(c["id"]))
		if s := b.steps[responseIDOf(m["message"])]; s != nil && s.epoch > 0 {
			f.id = isolatedCall(str(c["id"]), s.epoch)
		}
	}
	b.frags[uuid] = f
	b.fragOrder = append(b.fragOrder, uuid)
	if int64(len(b.fragOrder)) > b.lim.DuplicateWindow {
		delete(b.frags, b.fragOrder[0])
		b.fragOrder = b.fragOrder[1:]
	}
}

// late reports a fragment of a response whose step already ended, recorded as invalid input: a line arrived
// for a response already over (spec/codecs.md §3.8).
func (b *builder) late(response string) bool {
	if !b.closed[response] {
		return false
	}
	b.add(obj{"sessionUpdate": "loss", "kind": "invalid", "refs": []any{obj{"kind": "step", "id": stepID(response)}},
		"detail": "a fragment after its response ended"})
	return true
}

// blockType is the native type of an assistant line's single content block.
func blockType(message any) string {
	m, _ := message.(obj)
	if c := list(m["content"]); len(c) > 0 {
		x, _ := c[0].(obj)
		return str(x["type"])
	}
	return ""
}

func responseIDOf(message any) string {
	m, _ := message.(obj)
	return str(m["id"])
}

// result closes the turn (spec/codecs.md §3.3).
func (b *builder) result(m obj) {
	u := obj{"sessionUpdate": "turn_update", "turnId": b.turn, "status": "completed"}
	terminal := str(m["terminal_reason"])
	switch m["subtype"] {
	case "success":
		switch terminal {
		case "max_turns":
			u["stopReason"] = "max_turn_requests"
		case "aborted_streaming", "aborted_tools":
			u["stopReason"] = "cancelled"
		case "budget_exhausted":
			u["stopReason"] = "max_budget"
		case "completed":
			u["stopReason"] = "end_turn"
		default:
			switch r := str(m["stop_reason"]); r {
			case "end_turn", "max_tokens", "refusal":
				u["stopReason"] = r
			case "":
				u["stopReason"] = "end_turn"
			default:
				u["stopReason"] = r // a native outcome without a match keeps its own string
			}
		}
	case "error_max_turns":
		u["stopReason"] = "max_turn_requests"
	case "error_max_budget_usd":
		u["stopReason"] = "max_budget"
	default:
		u["stopReason"] = "error"
		e := obj{"message": fmt.Sprint(m["errors"])}
		if terminal != "" {
			e["code"] = terminal
		}
		u["error"] = e
	}
	if d, ok := m["duration_ms"].(json.Number); ok {
		u["durationMs"] = d
	}
	if n, ok := m["num_turns"].(json.Number); ok {
		u["modelRequests"] = n
	}
	if b.turn != "" {
		b.add(u)
	}
	if c, ok := m["total_cost_usd"].(json.Number); ok {
		b.add(obj{"sessionUpdate": "usage_update", "cost": obj{"amount": string(c), "currency": "USD"}})
	}
}

// DecodeTranscript decodes a session transcript (spec/codecs.md §3.7), one JSON line each.
func (c Codec) DecodeTranscript(lines []json.RawMessage) ([]json.RawMessage, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, err
	}
	b := newBuilder("transcript", lim)
	var total int64
	// First reading: the session and version. No decoded line is kept.
	for i, raw := range lines {
		if total += int64(len(raw)); total > lim.MemoryBudget {
			return nil, errors.New("claudecode: transcript over the memory budget")
		}
		m, err := native.Parse(raw, lim)
		if err != nil {
			return nil, fmt.Errorf("claudecode: transcript line %d: %w", i, err)
		}
		if sid := str(m["sessionId"]); sid != "" && b.session == "" {
			b.session = sid
		}
		if v := str(m["version"]); v != "" && b.version == "" {
			b.version = v
		}
	}
	for i, raw := range lines {
		m, _ := native.Parse(raw, lim) // checked above
		if sid := str(m["sessionId"]); sid != "" && sid != b.session {
			return nil, fmt.Errorf("claudecode: transcript line %d belongs to session %s, the log to %s", i, sid, b.session)
		}
		if err := b.transcriptLine(m); err != nil {
			return nil, fmt.Errorf("claudecode: transcript line %d: %w", i, err)
		}
		if err := b.out.Err(); err != nil {
			return nil, fmt.Errorf("claudecode: transcript line %d: %w", i, err)
		}
	}
	b.settle("")
	b.finish()
	// The file's end does not end the last turn: Claude Code may still be writing it (spec/codecs.md §3.7).
	return b.log(c.Namespace)
}

func (b *builder) transcriptLine(m obj) error {
	typ, _ := m["type"].(string)
	if typ != "assistant" {
		b.settle("")
	}
	if side, ok := m["isSidechain"].(bool); ok && side {
		b.partial = true
		b.raw(typ, m, true)
		return nil
	}
	switch typ {
	case "user":
		return b.user(str(m["uuid"]), mustRaw(m["message"]), m["toolUseResult"])
	case "assistant":
		if b.replayed(m) {
			return nil
		}
		b.settle(responseIDOf(m["message"]))
		if b.late(responseIDOf(m["message"])) {
			return nil
		}
		idx := -1
		if n, ok := m["apiBlockIndex"].(json.Number); ok {
			i, err := strconv.Atoi(string(n))
			if err != nil {
				return err
			}
			idx = i
		}
		msg := mustRaw(m["message"])
		var head struct {
			ID    string `json:"id"`
			Model string `json:"model"`
		}
		json.Unmarshal(msg, &head)
		s := b.stepFor(head.ID, head.Model)
		if idx < 0 {
			// Without apiBlockIndex only the fragment's position is known, which is not evidence
			// (spec/codecs.md §3.7).
			idx = s.blocks
			b.partial = true
		}
		s.blocks++
		b.remember(m, idx)
		return b.fragment(msg, idx)
	case "api-request", "api-request-blob", "api-request-shape":
		// Request bodies, not conversation: dropped and reported (spec/codecs.md §3.7).
		b.add(obj{"sessionUpdate": "loss", "kind": "dropped", "detail": typ})
	case "queue-operation":
		// Without content it only marks a prompt taken at once, which the next user line carries
		// (observed); queued messages with content are not mapped yet.
		b.raw(typ, m, m["content"] != nil)
	case "system":
		if m["subtype"] == "compact_boundary" {
			b.partial = true // compaction is not mapped yet (spec/codecs.md §3.6)
		}
		b.raw(typ, m, true)
	case "last-prompt", "custom-title", "mode", "file-history-snapshot":
		b.raw(typ, m, false)
	case "cost-state":
		if c, ok := m["totalCostUSD"].(json.Number); ok {
			b.add(obj{"sessionUpdate": "usage_update", "cost": obj{"amount": string(c), "currency": "USD"}})
		}
	case "attachment":
		b.attachment(m)
	default:
		b.raw(typ, m, true) // what the model saw of these lines is not mapped yet
	}
	return nil
}

// attachment maps a transcript attachment line (spec/codecs.md §3.7): known injected context becomes an
// injected context, with what Claude Code rendered for the model where the line holds it; types observed to
// add nothing have no history effect; other types stay raw and leave the projection incomplete.
func (b *builder) attachment(m obj) {
	a, _ := m["attachment"].(obj)
	typ, uuid := str(a["type"]), str(m["uuid"])
	switch {
	case injectedTypes[typ] && uuid != "":
		u := obj{"sessionUpdate": "injected_context_update", "contextId": nativeID("context", uuid), "nativeType": typ}
		var content []any
		for _, r := range list(m["rendered"]) {
			if x, ok := r.(obj); ok {
				if t, ok := x["content"].(string); ok {
					content = append(content, obj{"kind": "part", "part": obj{"type": "text", "text": t}})
				}
			}
		}
		if len(content) > 0 {
			u["content"] = content
		}
		b.add(u)
	case notInjected[typ]:
		b.raw("attachment", m, false)
	default:
		b.raw("attachment", m, true)
	}
}

var (
	toObj  = native.ToObj
	decode = native.Decode
	encode = native.Encode
	str    = native.Str
	list   = native.List
)

func mustRaw(v any) json.RawMessage { return encode(v) }
