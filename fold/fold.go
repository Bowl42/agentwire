// Package fold is agentwire's reducer: it folds a session's log (spec/neutral.md §3) into state, and
// projects the model history from that state (§16). It folds incrementally, one entry at a time, keeps
// no copy of the log, and holds what it keeps within validate.Limits (§20.7). Field classes and shapes
// come from the embedded schema; the conformance vectors check the rest of the contract.
package fold

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/Bowl42/agentwire/jcs"
	"github.com/Bowl42/agentwire/schema"
	"github.com/Bowl42/agentwire/validate"
)

// Ref names an entity (§2.1). SessionID and PlanID are set only where a reference carries them.
type Ref struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	PlanID    string `json:"planId,omitempty"`
}

// Loss is a loss record (§17).
type Loss struct {
	Kind   string `json:"kind"`
	Refs   []Ref  `json:"refs,omitempty"`
	Detail string `json:"detail,omitempty"`
	Count  *int64 `json:"count,omitempty"`
}

// Reason says why a projection is incomplete (§16.6).
type Reason struct {
	Code string `json:"code"`
	Ref  *Ref   `json:"ref,omitempty"`
}

// Result is the fold of a log.
type Result struct {
	State         json.RawMessage
	Projection    json.RawMessage
	Losses        []Loss
	Authoritative bool
}

type obj = map[string]any

// knownFeatures are the required features this reducer implements (§3.6); draft 2 registers none.
var knownFeatures = map[string]bool{}

// Folder folds one session's log incrementally: New with the header, Feed each entry, then End.
type Folder struct {
	lim       validate.Limits
	codec     string
	sessionID string
	exact     bool

	// unreported is the header's statement of context the agent adds unreported (§16.7); stated tells an
	// empty statement from none.
	unreported []string
	stated     bool

	session     obj
	sessionSize int
	ents        map[string]map[string]obj

	reasonsBytes, lossesBytes, tombBytes int64
	sizes                                map[Ref]int
	total                                int

	// Kept as the fold goes, so a streamed entity costs time linear in its chunks (§20.7): the live
	// entities, each content list's canonical size, and a growing buffer for each streamed text.
	live       map[Ref]bool
	lists      map[fieldKey]*listSize
	builders   map[partKey]*strings.Builder
	tombstones map[Ref]bool
	tombOrder  []Ref
	losses     []Loss
	reasons    []Reason
	requires   []string

	authoritative bool
	stopped       bool

	at      string       // the at of the entry being applied, "" where it has none
	dirty   []Ref        // entities the entry being applied changed, once each
	isDirty map[Ref]bool // their set
	changed map[Ref]bool // entities changed since Changed last drained them, once watched
	watch   bool         // WatchChanges was called

	issues     int      // what feeding recorded against entries: losses, unknown kinds and fields
	issueKinds []string // those of the entry being fed strictly, bounded
	refused    bool     // FeedStrict refused an entry

	lastSeq uint64
	haveSeq bool
	window  map[uint64][32]byte
	ring    []uint64

	cp checkpoints
}

// New starts a fold at a log's header. The header gets the same checks as entries (§20.7); one that fails
// stops the fold before it starts.
func New(header json.RawMessage, lim validate.Limits) (*Folder, error) {
	if err := lim.CheckBounds(); err != nil {
		return nil, err
	}
	if int64(len(header)) > lim.EncodedUpdate {
		return nil, errors.New("header over the encoded-update bound")
	}
	hv, _, kind := read(header, int(lim.JSONDepth), int(lim.ObjectKeys))
	if kind != "" {
		return nil, errors.New("header: " + kind)
	}
	if !schema.ValidValue("Header", hv) {
		return nil, errors.New("invalid header")
	}
	h := hv.(obj)
	f := &Folder{
		lim: lim, session: obj{"sessionId": h["sessionId"]}, ents: map[string]map[string]obj{},
		sizes: map[Ref]int{}, tombstones: map[Ref]bool{}, authoritative: true, window: map[uint64][32]byte{},
		live: map[Ref]bool{}, lists: map[fieldKey]*listSize{}, builders: map[partKey]*strings.Builder{},
		isDirty: map[Ref]bool{}, changed: map[Ref]bool{},
	}
	f.sizeSession()
	f.sessionID = str(h["sessionId"])
	f.codec = str(h["codec"])
	f.exact = h["history"] == "exact"
	if tb, ok := h["truncatedBefore"].(string); ok {
		n, _ := strconv.ParseUint(tb, 10, 64)
		f.cp.restoring, f.cp.from = true, n
	}
	for _, r := range list(h["requires"]) {
		f.require(str(r))
	}
	if u, ok := h["unreported"].([]any); ok {
		if int64(len(u)) > lim.ListEntries {
			return nil, errors.New("header: unreported over the list-entry bound")
		}
		f.stated = true
		for _, x := range u {
			f.unreported = append(f.unreported, str(x))
		}
	}
	clear(f.changed) // the session as the header gives it is no change
	return f, nil
}

