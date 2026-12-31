package learning

import (
	"cmp"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// How alike two fingerprints must be for a past case to be named, and how
// many cases are.
const (
	AlikeFrom   = 0.6
	SimilarMost = 3
	// sameTime is how near two metrics began for their order to say
	// nothing: the measure's own blur.
	sameTime = 15 * time.Minute
	// outOfOrder is how much of the likeness is lost when what both share
	// moved in the opposite order.
	outOfOrder = 0.4
)

// MostAlike are the past cases an anomaly's fingerprint resembles, the
// most alike first. An anomaly is seen while a problem may still be to
// come, so what a case's metrics did only after its problem began counts
// when both have it and is not missed otherwise. One metric alone in
// common says little, since a workload's memory rises for a hundred
// reasons: it counts only on the same workload, node or claim by name.
func MostAlike(now Fingerprint, past []Fingerprint, at time.Time) []Similar {
	var out []Similar
	for _, p := range past {
		if objectKind(p.Object.Kind) != objectKind(now.Object.Kind) {
			continue
		}
		score, shared := alike(now.Shifts, p.Shifts, p.ProblemBegan)
		if score < AlikeFrom || len(shared) < 2 && !sameName(now.Object, p.Object) {
			continue
		}
		out = append(out, Similar{Number: p.Number, Score: score, Shared: shared, Compared: at})
	}
	slices.SortStableFunc(out, func(a, b Similar) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(len(b.Shared), len(a.Shared)), cmp.Compare(b.Number, a.Number))
	})
	return out[:min(len(out), SimilarMost)]
}

func sameName(a, b firetest.Object) bool {
	return a.Kind == b.Kind && a.Namespace == b.Namespace && a.Name == b.Name
}

// alike is how alike an anomaly's shifts are to a case's: what both have,
// over what either has less what the case had only after its problem
// began, and less for what moved in another order.
func alike(now, past []Shift, began time.Time) (float64, []string) {
	mine := map[string]Shift{}
	for _, s := range now {
		mine[s.Check+" "+s.Direction] = s
	}
	all := len(now)
	var a, b []Shift
	var shared []string
	for _, s := range past {
		m, ok := mine[s.Check+" "+s.Direction]
		switch {
		case ok:
			a, b = append(a, m), append(b, s)
			shared = append(shared, s.Check)
		case s.Began.Before(began):
			all++
		}
	}
	if len(shared) == 0 {
		return 0, nil
	}
	pairs, against := 0, 0
	for i := range a {
		for j := i + 1; j < len(a); j++ {
			x, y := a[j].Began.Sub(a[i].Began), b[j].Began.Sub(b[i].Began)
			if x.Abs() < sameTime || y.Abs() < sameTime {
				continue
			}
			pairs++
			if (x > 0) != (y > 0) {
				against++
			}
		}
	}
	score := float64(len(shared)) / float64(all)
	if pairs > 0 {
		score *= 1 - outOfOrder*float64(against)/float64(pairs)
	}
	return score, shared
}
