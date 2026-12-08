package fold

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

// kindOf maps an update type to the entity kind it patches, the kind's id field and its patch schema.
var kindOf = map[string]struct{ kind, idField, patch string }{
	"turn_update":             {"turn", "turnId", "TurnPatch"},
	"step_update":             {"step", "stepId", "StepPatch"},
	"user_message":            {"message", "messageId", "MessagePatch"},
	"agent_message":           {"message", "messageId", "MessagePatch"},
	"agent_thought":           {"message", "messageId", "MessagePatch"},
	"tool_call_update":        {"toolCall", "toolCallId", "ToolCallPatch"},
	"terminal_update":         {"terminal", "terminalId", "TerminalPatch"},
	"request_update":          {"request", "requestId", "RequestPatch"},
	"hook_update":             {"hookRun", "hookId", "HookRunPatch"},
	"injected_context_update": {"injectedContext", "contextId", "InjectedContextPatch"},
	"compaction_update":       {"compaction", "compactionId", "CompactionPatch"},
	"subagent_update":         {"subagent", "sessionId", "SubagentPatch"},
	"session_message":         {"sessionMessage", "messageId", "SessionMessagePatch"},
}

// chunkOf maps a chunk update to the entity kind, id field and content field it appends to.
var chunkOf = map[string]struct{ kind, idField, field string }{
	"user_message_chunk":       {"message", "messageId", "content"},
	"agent_message_chunk":      {"message", "messageId", "content"},
	"agent_thought_chunk":      {"message", "messageId", "content"},
	"compaction_summary_chunk": {"compaction", "compactionId", "summary"},
	"session_message_chunk":    {"sessionMessage", "messageId", "content"},
}