// Fold folds a whole log: its header, then its entries in the order written, under the given limits.
func Fold(log []json.RawMessage, lim validate.Limits) (Result, error) {
	if len(log) == 0 {
		return Result{}, errors.New("empty log")
	}
	f, err := New(log[0], lim)
	if err != nil {
		return Result{}, err
	}
	for _, raw := range log[1:] {
		f.Feed(raw)
	}
	return f.End(), nil
}

func (f *Folder) require(name string) {
	for _, r := range f.requires {
		if r == name {
			return
		}
	}
	f.requires = append(f.requires, name)
	if !knownFeatures[name] {
		f.stopped = true
		f.authoritative = false
		f.issue("required_feature")
		f.reason("required_feature", nil)
	}
}

// reason records a projection reason once (§16.6, §20.7).
func (f *Folder) reason(code string, r *Ref) {
	if addReason(&f.reasons, code, r, f.lim.LossRecords) {
		f.reasonsBytes += canonicalSize(f.reasons[len(f.reasons)-1])
	}
}

// addReason adds a reason to a list once, within the bound: past it, a reason is kept without its ref,
// once per code. It reports whether it added one.
func addReason(rs *[]Reason, code string, r *Ref, bound int64) bool {
	if int64(len(*rs)) >= bound {
		r = nil
	}
	for _, x := range *rs {
		if x.Code == code && sameRef(x.Ref, r) {
			return false
		}
	}
	*rs = append(*rs, Reason{Code: code, Ref: r})
	return true
}

func sameRef(a, b *Ref) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// loss records a loss, within the loss-record bound: past it, the last record is one of kind
// summarized that counts the records it stands for (§20.5).
func (f *Folder) loss(kind string, refs ...Ref) {
	f.issue(kind)
	f.record(Loss{Kind: kind, Refs: refs})
}

// issue notes something recorded against the entry being fed, for FeedStrict.
func (f *Folder) issue(kind string) {
	f.issues++
	if len(f.issueKinds) < maxIssueKinds {
		f.issueKinds = append(f.issueKinds, kind)
	}
}

const maxIssueKinds = 16

// StrictError is FeedStrict's refusal: what applying the entry recorded against it, the first few.
type StrictError struct{ Issues []string }

func (e *StrictError) Error() string {
	return "fold: entry not applied whole: " + strings.Join(e.Issues, ", ")
}

// ErrRefused is FeedStrict's answer after it refused an entry: the state may hold that entry in part.
var ErrRefused = errors.New("fold: an earlier entry was refused; fold the log again without it")

// FeedStrict folds one entry as Feed does, but only an entry a reader applies whole (spec/neutral.md
// §3.8): valid against its kind's closed definition, within the bounds, and recording no loss against
// the state so far. It returns a *StrictError naming what applying it recorded otherwise. An entry
// refused may have been applied in part, so from then on FeedStrict refuses every entry with
// ErrRefused: a writer checking its entries folds its log again without the refused one. An exact
// duplicate of an applied entry is accepted and changes nothing.
func (f *Folder) FeedStrict(raw []byte) error {
	if f.refused {
		return ErrRefused
	}
	if f.stopped {
		f.refused = true
		return &StrictError{Issues: []string{"stopped"}}
	}
	before := f.issues
	f.issueKinds = f.issueKinds[:0]
	f.Feed(raw)
	if f.issues == before && !f.stopped {
		return nil
	}
	f.refused = true
	issues := append([]string(nil), f.issueKinds...)
	if f.stopped && len(issues) == 0 {
		issues = []string{"stopped"}
	}
	return &StrictError{Issues: issues}
}

