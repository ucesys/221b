package lestrade

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// The risk of a finding: from its limit and when it reaches it, with why
// in words (MX-46); how far it moved, its kind and its replicas no longer
// raise it with nothing harmed (MX-60, MX-63).
func TestTheRiskOfAFinding(t *testing.T) {
	prof := &stats.Profile{Kind: stats.ProfileOscillating, Low: 10, High: 20, Median: 15}
	limit := &stats.Limit{Value: 100, Text: "the memory limit"}
	day := func(d time.Duration) *stats.Span {
		return &stats.Span{From: t0.Add(d - time.Hour), To: t0.Add(d + time.Hour)}
	}
	for _, c := range []struct {
		name  string
		f     stats.Finding
		p     *stats.Profile
		level string
		why   string
	}{
		{"inside its usual range", stats.Finding{Kind: stats.FindingLevelShift, Value: 15, Baseline: 12}, prof, RiskLow, "Inside its usual range. Nothing was harmed"},
		{"well above it, nothing harmed", stats.Finding{Kind: stats.FindingLevelShift, Value: 24.1, Baseline: 12}, prof, RiskLow, "Above its usual range. Nothing was harmed"},
		{"well below it, nothing harmed", stats.Finding{Kind: stats.FindingLevelShift, Value: 7.9, Baseline: 12}, prof, RiskLow, "Below its usual range."},
		{"no history, doubled", stats.Finding{Kind: stats.FindingLevelShift, Value: 20, Baseline: 10}, nil, RiskLow, "No usual range to compare with yet."},
		{"too little history", stats.Finding{Kind: stats.FindingLevelShift, Value: 15, Baseline: 5}, &stats.Profile{Kind: stats.ProfileTooLittleHistory, Low: 10, High: 20}, RiskLow, "Too little history"},
		{"a counter's percentiles are no range", stats.Finding{Kind: stats.FindingLevelShift, Value: 90, Baseline: 80}, &stats.Profile{Kind: stats.ProfileQuietCounter, Counter: true, Low: 1, High: 2}, RiskLow, "No usual range"},
		{"a constant that changed", stats.Finding{Kind: stats.FindingConstantBreak, Value: 1, Baseline: 0}, prof, RiskLow, "It changed from a value that had been constant. Nothing was harmed"},
		{"a rate above its history", stats.Finding{Kind: stats.FindingRateAboveHistory, Value: 1, Baseline: 1}, prof, RiskLow, "hourly rate"},
		{"away from the same hour", stats.Finding{Kind: stats.FindingSeasonalDeparture, Value: 15, Baseline: 12}, prof, RiskLow, "same hour"},
		{"its limit within a day", stats.Finding{Kind: stats.FindingTrendToLimit, Value: 15, Baseline: 12, Limit: limit, Arrives: day(20 * time.Hour)}, prof, RiskHigh, "reach the memory limit within 24 hours"},
		{"its limit within a week", stats.Finding{Kind: stats.FindingRisingFloor, Value: 15, Baseline: 12, Limit: limit, Arrives: day(60 * time.Hour)}, prof, RiskMedium, "within 7 days"},
		{"its limit in a month", stats.Finding{Kind: stats.FindingRisingFloor, Value: 15, Baseline: 12, Limit: limit, Arrives: day(30 * 24 * time.Hour)}, prof, RiskLow, "Inside its usual range. Nothing was harmed: its limit is not near"},
		{"its limit by its slope alone", stats.Finding{Kind: stats.FindingRisingFloor, Value: 40, Baseline: 12, Limit: limit, Slope: &stats.Slope{PerHour: 6, Low: 5, High: 7}}, prof, RiskHigh, "within 24 hours"},
		{"near its limit", stats.Finding{Kind: stats.FindingFlatTop, Value: 90, Baseline: 12, Limit: limit}, prof, RiskHigh, "Within 10% of the memory limit, and outside its usual range."},
		{"near its limit, the profile's", stats.Finding{Kind: stats.FindingFlatTop, Value: 90, Baseline: 80}, &stats.Profile{Kind: stats.ProfileTooLittleHistory, Limit: limit}, RiskHigh, "Within 10% of the memory limit."},
		{"near its limit, as usual", stats.Finding{Kind: stats.FindingFlatTop, Value: 95, Baseline: 92, Limit: limit}, &stats.Profile{Kind: stats.ProfileNoisy, Low: 90, High: 99}, RiskMedium, "usual for it"},
		{"near a limit it falls toward", stats.Finding{Kind: stats.FindingLevelShift, Value: 11, Baseline: 50, Limit: &stats.Limit{Value: 10, Below: true}}, &stats.Profile{Kind: stats.ProfileNoisy, Low: 40, High: 60}, RiskHigh, "Within 10% of its limit"},
		{"far above a limit it falls toward", stats.Finding{Kind: stats.FindingLevelShift, Value: 45, Baseline: 50, Limit: &stats.Limit{Value: 10, Below: true}}, &stats.Profile{Kind: stats.ProfileNoisy, Low: 40, High: 60}, RiskLow, "Inside"},
		{"two replicas no longer raise a low one", stats.Finding{Kind: stats.FindingLevelShift, Value: 15, Baseline: 12, Peers: &stats.Peers{Of: 3, Showing: 2}}, prof, RiskLow, "Inside its usual range."},
		{"one replica raises nothing", stats.Finding{Kind: stats.FindingLevelShift, Value: 15, Baseline: 12, Peers: &stats.Peers{Of: 3, Showing: 1}}, prof, RiskLow, "Inside its usual range."},
	} {
		if got := rate(c.f, c.p, Harm{Read: true}, stats.Thresholds{}); got.Level != c.level || !strings.Contains(got.Reason, c.why) {
			t.Errorf("%s: %+v, want %s with %q", c.name, got, c.level, c.why)
		}
	}
	if WarningRisk("error").Level != RiskHigh || WarningRisk("warning").Level != RiskMedium {
		t.Error("an early warning's risk")
	}
	if NumberText(123) != "A-123" || NumberText(0) != "" {
		t.Error("a number in words")
	}
}

