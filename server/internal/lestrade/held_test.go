package lestrade

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// heldAnomaly raises a confirmed anomaly at a risk and ends it an hour on.
func heldAnomaly(t *testing.T, s AnomalyKeeper, name, level string) Anomaly {
	t.Helper()
	ctx := context.Background()
	obj := engine()
	obj.Name, obj.WorkloadName = name, name
	f := floorFinding(t0)
	f.Object = obj
	a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
		Sentence: name + ": memory floor rising.", Object: obj, Finding: f, Began: t0, Seen: t0, Looks: 1, Risk: Risk{level, "It leaks."}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfirmAnomaly(ctx, a.ID, t0.Add(5*time.Minute), ConfirmedLasted); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndAnomaly(ctx, a.ID, t0.Add(time.Hour), AnomalyReturned); err != nil {
		t.Fatal(err)
	}
	got, _, _ := s.Anomaly(ctx, a.ID)
	return got
}

// An anomaly rated high stays in every list after it ended, however long
// before the day the lists cover, until a person dismisses it: Wiggins'
// dismissal leaves it, a person's takes it away, and a restore brings it
// back. One rated medium leaves when it ends, as before (MX-70).
func TestAHighAnomalyIsHeldUntilAPersonDismissesItMX70(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			st := s.(TriageStore)
			ctx := context.Background()
			high := heldAnomaly(t, s, "engine-executor", RiskHigh)
			medium := heldAnomaly(t, s, "coordinator", RiskMedium)
			at := t0.Add(2 * 24 * time.Hour)
			listed := func(q AnomalyQuery) []string {
				t.Helper()
				list, err := s.Anomalies(ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, a := range list {
					ids = append(ids, a.ID)
				}
				return ids
			}
			one := func(why string, got []string, want ...string) {
				t.Helper()
				if len(got) != len(want) || len(want) == 1 && got[0] != want[0] {
					t.Fatalf("%s: %v, want %v", why, got, want)
				}
			}
			if !HeldForAPerson(high, at) || HeldForAPerson(medium, at) {
				t.Fatalf("held: high %v, medium %v", HeldForAPerson(high, at), HeldForAPerson(medium, at))
			}
			one("two days after both ended", listed(AnomalyQuery{At: at}), high.ID)
			one("with Ended, two days after", listed(AnomalyQuery{At: at, Ended: true}), high.ID)
			// As of before it began, nothing.
			one("before it began", listed(AnomalyQuery{At: t0.Add(-time.Minute)}))
			// Wiggins dismissed it: it still waits for a person.
			if done, err := st.DismissAnomaly(ctx, high.ID, Dismissal{At: at, By: WigginsName, ByKind: DismissedByWiggins, Reason: "A rollout."}); err != nil || !done {
				t.Fatal(done, err)
			}
			one("dismissed by Wiggins", listed(AnomalyQuery{At: at.Add(time.Minute)}), high.ID)
			// A person's dismissal takes the place of Wiggins', and clears it.
			person := Dismissal{At: at.Add(2 * time.Minute), By: "ada@example.com", ByKind: DismissedByPerson, Reason: "Known and accepted.", ReasonKind: DismissAccepted}
			if done, err := st.DismissAnomaly(ctx, high.ID, person); err != nil || !done {
				t.Fatal("a person's dismissal over Wiggins':", done, err)
			}
			if got, _, _ := s.Anomaly(ctx, high.ID); got.Dismissed == nil || got.Dismissed.ByKind != DismissedByPerson || HeldForAPerson(got, at.Add(3*time.Minute)) {
				t.Fatalf("dismissed by a person: %+v", got.Dismissed)
			}
			if done, _ := st.DismissAnomaly(ctx, high.ID, Dismissal{At: at.Add(3 * time.Minute), By: WigginsName, ByKind: DismissedByWiggins, Reason: "Again."}); done {
				t.Fatal("Wiggins' dismissal took a person's place")
			}
			one("dismissed by a person", listed(AnomalyQuery{At: at.Add(3 * time.Minute)}))
			one("as of before the person's dismissal", listed(AnomalyQuery{At: at.Add(time.Minute)}), high.ID)
			// Behind Show dismissed it is listed only with the day's ended, as
			// any other.
			one("Show dismissed, two days after it ended", listed(AnomalyQuery{At: at.Add(3 * time.Minute), Ended: true, Dismissed: true}))
			if _, done, err := st.RestoreAnomaly(ctx, high.ID); err != nil || !done {
				t.Fatal(done, err)
			}
			one("restored", listed(AnomalyQuery{At: at.Add(4 * time.Minute)}), high.ID)
		})
	}
}

