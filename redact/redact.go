// Package redact makes a redacted copy of a log or of folded state (spec/neutral.md §20.8): values a
// selector chooses are left out and said to be, with omission records of reason redacted that hold no
// size or digest, the entity incomplete where a semantic field is left out, and entries that cannot keep
// their meaning without a value left out whole as a loss of kind redacted.
package redact

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/Bowl42/agentwire/fold"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

type obj = map[string]any

// Selector chooses what to leave out: a field of an entity, or of the session (Kind "session"). For an
// update about no single entity (a raw event, a notice, a session update), Kind is the update's type and
// ID empty; anything chosen there leaves the whole entry out.
type Selector func(r fold.Ref, field string) bool

// kept are the fields never left out: what names an entity and what the reader keeps about it.
var kept = map[string]bool{"sessionUpdate": true, "correction": true, "omitted": true, "incomplete": true,
	"truncated": true, "createdSeq": true, "createdAt": true, "updatedAt": true}

func identity(kind, field string) bool {
	if kind == "" {
		return false
	}
	classes, err := schema.Classes(string(kind[0]-'a'+'A') + kind[1:] + "Patch")
	return err == nil && classes[field] == "identity"
}

func record(field string) obj { return obj{"field": field, "reason": "redacted"} }

// State returns a redacted copy of folded state (State_): each selected field of the session and of every
// entity left out, with its omission record, and the entity incomplete where the field is semantic.
func State(state obj, sel Selector) (obj, error) {
	b, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	out, err := decode(b)
	if err != nil {
		return nil, err
	}
	if s, ok := out["session"].(obj); ok {
		id, _ := s["sessionId"].(string)
		redactEntity("session", fold.Ref{Kind: "session", ID: id}, s, sel)
	}
	ents, _ := out["entities"].(obj)
	for kind, m := range ents {
		mm, _ := m.(obj)
		for id, e := range mm {
			if eo, ok := e.(obj); ok {
				redactEntity(kind, fold.Ref{Kind: kind, ID: id}, eo, sel)
			}
		}
	}
	return out, nil
}

// redactEntity leaves the selected fields of one entity's state out, in place.
func redactEntity(kind string, r fold.Ref, e obj, sel Selector) {
	fields := selected(kind, r, e, sel)
	if len(fields) == 0 {
		return
	}
	apply(kind, e, fields, fields)
}

// selected are the fields of an entity's state or update a selector chooses: those it holds, and those
// it holds a record of (omitted at the bounds, or cut), whose records hold a size or digest of the value.
func selected(kind string, r fold.Ref, x obj, sel Selector) []string {
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if !seen[k] && !kept[k] && !identity(kind, k) && sel(r, k) {
			seen[k] = true
			out = append(out, k)
		}
	}
	for k := range x {
		add(k)
	}
	for _, key := range []string{"omitted", "truncated"} {
		for _, rec := range list(x[key]) {
			if m, ok := rec.(obj); ok {
				add(str(m["field"]))
			}
		}
	}
	sort.Strings(out)
	return out
}

// apply leaves fields out of x, an entity's state or an update, in place: their values go, their cut
// records go, and the omission records hold a redaction record for each of all, the fields left out of
// the entity so far, replacing any record of the same field; x is incomplete where one is semantic.
func apply(kind string, x obj, fields, all []string) {
	for _, k := range fields {
		delete(x, k)
	}
	if recs, ok := x["truncated"]; ok {
		out := []any{}
		drop := map[string]bool{}
		for _, k := range all {
			drop[k] = true
		}
		for _, rec := range list(recs) {
			if m, ok := rec.(obj); !ok || !drop[str(m["field"])] {
				out = append(out, rec)
			}
		}
		if len(out) == 0 {
			delete(x, "truncated")
		} else {
			x["truncated"] = out
		}
	}
	x["omitted"] = merge(list(x["omitted"]), all)
	for _, k := range all {
		if fold.SemanticField(kind, k) {
			x["incomplete"] = true
		}
	}
}

// merge adds redaction records for fields to a list of omission records, replacing any other record of
// the same field, ordered by field.
func merge(recs []any, fields []string) []any {
	by := map[string]any{}
	for _, x := range recs {
		if m, ok := x.(obj); ok {
			by[str(m["field"])] = m
		}
	}
	for _, f := range fields {
		by[f] = record(f)
	}
	names := make([]string, 0, len(by))
	for f := range by {
		names = append(names, f)
	}
	sort.Strings(names)
	out := make([]any, len(names))
	for i, f := range names {
		out[i] = by[f]
	}
	return out
}

// Redactor redacts a log entry by entry. It keeps, for each entity, the fields it has left out, so that an
// update that replaces the entity's omission records carries them all; within bounds.
type Redactor struct {
	sel     Selector
	session string
	left    map[fold.Ref]map[string]bool
	max     int
}

// New returns a Redactor for the log with this header.
func New(header json.RawMessage, sel Selector) (*Redactor, error) {
	h, err := decode(header)
	if err != nil {
		return nil, fmt.Errorf("redact: header: %w", err)
	}
	if _, ok := h["truncatedBefore"]; ok {
		return nil, errors.New("redact: a log that begins at a checkpoint is redacted from its folded state " +
			"(State, then a checkpoint of its own, fold.Folder.Checkpoint): its checkpoints cannot be redacted entry by entry")
	}
	lim := validate.Defaults()
	return &Redactor{sel: sel, session: str(h["sessionId"]), left: map[fold.Ref]map[string]bool{},
		max: int(lim.LiveEntities + lim.Tombstones)}, nil
}

