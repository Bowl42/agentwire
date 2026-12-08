package fold

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

const apiHeader = `{"agentwire":1,"namespace":"test","sessionId":"n:s","history":"exact","requires":[]}`

// apiLog is a small session: a turn, its prompt, a step with a tool call and its result, an answer, and a
// session update; n copies of the turn, each its own entities.
func apiLog(n int) []json.RawMessage {
	log := []json.RawMessage{json.RawMessage(apiHeader)}
	seq := 0
	add := func(u string) {
		seq++
		log = append(log, json.RawMessage(fmt.Sprintf(`{"seq":"%d","at":"2026-12-08T10:00:%02dZ","update":%s}`, seq, seq%60, u)))
	}
	add(`{"sessionUpdate":"session_info_update","title":"a session"}`)
	for i := 0; i < n; i++ {
		t, u, s, c, m := fmt.Sprintf("n:t%d", i), fmt.Sprintf("n:u%d", i), fmt.Sprintf("n:s%d", i), fmt.Sprintf("n:c%d", i), fmt.Sprintf("n:m%d", i)
		add(`{"sessionUpdate":"turn_update","turnId":"` + t + `","status":"running","promptMessageId":"` + u + `"}`)
		add(`{"sessionUpdate":"user_message","messageId":"` + u + `","content":[{"kind":"part","part":{"type":"text","text":"read a"}}],"delivery":"prompt","deliveryState":"delivered"}`)
		add(`{"sessionUpdate":"step_update","stepId":"` + s + `","turnId":"` + t + `","status":"running"}`)
		add(`{"sessionUpdate":"tool_call_update","toolCallId":"` + c + `","name":"read","kind":"read","status":"pending","stepId":"` + s + `","input":{"path":"a.txt"}}`)
		add(`{"sessionUpdate":"step_update","stepId":"` + s + `","turnId":"` + t + `","status":"completed","output":[{"ref":{"kind":"toolCall","id":"` + c + `"}}]}`)
		add(`{"sessionUpdate":"tool_call_update","toolCallId":"` + c + `","status":"completed","resultDelivery":"delivered","result":{"call_id":"c","content":[{"type":"text","text":"` + strings.Repeat("x", 100) + `"}]}}`)
		add(`{"sessionUpdate":"agent_message","messageId":"` + m + `","status":"final","content":[{"kind":"part","part":{"type":"text","text":"done"}}]}`)
		add(`{"sessionUpdate":"turn_update","turnId":"` + t + `","status":"completed","stopReason":"end_turn"}`)
	}
	return log
}

func folder(t *testing.T, log []json.RawMessage, lim validate.Limits) *Folder {
	t.Helper()
	f, err := New(log[0], lim)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range log[1:] {
		f.Feed(e)
	}
	return f
}

func entries(start uint64, updates []json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	for i, u := range updates {
		out = append(out, json.RawMessage(fmt.Sprintf(`{"seq":"%d","update":%s}`, start+uint64(i), u)))
	}
	return out
}