func (f *Folder) record(l Loss) {
	if len(f.losses) < int(f.lim.LossRecords) {
		f.losses = append(f.losses, l)
		f.lossesBytes += canonicalSize(l)
		return
	}
	n := int64(1)
	if l.Kind == "summarized" && l.Count != nil {
		n = *l.Count
	}
	last := &f.losses[len(f.losses)-1]
	f.lossesBytes -= canonicalSize(*last)
	if last.Kind != "summarized" {
		c := int64(1)
		*last = Loss{Kind: "summarized", Count: &c}
	}
	*last.Count += n
	f.lossesBytes += canonicalSize(*last)
}

// used is what the fold retains, in the budget's measure (§20.7): the canonical size (RFC 8785) of
// entities, the session, reasons, loss records, tombstones, required features, carried child activity,
// checkpoint assemblies (parts, snapshots and metadata) and held entries, plus 64 bytes per window digest.
func (f *Folder) used() int64 {
	n := int64(f.total+f.sessionSize) + 64*int64(len(f.ring))
	n += f.reasonsBytes + f.lossesBytes + f.tombBytes
	if len(f.requires) > 0 {
		n += canonicalSize(f.requires)
	}
	if len(f.cp.pendingChildren) > 0 {
		n += canonicalSize(f.cp.pendingChildren)
	}
	for _, a := range f.cp.asm {
		n += a.bytes + canonicalSize(obj{"checkpointId": a.id, "asOfSeq": strconv.FormatUint(a.asOf, 10),
			"parts": a.parts, "stateDigest": a.digest})
	}
	return n + f.cp.bufBytes
}

// enforce keeps the budget: it evicts the oldest live entities and, with none left, stops (§20.7).
func (f *Folder) enforce() {
	for !f.stopped && f.used() > f.lim.MemoryBudget {
		if !f.evictOldest(Ref{}) {
			f.loss("resource_exhausted")
			f.authoritative = false
			f.stopped = true
		}
	}
}

func (f *Folder) sizeSession() {
	f.sessionSize = int(canonicalSize(f.session))
	f.changedRef(f.sessionRef())
}

// Feed folds one entry, given as its encoded line.
func (f *Folder) Feed(raw []byte) {
	if f.stopped {
		return
	}
	defer f.enforce()
	if int64(len(raw)) > f.lim.EncodedUpdate {
		f.lost("resource_exhausted")
		return
	}
	v, canonical, kind := read(raw, int(f.lim.JSONDepth), int(f.lim.ObjectKeys))
	if kind != "" {
		f.lost(kind)
		return
	}
	e, ok := v.(obj)
	if !ok || !f.envelope(e) {
		f.lost("invalid")
		return
	}
	seq, _ := strconv.ParseUint(str(e["seq"]), 10, 64)
	// The digest is of the canonical form (§3.4): the text itself when the read found it canonical.
	digest, size := sha256.Sum256(raw), int64(len(raw))
	if !canonical {
		var err error
		if digest, size, err = jcs.Digest(e); err != nil {
			f.lost("invalid")
			return
		}
	}
	if f.haveSeq && seq <= f.lastSeq {
		if d, ok := f.window[seq]; ok && d == digest {
			return // a duplicate (§3.4)
		}
		f.loss("seq_conflict")
		f.authoritative = false
		return
	}
	f.remember(seq, digest)
	f.cp.prevSeq = f.lastSeq
	f.lastSeq, f.haveSeq = seq, true
	if f.cp.restoring {
		f.restoringEntry(e, seq, size) // held in canonical form: formatting does not count (§20.7)
		return
	}
	f.entry(e, seq)
}

// lost records an entry the reader could not use: a loss, and a gap in the history (§16.1).
func (f *Folder) lost(kind string) {
	f.loss(kind)
	f.reason("data_lost", nil)
}

