package lestrade

import (
	"context"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// What a live cluster's first day showed: anomalies judged with too
// little history each started a diagnosis, and an anomaly that ended and
// came back started one each time it came back.

// An anomaly judged against its own window alone (its profile too little
// history) is confirmed and listed, and starts no diagnosis and no triage.
func TestAnAnomalyJudgedWithoutAProfileIsNotDiagnosed(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m.history.alerts = []alerthistory.Alert{{ID: "a1", Cluster: "c1", Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z",
		Severity: "failed", Reason: "OOMKilled", Began: t0.Add(50 * time.Minute), Seen: t0.Add(time.Hour)}}
	young := shift
	young.Profile = stats.ProfileTooLittleHistory
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", young))
	m.steadyAt(t0.Add(time.Hour))
	a := m.anomalies(AlertKindAnomaly)
	if len(a) != 1 || !a[0].Confirmed {
		t.Fatalf("the anomaly: %+v", a)
	}
	if d := m.diagnoses(); len(d) != 0 || a[0].DiagnosisStarted != nil || len(m.triaged()) != 0 {
		t.Fatalf("diagnosed or triaged with too little history: %+v %+v", d, m.triaged())
	}
	// With no profile at all, the same.
	young.Profile = ""
	m2 := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m2.history.alerts = m.history.alerts
	m2.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", young))
	m2.steadyAt(t0.Add(time.Hour))
	if d := m2.diagnoses(); len(d) != 0 || len(m2.triaged()) != 0 {
		t.Fatalf("diagnosed or triaged with no profile: %+v %+v", d, m2.triaged())
	}
}

// An anomaly that ends and comes back on the same object and check is
// triaged once a day, not each time it comes back; and no anomaly starts
// the Alert diagnosis job any more (after M3, the owner, December 16,
// 2026): its severity switch covers the cluster's alerts, early warnings
// and trends.
func TestAnAnomalyThatComesBackIsTriagedOnceADay(t *testing.T) {
	// It comes back ten minutes after it ended: with no hold-off, which
	// would hold it off (MX-64, TestAnEndedAnomalyHoldsOffANewOneMX64).
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, noHoldOff)
	finds := on("query-engine", "workload.memory-floor", harmedShift)
	none := func(stats.Input) *stats.Finding { return nil }
	at := t0.Add(time.Hour)
	// lasted: three looks; then gone two looks (ended), back for three.
	cycle := func(from time.Time) time.Time {
		m.tests.set(stats.FindingLevelShift, finds)
		for i := 0; i < 3; i++ {
			m.steadyAt(from)
			from = from.Add(5 * time.Minute)
		}
		m.tests.set(stats.FindingLevelShift, none)
		for i := 0; i < 2; i++ {
			m.steadyAt(from)
			from = from.Add(5 * time.Minute)
		}
		return from
	}
	at = cycle(at)
	if len(m.triaged()) != 1 || len(m.diagnoses()) != 0 {
		t.Fatalf("first: %d triages, %d diagnoses", len(m.triaged()), len(m.diagnoses()))
	}
	at = cycle(at)
	ended := 0
	for _, a := range m.anomalies(AlertKindAnomaly) {
		if a.Ended != nil {
			ended++
		}
	}
	if ended != 2 {
		t.Fatalf("the made anomaly must end and come back: %d ended of %d", ended, len(m.anomalies(AlertKindAnomaly)))
	}
	if len(m.triaged()) != 1 || len(m.diagnoses()) != 0 {
		t.Fatalf("triaged again when it came back: %d triages, %d diagnoses", len(m.triaged()), len(m.diagnoses()))
	}
	// A day after the first: triaged again. (The simulator's scenario
	// spans hours, so the first triage is moved a day back instead.)
	m.store.mu.Lock()
	m.store.triages[0].Created = m.store.triages[0].Created.Add(-triagedWithin)
	m.store.mu.Unlock()
	cycle(at)
	if len(m.triaged()) != 2 || len(m.diagnoses()) != 0 {
		t.Fatalf("a day later: %d triages, %d diagnoses", len(m.triaged()), len(m.diagnoses()))
	}
}

// Both stores say whether an object's check was diagnosed since a moment:
// its anomaly open or ended, not another kind, check or object.
func TestTheStoresSayWhetherAnObjectWasDiagnosed(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			a := Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Sentence: "engine-executor: memory floor rising.",
				Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1}
			got, _, err := s.RaiseAnomaly(ctx, a)
			if err != nil {
				t.Fatal(err)
			}
			since := t0.Add(-time.Hour)
			ask := func(kind, check string, obj firetest.Object) bool {
				t.Helper()
				done, err := s.DiagnosedSince(ctx, "c1", kind, check, obj, since)
				if err != nil {
					t.Fatal(err)
				}
				return done
			}
			if ask(AlertKindAnomaly, "workload.memory-floor", engine()) {
				t.Fatal("diagnosed before any diagnosis")
			}
			if err := s.AnomalyDiagnosed(ctx, got.ID, t0.Add(10*time.Minute)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.EndAnomaly(ctx, got.ID, t0.Add(time.Hour), AnomalyReturned); err != nil {
				t.Fatal(err)
			}
			if !ask(AlertKindAnomaly, "workload.memory-floor", engine()) {
				t.Fatal("its ended anomaly's diagnosis is not seen")
			}
			other := engine()
			other.Name = "engine-coordinator"
			if ask(AlertKindTrend, "workload.memory-floor", engine()) || ask(AlertKindAnomaly, "workload.cpu", engine()) || ask(AlertKindAnomaly, "workload.memory-floor", other) {
				t.Fatal("another kind, check or object counts as diagnosed")
			}
			since = t0.Add(time.Hour)
			if ask(AlertKindAnomaly, "workload.memory-floor", engine()) {
				t.Fatal("a diagnosis before since counts")
			}
		})
	}
}

// noHoldOff sets the hold-off after an anomaly ends to none, for the tests
// of what follows an anomaly that comes back within minutes (MX-64).
func noHoldOff(o *Options) {
	o.Thresholds = func(context.Context) (stats.Thresholds, error) {
		th := stats.DefaultThresholds()
		th.HoldOff = 0
		return th, nil
	}
}
