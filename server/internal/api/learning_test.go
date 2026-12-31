package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/home"
	"github.com/ucesys/221b/server/internal/learning"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

type learnedCases map[int]casework.Completed

func (l learnedCases) Completed(_ context.Context, n int) (casework.Completed, bool, error) {
	c, ok := l[n]
	return c, ok, nil
}

// An anomaly's page names the completed cases it resembles, with their
// cause and fix, to those who read the cases, and to nobody else (MX-30).
func TestAnAnomalyNamesThePastCasesToWhoReadsThem(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	st := learning.NewMemory()
	closed := now.Add(-9 * 24 * time.Hour)
	svc := learning.New(learning.Options{Store: st, Cases: learnedCases{41: {Number: 41, Key: "C-41", Title: "The engine is killed for memory", Closed: closed,
		RCA: &casework.RCA{Cause: "Release 41 keeps every result.", Fix: "Rolled back to revision 40."}}}})
	if err := st.SetSimilar(context.Background(), "a2", []learning.Similar{{Number: 41, Score: 0.83, Shared: []string{"workload.memory-floor"}, Compared: now}}); err != nil {
		t.Fatal(err)
	}
	w := newHomeWorld(t, nil, withObservations(observations(now)), func(o *Options) { o.Learning = svc })
	read := func(who string) (anomalyView, string) {
		t.Helper()
		resp, b := send(t, signIn(t, w.srv, who), http.MethodGet, w.srv.URL+"/api/v1/observability/anomalies/a2", "")
		var v anomalyView
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil {
			t.Fatalf("%s: %s %s", who, resp.Status, b)
		}
		return v, b
	}
	for _, who := range []string{"sam", "sue"} {
		v, b := read(who)
		if len(v.SimilarCases) != 1 {
			t.Fatalf("%s: %s", who, b)
		}
		c := v.SimilarCases[0]
		if c.Case != "C-41" || c.Cause != "Release 41 keeps every result." || c.Fix != "Rolled back to revision 40." || !c.ClosedAt.Equal(closed) || len(c.Shared) != 1 || c.Shared[0].Title != "Memory floor" {
			t.Errorf("%s: %+v", who, c)
		}
	}
	if v, b := read("vera"); len(v.SimilarCases) != 0 || strings.Contains(b, "C-41") {
		t.Errorf("a Viewer, who reads no case, is told of one: %s", b)
	}
}

// What the Capacity review found to reach its limit stands under Coming
// up, for who may see the object, until the review is over a week old or
// an open trend says it (MX-31).
func TestHomeNamesTheLimitsReachedInDays(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	st := learning.NewMemory()
	find := func(ns, name string, in, ago time.Duration) learning.CapacityFinding {
		return learning.CapacityFinding{Cluster: "local", Kind: learning.CapacityTrend, Object: firetest.Object{Cluster: "local", Kind: "PersistentVolumeClaim", Namespace: ns, Name: name},
			Check: "volume.space", Now: 77 << 30, Against: 100 << 30, Unit: "bytes", PerHour: float64(7<<30) / 24, From: now.Add(in), To: now.Add(in + 12*time.Hour), Found: now.Add(-ago)}
	}
	request := find("web", "asks-much", 0, 0)
	request.Kind = learning.CapacityRequest
	day := 24 * time.Hour
	if err := st.ReplaceCapacity(context.Background(), "local", []learning.CapacityFinding{find("web", "data-0", 3*day, day), find("kube-system", "logs", 4*day, day),
		find("web", "old", 3*day, 9*day), find("web", "past", -day, 2*day), request}); err != nil {
		t.Fatal(err)
	}
	svc := learning.New(learning.Options{Store: st, Cases: learnedCases{}})
	deny := map[string]bool{"pods/": true, "pods/kube-system": true, "pods/default": true, "persistentvolumeclaims/": true, "persistentvolumeclaims/kube-system": true}
	w := newHomeWorld(t, deny, func(o *Options) { o.Learning = svc })
	a, b := askHome(t, signIn(t, w.srv, "adam"), w.srv.URL)
	var got []string
	for _, d := range a.Coming {
		if strings.HasPrefix(d.ID, "volume.space|") {
			got = append(got, d.Text)
			if d.Object == nil || d.Object.Name != "data-0" || d.Object.Kind != "PersistentVolumeClaim" || d.Note != "Space used, 7.0 GiB a day closer" || !d.At.Equal(now.Add(3*day)) {
				t.Errorf("%+v", d)
			}
		}
	}
	if !slices.Equal(got, []string{"data-0 reaches its limit"}) {
		t.Errorf("Coming up says %q: %s", got, b)
	}
	// An open trend about the object has its own line.
	o := home.Object{Kind: "PersistentVolumeClaim", Namespace: "web", Name: "data-0"}
	list := []homeDue{{Cluster: "local", Object: &o}}
	if l := notRaised(list, []home.Thing{{Cluster: "local", Objects: []home.Object{o}, Expect: &home.Expect{}}}); len(l) != 0 {
		t.Error("said twice")
	}
	if l := notRaised(list, []home.Thing{{Cluster: "other", Objects: []home.Object{o}, Expect: &home.Expect{}}, {Cluster: "local", Objects: []home.Object{o}}}); len(l) != 1 {
		t.Error("left out for another's trend, or an anomaly without one")
	}
}

