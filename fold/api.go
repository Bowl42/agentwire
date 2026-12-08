package fold

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/validate"
)

// What a writer that keeps a Folder for the life of a session needs beside Feed and End: an entity's
// state, which entities changed, a checkpoint to write (§20.6), a copy to roll back to, and the
// projection without ending the fold.

// Entity returns an entity's state, encoded, and whether the fold holds it. Ref{Kind: "session"} with the
// log's session id names the session.
func (f *Folder) Entity(r Ref) (json.RawMessage, bool) {
	if r.Kind == "session" {
		if r.ID != f.sessionID {
			return nil, false
		}
		return encode(f.session), true
	}
	e := f.ents[r.Kind][r.ID]
	if e == nil {
		return nil, false
	}
	return encode(e), true
}

// WatchChanges starts recording which entities change, for Changed. A Folder that is never asked keeps no
// such record. The record holds each entity, tombstone or the session once, so it is bounded as they are.
func (f *Folder) WatchChanges() { f.watch = true }

func (f *Folder) changedRef(r Ref) {
	if f.watch {
		f.changed[r] = true
	}
}

// Changed returns the entities changed since it was last called, or since WatchChanges, each once,
// sorted by kind and id, and forgets them: those an entry created or applied to, the session when it
// changed, and those the fold evicted or replaced from a checkpoint. An entity Entity no longer gives was
// removed.
func (f *Folder) Changed() []Ref {
	out := make([]Ref, 0, len(f.changed))
	for r := range f.changed {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	clear(f.changed)
	return out
}

func (f *Folder) sessionRef() Ref { return Ref{Kind: "session", ID: f.sessionID} }

// Projection returns the history projection and the loss records End would return now, and leaves the
// Folder as it was: it projects a copy, at the cost of copying the state. Checkpoints whose parts are
// still to come are not counted as missing, as End counts them.
func (f *Folder) Projection() (json.RawMessage, []Loss) {
	c := f.Clone()
	p := c.project()
	return p, c.losses
}

// clonedFields are the Folder's fields Clone copies, in declaration order: TestCloneCoversEveryField
// fails when they differ, so a field added to Folder is not left shared between a Folder and its clone.
const clonedFields = "lim codec sessionID exact unreported stated session sessionSize ents reasonsBytes lossesBytes " +
	"tombBytes sizes total live lists builders tombstones tombOrder losses reasons requires authoritative stopped " +
	"at dirty isDirty changed watch issues issueKinds refused lastSeq haveSeq window ring cp"

// The fields of the structs inside Folder that Clone copies, held to their declarations likewise.
const (
	clonedCheckpointFields = "restoring from restored asOf asm order buffer bufBytes prevSeq pendingChildren"
	clonedAssemblyFields   = "id bytes asOf parts digest got bad reported snapshot"
	clonedBufferedFields   = "e seq size"
)

// Clone returns an independent copy of the Folder: feeding either changes nothing of the other. A writer
// clones before applying entries it may yet abandon (an aborted transaction) and keeps the clone if it
// does.
func (f *Folder) Clone() *Folder {
	c := *f // the scalar fields, and lim
	c.unreported = append([]string(nil), f.unreported...)
	c.session = copyJSON(f.session).(obj)
	c.ents = make(map[string]map[string]obj, len(f.ents))
	for kind, m := range f.ents {
		km := make(map[string]obj, len(m))
		for id, e := range m {
			km[id] = copyJSON(e).(obj)
		}
		c.ents[kind] = km
	}
	c.sizes = copyMap(f.sizes)
	c.live = copyMap(f.live)
	c.lists = make(map[fieldKey]*listSize, len(f.lists))
	for k, v := range f.lists {
		x := *v
		c.lists[k] = &x
	}
	c.builders = make(map[partKey]*strings.Builder, len(f.builders))
	for k, b := range f.builders {
		var nb strings.Builder
		nb.WriteString(b.String())
		c.builders[k] = &nb
	}
	c.tombstones = copyMap(f.tombstones)
	c.tombOrder = append([]Ref(nil), f.tombOrder...)
	c.losses = make([]Loss, len(f.losses))
	for i, l := range f.losses {
		l.Refs = append([]Ref(nil), l.Refs...)
		if l.Count != nil {
			n := *l.Count
			l.Count = &n
		}
		c.losses[i] = l
	}
	c.reasons = make([]Reason, len(f.reasons))
	for i, r := range f.reasons {
		if r.Ref != nil {
			x := *r.Ref
			r.Ref = &x
		}
		c.reasons[i] = r
	}
	c.requires = append([]string(nil), f.requires...)
	c.dirty = append([]Ref(nil), f.dirty...)
	c.isDirty = copyMap(f.isDirty)
	c.changed = copyMap(f.changed)
	c.issueKinds = append([]string(nil), f.issueKinds...)
	c.window = copyMap(f.window)
	c.ring = append([]uint64(nil), f.ring...)
	c.cp = f.cp
	c.cp.order = append([]string(nil), f.cp.order...)
	if f.cp.asm != nil {
		c.cp.asm = make(map[string]*assembly, len(f.cp.asm))
		for id, a := range f.cp.asm {
			x := *a
			x.got = make(map[int]obj, len(a.got))
			for n, st := range a.got {
				x.got[n] = copyJSON(st).(obj)
			}
			if a.snapshot != nil {
				x.snapshot = copyJSON(a.snapshot)
			}
			c.cp.asm[id] = &x
		}
	}
	c.cp.buffer = make([]buffered, len(f.cp.buffer))
	for i, b := range f.cp.buffer {
		b.e = copyJSON(b.e).(obj)
		c.cp.buffer[i] = b
	}
	if f.cp.pendingChildren != nil {
		c.cp.pendingChildren = copyJSON(f.cp.pendingChildren).([]any)
	}
	return &c
}

func copyMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// copyJSON copies a decoded JSON value: objects and arrays anew, everything else as it is.
func copyJSON(v any) any {
	switch x := v.(type) {
	case obj:
		out := make(obj, len(x))
		for k, y := range x {
			out[k] = copyJSON(y)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, y := range x {
			out[i] = copyJSON(y)
		}
		return out
	}
	return v
}

// CheckpointRefused is Checkpoint's refusal: Ref names an entity no part can hold, which the writer
// reports with a loss of kind checkpoint_refused (§20.6); without Ref, Reason says why.
type CheckpointRefused struct {
	Ref    Ref
	Reason string
}

func (e *CheckpointRefused) Error() string {
	if e.Ref.Kind != "" {
		return fmt.Sprintf("fold: checkpoint refused: %s %s cannot be held whole by a part", e.Ref.Kind, e.Ref.ID)
	}
	return "fold: checkpoint refused: " + e.Reason
}

// EntryMargin is what each checkpoint part leaves of the encoded-update bound for the entry that carries
// it: its seq (up to 20 digits) and an at, with the entry's frame. A checkpoint belongs to no turn, so its
// entries carry no turnId.
const EntryMargin = 128

// Checkpoint writes the fold's state as of the last entry fed as a checkpoint (§20.6): the updates of its
// parts, in order, each within the encoded-update bound less EntryMargin. The writer gives part 1 the seq
// directly after the last entry fed and the others later ones. It refuses, with a *CheckpointRefused,
// where an entity alone does not fit a part (naming it) or the copy does not fit the memory budget; and
// it errs where nothing is folded yet, where the fold waits for a checkpoint to start from, or where id
// is not an id.
func (f *Folder) Checkpoint(id string) ([]json.RawMessage, error) {
	if err := validate.Id(id); err != nil {
		return nil, fmt.Errorf("fold: checkpoint id: %w", err)
	}
	if !f.haveSeq {
		return nil, errors.New("fold: no entry folded yet")
	}
	if f.cp.restoring {
		return nil, errors.New("fold: the fold has not started: it waits for a checkpoint")
	}
	state := f.view().(obj)
	for _, k := range []string{"requires", "reasons", "losses", "tombstones", "pendingChildren"} {
		if state[k] == nil {
			state[k] = []any{} // the schema's form of none, which the digest is taken over
		}
	}
	sum, size, err := jcs.Digest(state)
	if err != nil {
		return nil, err
	}
	if f.used()+size > f.lim.MemoryBudget {
		return nil, &CheckpointRefused{Reason: "its state does not fit the memory budget beside the fold"}
	}
	digest := hex.EncodeToString(sum[:])
	ents, _ := state["entities"].(obj)
	head := obj{}
	for k, v := range state {
		if k != "entities" {
			head[k] = v
		}
	}
	limit := int(f.lim.EncodedUpdate) - EntryMargin
	part := func(n, parts int, st obj) obj {
		return obj{"sessionUpdate": "checkpoint", "checkpointId": id, "asOfSeq": strconv.FormatUint(f.lastSeq, 10),
			"part": n, "parts": parts, "stateDigest": digest, "state": st}
	}
	// A part's length is its frame, numbers at their widest and an empty entities object, and the members
	// of its entities object, which add up. Each member is counted with a comma, one byte more than the
	// first of an object needs: the count errs long, never short.
	const wide = 1 << 30
	frame := func(st obj) int {
		x := obj{"entities": obj{}}
		for k, v := range st {
			x[k] = v
		}
		return len(encode(part(wide, wide, x)))
	}
	type member struct {
		kind, id string
		e        obj
		size     int // ,"id":{...}
	}
	var members []member
	for _, kind := range sortedKeys(ents) {
		m, _ := ents[kind].(obj)
		for _, eid := range sortedKeys(m) {
			e, _ := m[eid].(obj)
			members = append(members, member{kind, eid, e, 1 + len(encode(eid)) + 1 + len(encode(e))})
		}
	}
	var groups [][]member
	cur, used, kinds := []member(nil), 0, map[string]bool{}
	base := frame(head)
	if base > limit {
		return nil, &CheckpointRefused{Reason: "the session and the fold's records alone do not fit a part"}
	}
	for _, m := range members {
		wrap := 1 + len(encode(m.kind)) + 1 + len("{}") // ,"kind":{} around the kind's members
		add := m.size
		if !kinds[m.kind] {
			add += wrap
		}
		// A part that cannot take the entity is closed, part 1 even with no entity, holding the records
		// alone; an entity that does not fit an empty later part cannot be held.
		if base+used+add > limit && (len(cur) > 0 || len(groups) == 0) {
			groups = append(groups, cur)
			cur, used, kinds, base = nil, 0, map[string]bool{}, frame(obj{})
			add = m.size + wrap
		}
		if base+add > limit {
			return nil, &CheckpointRefused{Ref: Ref{Kind: m.kind, ID: m.id}}
		}
		cur, used, kinds[m.kind] = append(cur, m), used+add, true
	}
	groups = append(groups, cur)
	out := make([]json.RawMessage, len(groups))
	for i, g := range groups {
		st := obj{}
		if i == 0 {
			for k, v := range head {
				st[k] = v
			}
		}
		pe := obj{}
		for _, m := range g {
			km, _ := pe[m.kind].(obj)
			if km == nil {
				km = obj{}
				pe[m.kind] = km
			}
			km[m.id] = m.e
		}
		st["entities"] = pe
		out[i] = encode(part(i+1, len(groups), st))
		if len(out[i]) > limit {
			return nil, &CheckpointRefused{Reason: fmt.Sprintf("part %d came to %d bytes, over %d", i+1, len(out[i]), limit)}
		}
	}
	return out, nil
}

func sortedKeys(m obj) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// SemanticField reports whether a field of an entity kind ("toolCall", "session") is semantic (§20.2): a
// value left out of it, at the bounds or by redaction, makes the entity incomplete.
func SemanticField(kind, field string) bool {
	if kind == "" {
		return false
	}
	return semantic[strings.ToUpper(kind[:1])+kind[1:]+"Patch"][field]
}

// UpdateEntity names the entity a decoded update is about, as the fold applies it, and false for one
// about no single entity: a session update, a raw event, a notice.
func UpdateEntity(u map[string]any) (Ref, bool) { return idOf(u) }

// ChunkField returns the field a chunk update appends to ("content", "summary", "output"), and false for
// any other update.
func ChunkField(update string) (string, bool) {
	if c, ok := chunkOf[update]; ok {
		return c.field, true
	}
	switch update {
	case "tool_call_content_chunk":
		return "content", true
	case "terminal_output_chunk":
		return "output", true
	}
	return "", false
}
