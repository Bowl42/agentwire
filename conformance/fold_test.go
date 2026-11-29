package conformance

import (
	"encoding/json"

	"github.com/Bowl42/agentwire/fold"
	bounds "github.com/Bowl42/agentwire/validate"
)

// The Go reducer (package fold) runs the vectors.
func init() { Register(foldReducer{}) }

type foldReducer struct{}

func (foldReducer) Fold(log []json.RawMessage, limits map[string]int64) (Result, error) {
	lim, err := bounds.WithOverrides(limits)
	if err != nil {
		return Result{}, err
	}
	r, err := fold.Fold(log, lim)
	if err != nil {
		return Result{}, err
	}
	out := Result{State: r.State, Projection: r.Projection, Authoritative: r.Authoritative}
	for _, l := range r.Losses {
		var refs []json.RawMessage
		for _, ref := range l.Refs {
			b, _ := json.Marshal(ref)
			refs = append(refs, b)
		}
		out.Losses = append(out.Losses, Loss{Kind: l.Kind, Refs: refs, Count: l.Count})
	}
	return out, nil
}
