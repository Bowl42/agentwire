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
	var fields []string
	for k := range e {
		if !kept[k] && !identity(kind, k) && sel(r, k) {
			fields = append(fields, k)
		}
	}
	if len(fields) == 0 {
		return
	}
	for _, k := range fields {
		delete(e, k)
	}
	e["omitted"] = merge(list(e["omitted"]), fields)
	for _, k := range fields {
		if fold.SemanticField(kind, k) {
			e["incomplete"] = true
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
	lim := validate.Defaults()
	return &Redactor{sel: sel, session: str(h["sessionId"]), left: map[fold.Ref]map[string]bool{},
		max: int(lim.LiveEntities + lim.Tombstones)}, nil
}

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
	r, about := fold.UpdateEntity(u)
	kind := r.Kind
	if !about && name == "session_info_update" {
		r, kind, about = fold.Ref{Kind: "session", ID: rd.session}, "session", true
	}
	if !about {
		for k := range u {
			if !kept[k] && rd.sel(fold.Ref{Kind: name}, k) {
				return rd.loss(e, nil)
			}
		}
		return raw, true, nil
	}
	if field, chunk := fold.ChunkField(name); chunk {
		if rd.sel(r, field) {
			return rd.loss(e, &r) // a chunk without its value is no chunk (§3.2)
		}
		return raw, true, nil
	}
	var fields []string
	for k := range u {
		if !kept[k] && !identity(kind, k) && rd.sel(r, k) {
			fields = append(fields, k)
		}
	}
	_, ownRecords := u["omitted"]
	if len(fields) == 0 && !ownRecords {
		return raw, true, nil
	}
	left := rd.left[r]
	if left == nil && len(fields) > 0 {
		if len(rd.left) >= rd.max {
			return nil, false, errors.New("redact: more entities with values left out than the bounds hold")
		}
		left = map[string]bool{}
		rd.left[r] = left
	}
	for _, k := range fields {
		delete(u, k)
		left[k] = true
	}
	all := make([]string, 0, len(left))
	semantic := false
	for k := range left {
		all = append(all, k)
		semantic = semantic || fold.SemanticField(kind, k)
	}
	if len(all) > 0 {
		u["omitted"] = merge(list(u["omitted"]), all)
		if semantic {
			u["incomplete"] = true
		}
	}
	b, err := json.Marshal(e)
	return b, true, err
}

// loss replaces an entry by a loss of kind redacted at its seq, naming its entity where it has one.
func (rd *Redactor) loss(e obj, r *fold.Ref) (json.RawMessage, bool, error) {
	l := obj{"sessionUpdate": "loss", "kind": "redacted"}
	if r != nil {
		l["refs"] = []any{obj{"kind": r.Kind, "id": r.ID}}
	}
	out := obj{"seq": e["seq"], "update": l}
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