// TestCheckpointWriter: a checkpoint the Folder writes, in parts within the encoded-update bound, is
// checked without conflict by a reader folding from the start, and restores to the same result as that
// fold (§20.6).
func TestCheckpointWriter(t *testing.T) {
	lim := validate.Defaults()
	lim.EncodedUpdate = 2048 // several parts
	log := apiLog(12)
	f := folder(t, log, lim)
	parts, err := f.Checkpoint("n:cp1")
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 3 {
		t.Fatalf("%d parts, want several", len(parts))
	}
	asOf := uint64(len(log) - 1)
	cps := entries(asOf+1, parts)
	for i, e := range cps {
		if int64(len(e)) > lim.EncodedUpdate {
			t.Fatalf("part %d: %d bytes, over the bound", i+1, len(e))
		}
	}
	more := entries(asOf+uint64(len(cps))+1, []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"agent_message","messageId":"n:later","status":"final","content":[]}`)})
	full := append(append(append([]json.RawMessage{}, log...), cps...), more...)
	whole, err := Fold(full, lim)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range whole.Losses {
		t.Errorf("folding from the start: loss %s", l.Kind)
	}
	header := strings.Replace(apiHeader, `"requires":[]`, fmt.Sprintf(`"requires":[],"truncatedBefore":"%d"`, asOf+1), 1)
	from := append(append([]json.RawMessage{json.RawMessage(header)}, cps...), more...)
	restored, err := Fold(from, lim)
	if err != nil {
		t.Fatal(err)
	}
	if string(restored.State) != string(whole.State) || string(restored.Projection) != string(whole.Projection) ||
		!reflect.DeepEqual(restored.Losses, whole.Losses) || restored.Authoritative != whole.Authoritative {
		t.Fatalf("restored from the checkpoint:\n%s\n%s\nfrom the start:\n%s\n%s", restored.State, restored.Projection, whole.State, whole.Projection)
	}
	again, _ := f.Checkpoint("n:cp1")
	if !reflect.DeepEqual(again, parts) {
		t.Fatal("two checkpoints of one state differ")
	}
}

// TestCheckpointRefused: an entity no part can hold refuses the checkpoint, naming it (§20.6).
func TestCheckpointRefused(t *testing.T) {
	lim := validate.Defaults()
	lim.EncodedUpdate = 700 // the entry fits; the entity in a part, with its frame and margin, does not
	log := []json.RawMessage{json.RawMessage(apiHeader),
		json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"agent_message","messageId":"n:big","content":[{"kind":"part","part":{"type":"text","text":"` + strings.Repeat("y", 520) + `"}}]}}`)}
	f := folder(t, log, lim)
	_, err := f.Checkpoint("n:cp1")
	var refused *CheckpointRefused
	if !errorsAs(err, &refused) || refused.Ref != (Ref{Kind: "message", ID: "n:big"}) {
		t.Fatalf("%v, want a refusal naming the message", err)
	}
	if _, err := folder(t, log[:1], validate.Defaults()).Checkpoint("n:cp1"); err == nil {
		t.Fatal("a checkpoint of nothing folded")
	}
	if _, err := folder(t, log, validate.Defaults()).Checkpoint("not an id"); err == nil {
		t.Fatal("a checkpoint with an invalid id")
	}
}

// TestChangedAndEntity: Changed names each entity an entry changed, evictions and the session included,
// once, sorted, and is empty once drained; Entity gives an entity's state.
func TestChangedAndEntity(t *testing.T) {
	lim := validate.Defaults()
	lim.LiveEntities = 4
	log := apiLog(3)
	f, err := New(log[0], lim)
	if err != nil {
		t.Fatal(err)
	}
	f.WatchChanges()
	f.Feed(log[1])
	if got := f.Changed(); !reflect.DeepEqual(got, []Ref{{Kind: "session", ID: "n:s"}}) {
		t.Fatalf("after a session update: %v", got)
	}
	if got := f.Changed(); len(got) != 0 {
		t.Fatalf("drained twice: %v", got)
	}
	for _, e := range log[2:] {
		f.Feed(e)
	}
	got := f.Changed()
	if !sort.SliceIsSorted(got, func(i, j int) bool { return got[i].Kind+got[i].ID < got[j].Kind+got[j].ID }) {
		t.Fatalf("not sorted: %v", got)
	}
	seen := map[Ref]bool{}
	for _, r := range got {
		if seen[r] {
			t.Fatalf("%v twice", r)
		}
		seen[r] = true
	}
	for _, r := range []Ref{{Kind: "turn", ID: "n:t0"}, {Kind: "toolCall", ID: "n:c2"}, {Kind: "message", ID: "n:m2"}} {
		if !seen[r] {
			t.Errorf("%v changed and not named: %v", r, got)
		}
	}
	e, ok := f.Entity(Ref{Kind: "message", ID: "n:m2"})
	if !ok || !strings.Contains(string(e), `"done"`) {
		t.Errorf("Entity: %s, %v", e, ok)
	}
	s, ok := f.Entity(Ref{Kind: "session", ID: "n:s"})
	if !ok || !strings.Contains(string(s), `"a session"`) {
		t.Errorf("the session: %s, %v", s, ok)
	}
}