// A low-risk anomaly is confirmed and listed, and Wiggins is not asked; when
// a later look rates it higher, it is, once (MX-46): here when an alert
// opens on one of its pods, a sign of harm (MX-60).
func TestWigginsIsNotAskedAboutALowRisk(t *testing.T) {
	w := newTriage(t, nil)
	w.runner.answers = []string{`{"verdict": "watch", "reason": "Unusual.", "confidence": "low"}`}
	w.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	for i := range 3 {
		w.steadyAt(t0.Add(time.Hour + time.Duration(i)*5*time.Minute))
	}
	w.jobs.Wait()
	a, _, _ := w.store.Anomaly(context.Background(), w.anomalies(AlertKindAnomaly)[0].ID)
	if !a.Confirmed || a.Number != 1 || a.Risk.Level != RiskLow || !strings.Contains(a.Risk.Reason, "Nothing was harmed") {
		t.Fatalf("the anomaly: number %d, %+v, confirmed %v", a.Number, a.Risk, a.Confirmed)
	}
	if calls := w.runner.asked(); len(calls) != 0 || len(w.triagesOf(t, a.ID)) != 0 {
		t.Fatalf("a low risk was triaged: %+v", calls)
	}
	a = w.confirm(t0.Add(75 * time.Minute))
	if a.Risk.Level != RiskMedium || len(w.triagesOf(t, a.ID)) != 1 {
		t.Fatalf("risen to %+v: %d triages", a.Risk, len(w.triagesOf(t, a.ID)))
	}
	calls := w.runner.asked()
	if len(calls) != 1 || !strings.Contains(calls[0].Task, "risk, rated with no AI: medium. An alert is open on it: pod alert on query-engine-7c8b5-m9q4z, failed: OOMKilled.") ||
		!strings.Contains(calls[0].Task, "GiB; usual level: ") {
		t.Fatalf("the question: %+v", calls)
	}
	if l := w.w.triageEvent(&a, Triage{ID: "t"}, t0).Label; !strings.HasPrefix(l, "Triage of A-1, workload.memory-floor on query-engine at ") {
		t.Fatalf("the run's name: %q", l)
	}
	w.confirm(t0.Add(80 * time.Minute))
	if n := len(w.runner.asked()); n != 1 {
		t.Fatalf("asked %d times", n)
	}
}

