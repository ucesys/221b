package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/stats"
)

// heldStore is lestrade's own store with anomalies of each kind MX-70
// tells apart: one active; one rated high that ended two days ago, one
// such Wiggins dismissed and one a person dismissed; one rated medium,
// and one rated medium then high then low (a person's mark), that ended
// an hour ago.
func heldStore(t *testing.T, now time.Time) *lestrade.Memory {
	t.Helper()
	m := lestrade.NewMemory()
	ctx := context.Background()
	add := func(id, level string, began, ended time.Time, d *lestrade.Dismissal) {
		t.Helper()
		obj := firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "web", Name: id, WorkloadKind: "Deployment", WorkloadName: id}
		confirmed := began.Add(5 * time.Minute)
		a := lestrade.Anomaly{ID: id, Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.memory-floor", Severity: "warning", Sentence: id + ": up.", Object: obj,
			Finding:   stats.Finding{Kind: stats.FindingLevelShift, Object: obj, Detail: "up", Onset: began, Window: stats.Span{From: began.Add(-time.Hour), To: began}},
			Confirmed: true, ConfirmedAt: &confirmed, ConfirmedBy: lestrade.ConfirmedLasted, Began: began, Seen: began, Looks: 3, Risk: lestrade.Risk{Level: level, Reason: "It leaks."}}
		if !ended.IsZero() {
			a.Ended, a.EndedReason = &ended, lestrade.AnomalyReturned
		}
		if _, _, err := m.RaiseAnomaly(ctx, a); err != nil {
			t.Fatal(err)
		}
		if d != nil {
			if done, err := m.DismissAnomaly(ctx, id, *d); err != nil || !done {
				t.Fatal(done, err)
			}
		}
	}
	long, lately := now.Add(-2*24*time.Hour), now.Add(-time.Hour)
	add("active", lestrade.RiskMedium, now.Add(-30*time.Minute), time.Time{}, nil)
	add("high-past", lestrade.RiskHigh, long.Add(-time.Hour), long, nil)
	add("high-wiggins", lestrade.RiskHigh, long.Add(-time.Hour), long, &lestrade.Dismissal{At: long, By: lestrade.WigginsName, ByKind: lestrade.DismissedByWiggins, Reason: "A rollout."})
	add("high-person", lestrade.RiskHigh, lately.Add(-time.Hour), lately, &lestrade.Dismissal{At: lately, By: "ops@corp.example", ByKind: lestrade.DismissedByPerson, Reason: "Accepted."})
	add("medium-past", lestrade.RiskMedium, lately.Add(-time.Hour), lately, nil)
	add("marked", lestrade.RiskMedium, lately.Add(-time.Hour), lately, nil)
	for _, level := range []string{lestrade.RiskHigh, lestrade.RiskLow} {
		if err := m.SetAnomalyRisk(ctx, "marked", lestrade.Risk{Level: level, Reason: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// MX-70 (the owner, December 21, 2026): "High risk anomaly should stay in
// Needs attention even after it's back to normal until 'Dismissed'". An
// anomaly rated high at any look needs attention after it ended, however
// long ago, and after Wiggins dismissed it, until a person dismisses it;
// one rated medium leaves Needs attention when it ends. Each row says
// whether it is active or past, and its highest risk; the home page lists
// the active ones first, each item saying whether it is past.
func TestAHighAnomalyNeedsAttentionUntilAPersonDismissesItMX70(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Observations = Observations{Anomalies: heldStore(t, now)}
		o.AlertHistory = alerthistory.NewMemory()
	})
	base := srv.URL + "/api/v1/observability/anomalies"
	byID := func(q string) map[string]anomalyRow {
		t.Helper()
		code, a, b := askAnomalies(t, ops, base+q)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", q, code, b)
		}
		out := map[string]anomalyRow{}
		for _, r := range a.Anomalies {
			out[r.AnomalyID] = r
		}
		return out
	}
	needs := func(rows map[string]anomalyRow) string {
		var out []string
		for _, id := range []string{"active", "high-past", "high-wiggins", "high-person", "medium-past", "marked"} {
			if r, ok := rows[id]; ok && r.NeedsAttention {
				out = append(out, id)
			}
		}
		return fmt.Sprint(out)
	}
	// By default: what holds, and the high ones no person dismissed.
	rows := byID("")
	if got := fmt.Sprint(len(rows), " ", needs(rows)); got != "4 [active high-past high-wiggins marked]" {
		t.Fatalf("listed by default: %s, %v", got, rows)
	}
	if r := rows["active"]; !r.Active || r.PeakRisk != lestrade.RiskMedium {
		t.Errorf("the active one: active %v, peak %q", r.Active, r.PeakRisk)
	}
	if r := rows["high-past"]; r.Active || r.Ended == nil || r.State != lestrade.AnomalyReturned || r.PeakRisk != lestrade.RiskHigh || r.Dismissed != nil {
		t.Errorf("the past high one: %+v", r)
	}
	if r := rows["high-wiggins"]; r.Dismissed == nil || !r.Dismissed.ByWiggins || !r.NeedsAttention {
		t.Errorf("the high one Wiggins dismissed: %+v", r)
	}
	// Its last rating low, a person's mark, its peak still high.
	if r := rows["marked"]; r.Risk == nil || r.Risk.Level != lestrade.RiskLow || r.PeakRisk != lestrade.RiskHigh || r.Active {
		t.Errorf("the marked one: risk %+v, peak %q", r.Risk, r.PeakRisk)
	}
	// With the day's ended and the dismissed: the medium one ended and the
	// one a person dismissed are listed, needing nobody.
	rows = byID("?all=1&dismissed=1")
	if got := needs(rows); got != "[active high-past high-wiggins marked]" {
		t.Fatalf("needing attention, with all=1&dismissed=1: %s", got)
	}
	for _, id := range []string{"high-person", "medium-past"} {
		if r, ok := rows[id]; !ok || r.NeedsAttention || r.Active {
			t.Errorf("%s: listed %v, %+v", id, ok, r)
		}
	}

	// The home page: the active one first, then the past ones; each says
	// whether it is past.
	a, _ := askAttention(t, ops, srv.URL)
	var got []string
	for _, it := range a.Anomalies.Items {
		got = append(got, fmt.Sprintf("%s:%v", it.ID, it.Past))
	}
	if a.Anomalies.Count != 4 || len(got) != 4 || got[0] != "active:false" || got[1] != "high-past:true" && got[1] != "high-wiggins:true" && got[1] != "marked:true" {
		t.Fatalf("the home page's anomalies: %d %v", a.Anomalies.Count, got)
	}
}

// The drawer reads an ended anomaly with the same fields, so it can offer
// Dismiss (MX-70).
func TestAnEndedAnomalysDrawerSaysItIsPastMX70(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	srv, ops, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Observations = Observations{Anomalies: heldStore(t, now)}
		o.AlertHistory = alerthistory.NewMemory()
	})
	resp, b := send(t, ops, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/high-past", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	for _, want := range []string{`"active":false`, `"peakRisk":"high"`, `"needsAttention":true`} {
		if !strings.Contains(b, want) {
			t.Errorf("the drawer lacks %s: %s", want, b)
		}
	}
}