// TestProjectionIsNotTerminal: Projection gives what End would, and leaves the Folder as it was.
func TestProjectionIsNotTerminal(t *testing.T) {
	log := apiLog(2)
	f := folder(t, log[:10], validate.Defaults())
	p1, l1 := f.Projection()
	p2, l2 := f.Projection()
	if string(p1) != string(p2) || !reflect.DeepEqual(l1, l2) {
		t.Fatal("two projections differ")
	}
	c := f.Clone()
	c.endCheckpoints()
	if want := c.End(); string(want.Projection) != string(p1) || !reflect.DeepEqual(want.Losses, l1) {
		t.Fatalf("Projection gave %v, End would give %v", l1, want.Losses)
	}
	for _, e := range log[10:] {
		f.Feed(e)
	}
	end := f.End()
	whole, _ := Fold(log, validate.Defaults())
	if string(end.Projection) != string(whole.Projection) || string(end.State) != string(whole.State) {
		t.Fatal("projecting changed the fold")
	}
}

// TestCloneIsIndependent: a clone folds on as the original would, and neither sees the other's entries.
func TestCloneIsIndependent(t *testing.T) {
	log := apiLog(4)
	cut := 20
	f := folder(t, log[:cut], validate.Defaults())
	c := f.Clone()
	for _, e := range log[cut:] {
		c.Feed(e)
	}
	other := entries(uint64(cut), []json.RawMessage{
		json.RawMessage(`{"sessionUpdate":"agent_message","messageId":"n:elsewhere","status":"final","content":[]}`)})
	for _, e := range other {
		f.Feed(e)
	}
	got := c.End()
	want, _ := Fold(log, validate.Defaults())
	if string(got.State) != string(want.State) || string(got.Projection) != string(want.Projection) {
		t.Fatal("the clone folded otherwise than the log")
	}
	orig := f.End()
	wantOrig, _ := Fold(append(append([]json.RawMessage{}, log[:cut]...), other...), validate.Defaults())
	if string(orig.State) != string(wantOrig.State) {
		t.Fatal("the original saw the clone's entries")
	}
}

// TestCloneCoversEveryField fails when a field is added to Folder: Clone must be taught to copy it.
func TestCloneCoversEveryField(t *testing.T) {
	var names []string
	ty := reflect.TypeOf(Folder{})
	for i := 0; i < ty.NumField(); i++ {
		names = append(names, ty.Field(i).Name)
	}
	if got := strings.Join(names, " "); got != clonedFields {
		t.Fatalf("Folder's fields are\n%s\nClone copies\n%s", got, clonedFields)
	}
	for _, x := range []struct {
		v    any
		want string
	}{{checkpoints{}, clonedCheckpointFields}, {assembly{}, clonedAssemblyFields}, {buffered{}, clonedBufferedFields}} {
		ty := reflect.TypeOf(x.v)
		var fs []string
		for i := 0; i < ty.NumField(); i++ {
			fs = append(fs, ty.Field(i).Name)
		}
		if got := strings.Join(fs, " "); got != x.want {
			t.Errorf("%s's fields are\n%s\nClone copies\n%s", ty.Name(), got, x.want)
		}
	}
}

func errorsAs(err error, target **CheckpointRefused) bool {
	r, ok := err.(*CheckpointRefused)
	if ok {
		*target = r
	}
	return ok
}

// TestChangedNamesEvictions: an entity evicted under the live bound is named by Changed, and Entity no
// longer gives it, so a writer mirroring state removes it.
func TestChangedNamesEvictions(t *testing.T) {
	lim := validate.Defaults()
	lim.LiveEntities = 3
	var updates []json.RawMessage
	for i := 0; i < 6; i++ {
		updates = append(updates, json.RawMessage(fmt.Sprintf(`{"sessionUpdate":"tool_call_update","toolCallId":"n:p%d","status":"pending"}`, i)))
	}
	f, err := New(json.RawMessage(apiHeader), lim)
	if err != nil {
		t.Fatal(err)
	}
	f.WatchChanges()
	for _, e := range entries(1, updates) {
		f.Feed(e)
	}
	changed := map[Ref]bool{}
	for _, r := range f.Changed() {
		changed[r] = true
	}
	if len(f.tombOrder) == 0 {
		t.Fatal("nothing evicted")
	}
	for _, r := range f.tombOrder {
		if !changed[r] {
			t.Errorf("evicted %v not named", r)
		}
		if _, ok := f.Entity(r); ok {
			t.Errorf("evicted %v still given", r)
		}
	}
}

