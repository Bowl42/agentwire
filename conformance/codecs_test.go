package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"
)

type acpVector struct {
	Description string            `json:"description"`
	In          []json.RawMessage `json:"in"`
	Out         []json.RawMessage `json:"out"`
	ExpectLog   json.RawMessage   `json:"expectLog"`
}

type rolloutVector struct {
	Description string            `json:"description"`
	Rollout     []json.RawMessage `json:"rollout"`
	Splits      [][]int           `json:"splits"`
	IdleFlushes []int             `json:"idleFlushes"`
	Expect      string            `json:"expect"`
}

func loadCodec[T any](t *testing.T, codec string) map[string]T {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("codecs", codec, "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no %s vectors: %v", codec, err)
	}
	sort.Strings(paths)
	out := map[string]T{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var v T
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		out[filepath.Base(p)] = v
	}
	return out
}

// TestACPRoundTrip runs ACP in then ACP out over each vector: the messages must come back equal (JSON
// values, numbers exact), and the log must show what expectLog states. It fails until an ACP codec is
// registered.
func TestACPRoundTrip(t *testing.T) {
	for name, v := range loadCodec[acpVector](t, "acp") {
		t.Run(name, func(t *testing.T) {
			if acpCodec == nil {
				t.Fatal("no ACP codec registered (conformance.RegisterACP); the vectors come before the codec")
			}
			log, err := acpCodec.Decode(v.In)
			if err != nil {
				t.Fatal(err)
			}
			checkDecodedLog(t, log)
			if v.ExpectLog != nil {
				checkLog(t, log, v.ExpectLog)
			}
			out, err := acpCodec.Encode(log)
			if err != nil {
				t.Fatal(err)
			}
			want := v.Out
			if want == nil {
				want = v.In
			}
			if len(out) != len(want) {
				t.Fatalf("got %d messages, want %d", len(out), len(want))
			}
			for i := range want {
				if !Equal(out[i], want[i]) {
					t.Errorf("message %d:\n got %s\nwant %s", i, out[i], want[i])
				}
			}
		})
	}
}

// TestRolloutSplits decodes each rollout whole and split at every listed set of line indexes; every
// split must give the same log. It fails until a rollout codec is registered.
func TestRolloutSplits(t *testing.T) {
	for name, v := range loadCodec[rolloutVector](t, "codex") {
		t.Run(name, func(t *testing.T) {
			if rolloutCodec == nil {
				t.Fatal("no rollout codec registered (conformance.RegisterRollout); the vectors come before the codec")
			}
			whole, err := rolloutCodec.DecodeRollout(v.Rollout, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range v.Splits {
				got, err := rolloutCodec.DecodeRollout(v.Rollout, s, v.IdleFlushes)
				if err != nil {
					t.Fatal(err)
				}
				if !Equal(mustMarshal(t, got), mustMarshal(t, whole)) {
					t.Errorf("split at %v differs from the whole read", s)
				}
			}
		})
	}
}

// checkLog folds the decoded log and checks each kind's entities against expectLog: every entity of the
// kind has an id with idPrefix, native.id equal to nativeId, native.idAbsent as nativeIdAbsent, and
// contentEntries content entries, as far as the expectation states them.
func checkLog(t *testing.T, log []json.RawMessage, expect json.RawMessage) {
	t.Helper()
	if registered == nil {
		t.Fatal("expectLog needs a registered reducer")
	}
	res, err := registered.Fold(log, nil)
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Entities map[string]struct {
			IDPrefix       string `json:"idPrefix"`
			NativeID       string `json:"nativeId"`
			NativeIDAbsent bool   `json:"nativeIdAbsent"`
			ContentEntries int    `json:"contentEntries"`
		} `json:"entities"`
	}
	var got struct {
		Entities map[string]map[string]struct {
			Native struct {
				ID       any  `json:"id"`
				IDAbsent bool `json:"idAbsent"`
			} `json:"native"`
			Content []json.RawMessage `json:"content"`
		} `json:"entities"`
	}
	if err := json.Unmarshal(expect, &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(res.State, &got); err != nil {
		t.Fatal(err)
	}
	for kind, w := range want.Entities {
		ents := got.Entities[kind]
		if len(ents) == 0 {
			t.Errorf("no %s entities in the log", kind)
		}
		for id, e := range ents {
			if w.IDPrefix != "" && (len(id) < len(w.IDPrefix) || id[:len(w.IDPrefix)] != w.IDPrefix) {
				t.Errorf("%s %s: id without prefix %s", kind, id, w.IDPrefix)
			}
			if w.NativeID != "" && e.Native.ID != w.NativeID {
				t.Errorf("%s %s: native.id = %v, want %s", kind, id, e.Native.ID, w.NativeID)
			}
			if w.NativeIDAbsent && !e.Native.IDAbsent {
				t.Errorf("%s %s: native.idAbsent not set", kind, id)
			}
			if w.ContentEntries != 0 && len(e.Content) != w.ContentEntries {
				t.Errorf("%s %s: %d content entries, want %d", kind, id, len(e.Content), w.ContentEntries)
			}
		}
	}
}

// checkDecodedLog requires a codec's log to be what a conforming writer writes: every line valid against
// the schema, and a fold with no losses and no unknown updates.
func checkDecodedLog(t *testing.T, log []json.RawMessage) {
	t.Helper()
	schema := compile(t)
	validate(t, schema("Header"), log[0], "decoded header")
	entry := schema("Entry")
	for i, e := range log[1:] {
		validate(t, entry, e, "decoded entry "+strconv.Itoa(i+1))
	}
	if registered == nil {
		return
	}
	res, err := registered.Fold(log, nil)
	if err != nil {
		t.Fatalf("fold of the decoded log: %v", err)
	}
	if len(res.Losses) > 0 {
		t.Errorf("fold of the decoded log reports losses: %s", mustMarshal(t, res.Losses))
	}
	var p struct {
		Reasons []struct {
			Code string `json:"code"`
		} `json:"reasons"`
	}
	if err := json.Unmarshal(res.Projection, &p); err != nil {
		t.Fatal(err)
	}
	raw := false
	for _, e := range log[1:] {
		var x struct {
			Update struct {
				SessionUpdate  string `json:"sessionUpdate"`
				AffectsHistory *bool  `json:"affectsHistory"`
			} `json:"update"`
		}
		if json.Unmarshal(e, &x) == nil && x.Update.SessionUpdate == "raw" && (x.Update.AffectsHistory == nil || *x.Update.AffectsHistory) {
			raw = true // an unmapped update that may affect history: the projection must say so
		}
	}
	for _, r := range p.Reasons {
		if r.Code == "unknown_update" && !raw {
			t.Errorf("fold of the decoded log finds unknown updates: %s", res.Projection)
		}
	}
}
