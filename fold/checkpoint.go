package fold

import (
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/schema"
)

// checkpoints is the fold's checkpoint work (§20.6): restoring a log that does not start at the
// beginning, or checking the checkpoints of one that does.
type checkpoints struct {
	restoring bool   // the log has truncatedBefore and no checkpoint is restored yet
	from      uint64 // truncatedBefore
	restored  bool
	asOf      uint64

	asm   map[string]*assembly
	order []string

	buffer   []buffered // entries after a checkpoint, held until it is restored
	bufBytes int64

	prevSeq         uint64 // the seq applied before the current entry
	pendingChildren []any
}

type buffered struct {
	e    obj
	seq  uint64
	size int64
}

type assembly struct {
	id       string
	bytes    int64 // what this assembly retains, in the budget's measure
	asOf     uint64
	parts    int
	digest   string
	got      map[int]obj
	bad      bool
	reported bool
	snapshot any // the fold's view as of asOf, when checking
}

func base32Lower(b []byte) string {
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
}

// part adds one checkpoint part to its assembly. A part that disagrees with the earlier ones on asOfSeq,
// parts or stateDigest, repeats a part number, sits at or before asOfSeq, or does not fit the memory
// budget makes the checkpoint unusable.
func (f *Folder) part(u obj, seq uint64) (*assembly, bool) {
	if !schema.ValidValue("Update_checkpoint", u) {
		f.loss("unreadable") // a malformed part: its checkpoint cannot be used (§20.6)
		return nil, false
	}
	if f.cp.asm == nil {
		f.cp.asm = map[string]*assembly{}
	}
	id := str(u["checkpointId"])
	asOf, _ := strconv.ParseUint(str(u["asOfSeq"]), 10, 64)
	parts, _ := strconv.Atoi(string(u["parts"].(json.Number)))
	n, _ := strconv.Atoi(string(u["part"].(json.Number)))
	a := f.cp.asm[id]
	first := a == nil
	if first {
		a = &assembly{id: id, asOf: asOf, parts: parts, digest: str(u["stateDigest"]), got: map[int]obj{}}
		f.cp.asm[id] = a
		f.cp.order = append(f.cp.order, id)
	}
	if a.asOf != asOf || a.parts != parts || a.digest != str(u["stateDigest"]) || n > parts {
		a.bad = true
	}
	if _, dup := a.got[n]; dup {
		a.bad = true
	}
	if seq <= asOf {
		a.bad = true // a part at or before its own position claims a future state (§20.6)
	}
	st, _ := u["state"].(obj)
	size := canonicalSize(st)
	if !a.bad && f.used()+size > f.lim.MemoryBudget {
		a.bad = true // it does not fit the one budget (§20.7)
	}
	if !a.bad {
		a.got[n] = st
		a.bytes += size
	}
	return a, first
}

// settle releases a checkpoint that was restored, checked or found unusable (§20.7).
func (f *Folder) settleCheckpoint(a *assembly) {
	a.reported = true
	a.bytes, a.got, a.snapshot = 0, nil, nil
	delete(f.cp.asm, a.id)
	for i, id := range f.cp.order {
		if id == a.id {
			f.cp.order = append(f.cp.order[:i:i], f.cp.order[i+1:]...)
			break
		}
	}
}

func (f *Folder) unusable(a *assembly) {
	if !a.reported {
		f.loss("unreadable")
	}
	f.settleCheckpoint(a)
}

// valid checks an assembled checkpoint state before it is adopted (§20.6): the log's session, entities
// valid against their state schemas and stored under their own ids, none created after asOfSeq.
func (f *Folder) valid(state obj, asOf uint64) bool {
	s, ok := state["session"].(obj)
	if !ok || str(s["sessionId"]) != f.sessionID {
		return false
	}
	ents, ok := state["entities"].(obj)
	if !ok {
		return false
	}
	for kind, m := range ents {
		idField, ok := idFields[kind]
		if !ok {
			return false
		}
		mm, ok := m.(obj)
		if !ok {
			return false
		}
		for id, e := range mm {
			eo, ok := e.(obj)
			if !ok || str(eo[idField]) != id {
				return false
			}
			if !schema.ValidValue(stateDef(kind), eo) {
				return false
			}
			if c, err := strconv.ParseUint(str(eo["createdSeq"]), 10, 64); err != nil || c > asOf {
				return false
			}
		}
	}
	return true
}