// A person dismisses and restores an anomaly that ended, in both stores;
// they may dismiss a high one Wiggins dismissed, their dismissal taking
// its place, and not a medium one (MX-70).
func TestAPersonDismissesAndRestoresAnEndedAnomalyMX70(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			st := s.(TriageStore)
			ctx := context.Background()
			now := t0.Add(3 * time.Hour)
			w := New(Options{Anomalies: s, Now: func() time.Time { return now }})
			high := heldAnomaly(t, s, "engine-executor", RiskHigh)
			d, err := w.Dismiss(ctx, high.ID, "ada@example.com", DismissAccepted, "")
			if err != nil || d.ByKind != DismissedByPerson {
				t.Fatalf("an ended anomaly's dismissal: %+v %v", d, err)
			}
			if got, _, _ := s.Anomaly(ctx, high.ID); got.Dismissed == nil || got.Ended == nil {
				t.Fatalf("dismissed: %+v, ended %v", got.Dismissed, got.Ended)
			}
			if _, err := w.Dismiss(ctx, high.ID, "ada@example.com", DismissAccepted, ""); !errors.Is(err, ErrActionRefused) {
				t.Fatalf("dismissed twice: %v", err)
			}
			if _, err := w.Restore(ctx, high.ID, "ada@example.com"); err != nil {
				t.Fatalf("an ended anomaly's restore: %v", err)
			}
			if got, _, _ := s.Anomaly(ctx, high.ID); got.Dismissed != nil || !HeldForAPerson(got, now) {
				t.Fatalf("restored: %+v", got.Dismissed)
			}
			// Wiggins dismissed it: a person dismisses it still.
			if _, err := st.DismissAnomaly(ctx, high.ID, Dismissal{At: now, By: WigginsName, ByKind: DismissedByWiggins, Reason: "A rollout."}); err != nil {
				t.Fatal(err)
			}
			if d, err := w.Dismiss(ctx, high.ID, "ada@example.com", DismissOther, "Looked at it."); err != nil || d.ByKind != DismissedByPerson {
				t.Fatalf("a high one Wiggins dismissed: %+v %v", d, err)
			}
			if got, _, _ := s.Anomaly(ctx, high.ID); got.Dismissed == nil || got.Dismissed.By != "ada@example.com" || got.Dismissed.Reason != "Looked at it." {
				t.Fatalf("the person's dismissal: %+v", got.Dismissed)
			}
			medium := heldAnomaly(t, s, "coordinator", RiskMedium)
			if _, err := st.DismissAnomaly(ctx, medium.ID, Dismissal{At: now, By: WigginsName, ByKind: DismissedByWiggins, Reason: "A rollout."}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Dismiss(ctx, medium.ID, "ada@example.com", DismissOther, "Looked at it."); !errors.Is(err, ErrActionRefused) {
				t.Fatalf("a medium one Wiggins dismissed: %v", err)
			}
		})
	}
}

// An open anomaly's sentence is what the last look found, in both stores:
// the leak raised at its ceiling that climbs again says it climbs; a look
// whose finding says nothing keeps it (MX-71).
func TestAnAnomalysSentenceFollowsItsFindingMX71(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			f := floorFinding(t0)
			f.Kind, f.Detail = stats.FindingLeak, "memory at its ceiling of 8 GiB after climbing 9 hours"
			first := anomalySentence(f, "Memory floor")
			a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: first, Object: engine(), Finding: f, Began: t0, Seen: t0, Looks: 1})
			if err != nil {
				t.Fatal(err)
			}
			later := f
			later.Detail = "memory climbing again after a restart"
			now := sightedSentence(a, later, "Memory floor")
			if now != "engine-executor: memory climbing again after a restart." {
				t.Fatalf("the sentence of the later look: %q", now)
			}
			if err := s.SawAnomaly(ctx, a.ID, t0.Add(5*time.Minute), 2, later, now); err != nil {
				t.Fatal(err)
			}
			if got, _, _ := s.Anomaly(ctx, a.ID); got.Sentence != now {
				t.Fatalf("after the later look: %q", got.Sentence)
			}
			quiet := later
			quiet.Detail = ""
			if sightedSentence(a, quiet, "Memory floor") != "" {
				t.Fatal("a finding that says nothing makes a sentence")
			}
			if err := s.SawAnomaly(ctx, a.ID, t0.Add(10*time.Minute), 3, quiet, ""); err != nil {
				t.Fatal(err)
			}
			if got, _, _ := s.Anomaly(ctx, a.ID); got.Sentence != now {
				t.Fatalf("a look that says nothing: %q", got.Sentence)
			}
		})
	}
}

// However long ago it began: a high one held, and one still active, are
// listed months later, while one rated medium that ended is not; and
// neither is pushed out by a great many newer ones that ended.
func TestAnOldAnomalyStaysListed(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			high := heldAnomaly(t, s, "engine-executor", RiskHigh)
			heldAnomaly(t, s, "coordinator", RiskMedium)
			obj := engine()
			obj.Name, obj.WorkloadName = "active", "active"
			f := floorFinding(t0)
			f.Object = obj
			active, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Sentence: "active: memory floor rising.", Object: obj, Finding: f, Began: t0, Seen: t0, Looks: 1, Risk: Risk{RiskMedium, "It leaks."}})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ConfirmAnomaly(ctx, active.ID, t0.Add(5*time.Minute), ConfirmedLasted); err != nil {
				t.Fatal(err)
			}
			for _, days := range []int{29, 31, 80} {
				list, err := s.Anomalies(ctx, AnomalyQuery{At: t0.Add(time.Duration(days) * 24 * time.Hour), Ended: true})
				got := map[string]bool{}
				for _, a := range list {
					got[a.ID] = true
				}
				if err != nil || len(list) != 2 || !got[high.ID] || !got[active.ID] {
					t.Errorf("after %d days: %v %v, want the held and the active one", days, got, err)
				}
			}
		})
	}
	at := t0.Add(40 * 24 * time.Hour)
	ended := at.Add(-time.Hour)
	list := []Anomaly{{ID: "held", Kind: AlertKindAnomaly, Confirmed: true, PeakRisk: RiskHigh, Began: t0, Ended: &ended}, {ID: "active", Kind: AlertKindAnomaly, Confirmed: true, Began: t0}}
	for i := range maxWarnings + 5 {
		list = append(list, Anomaly{ID: "e", Kind: AlertKindAnomaly, Confirmed: true, Began: at.Add(-time.Duration(i+2) * time.Hour / 100), Ended: &ended})
	}
	most := mostAnomalies(list, at)
	if len(most) != maxWarnings || most[len(most)-1].ID == "e" || most[len(most)-2].ID == "e" {
		t.Errorf("%d listed, ending in %s, %s", len(most), most[len(most)-2].ID, most[len(most)-1].ID)
	}
}
