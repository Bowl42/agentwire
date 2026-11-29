package codex

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
	"github.com/Bowl42/agentwire/validate"
	"github.com/Bowl42/modelwire/dialect"
	"github.com/Bowl42/modelwire/dialect/openai/responses"
	"github.com/Bowl42/modelwire/neutral"
)

// RolloutReader decodes a rollout file as it grows (spec/codecs.md §4.5-§4.7). Its decisions depend only on
// the order of the lines, never on where reads end, so a file read in pieces, with or without idle points,
// gives the log read whole.
type RolloutReader struct {
	c   Codec
	lim validate.Limits
	err error // invalid limits
	log *native.Log

	thread, version string
	paginated       bool
	partial         bool
	at              string // the current line's timestamp

	items, messages int  // items and messages decoded so far (WithItemOffset)
	inToolRun       bool // the last item was a tool output, or an unknown item inside a tool run

	turn   string
	typed  int // user-typed messages in the turn
	steps  int // steps in the turn
	step   *rstep
	last   *rstep    // the turn's last step, whose response a token_usage_record names
	inputs []any     // HistoryRefs entering before the next step
	queue  []*queued // inputs held behind a typed user item that waits for its item_completed
	system []any     // content entries of the leading developer items
}

type rstep struct {
	id       string
	output   []any
	response bool // responseId set
}

// queued is an input held in file order while a typed user item before it waits for its item_completed,
// which gives that item its id (spec/codecs.md §4.1). Codex records a prompt's prepared items before it
// emits the prompt's item, and preparing may add items of its own, so the completion need not come next.
type queued struct {
	typed   bool   // a user-typed message waiting for its completion
	paired  bool   // its completion came
	id      string // its id: from the completion, else its own
	content []any
	at      string
	emit    func() // any other input
	bytes   int64  // what it holds, reserved against the memory budget until written
}

// NewRolloutReader starts reading a rollout.
func (c Codec) NewRolloutReader() *RolloutReader {
	lim, err := c.limits()
	return &RolloutReader{c: c, lim: lim, err: err, log: native.NewLog(lim)}
}

func (r *RolloutReader) add(u obj, noHistory bool) {
	r.log.Add(u, native.Meta{At: r.at, TurnID: r.turn, NoHistory: noHistory})
}

func (r *RolloutReader) raw(typ string, data any, affects bool) {
	r.add(obj{"sessionUpdate": "raw", "codec": Name, "type": typ, "data": data}, !affects)
}

// Read decodes the next lines of the file.
func (r *RolloutReader) Read(lines []json.RawMessage) error {
	if r.err != nil {
		return r.err
	}
	// Lines are taken in chunks, each within the list-entry bound in lines and within modelwire's request
	// bound in item bytes (spec/codecs.md §4.7), and decoded and applied before the next, so no more than a
	// chunk is held decoded.
	for from := 0; from < len(lines); {
		to, bytes := from, 0
		for to < len(lines) && int64(to-from) < r.lim.ListEntries {
			n := len(lines[to])
			if to > from && bytes+n > dialect.DefaultMaxBody {
				break
			}
			bytes += n
			to++
		}
		if err := r.chunk(lines[from:to], from); err != nil {
			return err
		}
		from = to
	}
	return nil
}

// chunk decodes and applies one chunk of lines; first is the index of its first line in the Read.
func (r *RolloutReader) chunk(lines []json.RawMessage, first int) error {
	parsed := make([]obj, len(lines))
	var raws [][]byte
	var at []int // line index of each raw
	for i, l := range lines {
		m, err := native.Parse(l, r.lim)
		if err != nil {
			return fmt.Errorf("codex: rollout line %d: %w", first+i, err)
		}
		parsed[i] = m
		p := o(m["payload"])
		if m["type"] == "session_meta" && r.thread == "" {
			r.thread, r.version = str(p["id"]), str(p["cli_version"])
			r.paginated = p["history_mode"] == "paginated"
		}
		if r.thread == "" {
			return errors.New("codex: a rollout that does not start with session_meta")
		}
		if t := str(p["thread_id"]); t != "" && t != r.thread {
			return fmt.Errorf("codex: rollout line %d belongs to thread %s, the log to %s", first+i, t, r.thread)
		}
		if m["type"] == "response_item" {
			raws = append(raws, native.Encode(p))
			at = append(at, i)
		}
	}
	base := r.items // the position of the chunk's first item in the file
	m, err := responses.Responses.DecodeMessages(raws, dialect.WithItemOffset(r.items, r.messages))
	if err != nil {
		return fmt.Errorf("codex: rollout items: %w", err)
	}
	parts := make([][]neutral.Part, len(raws))
	system := make([][]neutral.Part, len(raws))
	for i, msg := range m.Messages {
		for j, p := range msg.Parts {
			parts[m.From[i][j]] = append(parts[m.From[i][j]], p)
		}
	}
	for j, p := range m.System {
		system[m.SystemFrom[j]] = append(system[m.SystemFrom[j]], p)
	}
	r.items += len(raws)
	r.messages += len(m.Messages)
	next := 0
	for i, m := range parsed {
		r.at = str(m["timestamp"])
		if next < len(at) && at[next] == i {
			r.item(o(m["payload"]), base+next, parts[next], system[next])
			next++
		} else {
			r.line(m)
		}
		if err := r.log.Err(); err != nil {
			return fmt.Errorf("codex: rollout line %d: %w", first+i, err)
		}
	}
	return nil
}

