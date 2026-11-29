package conformance

import (
	"encoding/json"

	"github.com/Bowl42/agentwire/codex"
)

// The Codex codec (package codex) runs the rollout vectors.
func init() { RegisterRollout(rolloutReader{codex.Codec{Namespace: "test"}}) }

type rolloutReader struct{ c codex.Codec }

func (r rolloutReader) DecodeRollout(lines []json.RawMessage, splits, idleFlushes []int) ([]json.RawMessage, error) {
	rd := r.c.NewRolloutReader()
	idle := map[int]bool{}
	for _, i := range idleFlushes {
		idle[i] = true
	}
	from := 0
	for _, s := range append(append([]int{}, splits...), len(lines)) {
		if s < from || s > len(lines) {
			continue
		}
		if err := rd.Read(lines[from:s]); err != nil {
			return nil, err
		}
		if idle[s] {
			if err := rd.Idle(); err != nil {
				return nil, err
			}
		}
		from = s
	}
	return rd.Log(true)
}