// Both stores number anomalies, trends and early warnings from one series,
// a warning by its first firing and a pilot's not at all; and keep the
// risk.
func TestTheStoresNumberAnomaliesAndWarnings(t *testing.T) {
	for name, mk := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, watch := mk(t)
			watch(fabSig, fabVers)
			ks := s.(AnomalyKeeper)
			raise := func(name, kind string) Anomaly {
				t.Helper()
				o := engine()
				o.Name = name
				f := floorFinding(t0)
				a, _, err := ks.RaiseAnomaly(ctx, Anomaly{Kind: kind, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Object: o, Finding: f, Began: t0, Seen: t0,
					Looks: 1, Risk: Risk{RiskMedium, "Why."}})
				if err != nil {
					t.Fatal(err)
				}
				return a
			}
			a := raise("one", AlertKindAnomaly)
			pilot := firing(idC, idC, pod("executor-9", "w-09"), t0)
			pilot.Pilot, pilot.Raised = true, false
			list := []Firing{firing(idA, idA, pod("executor-3", "w-07"), t0), pilot, firing(idB, idA, pod("executor-4", "w-07"), t0)}
			if err := s.Add(ctx, list); err != nil {
				t.Fatal(err)
			}
			if a.Number != 1 || list[0].Number != 2 || list[1].Number != 0 || list[2].Number != 0 {
				t.Fatalf("the numbers: %d, then %d %d %d", a.Number, list[0].Number, list[1].Number, list[2].Number)
			}
			if wn, ok, err := s.Warning(ctx, idB); err != nil || !ok || wn.Head().Number != 2 {
				t.Fatalf("the warning read back: %v %v %+v", ok, err, wn.Head())
			}
			b := raise("two", AlertKindTrend)
			if b.Number != 3 || b.Risk != (Risk{RiskMedium, "Why."}) {
				t.Fatalf("the next: %+v", b)
			}
			// Open already: no new number is given.
			if again := raise("two", AlertKindTrend); again.Number != 3 {
				t.Fatalf("again: %d", again.Number)
			}
			if err := ks.SetAnomalyRisk(ctx, b.ID, Risk{RiskHigh, "Nearer."}); err != nil {
				t.Fatal(err)
			}
			got, _, _ := ks.Anomaly(ctx, b.ID)
			if got.Number != 3 || got.Risk != (Risk{RiskHigh, "Nearer."}) || got.Named() != "A-3 ("+b.ID+")" {
				t.Fatalf("read back: %d %+v", got.Number, got.Risk)
			}
			if c := raise("three", AlertKindAnomaly); c.Number != 4 {
				t.Fatalf("after one raised twice: %d", c.Number)
			}
		})
	}
}