// side is whether an item enters the model (input) or comes from it (output) (spec/codecs.md §4.7).
func (r *RolloutReader) side(p obj) (input, known bool) {
	switch str(p["type"]) {
	case "message":
		return p["role"] != "assistant", true
	case "function_call_output", "custom_tool_call_output", "tool_search_output":
		return true, true
	case "reasoning", "function_call", "custom_tool_call", "local_shell_call", "web_search_call",
		"tool_search_call", "image_generation_call":
		return false, true
	}
	return r.inToolRun, false
}

// itemID is an item's entity id: its own id, else derived from its position in the file.
func (r *RolloutReader) itemID(p obj, pos int) string {
	if id := str(p["id"]); id != "" {
		return nativeID("message", id)
	}
	return fold.DeriveID(Name, "item", r.thread, pos)
}

// item applies one response_item, its parts as modelwire read them.
func (r *RolloutReader) item(p obj, pos int, parts, system []neutral.Part) {
	input, known := r.side(p)
	typ := str(p["type"])
	r.inToolRun = (known && (typ == "function_call_output" || typ == "custom_tool_call_output" ||
		typ == "tool_search_output")) || (!known && r.inToolRun)
	if !input {
		r.drain() // the model has its input: completions it waited for would have come
		r.openStep()
		r.outputItem(p, pos, known, parts)
		return
	}
	r.closeStep(true)
	if typ == "message" && p["role"] == "user" && typed(p) && r.paginated {
		content := entries(parts)
		r.hold(&queued{typed: true, id: r.itemID(p, pos), content: content, at: r.at,
			bytes: int64(len(native.Encode(content)))})
		return
	}
	at := r.at
	emit := func() {
		saved := r.at
		r.at = at
		r.inputItem(p, pos, known, parts, system)
		r.at = saved
	}
	if len(r.queue) > 0 {
		r.hold(&queued{emit: emit, bytes: int64(len(native.Encode(p)) + len(native.Encode(parts)) + len(native.Encode(system)))})
		return
	}
	emit()
}

// inputItem applies an input item that does not wait.
func (r *RolloutReader) inputItem(p obj, pos int, known bool, parts, system []neutral.Part) {
	typ := str(p["type"])
	switch {
	case !known:
		r.raw("response_item", p, true)
	case typ == "message" && p["role"] == "user":
		r.user(r.itemID(p, pos), entries(parts), typed(p))
	case typ == "message" && p["role"] != "assistant":
		if len(system) > 0 && len(parts) == 0 {
			r.system = append(r.system, entries(system)...)
			r.add(obj{"sessionUpdate": "session_info_update",
				"systemPrompt": obj{"mode": "append", "content": append([]any{}, r.system...)}}, false)
			return
		}
		r.raw("response_item", p, true) // a system message inside the conversation (spec/codecs.md §4.5)
	default:
		for _, part := range parts {
			if part.Type != neutral.PartToolResult {
				continue
			}
			id := nativeID("toolCall", part.ToolResult.CallID)
			status := "completed"
			if part.ToolResult.IsError {
				status = "failed"
			}
			r.add(obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": status,
				"result": native.ToObj(*part.ToolResult), "resultDelivery": "delivered"}, false)
			r.input(obj{"ref": obj{"kind": "toolCall", "id": id}})
		}
	}
}