// extensionNameRE is an extension's name for an update type or a feature: owner/name (§3.6). The owner
// is lowercase letters, digits, dots and hyphens (a domain or a short name); the name adds underscores.
var extensionNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*/[a-z0-9][a-z0-9._-]*$`)

// extensionName reports whether name is in the space the neutral form leaves to extensions.
func extensionName(name string) bool { return extensionNameRE.MatchString(name) }

// updateDef is an update kind's definition, open and closed.
type updateDef struct{ open, closed *schema.Validator }

// updateDefs holds every update kind's definitions, compiled once and looked up by name, so applying an
// update builds no definition path.
var updateDefs = sync.OnceValue(func() map[string]updateDef {
	var doc struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(schema.Agentwire, &doc); err != nil {
		panic(err)
	}
	out := map[string]updateDef{}
	for def := range doc.Defs {
		if name, ok := strings.CutPrefix(def, "Update_"); ok {
			out[name] = updateDef{schema.MustOpenDef(def), schema.MustClosedDef(def)}
		}
	}
	return out
})

// idOf names the entity an update is about, for reports.
func idOf(u obj) (Ref, bool) {
	name := str(u["sessionUpdate"])
	if k, ok := kindOf[name]; ok {
		return Ref{Kind: k.kind, ID: str(u[k.idField])}, validate.Id(str(u[k.idField])) == nil
	}
	if c, ok := chunkOf[name]; ok {
		return Ref{Kind: c.kind, ID: str(u[c.idField])}, validate.Id(str(u[c.idField])) == nil
	}
	switch name {
	case "tool_call_content_chunk":
		return Ref{Kind: "toolCall", ID: str(u["toolCallId"])}, validate.Id(str(u["toolCallId"])) == nil
	case "terminal_output_chunk":
		return Ref{Kind: "terminal", ID: str(u["terminalId"])}, validate.Id(str(u["terminalId"])) == nil
	case "plan_update", "plan_entry_update", "plan_entry_removed", "plan_removed", "plan":
		return Ref{Kind: "plan", ID: str(u["planId"])}, validate.Id(str(u["planId"])) == nil
	}
	return Ref{}, false
}

// finalStatus lists, per kind, the statuses that are final (§3.3, §7.2).
var finalStatus = map[string]map[string]bool{
	"message":    {"final": true, "cancelled": true},
	"toolCall":   {"completed": true, "failed": true, "cancelled": true, "declined": true, "interrupted": true},
	"compaction": {"completed": true, "failed": true, "cancelled": true},
	"turn":       {"completed": true},
	"step":       {"completed": true, "failed": true, "cancelled": true},
	"request":    {"answered": true, "cancelled": true, "expired": true},
	"terminal":   {"exited": true, "cancelled": true, "interrupted": true},
	"hookRun":    {"completed": true, "failed": true, "cancelled": true},
}

func (f *Folder) apply(u obj, seq string, affects any) {
	name := str(u["sessionUpdate"])
	known := name == "session_info_update" || name == "plan_update" || kindOf[name].kind != "" || chunkOf[name].kind != "" ||
		map[string]bool{"state_update": true, "config_option_update": true, "current_mode_update": true,
			"available_commands_update": true, "usage_update": true, "plan": true, "plan_entry_update": true,
			"plan_entry_removed": true, "plan_removed": true, "tool_call_content_chunk": true,
			"terminal_output_chunk": true, "notice": true, "error": true, "raw": true, "loss": true}[name]
	if !known {
		if !extensionName(name) {
			f.issue("unknown_update") // a type a later version may define, or a malformed extension name
		}
		if b, ok := affects.(bool); !ok || b {
			f.reason("unknown_update", nil)
		}
		return
	}
	// Unknown fields anywhere in a known update make the history incomplete (§16.4). For a known kind, the
	// update schema is that kind's: validating against it directly spares evaluating every other kind.
	// An update valid against it spares the handlers their own checks, which it is proven to pass
	// (TestValidUpdatesPassTheChecksTheyAreSpared); they check an invalid one to tell what is wrong.
	d := updateDefs()[name]
	valid := d.closed.Valid(u)
	if !valid && d.open.Valid(u) {
		valid = true
		f.issue("unknown_field")
		r, ok := idOf(u)
		if name == "raw" || name == "loss" || name == "notice" || name == "error" || !ok {
			f.reason("unknown_update", nil)
		} else {
			f.reason("unknown_update", &r)
		}
	}
	if !valid {
		f.issue("invalid") // whatever the handler keeps of it
	}
	if k, ok := kindOf[name]; ok {
		f.upsert(k.kind, k.idField, k.patch, u, seq, valid)
		return
	}
	if c, ok := chunkOf[name]; ok {
		f.chunk(c.kind, c.idField, c.field, u, seq, valid)
		return
	}
	switch name {
	case "session_info_update":
		f.patch("session", "SessionPatch", f.session, u, Ref{Kind: "session", ID: f.sessionID}, false, valid)
		f.sizeSession()
	case "state_update", "config_option_update", "current_mode_update", "available_commands_update", "usage_update":
		f.sessionOwn(name, u, valid)
	case "plan":
		f.wholePlan(u, seq, valid)
	case "plan_update":
		f.planUpdate(u, seq, valid)
	case "plan_entry_update":
		f.entryUpdate(u, seq, valid)
	case "plan_entry_removed":
		f.entryRemoved(u, valid)
	case "plan_removed":
		if p := f.ents["plan"][str(u["planId"])]; p != nil {
			p["retracted"] = obj{"reason": "plan_removed"}
			f.settle(Ref{Kind: "plan", ID: str(u["planId"])}, p, false) // its size changed (§20.7)
		}
	case "tool_call_content_chunk":
		f.toolChunk(u, seq, valid)
	case "terminal_output_chunk":
		f.terminalChunk(u, seq, valid)
	case "raw":
		if b, ok := u["affectsHistory"].(bool); ok && !b {
			return
		}
		if b, ok := affects.(bool); ok && !b {
			return
		}
		f.reason("unknown_update", nil)
	case "loss":
		var first *Ref
		if refs := list(u["refs"]); len(refs) > 0 {
			if m, ok := refs[0].(obj); ok {
				first = &Ref{Kind: str(m["kind"]), ID: str(m["id"]), SessionID: str(m["sessionId"]), PlanID: str(m["planId"])}
			}
		}
		if str(u["kind"]) == "redacted" {
			f.reason("redacted", first) // left out of a redacted copy (§20.8)
		} else {
			f.reason("data_lost", first)
		}
	case "notice", "error":
		// no state (§14)
	}
}

// get returns the entity, creating it when absent; nil when its id is invalid or tombstoned.
func (f *Folder) get(kind, idField string, u obj, seq string) (obj, Ref, bool) {
	id := str(u[idField])
	if validate.Id(id) != nil {
		f.loss("invalid")
		f.reason("data_lost", nil) // an update rejected whole (§20.7)
		return nil, Ref{}, false
	}
	r := Ref{Kind: kind, ID: id}
	if f.tombstones[r] {
		f.loss("resource_exhausted", r)
		return nil, r, false
	}
	m := f.ents[kind]
	if m == nil {
		m = map[string]obj{}
		f.ents[kind] = m
	}
	e := m[id]
	created := e == nil
	if created {
		e = obj{idField: id, "createdSeq": seq}
		m[id] = e
	}
	return e, r, created
}

func (f *Folder) upsert(kind, idField, patch string, u obj, seq string, valid bool) {
	e, r, created := f.get(kind, idField, u, seq)
	if e == nil {
		return
	}
	if kind == "request" && !created {
		u = f.revised(e, u, r)
	}
	f.patch(kind, patch, e, u, r, created, valid)
	f.settle(r, e, created)
}

// asked are a request's fields that say what it asks: changing one raises its revision (§9.3).
var asked = []string{"permission", "question", "presentedInput", "inputDigest"}

// revised holds a request update to its revision (§9.3): a revision lower than the request's, or a
// change to a value of what it asks without a higher revision, is a conflict, and the reader keeps what
// it had. A value never reported is filled, not compared. A value omitted at the bounds is compared with
// its omission's digest, and where only part of it was read and no digest kept, it cannot be shown to be
// what was asked, so it is refused. Revisions compare as numbers, by value; where the request holds none,
// any revision is a raise. It returns the update without the fields it refuses.
func (f *Folder) revised(e, u obj, r Ref) obj {
	next, has := u["revision"]
	order := 0 // next against the held revision
	if old, held := e["revision"]; held && has {
		order, _ = schema.CompareNumbers(next, old)
	} else if has {
		order = 1
	}
	var refuse []string
	if order < 0 {
		refuse = append(refuse, "revision")
	}
	if order <= 0 {
		for _, k := range asked {
			v, ok := u[k]
			if !ok {
				continue
			}
			if held, holds := e[k]; holds {
				if !sameJSON(v, held) {
					refuse = append(refuse, k)
				}
			} else if rec := omission(e, k); rec != nil && !matchesOmission(v, rec) {
				refuse = append(refuse, k)
			}
		}
	}
	if len(refuse) == 0 {
		return u
	}
	f.loss("conflict", r)
	out := make(obj, len(u))
	for k, v := range u {
		out[k] = v
	}
	for _, k := range refuse {
		delete(out, k)
	}
	return out
}

// omission is the record of a field omitted at the bounds (§20.2), or nil.
func omission(e obj, field string) obj {
	for _, x := range list(e["omitted"]) {
		if m, ok := x.(obj); ok && m["field"] == field {
			return m
		}
	}
	return nil
}

// matchesOmission reports whether v is the value an omission recorded: its canonical form has the
// recorded digest. A record without one (only part of the value read) matches nothing.
func matchesOmission(v any, rec obj) bool {
	want, ok := rec["sha256"].(string)
	if !ok {
		return false
	}
	sum, _, err := jcs.Digest(v)
	return err == nil && hex.EncodeToString(sum[:]) == want
}

// sameJSON reports whether two values have one canonical form (§3.1).
func sameJSON(a, b any) bool {
	da, _, errA := jcs.Digest(a)
	db, _, errB := jcs.Digest(b)
	return errA == nil && errB == nil && da == db
}

// classes holds every patch schema's field classes, read once from the embedded schema and never
// written again, so folders running at once share it safely.
var (
	classesOnce sync.Once
	classes     map[string]map[string]string
)

func classesOf(patch string) map[string]string {
	classesOnce.Do(func() {
		m := map[string]map[string]string{}
		for _, p := range []string{"SessionPatch", "TurnPatch", "StepPatch", "MessagePatch", "ToolCallPatch", "TerminalPatch",
			"RequestPatch", "PlanPatch", "CompactionPatch", "HookRunPatch", "InjectedContextPatch", "SessionMessagePatch",
			"SubagentPatch"} {
			c, err := schema.Classes(p)
			if err != nil {
				panic(err) // the embedded schema is part of the build
			}
			m[p] = c
		}
		classes = m
	})
	c, ok := classes[patch]
	if !ok {
		panic("no classes for " + patch)
	}
	return c
}

// patch applies an update's fields to e under their classes (§3.2, §3.3).
func (f *Folder) patch(kind, patchDef string, e, u obj, r Ref, created, valid bool) {
	classes := classesOf(patchDef)
	correction := u["correction"] == true
	var refs []Ref
	if r.ID != "" {
		refs = []Ref{r}
	}
	pending := created || str(e["status"]) == "pending"
	keys := make([]string, 0, len(u))
	for k := range u {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := u[k]
		if k == "sessionUpdate" || k == "correction" {
			continue
		}
		if k == "createdSeq" || k == "createdAt" || k == "updatedAt" {
			f.loss("invalid", refs...) // the reader's to set (§3.2), not an update's
			continue
		}
		class, known := classes[k]
		if class == "identity" {
			continue
		}
		if !known {
			e[k] = v // unknown neutral fields stay where they are (§19); apply reported them
			continue
		}
		if !valid && !schema.ValidValue(patchDef+"/properties/"+k, v) {
			f.loss("invalid", refs...)
			if semantic[patchDef][k] {
				e["incomplete"] = true // model-history data was rejected (§20.2)
			}
			continue
		}
		old, has := e[k]
		if class == "patchable-while-pending" && !pending {
			class = "set-once"
		}
		switch class {
		case "link":
			if has && !Same(old, v) {
				f.loss("conflict", refs...)
				continue
			}
		case "set-once":
			if has && !Same(old, v) && !correction {
				f.loss("conflict", refs...)
				continue
			}
		}
		if v == nil { // clearable: the schema rejected null elsewhere
			delete(e, k)
			continue
		}
		if k == "status" && has && !created {
			if fs := finalStatus[kind]; fs[str(old)] && !fs[str(v)] && !correction {
				f.loss("conflict", refs...)
				continue
			}
		}
		if k == "detail" && has {
			merged, ok := mergeDetail(old, v)
			if !ok {
				f.loss("conflict", refs...)
				continue
			}
			v = merged
		}
		f.forget(r, k) // the field is replaced: what was kept about it no longer holds
		if f.overBound(kind, e, k, v, r) {
			continue
		}
		e[k] = v
		f.clearOmitted(e, k)
	}
}

// mergeDetail patches a tool call's detail field by field (§7.3); a different type is a conflict.
func mergeDetail(old, v any) (any, bool) {
	o, ok1 := old.(obj)
	n, ok2 := v.(obj)
	if !ok1 || !ok2 {
		return v, true
	}
	if t, ok := n["type"]; ok {
		if ot, has := o["type"]; has && ot != t {
			return nil, false
		}
	}
	out := obj{}
	for k, x := range o {
		out[k] = x
	}
	for k, x := range n {
		out[k] = x
	}
	return out, true
}

// clearOmitted removes the omission record of a field that now has a value (§20.2).
func (f *Folder) clearOmitted(e obj, field string) {
	if field == "omitted" || field == "incomplete" {
		return
	}
	recs := list(e["omitted"])
	if len(recs) == 0 {
		return
	}
	var keep []any
	for _, r := range recs {
		if m, ok := r.(obj); ok && m["field"] == field {
			continue
		}
		keep = append(keep, r)
	}
	if len(keep) == len(recs) {
		return
	}
	if len(keep) == 0 {
		delete(e, "omitted")
		e["incomplete"] = false
		return
	}
	e["omitted"] = keep
}

func (f *Folder) sessionOwn(name string, u obj, valid bool) {
	defer f.sizeSession()
	if !valid && !schema.ValidValue("Update_"+name, u) {
		f.loss("invalid")
		f.reason("data_lost", nil)
		return
	}
	switch name {
	case "state_update":
		if u["state"] == nil {
			delete(f.session, "state")
		} else {
			f.session["state"] = u["state"]
		}
	case "config_option_update":
		f.displayList(f.session, "configOptions", list(u["configOptions"]), f.lim.ListEntries)
	case "current_mode_update":
		m, _ := f.session["modes"].(obj)
		if m == nil {
			m = obj{}
		}
		m["currentModeId"] = u["currentModeId"]
		f.session["modes"] = m
	case "available_commands_update":
		f.displayList(f.session, "commands", list(u["availableCommands"]), f.lim.ListEntries)
	case "usage_update":
		m, _ := f.session["usage"].(obj)
		if m == nil {
			m = obj{}
		}
		for k, v := range u {
			if k != "sessionUpdate" {
				m[k] = v
			}
		}
		f.session["usage"] = m
	}
}

// closed reports whether an entity's streamed content is closed (§3.3).
func closed(kind string, e obj) bool {
	switch kind {
	case "message":
		s := str(e["status"])
		return s == "final" || s == "cancelled"
	case "toolCall":
		return finalStatus["toolCall"][str(e["status"])]
	case "compaction":
		s, ok := e["status"].(string)
		return ok && s != "in_progress"
	case "terminal":
		_, ok := e["exitStatus"]
		s := str(e["status"])
		return ok || s == "exited" || s == "cancelled" || s == "interrupted"
	}
	return false
}

func omittedField(e obj, field string) bool {
	for _, r := range list(e["omitted"]) {
		if m, ok := r.(obj); ok && m["field"] == field {
			return true
		}
	}
	return false
}

func (f *Folder) chunk(kind, idField, field string, u obj, seq string, valid bool) {
	_, hasContent := u["content"]
	_, hasDelta := u["delta"]
	if hasContent == hasDelta {
		if validate.Id(str(u[idField])) == nil {
			f.loss("invalid", Ref{Kind: kind, ID: str(u[idField])})
		} else {
			f.loss("invalid")
		}
		f.reason("data_lost", nil) // an update rejected whole (§20.7)
		return
	}
	e, r, created := f.get(kind, idField, u, seq)
	if e == nil {
		return
	}
	// A chunk that grows the entity by a known amount settles by it; any other change measures it whole.
	whole, grown, unchanged := true, 0, false
	defer func() {
		if unchanged && !created {
			return // rejected whole, or nothing to do: the entity is as it was (§3.2)
		}
		if whole || created {
			f.settle(r, e, created)
		} else {
			f.settleBy(r, e, created, grown)
		}
	}()
	if closed(kind, e) {
		f.loss("late_chunk", r)
		unchanged = true
		return
	}
	if omittedField(e, field) {
		unchanged = true // already over its bound and reported (§20.2)
		return
	}
	raw, had := e[field]
	items := list(raw)
	if hasContent {
		entry := u["content"]
		if !valid && !schema.ValidValue("Content", entry) {
			f.loss("invalid", r)
			e["incomplete"] = true // content of the model history was rejected (§20.2)
			return
		}
		// Only what is new is checked: the list's length, the entry's own bounds, and the list's size grown
		// by the entry (§20.7).
		size := f.listOf(r, field, items)
		add := canonicalSize(entry)
		if len(items) > 0 {
			add++ // the comma
		}
		next := append(items, entry)
		if int64(len(next)) > f.lim.ListEntries || f.listsOver(entry) || f.entriesOver([]any{entry}) ||
			size.bytes+add > f.lim.AccumulatedContent {
			f.forget(r, field)
			f.omit(e, field, r, next, false)
			return
		}
		e[field] = next
		size.n, size.bytes = len(next), size.bytes+add
		whole, grown = !had, int(add)
		return
	}
	if !valid && !schema.ValidValue("Chunk", obj{"delta": u["delta"]}) || len(items) == 0 {
		f.loss("invalid", r)
		unchanged = true
		return
	}
	last, _ := items[len(items)-1].(obj)
	p, _ := last["part"].(obj)
	d := u["delta"].(obj)
	if last["kind"] == "part" && p != nil && len(d) == 1 {
		if t, ok := d["text"].(string); ok {
			if n, ok := f.appendDelta(r, field, items, p, t); ok {
				whole, grown = false, n
				return
			}
		}
	}
	// Any other delta (a signature, a citation, the first text of a reasoning): applied and measured whole.
	f.forget(r, field)
	if last["kind"] != "part" || p == nil || !applyDelta(p, d) {
		f.loss("invalid", r)
		unchanged = true // applyDelta refuses before changing anything
		return
	}
	if f.contentOver(items) {
		f.forget(r, field)
		f.omit(e, field, r, items, false)
	}
}

// appendDelta appends a text delta to the last Part of a content list in place, through its buffer, and
// returns how many bytes the entity's canonical form grew by. ok is false where the Part's text is not
// there to append to; the caller then applies the delta the general way. Over a bound, it omits the field
// and reports it, measured whole (n is then the change and ok true only when nothing was omitted).
func (f *Folder) appendDelta(r Ref, field string, items []any, p obj, t string) (int, bool) {
	holder, key, reasoning := p, "text", false
	switch str(p["type"]) {
	case "text", "refusal":
	case "reasoning":
		rr, _ := p["reasoning"].(obj)
		if rr == nil {
			return 0, false
		}
		holder, reasoning = rr, true
	default:
		return 0, false
	}
	cur, ok := holder[key].(string)
	if !ok {
		return 0, false // no text yet: the general way adds the member
	}
	size := f.listOf(r, field, items)
	add := escLen(t)
	if int64(len(cur)+len(t)) > f.lim.TextPart || size.bytes+add > f.lim.AccumulatedContent {
		return 0, false // over a bound: the general way omits and reports it
	}
	holder[key] = f.appendText(partKey{r, field, len(items) - 1, reasoning}, cur, t)
	size.bytes += add
	return int(add), true
}

// applyDelta applies an mw.Delta to a Part as modelwire accumulates stream deltas: text appends,
// signature and encrypted replace, a citation is added (§6.1). It reports whether the Part takes it.
func applyDelta(p, d obj) bool {
	switch str(p["type"]) {
	case "text", "refusal":
		if _, ok := d["encrypted"]; ok {
			return false
		}
		if t, ok := d["text"].(string); ok {
			p["text"] = str(p["text"]) + t
		}
		if c, ok := d["citation"]; ok {
			p["citations"] = append(list(p["citations"]), c)
		}
	case "reasoning":
		r, _ := p["reasoning"].(obj)
		if r == nil {
			r = obj{}
			p["reasoning"] = r
		}
		if t, ok := d["text"].(string); ok {
			r["text"] = str(r["text"]) + t
		}
		if x, ok := d["encrypted"].(string); ok {
			r["encrypted"] = x
		}
	default:
		return false
	}
	if s, ok := d["signature"].(string); ok {
		p["signature"] = s
	}
	return true
}

func (f *Folder) toolChunk(u obj, seq string, valid bool) {
	if !valid && !schema.ValidValue("Update_tool_call_content_chunk", u) {
		f.loss("invalid")
		return
	}
	e, r, created := f.get("toolCall", "toolCallId", u, seq)
	if e == nil {
		return
	}
	if closed("toolCall", e) {
		f.loss("late_chunk", r)
		if created {
			f.settle(r, e, created)
		}
		return
	}
	raw, had := e["content"]
	items := list(raw)
	if int64(len(items)) >= f.lim.ToolContentItems {
		count := int64(len(items))
		c, counted := truncatedCount(e, "content")
		if counted {
			count = c
		}
		before, hadCut := e["truncated"]
		addTruncatedCount(e, "content", count+1) // display content: the first items are kept (§20.1)
		if !counted || !hadCut || created {
			f.settle(r, e, created)
			return
		}
		// Only the count in the truncation record changed: the entity grows by that record's change.
		f.settleBy(r, e, created, int(canonicalSize(e["truncated"])-canonicalSize(before)))
		return
	}
	// The item is appended in place, and the entity grows by its canonical size and a comma (§20.7).
	add := canonicalSize(u["content"])
	if len(items) > 0 {
		add++
	}
	e["content"] = append(items, u["content"])
	if !had || created {
		f.settle(r, e, created)
		return
	}
	f.settleBy(r, e, created, int(add))
}

func (f *Folder) terminalChunk(u obj, seq string, valid bool) {
	if !valid && !schema.ValidValue("Update_terminal_output_chunk", u) {
		f.loss("invalid")
		return
	}
	e, r, created := f.get("terminal", "terminalId", u, seq)
	if e == nil {
		return
	}
	if closed("terminal", e) {
		f.loss("late_chunk", r)
		if created {
			f.settle(r, e, created)
		}
		return
	}
	data := str(u["data"])
	// Within the output bound, the output grows in place by the data's escaped length (§20.7); past it, its
	// tail is kept and the entity measured whole (§20.1).
	if cur, ok := e["output"].(string); ok && !created && int64(len(cur)+len(data)) <= f.lim.Output {
		if _, cut := truncatedRecord(e, "output"); !cut {
			e["output"] = f.appendText(partKey{r: r, field: "output"}, cur, data)
			f.settleBy(r, e, created, int(escLen(data)))
			return
		}
	}
	f.keepTail(e, "output", str(e["output"])+data, int64(len(data)), false)
	f.settle(r, e, created)
}

// ---------------------------------------------------------------- bounds (§20)

// boundEntity applies every bound to an entity's fields as they stand, for values that did not come
// through an update: a restored checkpoint (§20.7).
func (f *Folder) boundEntity(kind string, e obj, r Ref) {
	keys := make([]string, 0, len(e))
	for k := range e {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		switch k {
		case "createdSeq", "omitted", "truncated", "incomplete":
			continue
		}
		f.overBound(kind, e, k, e[k], r)
	}
}

// semantic lists, per patch schema, the fields the model history depends on (§20.2). One that is
// rejected as invalid, or omitted at its bound, leaves the entity incomplete.
var semantic = map[string]map[string]bool{
	"MessagePatch":        {"content": true, "contextContent": true, "delivery": true, "deliveryState": true, "stepId": true, "status": true},
	"ToolCallPatch":       {"input": true, "dispatchedInput": true, "modelPart": true, "modelResultPart": true, "result": true, "contextResult": true, "contextOmitted": true, "resultDelivery": true, "stepId": true, "status": true},
	"StepPatch":           {"turnId": true, "status": true, "inputs": true, "output": true, "seqOrderIsModelOrder": true},
	"TurnPatch":           {"promptMessageId": true},
	"SessionMessagePatch": {"content": true, "senderSessionId": true, "recipientSessionId": true},
	"SessionPatch":        {"systemPrompt": true, "tools": true},
	"CompactionPatch":     {"status": true, "summary": true, "contextSummary": true, "summaryRole": true, "replaces": true, "retained": true, "replacement": true},
	"PlanPatch":           {"entries": true},
	"RequestPatch":        {"permission": true, "question": true, "answer": true, "presentedInput": true, "inputDigest": true},
}

// historyKinds are the entity kinds that can contribute to the model history (§16.1).
var historyKinds = map[string]bool{"message": true, "toolCall": true, "step": true, "turn": true,
	"compaction": true, "sessionMessage": true}

// contentOver reports whether a content list is over a bound: a list in it over the list bound, a Part
// in it over its own bounds, or its canonical size over the accumulated bound (§20.7).
func (f *Folder) contentOver(items []any) bool {
	return f.listsOver(items) || f.entriesOver(items) || canonicalSize(items) > f.lim.AccumulatedContent
}

// listsOver reports whether any list anywhere in a value, under any property name, is over the list
// bound. It reads the value as plain JSON (§20.7).
func (f *Folder) listsOver(v any) bool {
	switch x := v.(type) {
	case []any:
		if int64(len(x)) > f.lim.ListEntries {
			return true
		}
		for _, e := range x {
			if f.listsOver(e) {
				return true
			}
		}
	case obj:
		for _, e := range x {
			if f.listsOver(e) {
				return true
			}
		}
	}
	return false
}

// shapedOver checks the Parts a semantic field's schema places against their bounds (§20.7). Arbitrary
// JSON in the field (tool arguments, inputs, schemas) is not read as Parts.
func (f *Folder) shapedOver(field string, v any) bool {
	switch field {
	case "content", "contextContent", "summary", "contextSummary":
		return f.entriesOver(list(v))
	case "systemPrompt":
		sp, _ := v.(obj)
		return f.entriesOver(list(sp["content"]))
	case "result", "contextResult":
		return f.toolResultOver(v)
	case "modelPart", "modelResultPart":
		return f.partDeepOver(v)
	case "replacement":
		for _, m := range list(v) {
			mm, _ := m.(obj)
			for _, p := range list(mm["parts"]) {
				if f.partDeepOver(p) {
					return true
				}
			}
		}
	}
	return false
}

// entriesOver checks content entries: each entry's Part and its resource link's expansion.
func (f *Folder) entriesOver(entries []any) bool {
	for _, x := range entries {
		m, _ := x.(obj)
		if p, ok := m["part"]; ok && f.partDeepOver(p) {
			return true
		}
		for _, p := range list(m["expansion"]) {
			if f.partDeepOver(p) {
				return true
			}
		}
	}
	return false
}

// partDeepOver checks one Part and the Parts its schema nests (a tool result's content).
func (f *Folder) partDeepOver(v any) bool {
	p, ok := v.(obj)
	if !ok {
		return false
	}
	if f.partOver(p) {
		return true
	}
	if r, ok := p["tool_result"]; ok {
		return f.toolResultOver(r)
	}
	return false
}

func (f *Folder) toolResultOver(v any) bool {
	r, ok := v.(obj)
	if !ok {
		return false
	}
	for _, p := range list(r["content"]) {
		if f.partDeepOver(p) {
			return true
		}
	}
	return false
}

func (f *Folder) partOver(v any) bool {
	p, ok := v.(obj)
	if !ok {
		return false
	}
	if int64(len(str(p["text"]))) > f.lim.TextPart {
		return true
	}
	if r, ok := p["reasoning"].(obj); ok && int64(len(str(r["text"]))) > f.lim.TextPart {
		return true
	}
	if m, ok := p["media"].(obj); ok {
		if d := str(m["data"]); d != "" && int64(base64.StdEncoding.DecodedLen(len(d))-padding(d)) > f.lim.InlineMedia {
			return true
		}
	}
	return false
}

func padding(s string) int {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '='; i-- {
		n++
	}
	return n
}

// canonicalSize is a value's size in canonical JSON (RFC 8785), the budget's measure (§20.7). Values the
// fold holds are decoded JSON or its own structs; those are written through encoding/json first.
func canonicalSize(v any) int64 {
	if n, err := jcs.Size(v); err == nil {
		return n
	}
	b, err := jcs.Canonicalize(encode(v))
	if err != nil {
		return int64(len(encode(v)))
	}
	return int64(len(b))
}

// overBound handles a value over its bound before it is stored (§20.1, §20.2, §20.7): semantic values are
// omitted, display values cut. It reports whether it stored (or left out) the value itself.
func (f *Folder) overBound(kind string, e obj, field string, v any, r Ref) bool {
	// display fields
	switch {
	case kind == "terminal" && field == "output":
		if s, ok := v.(string); ok {
			f.keepTail(e, field, s, 0, true)
			return true
		}
		return false
	case field == "rawOutput":
		if n := int64(len(encode(v))); n > f.lim.DisplayJSON {
			e[field] = cutHead(string(encode(v)), int(f.lim.DisplayJSON))
			addTruncated(e, field, n)
			return true
		}
		return false
	case field == "detail":
		if d, ok := v.(obj); ok {
			for _, k := range []string{"output", "stdout", "stderr"} {
				if s, ok := d[k].(string); ok && int64(len(s)) > f.lim.Output {
					d[k] = cutTail(s, int(f.lim.Output))
					addTruncated(e, "detail."+k, int64(len(s)))
				}
			}
			for _, k := range []string{"matches", "changes", "actions"} {
				if l := list(d[k]); int64(len(l)) > f.lim.ListEntries {
					d[k] = l[:f.lim.ListEntries]
					addTruncatedCount(e, "detail."+k, int64(len(l)))
				}
			}
		}
		return false
	case kind == "toolCall" && field == "content":
		if l := list(v); int64(len(l)) > f.lim.ToolContentItems {
			f.displayList(e, field, l, f.lim.ToolContentItems)
			return true
		}
		return false
	case field == "locations" || (kind == "session" && (field == "configOptions" || field == "commands")):
		if l := list(v); int64(len(l)) > f.lim.ListEntries {
			f.displayList(e, field, l, f.lim.ListEntries)
			return true
		}
		return false
	}
	// semantic fields
	over := false
	switch field {
	case "content", "contextContent", "summary", "contextSummary":
		over = f.contentOver(list(v))
	case "entries", "inputs", "output", "retained", "input", "dispatchedInput", "presentedInput", "result", "contextResult", "modelPart", "modelResultPart",
		"replacement", "systemPrompt", "tools", "permission", "question", "answer":
		over = f.listsOver(v) || f.shapedOver(field, v) || canonicalSize(v) > f.lim.SemanticJSON
	}
	if over {
		f.omit(e, field, r, v, true)
		return true
	}
	return false
}

// omit leaves a semantic field out, records the omission and marks the entity incomplete (§20.2).
func (f *Folder) omit(e obj, field string, r Ref, v any, whole bool) {
	f.forget(r, field)
	delete(e, field)
	rec := obj{"field": field}
	b, err := jcs.Value(v)
	if err != nil {
		b = encode(v)
	}
	if whole {
		sum := sha256.Sum256(b)
		rec["bytes"] = json.Number(strconv.Itoa(len(b)))
		rec["sha256"] = hex.EncodeToString(sum[:])
	} else {
		rec["bytesAtLeast"] = json.Number(strconv.Itoa(len(b)))
	}
	e["omitted"] = append(list(e["omitted"]), rec)
	e["incomplete"] = true
	if r.ID != "" {
		f.loss("omitted", r)
	} else {
		f.loss("omitted")
	}
}

// displayList stores a display list cut to its first entries, recording the original count (§20.1).
func (f *Folder) displayList(e obj, field string, l []any, max int64) {
	if int64(len(l)) <= max {
		e[field] = l
		removeTruncated(e, field)
		return
	}
	e[field] = append([]any{}, l[:max]...)
	addTruncatedCount(e, field, int64(len(l)))
}

// keepTail stores display text over the output bound as its tail (§20.1). A snapshot replaces the text
// and is counted on its own; an append adds to the original size known so far, which stays unknown when
// an earlier record did not state it.
func (f *Folder) keepTail(e obj, field, s string, appended int64, snapshot bool) {
	if int64(len(s)) <= f.lim.Output {
		e[field] = s
		if snapshot {
			removeTruncated(e, field)
		}
		return
	}
	original := int64(len(s))
	if !snapshot {
		if rec, ok := truncatedRecord(e, field); ok {
			if n, ok := rec["originalBytes"].(json.Number); ok {
				prev, err := strconv.ParseInt(string(n), 10, 64)
				original = prev + appended
				if err != nil {
					original = -1
				}
			} else {
				original = -1
			}
		}
	}
	e[field] = cutTail(s, int(f.lim.Output))
	addTruncated(e, field, original)
}

func truncatedRecord(e obj, field string) (obj, bool) {
	for _, t := range list(e["truncated"]) {
		if m, ok := t.(obj); ok && m["field"] == field {
			return m, true
		}
	}
	return nil, false
}

func truncatedCount(e obj, field string) (int64, bool) {
	rec, ok := truncatedRecord(e, field)
	if !ok {
		return 0, false
	}
	n, ok := rec["originalCount"].(json.Number)
	if !ok {
		return 0, false
	}
	c, err := strconv.ParseInt(string(n), 10, 64)
	return c, err == nil
}

func removeTruncated(e obj, field string) {
	var out []any
	for _, t := range list(e["truncated"]) {
		if m, ok := t.(obj); ok && m["field"] == field {
			continue
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		delete(e, "truncated")
		return
	}
	e["truncated"] = out
}

// addTruncated records a cut of text; original < 0 is an unknown original size.
func addTruncated(e obj, field string, original int64) {
	removeTruncated(e, field)
	rec := obj{"field": field}
	if original >= 0 {
		rec["originalBytes"] = json.Number(strconv.FormatInt(original, 10))
	}
	e["truncated"] = append(list(e["truncated"]), rec)
}

func addTruncatedCount(e obj, field string, count int64) {
	removeTruncated(e, field)
	e["truncated"] = append(list(e["truncated"]), obj{"field": field, "originalCount": json.Number(strconv.FormatInt(count, 10))})
}

func cutTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	t := s[len(s)-n:]
	for len(t) > 0 && !utf8.RuneStart(t[0]) {
		t = t[1:]
	}
	return t
}

func cutHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	h := s[:n]
	for len(h) > 0 && !utf8.ValidString(h) {
		h = h[:len(h)-1]
	}
	return h
}

// live reports whether an entity is still open: a kind with final statuses whose status is not final,
// or a terminal with neither an exit status nor a final status.
func live(kind string, e obj) bool {
	if kind == "terminal" {
		return !closed(kind, e) // an exit status, or a final status (§8)
	}
	fs, ok := finalStatus[kind]
	return ok && !fs[str(e["status"])]
}

// settle accounts an entity's size, keeps the live-entity bound and the memory budget (§20.5, §20.7).
func (f *Folder) settle(r Ref, e obj, created bool) {
	if f.ents[r.Kind][r.ID] == nil {
		return
	}
	f.note(r)
	size := int(canonicalSize(e))
	f.total += size - f.sizes[r]
	f.sizes[r] = size
	f.track(r, e)
	if created && f.live[r] {
		f.keepLive(r)
	}
	f.enforce()
}

// keepLive evicts the oldest live entities other than keep while there are more than the bound.
func (f *Folder) keepLive(keep Ref) {
	for f.liveCount() > f.lim.LiveEntities {
		if !f.evictOldest(keep) {
			return
		}
	}
}

func (f *Folder) liveCount() int64 { return int64(len(f.live)) }

// evictOldest stops tracking the oldest live entity other than keep, leaving a tombstone (§20.5).
func (f *Folder) evictOldest(keep Ref) bool {
	var best Ref
	var bestSeq uint64
	found := false
	for r := range f.live {
		e := f.ents[r.Kind][r.ID]
		if r == keep || e == nil {
			continue
		}
		{
			s, _ := strconv.ParseUint(str(e["createdSeq"]), 10, 64)
			if !found || s < bestSeq || (s == bestSeq && (r.Kind < best.Kind || r.Kind == best.Kind && r.ID < best.ID)) {
				best, bestSeq, found = r, s, true
			}
		}
	}
	if !found {
		return false
	}
	delete(f.ents[best.Kind], best.ID)
	f.changedRef(best)
	f.total -= f.sizes[best]
	delete(f.sizes, best)
	delete(f.live, best)
	f.loss("resource_exhausted", best)
	if historyKinds[best.Kind] {
		f.reason("data_lost", refp(best)) // history the model saw is gone from the fold (§20.7)
	}
	f.tombstone(best)
	return true
}

func (f *Folder) tombstone(r Ref) {
	if f.tombstones[r] || f.stopped {
		return
	}
	if int64(len(f.tombOrder)) >= f.lim.Tombstones {
		f.loss("resource_exhausted")
		f.authoritative = false
		f.stopped = true
		return
	}
	f.tombstones[r] = true
	f.tombOrder = append(f.tombOrder, r)
	f.tombBytes += canonicalSize(r)
}

// ---------------------------------------------------------------- plans (§10)

func (f *Folder) wholePlan(u obj, seq string, valid bool) {
	if !valid && !schema.ValidValue("Update_plan", u) {
		f.loss("invalid")
		return
	}
	id := str(u["planId"])
	if id == "" {
		id = DeriveID(f.codec, "plan", nil)
	}
	e, r, created := f.get("plan", "planId", obj{"planId": id}, seq)
	if e == nil {
		return
	}
	for k := range e {
		if k != "planId" && k != "createdSeq" {
			delete(e, k)
		}
	}
	e["type"] = "items"
	e["complete"] = true
	if !f.overBound("plan", e, "entries", u["entries"], r) {
		e["entries"] = u["entries"]
	}
	f.settle(r, e, created)
}

// planUpdate replaces a plan whole (§10): every field but its id and createdSeq.
func (f *Folder) planUpdate(u obj, seq string, valid bool) {
	if !valid && !schema.ValidValue("Update_plan_update", u) {
		f.loss("invalid")
		return
	}
	e, r, created := f.get("plan", "planId", u, seq)
	if e == nil {
		return
	}
	for k := range e {
		if k != "planId" && k != "createdSeq" {
			delete(e, k)
		}
	}
	f.patch("plan", "PlanPatch", e, u, r, true, valid)
	e["complete"] = true
	f.settle(r, e, created)
}

func (f *Folder) entryUpdate(u obj, seq string, valid bool) {
	if !valid && !schema.ValidValue("Update_plan_entry_update", u) {
		f.loss("invalid")
		return
	}
	e, r, created := f.get("plan", "planId", u, seq)
	if e == nil {
		return
	}
	defer f.settle(r, e, created)
	if created {
		e["type"] = "items"
		e["complete"] = false
		e["entries"] = []any{}
	}
	entry := u["entry"].(obj)
	id := str(entry["id"])
	entries := list(e["entries"])
	at := -1
	for i, x := range entries {
		if m, ok := x.(obj); ok && m["id"] == id {
			at = i
		}
	}
	after, hasAfter := u["after"]
	var item obj
	if at >= 0 {
		item = entries[at].(obj)
		for k, v := range entry {
			item[k] = v
		}
		if !hasAfter {
			return
		}
		entries = append(entries[:at:at], entries[at+1:]...)
	} else {
		if int64(len(entries)) >= f.lim.ListEntries {
			f.loss("dropped", r)
			return
		}
		item = obj{}
		for k, v := range entry {
			item[k] = v
		}
	}
	pos := len(entries)
	if hasAfter {
		if after == nil {
			pos = 0
		} else {
			found := false
			for i, x := range entries {
				if m, ok := x.(obj); ok && m["id"] == after {
					pos, found = i+1, true
				}
			}
			if !found {
				f.loss("conflict", r)
			}
		}
	}
	out := make([]any, 0, len(entries)+1)
	out = append(out, entries[:pos]...)
	out = append(out, item)
	out = append(out, entries[pos:]...)
	e["entries"] = out
}

func (f *Folder) entryRemoved(u obj, valid bool) {
	if !valid && !schema.ValidValue("Update_plan_entry_removed", u) {
		f.loss("invalid")
		return
	}
	e := f.ents["plan"][str(u["planId"])]
	if e == nil {
		return
	}
	defer f.settle(Ref{Kind: "plan", ID: str(u["planId"])}, e, false) // its size changed (§20.7)
	out := []any{}
	for _, x := range list(e["entries"]) {
		if m, ok := x.(obj); ok && m["id"] == u["entryId"] {
			continue
		}
		out = append(out, x)
	}
	e["entries"] = out
}

// ---------------------------------------------------------------- state, comparison, ids

// state renders the folded state: the session, and entities by kind then id.
func (f *Folder) state() json.RawMessage {
	ents := obj{}
	for kind, m := range f.ents {
		if len(m) == 0 {
			continue
		}
		km := obj{}
		for id, e := range m {
			km[id] = e
		}
		ents[kind] = km
	}
	return encode(obj{"session": f.session, "entities": ents})
}

// Same reports whether two decoded JSON values are equal, numbers by exact decimal value.
func Same(x, y any) bool {
	switch a := x.(type) {
	case obj:
		b, ok := y.(obj)
		if !ok || len(a) != len(b) {
			return false
		}
		for k, v := range a {
			w, ok := b[k]
			if !ok || !Same(v, w) {
				return false
			}
		}
		return true
	case []any:
		b, ok := y.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !Same(a[i], b[i]) {
				return false
			}
		}
		return true
	case json.Number:
		b, ok := y.(json.Number)
		if !ok {
			return false
		}
		r, ok1 := new(big.Rat).SetString(string(a))
		s, ok2 := new(big.Rat).SetString(string(b))
		return ok1 && ok2 && r.Cmp(s) == 0
	default:
		return x == y
	}
}

// DeriveID forms a derived id (§2.3): d: and the lowercase base32 of the first 20 bytes of the SHA-256 of
// the RFC 8785 form of ["agentwire/1", codec, kind, inputs...].
func DeriveID(codec, kind string, inputs ...any) string {
	arr := append([]any{"agentwire/1", codec, kind}, inputs...)
	b, err := jcs.Value(arr)
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(b)
	return "d:" + base32Lower(sum[:20])
}
