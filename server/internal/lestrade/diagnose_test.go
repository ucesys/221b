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
// history) is confirmed and listed, and starts no diagnosis.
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
	if d := m.diagnoses(); len(d) != 0 || a[0].DiagnosisStarted != nil {
		t.Fatalf("diagnosed with too little history: %+v", d)
	}
	// With no profile at all, the same.
	young.Profile = ""
	m2 := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m2.history.alerts = m.history.alerts
	m2.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", young))
	m2.steadyAt(t0.Add(time.Hour))
	if d := m2.diagnoses(); len(d) != 0 {
		t.Fatalf("diagnosed with no profile: %+v", d)
	}
}

// An anomaly that ends and comes back on the same object and check is
// diagnosed once a day, not each time it comes back.
func TestAnAnomalyThatComesBackIsDiagnosedOnceADay(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	finds := on("query-engine", "workload.memory-floor", shift)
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
	if len(m.diagnoses()) != 1 {
		t.Fatalf("first: %d diagnoses", len(m.diagnoses()))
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
	if d := m.diagnoses(); len(d) != 1 {
		t.Fatalf("diagnosed again when it came back: %d diagnoses", len(d))
	}
	// A day after the first: diagnosed again. (The simulator's scenario
	// spans hours, so the first diagnosis is moved a day back instead.)
	first := m.anomalies(AlertKindAnomaly)[0]
	if err := m.store.update(first.ID, func(a *Anomaly) { d := a.DiagnosisStarted.Add(-diagnosedWithin); a.DiagnosisStarted = &d }); err != nil {
		t.Fatal(err)
	}
	cycle(at)
	if d := m.diagnoses(); len(d) != 2 {
		t.Fatalf("a day later: %d diagnoses", len(d))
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