// outputItem applies an item that comes from the model, in the open step.
func (r *RolloutReader) outputItem(p obj, pos int, known bool, parts []neutral.Part) {
	typ := str(p["type"])
	switch {
	case !known:
		r.raw("response_item", p, true)
	case typ == "message" || typ == "reasoning":
		kind := "agent_message"
		if typ == "reasoning" {
			kind = "agent_thought"
		}
		id := r.itemID(p, pos)
		u := obj{"sessionUpdate": kind, "messageId": id, "stepId": r.step.id, "status": "final", "content": entries(parts)}
		if ph := str(p["phase"]); ph != "" && kind == "agent_message" {
			u["phase"] = ph
		}
		r.add(u, false)
		r.output(obj{"ref": obj{"kind": "message", "id": id}})
	default:
		r.calls(p, parts)
	}
}

// calls applies an item that holds tool calls.
func (r *RolloutReader) calls(p obj, parts []neutral.Part) {
	n := 0
	for _, part := range parts {
		if part.Type != neutral.PartToolCall || part.ToolCall == nil {
			continue
		}
		n++
		tc := part.ToolCall
		id := nativeID("toolCall", tc.ID)
		var input any
		if len(tc.Arguments) > 0 {
			input, _ = native.Decode(tc.Arguments)
		}
		mp := native.ToObj(part)
		if c := o(mp["tool_call"]); c != nil {
			c["arguments"] = nil
		}
		u := obj{"sessionUpdate": "tool_call_update", "toolCallId": id, "name": tc.Name, "stepId": r.step.id,
			"status": "pending", "input": input, "modelPart": mp}
		toolDetail(u, tc.Name, input)
		r.add(u, false)
		r.output(obj{"ref": obj{"kind": "toolCall", "id": id}})
	}
	if n == 0 {
		r.raw("response_item", p, true) // a call kind modelwire reads otherwise; not mapped yet
	}
}

// typed reports whether the user typed a message item (spec/codecs.md §4.5): its provenance says user, or
// it says nothing.
func typed(p obj) bool {
	meta := list(o(p["internal_chat_message_metadata_passthrough"])["content_item_metadata"])
	for _, m := range meta {
		if t := str(o(o(m)["provenance"])["type"]); t != "" && t != "user" {
			return false
		}
	}
	return true
}

func entries(parts []neutral.Part) []any {
	out := make([]any, 0, len(parts))
	for _, p := range parts {
		out = append(out, obj{"kind": "part", "part": native.ToObj(p)})
	}
	return out
}

// user writes a delivered user message: the turn's first typed one is its prompt, later ones are steers,
// and Codex's own are synthetic.
func (r *RolloutReader) user(id string, content []any, isTyped bool) {
	u := obj{"sessionUpdate": "user_message", "messageId": id, "content": content, "deliveryState": "delivered"}
	switch {
	case !isTyped:
		u["source"] = "synthetic"
	case r.typed == 0:
		u["delivery"], u["source"] = "prompt", "user"
	default:
		u["delivery"], u["source"] = "steer", "user"
	}
	r.add(u, false)
	if isTyped && r.typed == 0 && r.turn != "" {
		r.add(obj{"sessionUpdate": "turn_update", "turnId": r.turn, "promptMessageId": id}, false)
	}
	if isTyped {
		r.typed++
	}
	r.input(obj{"ref": obj{"kind": "message", "id": id}})
}

// hold queues an input behind the typed user item that waits, within the list-entry bound.
func (r *RolloutReader) hold(q *queued) {
	r.log.Reserve(q.bytes) // what it holds counts until it is written (internal/native)
	r.queue = append(r.queue, q)
	if int64(len(r.queue)) > r.lim.ListEntries {
		r.log.Fail(fmt.Errorf("%d inputs held for a user item's completion, over the list-entry bound", len(r.queue)))
	}
}

// release writes the held inputs from the front while they are ready.
func (r *RolloutReader) release() {
	for len(r.queue) > 0 && (!r.queue[0].typed || r.queue[0].paired) {
		q := r.queue[0]
		r.queue = r.queue[1:]
		r.emit(q)
	}
}

// drain writes every held input; typed items whose completion did not come keep their own ids.
func (r *RolloutReader) drain() {
	for len(r.queue) > 0 {
		q := r.queue[0]
		r.queue = r.queue[1:]
		r.emit(q)
	}
}