var idFields = map[string]string{"turn": "turnId", "step": "stepId", "message": "messageId", "toolCall": "toolCallId",
	"terminal": "terminalId", "request": "requestId", "plan": "planId", "compaction": "compactionId",
	"hookRun": "hookId", "injectedContext": "contextId", "sessionMessage": "messageId", "subagent": "sessionId"}

func stateDef(kind string) string { return strings.ToUpper(kind[:1]) + kind[1:] + "State" }

// assemble returns the checkpoint state once every part is in and the union matches stateDigest.
func (a *assembly) assemble() (obj, bool) {
	if a.bad || len(a.got) != a.parts {
		return nil, false
	}
	first := a.got[1]
	if first == nil {
		return nil, false
	}
	state := obj{}
	for k, v := range first {
		if k != "entities" {
			state[k] = v
		}
	}
	ents := obj{}
	for i := 1; i <= a.parts; i++ {
		p := a.got[i]
		if p == nil {
			return nil, false
		}
		pe, _ := p["entities"].(obj)
		for kind, m := range pe {
			km, _ := ents[kind].(obj)
			if km == nil {
				km = obj{}
				ents[kind] = km
			}
			mm, _ := m.(obj)
			for id, e := range mm {
				if _, dup := km[id]; dup {
					return nil, false
				}
				km[id] = e
			}
		}
	}
	state["entities"] = ents
	sum, _, err := jcs.Digest(state)
	if err != nil {
		return nil, false
	}
	if hex.EncodeToString(sum[:]) != a.digest {
		return nil, false
	}
	return state, true
}

// restoringEntry handles an entry of a log with truncatedBefore before a checkpoint is restored:
// checkpoint parts are assembled; other entries are held, within the memory budget, for replay.
func (f *Folder) restoringEntry(e obj, seq uint64, size int64) {
	u := e["update"].(obj)
	if u["sessionUpdate"] != "checkpoint" {
		f.cp.bufBytes += size // under the one budget, which Feed enforces (§20.7)
		f.cp.buffer = append(f.cp.buffer, buffered{e: e, seq: seq, size: size})
		return
	}
	for _, r := range list(e["requires"]) {
		f.require(str(r))
	}
	if f.stopped {
		return
	}
	a, _ := f.part(u, seq)
	if a == nil {
		return
	}
	if f.cp.from > 0 && a.asOf+1 < f.cp.from {
		a.bad = true // it does not reach the beginning this log has (§20.6)
	}
	if a.bad {
		f.unusable(a)
		return
	}
	state, ok := a.assemble()
	if !ok {
		if len(a.got) == a.parts {
			f.unusable(a) // complete, but the digest does not match
		}
		return // more parts to come, or unusable at the end
	}
	if !f.valid(state, a.asOf) {
		f.unusable(a)
		return
	}
	// The first usable checkpoint in log order: earlier ones still incomplete are not usable.
	for _, id := range append([]string{}, f.cp.order...) {
		if other := f.cp.asm[id]; other != nil && other != a {
			f.unusable(other)
		}
	}
	f.restore(a, state)
}

