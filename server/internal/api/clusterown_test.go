package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// --- The cluster's own alerts under Observability › Alerts (Phase 14 M3, MX-27) ---

// leakDayZero is when the tests' leak-day ends.
var leakDayZero = time.Date(2026, 11, 30, 18, 0, 0, 0, time.UTC)

// oom2 is when leak-day's engine-executor-2 is killed for memory, and its
// rule ExecutorRestarting fires two minutes later.
var oom2 = leakDayZero.Add(-(time.Hour + 35*time.Minute))

type ownClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *ownClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *ownClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// ownSetup is a console whose local cluster's source is a simulated
// Prometheus running leak-day, at a direct address, on one clock; the
// cluster has the namespace analytics too, and its source's last test
// says the store keeps retention.
func ownSetup(t *testing.T, deny map[string]bool, retention time.Duration, mods ...func(*Options)) (*httptest.Server, *ownClock, *source) {
	t.Helper()
	clk := &ownClock{t: oom2.Add(3 * time.Minute)}
	p, err := promsim.New(promsim.Options{Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("leak-day", leakDayZero); err != nil {
		t.Fatal(err)
	}
	store := httptest.NewServer(p)
	t.Cleanup(store.Close)
	repo := metrics.NewMemoryRepo()
	src := metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: store.URL}
	saved, err := repo.Save(context.Background(), src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if retention > 0 {
		if err := repo.NoteTest(context.Background(), clusters.LocalID, saved.Version, metrics.LastTest{At: clk.now(), OK: true, RetentionSeconds: int64(retention / time.Second), ScrapeIntervalSeconds: 30}); err != nil {
			t.Fatal(err)
		}
	}
	all := append([]func(*Options){func(o *Options) {
		o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: repo, Limits: metrics.Limits{CacheFor: -1}, Now: clk.now})
		o.Now = clk.now
	}}, mods...)
	srv, _, _, _, local, _ := multiSetupWith(t, "ops@corp.example", deny, all...)
	local.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "analytics"}})
	return srv, clk, local
}

// ownAnswer reads the alerts of every cluster and keeps the cluster's own.
func ownAnswer(t *testing.T, c *http.Client, url string) (alertsAnswer, []alertEntry) {
	t.Helper()
	resp, body := send(t, c, http.MethodGet, url, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %s", resp.Status, body)
	}
	var a alertsAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	var own []alertEntry
	for _, e := range a.Alerts {
		if e.Kind == "prometheus" {
			own = append(own, e)
		}
	}
	return a, own
}

// TestTheClustersOwnAlertUnderAlerts (MX-27): the simulated store's firing
// rule, leak-day's ExecutorRestarting, is a row of the Alerts' answer as
// the cluster's own, now; a Viewer of another namespace does not get it,
// and one of analytics does.
func TestTheClustersOwnAlertUnderAlerts(t *testing.T) {
	srv, _, _ := ownSetup(t, nil, 15*24*time.Hour)
	admin := signIn(t, srv, "ops@corp.example")
	a, own := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts")
	if len(own) != 1 {
		t.Fatalf("%d of the cluster's own: %+v", len(own), a)
	}
	e := own[0]
	if e.Cluster != clusters.LocalID || e.Reason != "ExecutorRestarting" || e.ObjectKind != "Pod" || e.Namespace != "analytics" || e.Name != "engine-executor-2" ||
		e.Severity != "warning" || e.Message != "An engine executor is restarting." || e.Began == nil || !e.Began.Equal(oom2) || e.ID != "" || e.Row != nil ||
		e.Own == nil || e.Own.Rule != "ExecutorRestarting" || e.Own.Labels["pod"] != "engine-executor-2" || e.Own.Description == "" || !strings.HasPrefix(e.Key, "prometheus:ExecutorRestarting:") {
		t.Fatalf("%+v %+v", e, e.Own)
	}
	if st := a.Clusters[0].Own; st == nil || st.State != OwnRead || st.Since == nil {
		t.Fatalf("its state %+v", st)
	}
	// One cluster's answer has it too.
	if _, own := ownAnswer(t, admin, srv.URL+"/api/v1/alerts"); len(own) != 1 {
		t.Fatalf("the cluster's answer: %d", len(own))
	}
	// A Viewer of web only (analytics refused as the others): none of it.
	srv, _, _ = ownSetup(t, map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true, "pods/analytics": true}, 15*24*time.Hour)
	viewer := signIn(t, srv, "viewer@corp.example")
	a, own = ownAnswer(t, viewer, srv.URL+"/api/v1/observability/alerts")
	if len(own) != 0 {
		t.Fatalf("a Viewer of another namespace got %+v", own)
	}
	if st := a.Clusters[0].Own; st == nil || st.State != OwnRead {
		t.Fatalf("the viewer's state %+v", st)
	}
}