// remember keeps an applied entry's digest in the bounded duplicate window (§3.4, §20.7).
func (f *Folder) remember(seq uint64, d [32]byte) {
	f.window[seq] = d
	f.ring = append(f.ring, seq)
	if int64(len(f.ring)) > f.lim.DuplicateWindow {
		delete(f.window, f.ring[0])
		f.ring = f.ring[1:]
	}
}

// entryField is a field of an entry beside its update, with its compiled definition.
type entryField struct {
	name string
	def  *schema.Validator
}

// entryFields are compiled once, so checking an entry builds no definition paths.
var entryFields = sync.OnceValue(func() []entryField {
	var out []entryField
	for _, k := range []string{"at", "turnId", "requires", "affectsHistory"} {
		out = append(out, entryField{k, schema.MustOpenDef("Entry/properties/" + k)})
	}
	return out
})

// envelope checks an entry's own fields (§3.1).
func (f *Folder) envelope(e obj) bool {
	if validate.Seq(str(e["seq"])) != nil {
		return false
	}
	if _, ok := e["update"].(obj); !ok {
		return false
	}
	for _, f := range entryFields() {
		if v, ok := e[f.name]; ok && !f.def.Valid(v) {
			return false
		}
	}
	if t, ok := e["turnId"].(string); ok && validate.Id(t) != nil {
		return false
	}
	return true
}

// entry applies one entry that passed the checks.
func (f *Folder) entry(e obj, seq uint64) {
	for _, r := range list(e["requires"]) {
		f.require(str(r))
	}
	if f.stopped {
		return
	}
	u := e["update"].(obj)
	if u["sessionUpdate"] == "checkpoint" {
		f.checkpointWhileFolding(u, seq)
		return
	}
	f.at = str(e["at"])
	f.apply(u, strconv.FormatUint(seq, 10), e["affectsHistory"])
	f.stamp(strconv.FormatUint(seq, 10))
	f.at = ""
}

// stamp gives the entities the entry changed its time (§3.2): createdAt to one it created, updatedAt to
// each, from its at. An entry without at leaves both as they were.
func (f *Folder) stamp(seq string) {
	dirty := f.dirty
	f.dirty = f.dirty[:0]
	clear(f.isDirty)
	if f.at == "" {
		return
	}
	for _, r := range dirty {
		e := f.ents[r.Kind][r.ID]
		if e == nil {
			continue
		}
		delta := setTime(e, "updatedAt", f.at)
		if e["createdSeq"] == seq {
			delta += setTime(e, "createdAt", f.at)
		}
		f.sizes[r] += delta
		f.total += delta
	}
	f.enforce()
}

// setTime sets a time member of an entity and returns how much its canonical form grew.
func setTime(e obj, field, at string) int {
	old, had := e[field]
	e[field] = at
	if had {
		return int(canonicalSize(at) - canonicalSize(old))
	}
	return 1 + int(escLen(field)) + 3 + int(escLen(at)) + 2 // ,"field":"at"
}

// note records an entity the entry being applied changed.
func (f *Folder) note(r Ref) {
	f.changedRef(r)
	if !f.isDirty[r] {
		f.isDirty[r] = true
		f.dirty = append(f.dirty, r)
	}
}

// End finishes the fold and returns its result.
func (f *Folder) End() Result {
	f.endCheckpoints()
	return Result{State: f.state(), Projection: f.project(), Losses: f.losses, Authoritative: f.authoritative}
}

// read reads an encoded entry or header in one pass (jcs.Read): nesting and members per object within
// their bounds, else "resource_exhausted", and exactly one I-JSON value, else "unreadable" (§20.7).
func read(raw []byte, maxDepth, maxKeys int) (v any, canonical bool, kind string) {
	v, canonical, err := jcs.Read(raw, maxDepth, maxKeys)
	switch {
	case errors.Is(err, jcs.ErrBounds):
		return nil, false, "resource_exhausted"
	case err != nil:
		return nil, false, "unreadable"
	}
	return v, canonical, ""
}

func decode(raw []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return v, nil
}

func encode(v any) json.RawMessage {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimRight(b.Bytes(), "\n")
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}