// chunkOf maps a chunk update to the update of its entity, the entity's id field, the entity field the
// chunk appends to, and the chunk's own value fields. A chunk whose value is left out becomes its
// entity's update with the field's redaction record, which folds as the redacted state does.
var chunkOf = map[string]struct {
	base, idField, field string
	values               []string
}{
	"agent_message_chunk":      {"agent_message", "messageId", "content", []string{"content", "delta"}},
	"user_message_chunk":       {"user_message", "messageId", "content", []string{"content", "delta"}},
	"agent_thought_chunk":      {"agent_thought", "messageId", "content", []string{"content", "delta"}},
	"session_message_chunk":    {"session_message", "messageId", "content", []string{"content", "delta"}},
	"compaction_summary_chunk": {"compaction_update", "compactionId", "summary", []string{"content", "delta"}},
	"tool_call_content_chunk":  {"tool_call_update", "toolCallId", "content", []string{"content"}},
	"terminal_output_chunk":    {"terminal_update", "terminalId", "output", []string{"data"}},
}

// sessionField maps a session-level update to the session field it sets. One whose field is left out
// becomes a session_info_update with the field's redaction record.
var sessionField = map[string]string{"state_update": "state", "config_option_update": "configOptions",
	"current_mode_update": "modes", "available_commands_update": "commands", "usage_update": "usage"}

// Entry returns the redacted form of one entry, or false to leave it out: a checkpoint, whose state and
// digest the redaction would contradict (the redactor writes its own, fold.Folder.Checkpoint, §20.8).
func (rd *Redactor) Entry(raw json.RawMessage) (json.RawMessage, bool, error) {
	e, err := decode(raw)
	if err != nil {
		return nil, false, fmt.Errorf("redact: %w", err)
	}
	u, _ := e["update"].(obj)
	name := str(u["sessionUpdate"])
	if name == "checkpoint" {
		return nil, false, nil
	}
	session := fold.Ref{Kind: "session", ID: rd.session}
	if f, ok := sessionField[name]; ok {
		if !rd.sel(session, f) {
			return raw, true, nil
		}
		next := obj{"sessionUpdate": "session_info_update"}
		if err := rd.leave("session", session, next, []string{f}); err != nil {
			return nil, false, err
		}
		return rd.encode(e, next)
	}
	r, about := fold.UpdateEntity(u)
	kind := r.Kind
	if name == "session_info_update" {
		r, kind, about = session, "session", true
	}
	if !about {
		for k := range u {
			if !kept[k] && rd.sel(fold.Ref{Kind: name}, k) {
				return rd.loss(e)
			}
		}
		return raw, true, nil
	}
	if c, chunk := chunkOf[name]; chunk {
		var others []string
		for k := range u {
			if !kept[k] && !identity(kind, k) && !contains(c.values, k) && rd.sel(r, k) {
				others = append(others, k)
			}
		}
		for _, k := range others {
			delete(u, k)
		}
		if !rd.sel(r, c.field) {
			if len(others) == 0 {
				return raw, true, nil
			}
			return rd.encode(e, u)
		}
		// A chunk sets nothing of its entity but its value (§16.4): its entity's update names the entity
		// and holds the record, nothing else.
		next := obj{"sessionUpdate": c.base, c.idField: u[c.idField]}
		if err := rd.leave(kind, r, next, []string{c.field}); err != nil {
			return nil, false, err
		}
		return rd.encode(e, next)
	}
	fields := selected(kind, r, u, rd.sel)
	_, ownRecords := u["omitted"]
	if len(fields) == 0 && !ownRecords {
		return raw, true, nil
	}
	if err := rd.leave(kind, r, u, fields); err != nil {
		return nil, false, err
	}
	return rd.encode(e, u)
}

// leave leaves fields out of an update of an entity, with the records of every field left out of it so
// far, as an update that carries omission records replaces the entity's list.
func (rd *Redactor) leave(kind string, r fold.Ref, u obj, fields []string) error {
	left := rd.left[r]
	if left == nil {
		if len(rd.left) >= rd.max {
			return errors.New("redact: more entities with values left out than the bounds hold")
		}
		left = map[string]bool{}
		rd.left[r] = left
	}
	for _, k := range fields {
		left[k] = true
	}
	all := make([]string, 0, len(left))
	for k := range left {
		all = append(all, k)
	}
	sort.Strings(all)
	if len(all) > 0 {
		apply(kind, u, fields, all)
	}
	return nil
}

func (rd *Redactor) encode(e, u obj) (json.RawMessage, bool, error) {
	e["update"] = u
	b, err := json.Marshal(e)
	return b, true, err
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// loss replaces an entry about no single entity by a loss of kind redacted at its seq.
func (rd *Redactor) loss(e obj) (json.RawMessage, bool, error) {
	out := obj{"seq": e["seq"], "update": obj{"sessionUpdate": "loss", "kind": "redacted"}}
	for _, k := range []string{"at", "turnId"} {
		if v, ok := e[k]; ok {
			out[k] = v
		}
	}
	b, err := json.Marshal(out)
	return b, true, err
}

func decode(raw []byte) (obj, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v obj
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("more than one JSON value")
	}
	return v, nil
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
