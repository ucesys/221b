package lestrade

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// Both stores say which checks people mostly dismissed on a workload: at
// least three of a person's in 30 days, three quarters of those confirmed;
// not Wiggins', not one restored, not older ones (Phase 14 M4).
func TestWhatPeopleMostlyDismissIsLessSensitive(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, _ := mk(t)
			st := s.(TriageStore)
			since := t0.Add(-LessSensitiveWithin)
			raise := func(obj firetest.Object, daysAgo int, move float64, by string, end bool) string {
				t.Helper()
				began := t0.Add(-time.Duration(daysAgo) * 24 * time.Hour)
				f := floorFinding(began)
				f.Value, f.Baseline = 1e9+move, 1e9
				a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Sentence: "up.",
					Object: obj, Finding: f, Began: began, Seen: began, Looks: 2, Confirmed: true})
				if err != nil {
					t.Fatal(err)
				}
				if by != "" {
					if _, err := st.DismissAnomaly(ctx, a.ID, Dismissal{At: began.Add(time.Hour), By: "ada", ByKind: by, Reason: "x", ReasonKind: DismissTooSmall}); err != nil {
						t.Fatal(err)
					}
				}
				if end {
					if _, err := s.EndAnomaly(ctx, a.ID, began.Add(2*time.Hour), AnomalyReturned); err != nil {
						t.Fatal(err)
					}
				}
				return a.ID
			}
			list := func() []LessSensitive {
				t.Helper()
				out, err := st.LessSensitive(ctx, "c1", since)
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			raise(engine(), 40, 9e8, DismissedByPerson, true) // too long ago
			raise(engine(), 9, 1e8, DismissedByPerson, true)
			raise(engine(), 8, 3e8, DismissedByPerson, true)
			raise(engine(), 7, 5e8, DismissedByWiggins, true)
			if got := list(); len(got) != 0 {
				t.Fatalf("two of a person's: %+v", got)
			}
			last := raise(engine(), 6, 2e8, DismissedByPerson, true)
			got := list()
			if len(got) != 1 || got[0].Dismissed != 3 || got[0].Of != 4 || got[0].Middle != 2e8 || got[0].Least != 3e8 || got[0].Open ||
				got[0].Object.Name != engine().Name || !got[0].Last.Equal(t0.Add(-6*24*time.Hour+time.Hour)) {
				t.Fatalf("three of four: %+v", got)
			}
			// One open waits; another people looked into tips it back.
			open := raise(engine(), 5, 4e8, DismissedByPerson, false)
			if got = list(); len(got) != 1 || !got[0].Open {
				t.Fatalf("with one open: %+v", got)
			}
			if _, err := s.EndAnomaly(ctx, open, t0.Add(-5*24*time.Hour+2*time.Hour), AnomalyReturned); err != nil {
				t.Fatal(err)
			}
			raise(engine(), 4, 4e8, "", true)
			if got = list(); len(got) != 0 {
				t.Fatalf("four of six: %+v", got)
			}
			raise(engine(), 3, 4e8, DismissedByPerson, true)
			raise(engine(), 2, 4e8, DismissedByPerson, true)
			if got = list(); len(got) != 1 {
				t.Fatalf("six of eight: %+v", got)
			}
			// Restore undoes a dismissal's part in it.
			if _, ok, err := st.RestoreAnomaly(ctx, last); err != nil || !ok {
				t.Fatal(ok, err)
			}
			if got = list(); len(got) != 0 {
				t.Fatalf("after a restore: %+v", got)
			}
		})
	}
}

// The steady lane raises a move of the size people dismissed no more, and
// says why; a larger one, one near its limit, one with an anomaly open and
// a leak it raises as before.
func TestALessSensitiveCheckRaisesOnlyLargerMoves(t *testing.T) {
	obj := firetest.Object{Kind: "Deployment", Namespace: "orders", Name: "search"}
	in := stats.Input{Object: obj, Check: "workload.cpu", Points: []metrics.Point{{T: t0, V: 0.5}}}
	l := &laneLook{less: map[string]LessSensitive{lessKey("workload.cpu", obj): {Least: 0.6}}}
	if got := l.leastHere(stats.FindingLevelShift, in); got != 0.6 {
		t.Fatalf("on the workload: %v", got)
	}
	pod := in
	pod.Object = firetest.Object{Kind: "Pod", Namespace: "orders", Name: "search-1", WorkloadKind: "Deployment", WorkloadName: "search"}
	if got := l.leastHere(stats.FindingLevelShift, pod); got != 0.6 {
		t.Fatalf("on its pod: %v", got)
	}
	other := in
	other.Object.Name = "payments"
	near := in
	near.Limit = &stats.Limit{Value: 0.52}
	for what, got := range map[string]float64{
		"another workload": l.leastHere(stats.FindingLevelShift, other),
		"a leak":           l.leastHere(stats.FindingLeak, in),
		"near its limit":   l.leastHere(stats.FindingLevelShift, near),
		"no adjustment":    (&laneLook{}).leastHere(stats.FindingLevelShift, in),
		"one open": (&laneLook{less: map[string]LessSensitive{lessKey("workload.cpu", obj): {Least: 0.6, Open: true}}}).
			leastHere(stats.FindingLevelShift, in),
	} {
		if got != 0 {
			t.Errorf("%s: %v", what, got)
		}
	}
}

// Through the lane: search went from 0.1 to 0.5 vCPU. People dismissed
// three such moves on it: it is not raised again; three of 0.1 vCPU leave
// this one raised.
func TestADismissedMoveIsNotRaisedAgainOnTheLane(t *testing.T) {
	for _, tc := range []struct {
		move   float64
		raised bool
	}{{0.4, false}, {0.1, true}} {
		found := movesWorldAfter(t, func(m *m3) {
			ctx := context.Background()
			for i := 1; i <= 3; i++ {
				began := precisionAt.Add(-time.Duration(i) * 48 * time.Hour)
				f := floorFinding(began)
				f.Value, f.Baseline = 0.1+tc.move, 0.1
				a, _, err := m.store.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.cpu", Severity: "warning", Sentence: "up.",
					Object: firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "orders", Name: "search"}, Finding: f, Began: began, Seen: began, Looks: 2, Confirmed: true})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := m.store.DismissAnomaly(ctx, a.ID, Dismissal{At: began.Add(time.Hour), By: "ada", ByKind: DismissedByPerson, Reason: "x", ReasonKind: DismissAccepted}); err != nil {
					t.Fatal(err)
				}
				if _, err := m.store.EndAnomaly(ctx, a.ID, began.Add(2*time.Hour), AnomalyReturned); err != nil {
					t.Fatal(err)
				}
			}
		})
		a, ok := found["search workload.cpu"]
		if raised := ok && a.Ended == nil; raised != tc.raised {
			t.Errorf("after three dismissed moves of %v vCPU: raised %v, want %v (%+v)", tc.move, raised, tc.raised, a)
		}
	}
}
