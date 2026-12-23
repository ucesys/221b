package firetest

import (
	"context"
	"sort"
	"strings"
	"time"
)

// PastChange is a planned change kube-state-metrics' history in the store
// shows under way on an object, from the first moment it shows it to the
// last (Phase 14 M3, MX-16): the Timeline's generation and replica
// changes, pods being deleted and nodes cordoned, read with the same arms
// as the backtest's (changes.go).
type PastChange struct {
	// Kind is StatefulSet, Deployment, DaemonSet, Pod or Node.
	Kind      string
	Namespace string
	Name      string
	// From and To are the first and the last moment of the run that show
	// it under way, at the step it was read at.
	From, To time.Time
}

// PastChanges reads the changes under way between from and to at step,
// each unbroken run of moments one change, in time order. It asks the
// store in chunks within the client's caps, as the backtest does.
func PastChanges(ctx context.Context, q Querier, from, to time.Time, step time.Duration) ([]PastChange, error) {
	if step <= 0 {
		step = DefaultScrape
	}
	ix, err := pastChanges(ctx, q, from, to, step)
	if err != nil {
		return nil, err
	}
	var out []PastChange
	for k, ts := range ix {
		kind, rest, _ := strings.Cut(k, "/")
		ns, name, _ := strings.Cut(rest, "/")
		start := 0
		for i := 1; i <= len(ts); i++ {
			if i < len(ts) && ts[i].Sub(ts[i-1]) <= step {
				continue
			}
			out = append(out, PastChange{Kind: kind, Namespace: ns, Name: name, From: ts[start], To: ts[i-1]})
			start = i
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.From.Equal(b.From) {
			return a.From.Before(b.From)
		}
		return changeKey(a.Kind, a.Namespace, a.Name) < changeKey(b.Kind, b.Namespace, b.Name)
	})
	return out, nil
}
