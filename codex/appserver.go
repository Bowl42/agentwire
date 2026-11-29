package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/internal/native"
)

// appServer decodes one app-server session (spec/codecs.md §4.1-§4.3).
type appServer struct {
	c   Codec
	log *native.Log

	thread, version string
	at              string
	turn            string
	prompt          string             // the id of the message the last turn/start sent
	ours            map[string]obj     // our requests by JSON-RPC id: method and params
	serverReqs      map[string]*appReq // server requests by JSON-RPC id
	ordinals        map[string]int     // requests per item
	started         map[string]bool    // items whose content has a first entry
}

type appReq struct {
	id, digest string
	submitted  bool
}

// DecodeAppServer decodes an app-server session: the messages the client and Codex exchanged, in the order
// they happened (spec/codecs.md §4.1-§4.3).
func (c Codec) DecodeAppServer(lines []Line) ([]json.RawMessage, error) {
	lim, err := c.limits()
	if err != nil {
		return nil, err
	}
	a := &appServer{c: c, log: native.NewLog(lim), ours: map[string]obj{}, serverReqs: map[string]*appReq{},
		ordinals: map[string]int{}, started: map[string]bool{}}
	var total int64
	for i, l := range lines {
		if total += int64(len(l.Line)); total > lim.MemoryBudget {
			return nil, errors.New("codex: session over the memory budget")
		}
		m, err := native.Parse(l.Line, lim)
		if err != nil {
			return nil, fmt.Errorf("codex: line %d: %w", i, err)
		}
		if t := str(o(m["params"])["threadId"]); t != "" && a.thread != "" && t != a.thread {
			return nil, fmt.Errorf("codex: line %d belongs to thread %s, the log to %s", i, t, a.thread)
		}
		a.at = msTime(m["emittedAtMs"])
		a.message(l.Dir, m)
		if err := a.log.Err(); err != nil {
			return nil, fmt.Errorf("codex: line %d: %w", i, err)
		}
		if n := len(a.ours) + len(a.serverReqs) + len(a.ordinals) + len(a.started); int64(n) > lim.LiveEntities {
			return nil, fmt.Errorf("codex: line %d: %d pending requests and tracked items, over the live-entity bound", i, n)
		}
	}
	if a.thread == "" {
		return nil, errors.New("codex: no thread")
	}
	log, err := a.log.With(header(c.namespace(), a.thread, "live", true, unreportedApp[a.version]))
	if err != nil {
		return nil, fmt.Errorf("codex: %w", err)
	}
	return log, nil
}

func (a *appServer) add(u obj) { a.log.Add(u, native.Meta{At: a.at, TurnID: a.turn}) }

func (a *appServer) raw(typ string, data any, affects bool) {
	a.log.Add(obj{"sessionUpdate": "raw", "codec": Name, "type": typ, "data": data},
		native.Meta{At: a.at, TurnID: a.turn, NoHistory: !affects})
}

func rpcID(v any) string {
	if v == nil {
		return ""
	}
	return string(native.Encode(v))
}

func (a *appServer) message(dir string, m obj) {
	method, id := str(m["method"]), rpcID(m["id"])
	p := o(m["params"])
	switch {
	case dir == "in" && method != "" && id != "":
		a.ours[id] = obj{"method": method, "params": p}
		a.request(method, p)
	case dir == "in" && method == "" && id != "":
		a.answer(id, o(m["result"]))
	case dir == "in":
		// notifications of ours (initialized) change nothing
	case method == "" && id != "":
		a.response(a.ours[id], o(m["result"]), m["error"])
		delete(a.ours, id)
	case id != "":
		a.serverRequest(method, id, p)
	default:
		a.notification(method, p)
	}
}

// request applies a request of ours that the conversation shows.
func (a *appServer) request(method string, p obj) {
	switch method {
	case "turn/start", "turn/steer":
		id := str(p["clientUserMessageId"])
		if id == "" {
			return // the message gets its id from its item
		}
		delivery := "prompt"
		if method == "turn/steer" {
			delivery = "steer"
		}
		mid := nativeID("message", id)
		a.add(obj{"sessionUpdate": "user_message", "messageId": mid, "content": a.inputs(mid, list(p["input"])),
			"delivery": delivery, "deliveryState": "pending", "source": "user"})
		if delivery == "prompt" {
			a.prompt = mid
		}
	}
}