// restore takes a checkpoint state as the state as of its asOfSeq and replays the held entries after it.
func (f *Folder) restore(a *assembly, state obj) {
	f.settleCheckpoint(a) // this is the checkpoint the fold starts from
	f.cp.restoring, f.cp.restored, f.cp.asOf = false, true, a.asOf
	if s, ok := state["session"].(obj); ok {
		f.session = s
		f.boundEntity("session", f.session, Ref{Kind: "session", ID: f.sessionID})
		f.sizeSession()
	}
	var saved []Loss
	for _, l := range list(state["losses"]) {
		var x Loss
		if json.Unmarshal(encode(l), &x) == nil {
			saved = append(saved, x)
		}
	}
	current := f.losses
	f.losses, f.lossesBytes = nil, 0
	for _, l := range append(saved, current...) {
		f.record(l) // within the loss-record bound (§20.7)
	}
	for _, t := range list(state["tombstones"]) {
		if m, ok := t.(obj); ok {
			f.tombstone(Ref{Kind: str(m["kind"]), ID: str(m["id"])})
		}
	}
	if ents, ok := state["entities"].(obj); ok {
		// The restored entities replace the folded ones: what was kept about those goes with them.
		f.lists, f.builders = map[fieldKey]*listSize{}, map[partKey]*strings.Builder{}
		for kind, m := range f.ents {
			for id := range m {
				f.changed[Ref{Kind: kind, ID: id}] = true
			}
		}
		kinds := make([]string, 0, len(ents))
		for kind := range ents {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			mm, _ := ents[kind].(obj)
			ids := make([]string, 0, len(mm))
			for id := range mm {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			km := map[string]obj{}
			f.ents[kind] = km
			for _, id := range ids {
				eo, _ := mm[id].(obj)
				r := Ref{Kind: kind, ID: id}
				f.boundEntity(kind, eo, r) // every bound applies to restored values too (§20.7)
				km[id] = eo
				f.changed[r] = true
				f.sizes[r] = int(canonicalSize(eo))
				f.total += f.sizes[r]
			}
		}
		f.live = map[Ref]bool{}
		for kind, m := range f.ents {
			for id, e := range m {
				f.track(Ref{Kind: kind, ID: id}, e)
			}
		}
		f.keepLive(Ref{})
	}
	if b, ok := state["authoritative"].(bool); ok && !b {
		f.authoritative = false
	}
	var savedReasons []Reason
	for _, r := range list(state["reasons"]) {
		var x Reason
		if json.Unmarshal(encode(r), &x) == nil {
			savedReasons = append(savedReasons, x)
		}
	}
	currentReasons := f.reasons
	f.reasons, f.reasonsBytes = nil, 0
	for _, x := range append(savedReasons, currentReasons...) {
		f.reason(x.Code, x.Ref) // within the bound, deduplicated (§20.7)
	}
	f.cp.pendingChildren = list(state["pendingChildren"])
	for _, r := range list(state["requires"]) {
		f.require(str(r))
	}
	held := f.cp.buffer
	f.cp.buffer = nil
	for _, b := range held {
		f.cp.bufBytes -= b.size // released as it is replayed (§20.7)
		if f.stopped {
			continue
		}
		if b.seq > a.asOf {
			f.entry(b.e, b.seq)
		}
		f.enforce()
	}
	f.cp.bufBytes = 0
}

// checkpointWhileFolding checks a checkpoint met while folding from the start (§20.6): its first part
// comes right after asOfSeq, so the fold's state at that part is its state as of asOfSeq.
func (f *Folder) checkpointWhileFolding(u obj, seq uint64) {
	a, first := f.part(u, seq)
	if a == nil {
		return
	}
	if first {
		if f.cp.prevSeq != a.asOf {
			a.bad = true // the first part must follow asOfSeq directly
		} else {
			a.snapshot = f.view()
			a.bytes += canonicalSize(a.snapshot)
		}
	}
	if a.bad {
		f.unusable(a)
		return
	}
	state, ok := a.assemble()
	if !ok {
		return
	}
	if !Same(normalizeView(a.snapshot), normalizeView(state)) {
		f.loss("seq_conflict")
		f.authoritative = false
	}
	f.settleCheckpoint(a) // checked
}

// endCheckpoints settles checkpoints at the end of the log: one never completed is not usable, and a log
// with truncatedBefore and no restored checkpoint has no authoritative state.
func (f *Folder) endCheckpoints() {
	for _, id := range append([]string{}, f.cp.order...) {
		f.unusable(f.cp.asm[id]) // never completed
	}
	if f.cp.restoring && !f.cp.restored {
		f.authoritative = false
	}
}

// view is the fold's state in the shape of a checkpoint state (§20.6).
func (f *Folder) view() any {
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
	tomb := []any{}
	for _, r := range f.tombOrder {
		tomb = append(tomb, r)
	}
	req := []any{}
	for _, r := range f.requires {
		req = append(req, r)
	}
	v := obj{"session": f.session, "entities": ents, "requires": req, "authoritative": f.authoritative,
		"reasons": f.reasons, "losses": f.losses, "tombstones": tomb, "pendingChildren": f.cp.pendingChildren}
	out, _ := decode(encode(v)) // a copy, in decoded form
	return out
}

// normalizeView fills the fields a checkpoint state may leave out with their empty values.
func normalizeView(v any) any {
	m, ok := v.(obj)
	if !ok {
		return v
	}
	out := obj{}
	for k, x := range m {
		out[k] = x
	}
	for _, k := range []string{"requires", "reasons", "losses", "tombstones", "pendingChildren"} {
		if out[k] == nil {
			out[k] = []any{}
		}
	}
	if _, ok := out["authoritative"]; !ok {
		out["authoritative"] = true
	}
	if out["entities"] == nil {
		out["entities"] = obj{}
	}
	return out
}