// A suggested signature is listed as one that waits, with its reason; a
// SuperAdmin keeps a poor score, and nobody else may (MX-29).
func TestSuggestedSignaturesAndPoorScores(t *testing.T) {
	svc, _ := signatureService(nil)
	form := strings.Replace(apiSignatureForm, "source: operator", "source: mined from C-41", 1)
	if !strings.Contains(form, "mined from C-41") {
		form += "\nsource: mined from C-41\n"
	}
	e, err := svc.Suggest(context.Background(), form, "It is never given back.", "R-7", "Troubleshooter (AI)")
	if err != nil {
		t.Fatal(err)
	}
	srv, ops, _, auditOut, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Signatures = svc })
	base := srv.URL + "/api/v1/observability/signatures"
	row := func(c *http.Client) signatureRow {
		t.Helper()
		_, b := send(t, c, http.MethodGet, base, "")
		var a struct {
			Signatures []signatureRow `json:"signatures"`
		}
		if err := json.Unmarshal([]byte(b), &a); err != nil || len(a.Signatures) != 1 {
			t.Fatalf("%v: %s", err, b)
		}
		return a.Signatures[0]
	}
	if r := row(ops); !r.Waits || r.Suggestion != "It is never given back." || r.SuggestionRun != "R-7" || r.OriginCase != "C-41" || r.ScoresPoorly {
		t.Errorf("suggested: %+v", r)
	}
	if r := row(signIn(t, srv, "viewer@corp.example")); !r.Waits || r.Suggestion != "" || r.SuggestionRun != "" {
		t.Errorf("a Viewer, who reads no case, reads what was drawn from one: %+v", r)
	}
	score := base + "/" + e.Signature.ID + "/score"
	viewer := signIn(t, srv, "viewer@corp.example")
	if resp, b := send(t, viewer, http.MethodPost, score, "{}"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("a Viewer kept a score: %s %s", resp.Status, b)
	}
	if resp, b := send(t, ops, http.MethodPost, score, "{}"); resp.StatusCode != http.StatusOK || !strings.Contains(auditOut.String(), `"action":"signature.score"`) {
		t.Errorf("kept: %s %s", resp.Status, b)
	}
	// Dismissed, with a reason, it waits no more.
	if resp, b := send(t, ops, http.MethodPost, base+"/"+e.Signature.ID+"/state", `{"to":"`+signatures.StateRetired+`","reason":"Suggested, and not wanted: we see this already"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("dismissed: %s %s", resp.Status, b)
	}
	if r := row(ops); r.Waits || r.State != signatures.StateRetired {
		t.Errorf("dismissed: %+v", r)
	}
}

// A check people mostly dismissed on a workload is less sensitive there: a
// SuperAdmin reads the list, nobody else, and the drawer of an anomaly of
// the check there says it (Phase 14 M4).
func TestTheChecksLessSensitiveAreShown(t *testing.T) {
	ctx, now := context.Background(), time.Now().UTC().Truncate(time.Second)
	m := lestrade.NewMemory()
	raise := func(name string, ago time.Duration, dismissed bool) string {
		t.Helper()
		o := firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "web", Name: name}
		a, _, err := m.RaiseAnomaly(ctx, lestrade.Anomaly{Kind: lestrade.AlertKindAnomaly, Cluster: "local", Check: "workload.memory-floor", Severity: "warning", Sentence: "up", Object: o, Confirmed: true, Looks: 2,
			Finding: stats.Finding{Kind: stats.FindingLevelShift, Object: o, Metric: "container_memory_working_set_bytes", Value: 3 << 30, Baseline: 1 << 30, Onset: now.Add(-ago)}, Began: now.Add(-ago), Seen: now.Add(-ago)})
		if err != nil {
			t.Fatal(err)
		}
		if dismissed {
			if ok, err := m.DismissAnomaly(ctx, a.ID, lestrade.Dismissal{At: now.Add(-ago), By: "ada", ByKind: lestrade.DismissedByPerson, Reason: "x", ReasonKind: lestrade.DismissTooSmall}); !ok || err != nil {
				t.Fatal(ok, err)
			}
		}
		if _, err := m.EndAnomaly(ctx, a.ID, now.Add(-ago+time.Minute), lestrade.AnomalyReturned); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	var last string
	for i := 1; i <= 3; i++ {
		last = raise("shop", time.Duration(i)*time.Hour, true)
	}
	other := raise("cart", time.Hour, true)
	w := newHomeWorld(t, nil, func(o *Options) { o.Observations = Observations{Anomalies: m} })
	const path = "/api/v1/admin/observability/less-sensitive"
	resp, b := send(t, signIn(t, w.srv, "sam"), http.MethodGet, w.srv.URL+path, "")
	var v struct{ Checks []lessSensitive }
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil || len(v.Checks) != 1 {
		t.Fatalf("%s: %s", resp.Status, b)
	}
	if c := v.Checks[0]; c.Name != "shop" || c.Title != "Memory floor" || c.Dismissed != 3 || c.Of != 3 || c.Least != "3 GiB" || c.Waits || c.ClusterName == "" {
		t.Errorf("%+v", c)
	}
	for _, who := range []string{"sue", "adam", "vera"} {
		if resp, b := send(t, signIn(t, w.srv, who), http.MethodGet, w.srv.URL+path, ""); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %s %s", who, resp.Status, b)
		}
	}
	for id, want := range map[string]bool{last: true, other: false} {
		_, b := send(t, signIn(t, w.srv, "vera"), http.MethodGet, w.srv.URL+"/api/v1/observability/anomalies/"+id, "")
		var a anomalyView
		if err := json.Unmarshal([]byte(b), &a); err != nil || (a.LessSensitive != nil) != want {
			t.Errorf("%s: %v %s", id, err, b)
		}
	}
}