// inputs maps UserInput to content entries (spec/codecs.md §4.2). This slice maps text; any other input is
// kept as a raw update and reported as a loss on the message, never dropped silently.
func (a *appServer) inputs(message string, in []any) []any {
	out := []any{}
	for _, x := range in {
		t := o(x)
		if t["type"] == "text" {
			out = append(out, obj{"kind": "part", "part": obj{"type": "text", "text": str(t["text"])}})
			continue
		}
		a.raw("userInput", t, true)
		a.add(obj{"sessionUpdate": "loss", "kind": "dropped", "refs": []any{obj{"kind": "message", "id": message}},
			"detail": "user input of type " + str(t["type"]) + " is not mapped"})
	}
	return out
}

func (a *appServer) response(ours obj, result obj, rpcErr any) {
	if rpcErr != nil {
		a.add(obj{"sessionUpdate": "error", "message": fmt.Sprint(rpcErr)})
		return
	}
	switch str(ours["method"]) {
	case "thread/start", "thread/resume", "thread/fork":
		a.threadInfo(o(result["thread"]))
	}
}

func (a *appServer) threadInfo(t obj) {
	if t == nil || a.thread != "" {
		return
	}
	a.thread, a.version = str(t["id"]), str(t["cliVersion"])
	u := obj{"sessionUpdate": "session_info_update", "agent": obj{"name": Name, "version": a.version}}
	if envs := list(t["environments"]); len(envs) > 0 {
		if cwd := str(o(envs[0])["cwd"]); cwd != "" {
			u["cwd"] = cwd
		}
	}
	a.add(u)
}

// serverRequest applies an approval Codex asks for (spec/codecs.md §4.3).
func (a *appServer) serverRequest(method, id string, p obj) {
	switch method {
	case "item/commandExecution/requestApproval":
		item := str(p["itemId"])
		a.ordinals[item]++
		rid := fold.DeriveID(Name, "request", a.thread, item, a.ordinals[item])
		subject := obj{"type": "command", "command": str(p["command"]), "cwd": str(p["cwd"])}
		if p["networkApprovalContext"] != nil {
			subject = obj{"type": "network"}
		}
		dg := digest(obj{"command": p["command"], "cwd": p["cwd"]})
		perm := obj{"subject": subject, "options": options(list(p["availableDecisions"]))}
		if r := str(p["reason"]); r != "" {
			perm["reason"] = r
		}
		if rules := amendmentRules(list(p["availableDecisions"])); len(rules) > 0 {
			perm["rules"] = rules
		}
		a.serverReqs[id] = &appReq{id: rid, digest: dg}
		a.add(obj{"sessionUpdate": "request_update", "requestId": rid, "type": "permission", "revision": 1,
			"status": "pending", "toolCallId": nativeID("toolCall", item), "inputDigest": dg, "permission": perm,
			"native": obj{"codec": Name, "correlation": id}})
	default:
		a.raw(method, p, false) // handed to the host (spec/codecs.md §1.1)
	}
}

// options are the approval's options from its available decisions, else the four (spec/codecs.md §4.3).
func options(decisions []any) []any {
	if len(decisions) == 0 {
		decisions = []any{"accept", "acceptForSession", "decline", "cancel"}
	}
	kinds := map[string][2]string{"accept": {"Accept", "allow_once"}, "acceptForSession": {"Accept for session", "allow_always"},
		"decline": {"Decline", "reject_once"}, "cancel": {"Cancel", "reject_once"}}
	var out []any
	for _, d := range decisions {
		name := decisionName(d)
		k, ok := kinds[name]
		if !ok {
			k = [2]string{name, "allow_always"} // an amendment: allowing from now on, with its rule
		}
		out = append(out, obj{"optionId": name, "name": k[0], "kind": k[1]})
	}
	return out
}