func (r *RolloutReader) emit(q *queued) {
	r.log.Release(q.bytes)
	if !q.typed {
		q.emit()
		return
	}
	saved := r.at
	r.at = q.at
	r.user(q.id, q.content, true)
	r.at = saved
}

func (r *RolloutReader) input(ref obj) {
	r.inputs = append(r.inputs, ref)
	if int64(len(r.inputs)) > r.lim.ListEntries {
		r.log.Fail(fmt.Errorf("%d inputs before one step, over the list-entry bound", len(r.inputs)))
	}
}

func (r *RolloutReader) output(ref obj) {
	r.step.output = append(r.step.output, ref)
	if int64(len(r.step.output)) > r.lim.ListEntries {
		r.log.Fail(fmt.Errorf("a step with %d outputs, over the list-entry bound", len(r.step.output)))
	}
}

// openStep starts the step of a run of output items, with the inputs that entered before it.
func (r *RolloutReader) openStep() {
	if r.step != nil {
		return
	}
	r.steps++
	r.step = &rstep{id: fold.DeriveID(Name, "step", r.turn, r.steps)}
	u := obj{"sessionUpdate": "step_update", "stepId": r.step.id, "status": "running"}
	if r.turn != "" {
		u["turnId"] = r.turn
	}
	if len(r.inputs) > 0 {
		u["inputs"] = r.inputs
		r.inputs = nil
	}
	r.add(u, false)
	r.last = r.step
}

// closeStep ends the open step, writing its output once; completed when the run ended (inputs followed or
// the turn ended), else only the output (the file ended inside the run).
func (r *RolloutReader) closeStep(completed bool) {
	if r.step == nil {
		return
	}
	u := obj{"sessionUpdate": "step_update", "stepId": r.step.id, "output": r.step.output}
	if completed {
		u["status"] = "completed"
	}
	r.add(u, false)
	r.step = nil
}

// line applies a line other than a response_item.
func (r *RolloutReader) line(m obj) {
	p := o(m["payload"])
	switch m["type"] {
	case "session_meta":
		u := obj{"sessionUpdate": "session_info_update", "agent": obj{"name": Name, "version": str(p["cli_version"])}}
		if cwd := str(p["cwd"]); cwd != "" {
			u["cwd"] = cwd
		}
		if b := p["base_instructions"]; b != nil {
			u["extra"] = obj{Name: obj{"base_instructions": b}} // not what Codex sends (spec/codecs.md §4.5)
		}
		r.add(u, false)
	case "turn_context":
		var opts []any
		if v := str(p["model"]); v != "" {
			opts = append(opts, obj{"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": v})
		}
		if v := str(p["approval_policy"]); v != "" {
			opts = append(opts, obj{"id": "mode", "name": "Approval policy", "category": "mode", "type": "select", "currentValue": v})
		}
		if len(opts) > 0 {
			r.add(obj{"sessionUpdate": "config_option_update", "configOptions": opts}, false)
		}
	case "event_msg":
		r.event(p)
	case "token_usage_record":
		if r.last != nil && !r.last.response && str(p["response_id"]) != "" {
			r.last.response = true
			r.add(obj{"sessionUpdate": "step_update", "stepId": r.last.id, "responseId": str(p["response_id"])}, false)
		}
	case "world_state":
		r.raw("world_state", p, false) // nothing of it reached the model (spec/codecs.md §4.5)
	case "compacted":
		r.partial = true // compaction is not mapped yet
		r.raw("compacted", p, true)
	default:
		r.raw(str(m["type"]), p, true)
	}
}