// A person's dismissal as normal for the workload gives its hours back to
// the profile; another reason does not, nor does Wiggins' dismissal, and a
// restore takes them away again. The dismissals with no answered triage are
// read back for Wiggins (MX-46).
func TestADismissalAsNormalTeachesTheProfile(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			st := s.(TriageStore)
			ctx := context.Background()
			a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning", Sentence: "engine-executor: up.",
				Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ConfirmAnomaly(ctx, a.ID, t0.Add(10*time.Minute), ConfirmedLasted); err != nil {
				t.Fatal(err)
			}
			spans := func() int {
				t.Helper()
				list, err := s.Abnormal(ctx, "c1", t0.Add(-time.Hour), t0.Add(time.Hour))
				if err != nil {
					t.Fatal(err)
				}
				return len(list)
			}
			if spans() != 1 {
				t.Fatal("a confirmed anomaly's hours are not left out")
			}
			at := t0.Add(20 * time.Minute)
			for _, c := range []struct {
				d    Dismissal
				want int
			}{
				{Dismissal{At: at, By: "ada", ByKind: DismissedByPerson, Reason: "Too small to matter.", ReasonKind: DismissTooSmall}, 1},
				{Dismissal{At: at, By: WigginsName, ByKind: DismissedByWiggins, Reason: "Normal."}, 1},
				{Dismissal{At: at, By: "ada", ByKind: DismissedByPerson, Reason: "Expected for this workload.", ReasonKind: DismissNormal}, 0},
			} {
				if done, err := st.DismissAnomaly(ctx, a.ID, c.d); err != nil || !done {
					t.Fatal(done, err)
				}
				if n := spans(); n != c.want {
					t.Errorf("dismissed by %s as %q: %d spans left out, want %d", c.d.By, c.d.ReasonKind, n, c.want)
				}
				past, err := st.PastDismissals(ctx, "c1", "workload.memory-floor", engine(), "", 5)
				if c.d.ByKind == DismissedByWiggins && (err != nil || len(past) != 0) || c.d.ByKind == DismissedByPerson &&
					(err != nil || len(past) != 1 || past[0].Dismissal != c.d || past[0].Object.Name != "engine-executor" || past[0].Sentence != "engine-executor: up.") {
					t.Errorf("read for Wiggins: %v %+v", err, past)
				}
				was, done, err := st.RestoreAnomaly(ctx, a.ID)
				if err != nil || !done || was != c.d {
					t.Fatalf("restored: %v %v %+v", err, done, was)
				}
				if spans() != 1 {
					t.Error("restored, its hours are still given back")
				}
			}
			// One Wiggins answered on is among the triages, not here.
			if _, err := st.DismissAnomaly(ctx, a.ID, Dismissal{At: at, By: "ada", ByKind: DismissedByPerson, Reason: "x", ReasonKind: DismissOther}); err != nil {
				t.Fatal(err)
			}
			if _, err := st.AddTriage(ctx, Triage{Anomaly: a.ID, Created: t0, State: TriageAnswered, Mode: jobs.ModePilot, Verdict: VerdictWatch, Confidence: "low"}); err != nil {
				t.Fatal(err)
			}
			if past, _ := st.PastDismissals(ctx, "c1", "workload.memory-floor", engine(), "", 5); len(past) != 0 {
				t.Errorf("one triaged is given twice: %+v", past)
			}
			if past, _ := st.PastTriages(ctx, "c1", "workload.memory-floor", engine(), "", 5); len(past) != 1 || past[0].Dismissed == nil || past[0].Dismissed.ReasonKind != DismissOther {
				t.Errorf("the triage's dismissal: %+v", past)
			}
		})
	}
}