// TestChangesAreOptIn: a Folder records changes only once WatchChanges is called, so a fold that never
// asks keeps no such set.
func TestChangesAreOptIn(t *testing.T) {
	f := folder(t, apiLog(3), validate.Defaults())
	if len(f.changed) != 0 {
		t.Fatalf("%d changes recorded without watching", len(f.changed))
	}
	f.WatchChanges()
	f.Feed(entries(uint64(len(apiLog(3))), []json.RawMessage{json.RawMessage(`{"sessionUpdate":"agent_message","messageId":"n:x","content":[]}`)})[0])
	if got := f.Changed(); len(got) != 1 || got[0] != (Ref{Kind: "message", ID: "n:x"}) {
		t.Fatalf("watching: %v", got)
	}
}

// TestReaderSetFieldsAreNotUpdates: createdSeq, createdAt and updatedAt are the reader's; an update that
// carries one is invalid there, and the times stay the entries' (§3.2), sizes exact.
func TestReaderSetFieldsAreNotUpdates(t *testing.T) {
	log := []json.RawMessage{json.RawMessage(apiHeader),
		json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"agent_message","messageId":"n:m","content":[],"createdAt":5,"updatedAt":"2000-01-01T00:00:00Z"}}`),
		json.RawMessage(`{"seq":"2","at":"2026-12-08T10:00:00Z","update":{"sessionUpdate":"agent_message","messageId":"n:m","status":"final"}}`)}
	f := folder(t, log, validate.Defaults())
	if err := checkSizes(f); err != nil {
		t.Fatal(err)
	}
	e := f.ents["message"]["n:m"]
	if _, ok := e["createdAt"]; ok {
		t.Errorf("createdAt from an update: %v", e)
	}
	if e["updatedAt"] != "2026-12-08T10:00:00Z" {
		t.Errorf("updatedAt %v", e["updatedAt"])
	}
	if len(f.losses) != 2 || f.losses[0].Kind != "invalid" || f.losses[1].Kind != "invalid" {
		t.Errorf("losses %v, want one invalid for each reader-set field", f.losses)
	}
}

// TestLateChunkLeavesUpdatedAt: a chunk refused as late changes nothing, its time included.
func TestLateChunkLeavesUpdatedAt(t *testing.T) {
	log := []json.RawMessage{json.RawMessage(apiHeader),
		json.RawMessage(`{"seq":"1","at":"2026-12-08T10:00:00Z","update":{"sessionUpdate":"agent_message","messageId":"n:m","status":"final","content":[]}}`),
		json.RawMessage(`{"seq":"2","at":"2026-12-08T10:09:00Z","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m","delta":{"text":"late"}}}`)}
	f := folder(t, log, validate.Defaults())
	if got := f.ents["message"]["n:m"]["updatedAt"]; got != "2026-12-08T10:00:00Z" {
		t.Fatalf("updatedAt %v after a late chunk", got)
	}
}

// TestCheckpointHeadInItsOwnPart: records too many to share part 1 with a large entity go in a part of
// their own, and the entity in the next; records no part can hold refuse the checkpoint as such.
func TestCheckpointHeadInItsOwnPart(t *testing.T) {
	lim := validate.Defaults()
	lim.EncodedUpdate = 1200
	log := []json.RawMessage{json.RawMessage(apiHeader),
		json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"agent_message","messageId":"n:big","status":"final","content":[{"kind":"part","part":{"type":"text","text":"` + strings.Repeat("y", 600) + `"}}]}}`),
		json.RawMessage(`{"seq":"2","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:big","delta":{"text":"a"}}}`),
		json.RawMessage(`{"seq":"3","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:big","delta":{"text":"b"}}}`)}
	f := folder(t, log, lim)
	parts, err := f.Checkpoint("n:cp1")
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	whole, _ := Fold(append(append([]json.RawMessage{}, log...), entries(4, parts)...), lim)
	for _, l := range whole.Losses {
		if l.Kind == "seq_conflict" || l.Kind == "unreadable" {
			t.Fatalf("the checkpoint does not check: %v", whole.Losses)
		}
	}
}