func (r *RolloutReader) event(p obj) {
	switch p["type"] {
	case "task_started", "turn_started":
		r.drain() // held inputs belong to the turn before
		r.closeStep(true)
		r.turn = nativeID("turn", str(p["turn_id"]))
		r.typed, r.steps, r.last = 0, 0, nil
		r.add(obj{"sessionUpdate": "turn_update", "turnId": r.turn, "status": "running"}, false)
	case "task_complete":
		r.drain()
		r.closeStep(true)
		u := obj{"sessionUpdate": "turn_update", "turnId": r.turn, "status": "completed", "stopReason": "end_turn"}
		if d, ok := p["duration_ms"].(json.Number); ok {
			u["durationMs"] = d
		}
		r.add(u, false)
		r.turn, r.last = "", nil
	case "turn_aborted":
		r.drain()
		r.closeStep(true)
		reason := str(p["reason"])
		switch reason {
		case "interrupted":
			reason = "cancelled"
		case "budget_limited":
			reason = "max_budget"
		}
		r.add(obj{"sessionUpdate": "turn_update", "turnId": r.turn, "status": "completed", "stopReason": reason}, false)
		r.turn, r.last = "", nil
	case "item_completed":
		r.completed(o(p["item"]), p["turn_id"])
	case "token_count":
		info := o(p["info"])
		u := obj{"sessionUpdate": "usage_update"}
		if t := usage(o(info["total_token_usage"])); t != nil {
			u["total"] = t
		}
		if w, ok := info["model_context_window"].(json.Number); ok {
			u["size"] = w
		}
		if len(u) > 1 {
			r.add(u, false)
		} else {
			r.raw("event_msg", p, false)
		}
	default:
		// Events repeat or report what the response_items hold; the model's input is the items
		// (spec/codecs.md §4.6).
		r.raw("event_msg", p, false)
	}
}

// completed applies an item_completed line (paginated mode, spec/codecs.md §4.5).
func (r *RolloutReader) completed(it obj, turnID any) {
	switch it["type"] {
	case "UserMessage":
		// The first typed item of this turn still waiting takes the completion's id; synthetic items
		// between them neither take it nor release it.
		if nativeID("turn", str(turnID)) == r.turn {
			for _, q := range r.queue {
				if q.typed && !q.paired {
					q.paired, q.id = true, userMessageID(str(it["client_id"]), str(it["id"]))
					r.release()
					return
				}
			}
		}
		r.raw("item_completed", it, false)
	case "CommandExecution":
		d := obj{"type": "command"}
		if argv := list(it["command"]); len(argv) > 0 {
			d["argv"] = argv
		}
		if cwd := str(it["cwd"]); cwd != "" {
			d["cwd"] = filePath(cwd)
		}
		if n, ok := it["exit_code"].(json.Number); ok {
			d["exitCode"] = n
		}
		u := obj{"sessionUpdate": "tool_call_update", "toolCallId": nativeID("toolCall", str(it["id"])), "detail": d}
		switch it["status"] {
		case "completed", "failed", "declined":
			u["status"] = it["status"]
		}
		r.add(u, false)
	default:
		r.raw("item_completed", it, false) // repeats a response_item under the same id
	}
}

// usage maps Codex's token usage to modelwire's (spec/codecs.md §4.7).
func usage(t obj) obj {
	if t == nil {
		return nil
	}
	u := obj{}
	for from, to := range map[string]string{"input_tokens": "input_tokens", "cached_input_tokens": "cache_read_tokens",
		"output_tokens": "output_tokens", "reasoning_output_tokens": "reasoning_tokens",
		"inputTokens": "input_tokens", "cachedInputTokens": "cache_read_tokens", "outputTokens": "output_tokens",
		"reasoningOutputTokens": "reasoning_tokens"} {
		if n, ok := t[from].(json.Number); ok {
			u[to] = n
		}
	}
	if len(u) == 0 {
		return nil
	}
	return u
}

// Idle tells the reader the file stopped growing for now. Its entities are final already; a user item
// still waits for its item_completed, which Codex writes right after it.
func (r *RolloutReader) Idle() error {
	if r.err != nil {
		return r.err
	}
	return r.log.Err()
}

// Log returns the log decoded so far. With final, the file is complete: a user item without its
// item_completed is written under its own id, and a step the file ended inside gets its output.
func (r *RolloutReader) Log(final bool) ([]json.RawMessage, error) {
	if r.err != nil {
		return nil, r.err
	}
	if final {
		r.drain()
		r.closeStep(false)
	}
	if r.thread == "" {
		return nil, errors.New("codex: no session_meta")
	}
	h := header(r.c.namespace(), r.thread, "transcript", r.partial, unreportedRollout[r.version])
	log, err := r.log.With(h)
	if err != nil {
		return nil, fmt.Errorf("codex: %w", err)
	}
	return log, nil
}

// DecodeRollout decodes a whole rollout file.
func (c Codec) DecodeRollout(lines []json.RawMessage) ([]json.RawMessage, error) {
	r := c.NewRolloutReader()
	if err := r.Read(lines); err != nil {
		return nil, err
	}
	return r.Log(true)
}