// A person's reason to dismiss reaches Wiggins with the next triage of the
// same check on the same workload, whether the anomaly was triaged or not,
// the newest five in all (MX-46).
func TestWigginsIsGivenWhyAPersonDismissed(t *testing.T) {
	ctx := context.Background()
	w := newTriage(t, nil)
	past := func(name, reason string, at time.Time) {
		t.Helper()
		f := shift
		f.Kind, f.Check = stats.FindingLevelShift, "workload.memory-floor"
		a, _, err := w.store.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: f.Check, Severity: "warning", Sentence: "Up.", Began: at, Seen: at, Looks: 1, Finding: f,
			Object: firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: name, WorkloadKind: "Deployment", WorkloadName: "query-engine"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.store.DismissAnomaly(ctx, a.ID, Dismissal{At: at.Add(time.Minute), By: "ada@example.com", ByKind: DismissedByPerson, Reason: reason, ReasonKind: DismissOther}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.store.EndAnomaly(ctx, a.ID, at.Add(time.Hour), AnomalyReturned); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 6 {
		past(fmt.Sprintf("query-engine-%d", i), fmt.Sprintf("Reason %d: %s", i, strings.Repeat("the nightly batch ", 30)), t0.Add(time.Duration(i-200)*time.Hour))
	}
	w.runner.answers = []string{`{"verdict": "watch", "reason": "Odd.", "confidence": "low"}`}
	a := w.confirm(t0.Add(time.Hour))
	got := quoted(w.runner.asked()[0].Task, "past-outcomes")
	lines := strings.Split(got, "\n")
	if len(lines) != 5 || !strings.Contains(lines[0], "Wiggins gave no verdict. A person did: dismissed it: “Reason 5: the nightly batch") || strings.Contains(got, "Reason 0:") ||
		strings.Contains(got, "ada@example.com") || len(lines[0]) > 450 {
		t.Fatalf("the past given:\n%s", got)
	}
	// One Wiggins triaged, dismissed as Expected with a word of the person's (MX-68).
	if _, err := w.w.Dismiss(ctx, a.ID, "ada", DismissNormal, "It grows with the day's load."); err != nil {
		t.Fatal(err)
	}
	b, _, _ := w.store.Anomaly(ctx, a.ID)
	if b.Dismissed == nil || b.Dismissed.Reason != "Expected for this workload: It grows with the day's load." || b.Dismissed.ReasonKind != DismissNormal {
		t.Fatalf("the dismissal: %+v", b.Dismissed)
	}
	other := b
	other.ID = "another"
	p := w.w.pastLines(ctx, &other)
	if len(p) != 5 || !p[0].reason || !strings.Contains(p[0].text, "Wiggins said watch (low confidence, pilot): Odd. A person did: dismissed it: “Expected for this workload: It grows with the day's load.”.") {
		t.Fatalf("the triage's line: %+v", p)
	}
}

// The quick reasons need no words; another does, and an unknown kind is
// refused.
func TestTheReasonsToDismiss(t *testing.T) {
	ctx := context.Background()
	w := newTriage(t, nil)
	w.runner.answers = []string{`{"verdict": "watch", "reason": "Odd.", "confidence": "low"}`}
	a := w.confirm(t0.Add(time.Hour))
	for _, kind := range []string{DismissOther, "", "boring"} {
		if _, err := w.w.Dismiss(ctx, a.ID, "ada", kind, " "); err == nil {
			t.Errorf("dismissed as %q with no words", kind)
		}
	}
	for kind, want := range map[string]string{DismissNormal: "Expected for this workload.", DismissAccepted: "Known and accepted.", DismissTooSmall: "Too small to matter."} {
		d, err := w.w.Dismiss(ctx, a.ID, "ada", kind, "")
		if err != nil || d.Reason != want || d.ReasonKind != kind {
			t.Errorf("%s: %+v %v", kind, d, err)
		}
		if _, err := w.w.Restore(ctx, a.ID, "ada"); err != nil {
			t.Fatal(err)
		}
	}
}

// Past the budget, a line with a person's reason outlives every line
// without one, older or not, and goes before the early warnings.
func TestAPersonsReasonIsCutAfterTheOtherLines(t *testing.T) {
	parts := func() packetParts {
		p := packetParts{anomaly: "check: x\n", dated: map[string][]packetLine{}, matches: map[string][]string{}}
		for i := range chartPoints {
			p.chart.points = append(p.chart.points, metrics.Point{T: t0.Add(time.Duration(i) * time.Minute), V: float64(i)})
		}
		line := func(s string, i int, reason bool) packetLine {
			return packetLine{at: t0.Add(time.Duration(i) * time.Hour), reason: reason, text: fmt.Sprintf("%s-%d %s", s, i, strings.Repeat("x", 100))}
		}
		for i := range 5 {
			p.dated["events"] = append(p.dated["events"], line("event", 10+i, false))
			// The reasons are older than every event, among outcomes without one.
			p.dated["past-outcomes"] = append(p.dated["past-outcomes"], line("past", i, i%2 == 0))
			p.dated[warningsSection] = append(p.dated[warningsSection], line("warning", i, false))
		}
		return p
	}
	some := false
	for budget := 1200; budget >= 300; budget -= 5 {
		p := fitPacket(parts(), budget)
		plain := strings.Count(p.text, "event-") + strings.Count(p.text, "past-1 ") + strings.Count(p.text, "past-3 ")
		reasons := strings.Count(p.text, "past-0 ") + strings.Count(p.text, "past-2 ") + strings.Count(p.text, "past-4 ")
		if reasons < 3 && plain > 0 {
			t.Fatalf("at %d tokens a reason was cut with %d other lines left", budget, plain)
		}
		if p.lines[warningsSection] < 5 && reasons > 0 {
			t.Fatalf("at %d tokens an early warning was cut with %d reasons left", budget, reasons)
		}
		if reasons > 0 && reasons < 3 {
			some = true
			if !strings.Contains(p.text, "past-4 ") {
				t.Fatalf("at %d tokens the newest reason went first", budget)
			}
		}
	}
	if !some {
		t.Fatal("no budget reached the reasons: the test proves nothing")
	}
}