// TestAppliedChangeOfNoSizeIsAChange: a tool-content chunk past the item bound changes only the count in
// its cut record, which may keep its length; it is still applied, so the time moves and Changed names it.
func TestAppliedChangeOfNoSizeIsAChange(t *testing.T) {
	lim := validate.Defaults()
	lim.ToolContentItems = 2
	f, err := New(json.RawMessage(apiHeader), lim)
	if err != nil {
		t.Fatal(err)
	}
	f.WatchChanges()
	f.Feed(json.RawMessage(`{"seq":"1","update":{"sessionUpdate":"tool_call_update","toolCallId":"n:c","status":"in_progress"}}`))
	for i := 2; i <= 7; i++ {
		f.Changed()
		f.Feed(json.RawMessage(fmt.Sprintf(`{"seq":"%d","at":"2026-12-08T10:00:0%dZ","update":{"sessionUpdate":"tool_call_content_chunk","toolCallId":"n:c","content":{"type":"content","content":{"kind":"part","part":{"type":"text","text":"x"}}}}}`, i, i)))
		if got := f.ents["toolCall"]["n:c"]["updatedAt"]; got != fmt.Sprintf("2026-12-08T10:00:0%dZ", i) {
			t.Fatalf("chunk %d: updatedAt %v", i, got)
		}
		if got := f.Changed(); len(got) != 1 {
			t.Fatalf("chunk %d: changed %v", i, got)
		}
	}
	if err := checkSizes(f); err != nil {
		t.Fatal(err)
	}
}

// TestInvalidChunkLeavesUpdatedAt: a delta with nothing to continue is rejected and changes nothing.
func TestInvalidChunkLeavesUpdatedAt(t *testing.T) {
	log := []json.RawMessage{json.RawMessage(apiHeader),
		json.RawMessage(`{"seq":"1","at":"2026-12-08T10:00:00Z","update":{"sessionUpdate":"agent_message","messageId":"n:m","content":[]}}`),
		json.RawMessage(`{"seq":"2","at":"2026-12-08T10:05:00Z","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m","delta":{"text":"x"}}}`)}
	f := folder(t, log, validate.Defaults())
	if got := f.ents["message"]["n:m"]["updatedAt"]; got != "2026-12-08T10:00:00Z" {
		t.Fatalf("updatedAt %v after a rejected chunk", got)
	}
}

// TestRefusedDeltaLeavesUpdatedAt: a delta its part cannot take (an encrypted delta to text) is rejected
// and changes nothing.
func TestRefusedDeltaLeavesUpdatedAt(t *testing.T) {
	log := []json.RawMessage{json.RawMessage(apiHeader),
		json.RawMessage(`{"seq":"1","at":"2026-12-08T10:00:00Z","update":{"sessionUpdate":"agent_message","messageId":"n:m","content":[{"kind":"part","part":{"type":"text","text":"a"}}]}}`),
		json.RawMessage(`{"seq":"2","at":"2026-12-08T10:05:00Z","update":{"sessionUpdate":"agent_message_chunk","messageId":"n:m","delta":{"encrypted":"zz"}}}`)}
	f := folder(t, log, validate.Defaults())
	if got := f.ents["message"]["n:m"]["updatedAt"]; got != "2026-12-08T10:00:00Z" {
		t.Fatalf("updatedAt %v after a refused delta", got)
	}
	if len(f.losses) != 1 || f.losses[0].Kind != "invalid" {
		t.Fatalf("losses %v", f.losses)
	}
}

// TestTerminalsClosedByStatusAreNotLive: a terminal that ended by its status holds no live slot, as one
// that exited does not, so it is never evicted for one (§20.5).
func TestTerminalsClosedByStatusAreNotLive(t *testing.T) {
	lim := validate.Defaults()
	lim.LiveEntities = 2
	var updates []json.RawMessage
	for i, st := range []string{"cancelled", "interrupted", "cancelled", "exited"} {
		updates = append(updates, json.RawMessage(fmt.Sprintf(`{"sessionUpdate":"terminal_update","terminalId":"n:x%d","status":%q}`, i, st)))
	}
	f := folder(t, append([]json.RawMessage{json.RawMessage(apiHeader)}, entries(1, updates)...), lim)
	if len(f.tombOrder) != 0 || len(f.losses) != 0 {
		t.Fatalf("evicted %v, losses %v", f.tombOrder, f.losses)
	}
}