// amendmentRules are the rules the approval's amendment options would add.
func amendmentRules(decisions []any) []any {
	var out []any
	for _, d := range decisions {
		if m := o(d); m != nil {
			for k, v := range m {
				out = append(out, obj{"optionId": k, "kind": k, "value": v})
			}
		}
	}
	return out
}

func decisionName(d any) string {
	if s, ok := d.(string); ok {
		return s
	}
	for k := range o(d) {
		return k
	}
	return ""
}

// answer applies our response to a server request: submitted, and answered once Codex resolves it
// (spec/neutral.md §9.3).
func (a *appServer) answer(id string, result obj) {
	r := a.serverReqs[id]
	if r == nil {
		return
	}
	r.submitted = true
	a.add(obj{"sessionUpdate": "request_update", "requestId": r.id, "status": "submitted",
		"answer": obj{"revision": 1, "inputDigest": r.digest, "acknowledged": true, "outcome": "selected",
			"optionId": decisionName(result["decision"])}, "answeredBy": "user"})
}

func (a *appServer) notification(method string, p obj) {
	switch method {
	case "thread/started":
		a.threadInfo(o(p["thread"]))
	case "thread/status/changed":
		a.add(obj{"sessionUpdate": "state_update", "state": obj{"state": workState(o(p["status"]))}})
	case "turn/started":
		a.turn = nativeID("turn", str(o(p["turn"])["id"]))
		u := obj{"sessionUpdate": "turn_update", "turnId": a.turn, "status": "running"}
		if a.prompt != "" {
			u["promptMessageId"] = a.prompt
			a.prompt = ""
		}
		a.add(u)
	case "turn/completed":
		t := o(p["turn"])
		u := obj{"sessionUpdate": "turn_update", "turnId": nativeID("turn", str(t["id"])), "status": "completed"}
		switch t["status"] {
		case "completed":
			u["stopReason"] = "end_turn"
		case "interrupted":
			u["stopReason"] = "cancelled"
		case "failed":
			u["stopReason"] = "error"
			if e := o(t["error"]); e != nil {
				u["error"] = obj{"message": str(e["message"])}
			}
		}
		if d, ok := t["durationMs"].(json.Number); ok {
			u["durationMs"] = d
		}
		a.add(u)
		a.turn = ""
		a.started = map[string]bool{}
	case "item/started", "item/completed":
		a.item(o(p["item"]), method == "item/completed")
	case "item/agentMessage/delta":
		a.chunk("agent_message_chunk", str(p["itemId"]), obj{"type": "text", "text": ""}, str(p["delta"]))
	case "item/reasoning/summaryPartAdded":
		id := str(p["itemId"])
		a.started[id] = true
		a.add(obj{"sessionUpdate": "agent_thought_chunk", "messageId": nativeID("message", id),
			"content": obj{"kind": "part", "part": obj{"type": "reasoning", "reasoning": obj{"text": "", "summary": true}}}})
	case "item/reasoning/summaryTextDelta":
		a.chunk("agent_thought_chunk", str(p["itemId"]),
			obj{"type": "reasoning", "reasoning": obj{"text": "", "summary": true}}, str(p["delta"]))
	case "serverRequest/resolved":
		id := rpcID(p["requestId"])
		if r := a.serverReqs[id]; r != nil {
			status := "answered"
			if !r.submitted {
				status = "expired"
			}
			a.add(obj{"sessionUpdate": "request_update", "requestId": r.id, "status": status})
			delete(a.serverReqs, id)
		}
	case "thread/tokenUsage/updated":
		tu := o(p["tokenUsage"])
		u := obj{"sessionUpdate": "usage_update"}
		if t := usage(o(tu["total"])); t != nil {
			u["total"] = t
		}
		if w, ok := tu["modelContextWindow"].(json.Number); ok {
			u["size"] = w
		}
		if len(u) > 1 {
			a.add(u)
		}
	case "warning", "configWarning", "deprecationNotice", "guardianWarning":
		title := str(p["message"])
		if title == "" {
			title = str(p["summary"])
		}
		if title == "" {
			title = method
		}
		a.add(obj{"sessionUpdate": "notice", "severity": "warning", "title": title})
	default:
		// Only notifications known to leave the conversation alone say so; any other may affect it.
		a.raw(method, p, !harmless[method])
	}
}

