package fold

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/agentwire/validate"
)

func newTestFolder(t *testing.T) *Folder {
	t.Helper()
	f, err := New(json.RawMessage(`{"agentwire":1,"namespace":"t","sessionId":"n:s","history":"exact"}`), validate.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// TestBudgetCountsEverythingRetained checks that values kept outside entities count against the budget
// (§20.7): buffered child activity carried by a checkpoint, required features, checkpoint assembly
// metadata, reasons by their size.
func TestBudgetCountsEverythingRetained(t *testing.T) {
	f := newTestFolder(t)
	base := f.used()
	f.cp.pendingChildren = []any{strings.Repeat("x", 1000)}
	if f.used() < base+1000 {
		t.Errorf("pendingChildren not counted: %d -> %d", base, f.used())
	}
	f.cp.pendingChildren = nil

	base = f.used()
	f.requires = append(f.requires, strings.Repeat("r", 500))
	if f.used() < base+500 {
		t.Errorf("required features not counted: %d -> %d", base, f.used())
	}
	f.requires = nil

	base = f.used()
	f.reason("unknown_update", &Ref{Kind: "message", ID: "n:" + strings.Repeat("m", 190)})
	if f.used() < base+190 {
		t.Errorf("a reason counted below its size: %d -> %d", base, f.used())
	}

	base = f.used()
	id, digest := "n:"+strings.Repeat("c", 190), strings.Repeat("0", 64)
	f.cp.asm = map[string]*assembly{id: {id: id, asOf: 7, parts: 2, digest: digest, got: map[int]obj{}}}
	f.cp.order = []string{id}
	meta := canonicalSize(obj{"checkpointId": id, "asOfSeq": "7", "parts": 2, "stateDigest": digest})
	if got := f.used() - base; got != meta {
		t.Errorf("checkpoint assembly metadata counted as %d bytes, want its canonical size %d", got, meta)
	}
}