// TestAViewerOfTheNamespaceGetsTheClustersOwnAlert: one who may see
// analytics alone gets it, with its words.
func TestAViewerOfTheNamespaceGetsTheClustersOwnAlert(t *testing.T) {
	srv, _, _ := ownSetup(t, map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true, "pods/web": true}, 0)
	viewer := signIn(t, srv, "viewer@corp.example")
	if _, own := ownAnswer(t, viewer, srv.URL+"/api/v1/observability/alerts"); len(own) != 1 || own[0].Message == "" {
		t.Fatalf("a Viewer of analytics: %+v", own)
	}
}

// TestTheClustersOwnAlertAsOf (MX-27): As of a past moment it is shown from
// ALERTS, when nothing fires now; before the store's reach the answer says
// that moment is gone, and asks the store nothing.
func TestTheClustersOwnAlertAsOf(t *testing.T) {
	srv, clk, _ := ownSetup(t, nil, 24*time.Hour, func(o *Options) { o.AlertHistory = nil })
	admin := signIn(t, srv, "ops@corp.example")
	clk.set(leakDayZero.Add(30 * time.Minute))
	if _, own := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts"); len(own) != 0 {
		t.Fatalf("firing at the end: %+v", own)
	}
	// As of needs the history of alerts; the cluster's own alerts are read
	// from the store whatever it keeps.
	srv, clk, _ = ownSetup(t, nil, 24*time.Hour, withAlertHistory(alerthistory.NewMemorySince(leakDayZero.Add(-48*time.Hour))))
	admin = signIn(t, srv, "ops@corp.example")
	clk.set(leakDayZero.Add(30 * time.Minute))
	at := oom2.Add(3 * time.Minute).Format(time.RFC3339)
	a, own := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts?asOf="+at)
	if len(own) != 1 || own[0].Name != "engine-executor-2" || own[0].Began == nil || !own[0].Began.Equal(oom2) {
		t.Fatalf("as of %s: %+v", at, own)
	}
	if a.ActiveNow == nil || *a.ActiveNow != 0 {
		t.Fatalf("active now %v", a.ActiveNow)
	}
	// As of the second restart, engine-executor-4's.
	at = leakDayZero.Add(-time.Hour + 3*time.Minute).Format(time.RFC3339)
	if _, own := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts?asOf="+at); len(own) != 1 || own[0].Name != "engine-executor-4" {
		t.Fatalf("as of %s: %+v", at, own)
	}
	// Before the store's reach: gone, and said.
	at = leakDayZero.Add(-30 * time.Hour).Format(time.RFC3339)
	a, own = ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts?asOf="+at)
	if st := a.Clusters[0].Own; len(own) != 0 || st == nil || st.State != OwnTooEarly || !strings.Contains(st.Message, "keeps 24 hours of data") || st.Since == nil {
		t.Fatalf("before the reach: %+v %+v", own, st)
	}
	// With no test kept, the store's own reach says it: leak-day's store
	// holds a day.
	srv, clk, _ = ownSetup(t, nil, 0, withAlertHistory(alerthistory.NewMemorySince(leakDayZero.Add(-48*time.Hour))))
	admin = signIn(t, srv, "ops@corp.example")
	clk.set(leakDayZero.Add(30 * time.Minute))
	a, own = ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts?asOf="+at)
	if st := a.Clusters[0].Own; len(own) != 0 || st == nil || st.State != OwnTooEarly || !strings.Contains(st.Message, "holds data from") || st.Since == nil || st.Since.After(leakDayZero.Add(-23*time.Hour)) {
		t.Fatalf("before the store's reach: %+v %+v", own, st)
	}
	if _, own := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts?asOf="+oom2.Add(3*time.Minute).Format(time.RFC3339)); len(own) != 1 {
		t.Fatalf("within the reach: %+v", own)
	}
}

// TestNoClustersOwnAlertsWithoutMetrics: with metrics off or no source the
// cluster says so and nothing is asked; a console that reads no metrics
// says nothing of them.
func TestNoClustersOwnAlertsWithoutMetrics(t *testing.T) {
	srv, _, _ := ownSetup(t, nil, 0, func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: false}) })
	admin := signIn(t, srv, "ops@corp.example")
	a, own := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts")
	if st := a.Clusters[0].Own; len(own) != 0 || st == nil || st.State != OwnOff || !strings.Contains(st.Message, "metrics are off") {
		t.Fatalf("metrics off: %+v %+v", own, st)
	}
	srv, _, _ = ownSetup(t, nil, 0, func(o *Options) {
		o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: metrics.NewMemoryRepo()})
	})
	admin = signIn(t, srv, "ops@corp.example")
	a, _ = ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts")
	if st := a.Clusters[0].Own; st == nil || st.State != OwnOff || !strings.Contains(st.Message, "no metrics source") {
		t.Fatalf("no source: %+v", st)
	}
	srv, _, _ = ownSetup(t, nil, 0, func(o *Options) { o.Metrics = nil })
	admin = signIn(t, srv, "ops@corp.example")
	if a, _ := ownAnswer(t, admin, srv.URL+"/api/v1/observability/alerts"); a.Clusters[0].Own != nil {
		t.Fatalf("no metrics: %+v", a.Clusters[0].Own)
	}
}