// harmless are notifications known not to change the model history (spec/codecs.md §4.1): accounts,
// remote control, read state, the thread's name, skills, and the deprecated compaction notice the
// contextCompaction item replaces.
var harmless = map[string]bool{
	"account/rateLimits/updated": true, "account/updated": true, "account/login/completed": true,
	"remoteControl/status/changed": true, "thread/readState/changed": true, "thread/name/updated": true,
	"skills/changed": true, "thread/compacted": true,
}

func workState(s obj) string {
	switch s["type"] {
	case "idle":
		return "idle"
	case "active":
		for _, f := range list(s["activeFlags"]) {
			if f == "waitingOnApproval" || f == "waitingOnUserInput" {
				return "requires_action"
			}
		}
		return "running"
	}
	return "unknown"
}

// chunk appends a delta to an item's content, opening it with an empty part of the given shape first.
func (a *appServer) chunk(kind, item string, open obj, delta string) {
	id := nativeID("message", item)
	if !a.started[item] {
		a.started[item] = true
		a.add(obj{"sessionUpdate": kind, "messageId": id, "content": obj{"kind": "part", "part": open}})
	}
	if delta != "" {
		a.add(obj{"sessionUpdate": kind, "messageId": id, "delta": obj{"text": delta}})
	}
}

// item applies an item as started or completed (spec/codecs.md §4.2).
func (a *appServer) item(it obj, done bool) {
	id := str(it["id"])
	status := "live"
	if done {
		status = "final"
	}
	switch it["type"] {
	case "userMessage":
		// Delivered when its item starts: that is when the input enters the model's (spec/codecs.md §4.1).
		if a.started["user:"+id] {
			return
		}
		a.started["user:"+id] = true
		mid := userMessageID(str(it["clientId"]), id)
		a.add(obj{"sessionUpdate": "user_message", "messageId": mid, "content": a.inputs(mid, list(it["content"])),
			"deliveryState": "delivered"})
	case "reasoning":
		u := obj{"sessionUpdate": "agent_thought", "messageId": nativeID("message", id), "status": status}
		if done {
			var c []any
			for _, s := range list(it["summary"]) {
				c = append(c, obj{"kind": "part", "part": obj{"type": "reasoning", "reasoning": obj{"text": str(s), "summary": true}}})
			}
			for _, s := range list(it["content"]) {
				c = append(c, obj{"kind": "part", "part": obj{"type": "reasoning", "reasoning": obj{"text": str(s)}}})
			}
			u["content"] = append([]any{}, c...)
		}
		a.add(u)
	case "agentMessage":
		u := obj{"sessionUpdate": "agent_message", "messageId": nativeID("message", id), "status": status}
		if done {
			u["content"] = []any{obj{"kind": "part", "part": obj{"type": "text", "text": str(it["text"])}}}
		}
		if ph := str(it["phase"]); ph != "" {
			u["phase"] = ph
		}
		a.add(u)
	case "commandExecution":
		d := obj{"type": "command", "command": str(it["command"])}
		if cwd := str(it["cwd"]); cwd != "" {
			d["cwd"] = cwd
		}
		if n, ok := it["exitCode"].(json.Number); ok {
			d["exitCode"] = n
		}
		if out := str(it["aggregatedOutput"]); out != "" {
			d["output"] = out
		}
		u := obj{"sessionUpdate": "tool_call_update", "toolCallId": nativeID("toolCall", id),
			"kind": commandKind(list(it["commandActions"])), "detail": d}
		switch it["status"] {
		case "inProgress":
			u["status"] = "in_progress"
		case "completed", "failed", "declined":
			u["status"] = it["status"]
		}
		if it["source"] == "userShell" {
			u["initiator"] = "user"
		}
		a.add(u)
	default:
		a.raw("item/"+strings.TrimSpace(str(it["type"])), it, true) // not mapped yet
	}
}
