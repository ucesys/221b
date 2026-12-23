package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/roles"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/timeline"
	"github.com/ucesys/221b/server/internal/watson"
)

// --- Observability › Timeline's API (Phase 14 M3, MX-16) ---

// leakTrend is leak-day's trend, as part B's store keeps it, until the
// join: its finding's onset at 09:12, raised at 11:10.
var leakTrend = lestrade.Anomaly{
	ID: "22222222-3333-4444-8555-666666666666", Cluster: clusters.LocalID, Kind: lestrade.AlertKindTrend, Check: "workload.memory-floor", Severity: "warning",
	Object: firetest.Object{Cluster: clusters.LocalID, Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"},
	Began:  leakDayZero.Add(-(6*time.Hour + 50*time.Minute)),
	Finding: stats.Finding{Kind: stats.FindingRisingFloor, Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes",
		Query: `sum by (pod) (container_memory_working_set_bytes{namespace="analytics", pod=~"engine-executor-[0-9]+", container!="", container!="POD"})`,
		Onset: leakDayZero.Add(-(8*time.Hour + 48*time.Minute)), Limit: &stats.Limit{Value: 8 << 30}},
}

type trendStore struct{ list []lestrade.Anomaly }

func (s trendStore) Anomalies(context.Context, lestrade.AnomalyQuery) ([]lestrade.Anomaly, error) {
	return s.list, nil
}
func (s trendStore) Anomaly(_ context.Context, id string) (lestrade.Anomaly, bool, error) {
	for _, a := range s.list {
		if a.ID == id {
			return a, true, nil
		}
	}
	return lestrade.Anomaly{}, false, nil
}
func (trendStore) EndAnomaly(context.Context, string, time.Time, string) (bool, error) {
	return false, nil
}
func (s trendStore) Between(context.Context, string, []firetest.Object, time.Time, time.Time) ([]lestrade.Anomaly, error) {
	return s.list, nil
}

// withTimeline gives the console the Timeline over its local cluster's
// cache, the trend, and A's statistics.
func withTimeline(local func() platform.Source, ev lestrade.Evidence) func(*Options) {
	return func(o *Options) {
		store := trendStore{list: []lestrade.Anomaly{leakTrend}}
		o.Timeline = &TimelineOptions{Anomalies: store, Evidence: ev, Builder: timeline.New(timeline.Options{
			Cache:       func(string) (platform.Source, bool) { return local(), true },
			Anomalies:   store,
			RankChanges: stats.RankChanges,
			Now:         o.Now,
		})}
	}
}

func askTimeline(t *testing.T, c *http.Client, url string) (int, timelineAnswer, string) {
	t.Helper()
	resp, body := send(t, c, http.MethodGet, url, "")
	var a timelineAnswer
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
	}
	return resp.StatusCode, a, body
}

func timelineLines(a timelineAnswer) string {
	var out []string
	for _, e := range a.Events {
		out = append(out, e.At.UTC().Format("15:04")+" "+e.Kind+" "+e.Text)
	}
	return strings.Join(out, "\n")
}

// TestTheTimelineAsTheirsMX16: the executors' day for a SuperAdmin, with
// the store's lines and the trend; a Viewer of web may not open it, and
// the whole cluster's shows them nothing of analytics; ?anomaly= opens on
// the trend's object and window; what is not a window is refused.
func TestTheTimelineAsTheirsMX16(t *testing.T) {
	var local *source
	srv, clk, local := ownSetup(t, nil, 0, withTimeline(func() platform.Source { return local }, nil))
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	path := "/api/v1/observability/timeline?cluster=local&object=StatefulSet/analytics/engine-executor&from=" + leakDayZero.Add(-9*time.Hour).Format(time.RFC3339) + "&to=" + leakDayZero.Format(time.RFC3339)
	code, a, body := askTimeline(t, admin, srv.URL+path)
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	got := timelineLines(a)
	for _, want := range []string{"09:12 metric Memory floor of StatefulSet engine-executor starts rising", "11:10 trend Trend raised", "16:25 kubernetes engine-executor-2 restarted, reason OOMKilled",
		"16:27 cluster-alert Prometheus alert ExecutorRestarting firing on engine-executor-2", "17:00 kubernetes engine-executor-4 restarted, reason OOMKilled", "p99 of StatefulSet engine-executor doubles"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if a.Object == nil || a.Object.Name != "engine-executor" || a.Show != "everything" || a.Chart == nil || a.Chart.State != metrics.ChartReady || a.Shaded == nil || len(a.Marks) == 0 {
		t.Fatalf("%+v", a)
	}
	// The trend's own window.
	code, a, body = askTimeline(t, admin, srv.URL+"/api/v1/observability/timeline?anomaly="+leakTrend.ID)
	if code != http.StatusOK || a.Object == nil || a.Object.Name != "engine-executor" || !a.From.Equal(leakTrend.Finding.Onset.Add(-2*time.Hour)) || !a.To.Equal(clk.now().Truncate(time.Second)) {
		t.Fatalf("by the anomaly: %d %+v %s", code, a, body)
	}
	// A window with no metric finding: the object's memory, then its vCPU,
	// and what they are (MX-44); the trend's day has neither.
	quiet := "/api/v1/observability/timeline?cluster=local&object=Pod/analytics/engine-executor-1&from=" + leakDayZero.Add(-11*time.Hour).Format(time.RFC3339) + "&to=" + leakDayZero.Add(-10*time.Hour).Format(time.RFC3339)
	code, a, body = askTimeline(t, admin, srv.URL+quiet)
	if code != http.StatusOK || a.Chart == nil || a.Chart.Key != "memory" || a.Chart.State != metrics.ChartReady || len(a.More) != 1 || a.More[0].Key != "cpu" || a.Shaded != nil ||
		a.ChartWords != "No metric finding in this window: memory of analytics/engine-executor-1, with its vCPU below." || a.NoChart != "" {
		t.Fatalf("a window with no finding: %d %s", code, body)
	}
	// The whole cluster's own, its memory then its vCPU (MX-72).
	if code, a, body := askTimeline(t, admin, srv.URL+"/api/v1/observability/timeline?cluster=local"); code != http.StatusOK || a.Chart == nil || a.Chart.Title != "Memory of the cluster" || len(a.More) != 1 || a.More[0].Title != "vCPU of the cluster" || a.NoChart != "" {
		t.Fatalf("the whole cluster: %d %s", code, body)
	}
	// What is not a timeline.
	for q, want := range map[string]int{
		"?cluster=local&object=StatefulSet/engine-executor":                        http.StatusBadRequest,
		"?cluster=local&from=yesterday":                                            http.StatusBadRequest,
		"?cluster=local&from=2026-11-01T00:00:00Z&to=2026-11-30T00:00:00Z":         http.StatusBadRequest,
		"?cluster=local&show=most":                                                 http.StatusBadRequest,
		"?object=Node/n1":                                                          http.StatusBadRequest,
		"?cluster=elsewhere":                                                       http.StatusNotFound,
		"?anomaly=33333333-0000-4000-8000-000000000000":                            http.StatusNotFound,
		"?cluster=local&object=Node/n1&from=2026-11-30T12:00:00Z&to=1796066000000": http.StatusOK,
	} {
		if code, _, body := askTimeline(t, admin, srv.URL+"/api/v1/observability/timeline"+q); code != want {
			t.Errorf("%s: %d, want %d: %s", q, code, want, body)
		}
	}
	// A Viewer of web: not the executors, and nothing of analytics in the
	// whole cluster's.
	srv, clk, local = ownSetup(t, map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true, "pods/analytics": true}, 0,
		withTimeline(func() platform.Source { return local }, nil))
	clk.set(leakDayZero.Add(30 * time.Minute))
	viewer := signIn(t, srv, "viewer@corp.example")
	if code, _, body := askTimeline(t, viewer, srv.URL+path); code != http.StatusForbidden {
		t.Fatalf("a Viewer of web: %d %s", code, body)
	}
	code, a, body = askTimeline(t, viewer, srv.URL+"/api/v1/observability/timeline?cluster=local&from="+leakDayZero.Add(-9*time.Hour).Format(time.RFC3339)+"&to="+leakDayZero.Format(time.RFC3339))
	if code != http.StatusOK || strings.Contains(body, "analytics") || strings.Contains(body, "engine") {
		t.Fatalf("the whole cluster for a Viewer of web: %d %s", code, timelineLines(a))
	}
	// With metrics off the store is not asked, and the answer says why, once.
	srv, clk, local = ownSetup(t, nil, 0, withTimeline(func() platform.Source { return local }, nil), func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: false}) })
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin = signIn(t, srv, "ops@corp.example")
	if code, a, body := askTimeline(t, admin, srv.URL+"/api/v1/observability/timeline?cluster=local"); code != http.StatusOK || len(a.Cut) != 1 || !strings.Contains(a.Cut[0], "the cluster's store: metrics are off") {
		t.Fatalf("metrics off: %d %s", code, body)
	}
	// An object's window says why it has no chart (MX-44).
	if code, a, body := askTimeline(t, admin, srv.URL+path); code != http.StatusOK || a.Chart != nil || !strings.HasPrefix(a.NoChart, "No chart: metrics are off") {
		t.Fatalf("metrics off, an object: %d %s", code, body)
	}
}

// TestTheTimelinesLinesOfTheSeventhList: each line says its severity and
// the word it was read from (MX-75), the cluster's own alerts are marks
// (MX-74), and nothing is said of the alerts already active when the
// window starts, even with no history of alerts to read (MX-73).
func TestTheTimelinesLinesOfTheSeventhList(t *testing.T) {
	var local *source
	srv, clk, local := ownSetup(t, nil, 0, withTimeline(func() platform.Source { return local }, nil))
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	path := "/api/v1/observability/timeline?cluster=local&object=StatefulSet/analytics/engine-executor&from=" + leakDayZero.Add(-9*time.Hour).Format(time.RFC3339) + "&to=" + leakDayZero.Format(time.RFC3339)
	resp, body := send(t, admin, http.MethodGet, srv.URL+path, "")
	if resp.StatusCode != http.StatusOK || strings.Contains(body, `"already"`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	type line struct {
		Kind, Text, Severity, SeverityWord string
	}
	var a struct{ Events, Marks []line }
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatal(err)
	}
	restarts, alerts := 0, 0
	for _, e := range a.Events {
		switch e.Kind {
		case timeline.KindKubernetes:
			restarts++
			if e.Severity != timeline.SeverityHigh || e.SeverityWord != "OOMKilled" {
				t.Errorf("%s: %q (%q)", e.Text, e.Severity, e.SeverityWord)
			}
		case timeline.KindClusterAlert:
			alerts++
			if e.Severity == "" || !strings.HasSuffix(e.SeverityWord, " (Prometheus)") {
				t.Errorf("%s: %q (%q)", e.Text, e.Severity, e.SeverityWord)
			}
		case timeline.KindChange, timeline.KindMetric:
			if e.Severity != "" || e.SeverityWord != "" {
				t.Errorf("%s: %q (%q)", e.Text, e.Severity, e.SeverityWord)
			}
		}
	}
	marked := 0
	for _, m := range a.Marks {
		if m.Kind == timeline.KindClusterAlert {
			marked++
		}
	}
	if restarts != 2 || alerts != 2 || marked != alerts {
		t.Errorf("%d restarts, %d alerts, %d marked", restarts, alerts, marked)
	}
}

// evidenceRecorder is part E's Evidence until the join.
type evidenceRecorder struct {
	mu     sync.Mutex
	cases  []string
	charts []casework.EvidenceChartInput
	asked  bool
}

func (e *evidenceRecorder) Snapshot(ctx context.Context, q firetest.Querier, caseKey string, charts []casework.EvidenceChartInput) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cases = append(e.cases, caseKey)
	e.charts = append(e.charts, charts...)
	if q != nil {
		_, err := q.Query(ctx, "up", time.Time{})
		e.asked = err == nil
	}
	return nil
}

// readyCharts is a Builder of a window with no finding, its charts ready.
type readyCharts []string

func (r readyCharts) Build(_ context.Context, _ timeline.Viewer, req timeline.Request) (timeline.Answer, error) {
	var out []metrics.ChartAnswer
	for _, k := range r {
		out = append(out, metrics.ChartAnswer{Chart: metrics.Chart{Key: k}, State: metrics.ChartReady})
	}
	return timeline.Answer{Request: req, Chart: &out[0], More: out[1:]}, nil
}

// TestAddTheTimelineToACaseMX16: *Add to case* adds the ordered list as an
// internal note where the cases' rights let the person work the case, and
// keeps the chart as its evidence through their own Querier; refused, it
// keeps nothing; both are audited.
func TestAddTheTimelineToACaseMX16(t *testing.T) {
	clk := &ownClock{t: leakDayZero.Add(30 * time.Minute)}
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
	if _, err := repo.Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: store.URL}, 0); err != nil {
		t.Fatal(err)
	}
	src := &source{Source: fake.New("n1"), logs: map[string][]string{}}
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "analytics"}})
	hash, _ := auth.HashPassword("correct horse battery staple")
	var auditOut lockedBuffer
	log := audit.New(audit.Options{Out: &auditOut})
	svc, err := auth.New(auth.Config{Mode: auth.ModeLocal, Local: []auth.LocalUser{
		{Username: "vera", Name: "Vera", Groups: []string{"web-readers"}, PasswordHash: hash},
		{Username: "sam", Name: "Sam", Roles: []string{"superAdmin"}, PasswordHash: hash},
	}, LocalGroups: []auth.LocalGroup{{Name: "web-readers", Role: roles.Viewer, Namespaces: []string{"web", "analytics"}}}, SessionIdle: 30 * time.Minute, SessionMax: 2 * time.Hour}, quietLog(), log, nil)
	if err != nil {
		t.Fatal(err)
	}
	kinds := jobs.NewRegistry()
	js := jobs.New(jobs.Options{Kinds: kinds, Logger: quietLog()})
	t.Cleanup(js.Stop)
	cw := casework.New(casework.Options{Jobs: js, Logger: quietLog(), Audit: log})
	t.Cleanup(cw.Stop)
	kinds.Register(cw.Kind())
	shared := settings.NewService(context.Background(), &settings.Memory{}, settings.Default, quietLog(), nil)
	ev := &evidenceRecorder{}
	o := Options{Store: live.New(src, live.Options{}), Cluster: src, Settings: shared, Auth: svc, Audit: log, Logger: quietLog(), Jobs: js, Casework: cw, CardRoles: []roles.ID{roles.Admin},
		Metrics: metrics.New(metrics.Options{Enabled: true, Repo: repo, Limits: metrics.Limits{CacheFor: -1}, Now: clk.now}), Now: clk.now, UI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("app")) })}
	withTimeline(func() platform.Source { return src }, ev)(&o)
	srv := httptest.NewServer(New(o))
	t.Cleanup(srv.Close)
	vera, sam := signIn(t, srv, "vera"), signIn(t, srv, "sam")
	if resp, body := send(t, sam, "POST", srv.URL+casework.Prefix, `{"title": "The executors restart", "cluster": "local", "resource": "analytics/StatefulSet/engine-executor", "priority": 2}`); resp.StatusCode != http.StatusCreated {
		t.Fatalf("a case: %d %s", resp.StatusCode, body)
	}
	body := `{"cluster": "local", "object": "StatefulSet/analytics/engine-executor", "from": "` + leakDayZero.Add(-9*time.Hour).Format(time.RFC3339) + `", "to": "` + leakDayZero.Format(time.RFC3339) + `", "case": "C-1"}`
	// A Viewer may not work the case: nothing is kept.
	if resp, b := send(t, vera, "POST", srv.URL+"/api/v1/observability/timeline/case", body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a Viewer: %d %s", resp.StatusCode, b)
	}
	if len(ev.cases) != 0 {
		t.Fatal("a refused add kept the chart")
	}
	// The SuperAdmin adds it.
	resp, b := send(t, sam, "POST", srv.URL+"/api/v1/observability/timeline/case", body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(b, `"case":"C-1"`) || !strings.Contains(b, `"charts":1`) {
		t.Fatalf("added: %d %s", resp.StatusCode, b)
	}
	if len(ev.cases) != 1 || ev.cases[0] != "C-1" || len(ev.charts) != 1 || !ev.asked {
		t.Fatalf("evidence %+v", ev)
	}
	c := ev.charts[0]
	if c.Reason != casework.EvidenceTimeline || c.Object.Name != "engine-executor" || c.AlertHistoryID != leakTrend.ID || c.By == "" || len(c.Chart.Lines) == 0 || !c.From.Equal(leakDayZero.Add(-9*time.Hour)) {
		t.Fatalf("chart %+v", c)
	}
	if !strings.Contains(c.Chart.Lines[0].Query, "min_over_time((sum by (pod) (container_memory_working_set_bytes") {
		t.Errorf("kept as narrowed or as something else: %s", c.Chart.Lines[0].Query)
	}
	// A window with no finding: the object's charts that have a series are
	// kept, here its memory alone (MX-44); then both, where both have.
	quiet := `{"cluster": "local", "object": "Pod/analytics/engine-executor-1", "from": "` + leakDayZero.Add(-11*time.Hour).Format(time.RFC3339) + `", "to": "` + leakDayZero.Add(-10*time.Hour).Format(time.RFC3339) + `", "case": "C-1"}`
	for i, want := range []string{`"charts":1`, `"charts":2`} {
		if i == 1 {
			o.Timeline.Builder = readyCharts{"memory", "cpu"}
		}
		if resp, b := send(t, sam, "POST", srv.URL+"/api/v1/observability/timeline/case", quiet); resp.StatusCode != http.StatusOK || !strings.Contains(b, want) {
			t.Fatalf("a window with no finding added: %d %s, want %s", resp.StatusCode, b, want)
		}
	}
	if len(ev.charts) != 4 || ev.charts[1].Chart.Key != "memory" || ev.charts[2].Chart.Key != "memory" || ev.charts[3].Chart.Key != "cpu" || ev.charts[1].AlertHistoryID != "" {
		t.Fatalf("evidence of a window with no finding: %+v", ev.charts)
	}
	resp, b = send(t, sam, "GET", srv.URL+casework.Prefix+"/C-1", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(b, "Timeline of StatefulSet analytics/engine-executor on local") || !strings.Contains(b, "engine-executor-2 restarted, reason OOMKilled") {
		t.Fatalf("the case's note: %s", b)
	}
	// No such case; not a case; not JSON.
	for in, want := range map[string]int{
		strings.Replace(body, "C-1", "C-9", 1): http.StatusNotFound,
		strings.Replace(body, "C-1", "x", 1):   http.StatusBadRequest,
		`{"case": "C-1", "colour": "blue"}`:    http.StatusBadRequest,
	} {
		if resp, b := send(t, sam, "POST", srv.URL+"/api/v1/observability/timeline/case", in); resp.StatusCode != want {
			t.Errorf("%s: %d %s", in, resp.StatusCode, b)
		}
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/v1/observability/timeline/case", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "text/plain")
	if r, err := sam.Do(req); err != nil || r.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("not JSON: %v %v", r, err)
	}
	// Both audited.
	out := auditOut.String()
	if !strings.Contains(out, `"action":"timeline.add-to-case"`) || !strings.Contains(out, `"outcome":"denied"`) || !strings.Contains(out, "lines, 1 charts") {
		t.Errorf("audit: %s", out)
	}
}

// TestTheWholeClustersTimelineMX47: over a window that starts with the
// executors' alert firing, Changes has no restart and Kubernetes has them;
// what the console did is there for who may see what it was done to, and
// what was done to nothing it knows only for who may see the record: a
// SuperAdmin, as the audit log is. Since MX-73 the answer says nothing of
// the alerts already active when the window starts.
func TestTheWholeClustersTimelineMX47(t *testing.T) {
	var local *source
	timelined := func(o *Options) {
		act := func(words string, on ...firetest.Object) planned.Act {
			return planned.Act{Change: planned.Change{Kind: planned.KindWatsonCommand, Words: "Watson: " + words, Began: leakDayZero.Add(-time.Hour)}, Objects: on}
		}
		o.Timeline = &TimelineOptions{Anomalies: trendStore{}, Builder: timeline.New(timeline.Options{
			Cache: func(string) (platform.Source, bool) { return local, true },
			Acted: func(context.Context, string, time.Time, time.Time) ([]planned.Act, error) {
				return []planned.Act{
					act("kubectl delete pod shop -n web", firetest.Object{Cluster: clusters.LocalID, Kind: "Pod", Namespace: "web", Name: "shop"}),
					act("kubectl rollout restart statefulset engine-executor -n analytics", firetest.Object{Cluster: clusters.LocalID, Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}),
					act("kubectl annotate storageclass fast tier=1"),
				}, nil
			},
			Now: o.Now,
		})}
	}
	from := oom2.Add(3 * time.Minute)
	path := "/api/v1/observability/timeline?cluster=local&from=" + from.Format(time.RFC3339) + "&to=" + leakDayZero.Format(time.RFC3339)
	srv, clk, local := ownSetup(t, nil, 0, timelined)
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	code, a, body := askTimeline(t, admin, srv.URL+path)
	if code != http.StatusOK || strings.Contains(body, `"already"`) {
		t.Fatalf("%d %s", code, body)
	}
	got := timelineLines(a)
	for _, want := range []string{"change Watson: kubectl delete pod shop -n web", "change Watson: kubectl rollout restart statefulset engine-executor -n analytics", "change Watson: kubectl annotate storageclass fast tier=1"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if a.Events[0].Link == "" || !strings.Contains(body, "#/observability/activity/audit?") {
		t.Errorf("no link to the record: %+v", a.Events[0])
	}
	for show, want := range map[string]string{"changes": "change", "kubernetes": "kubernetes"} {
		code, a, body := askTimeline(t, admin, srv.URL+path+"&show="+show)
		if code != http.StatusOK || len(a.Events) == 0 {
			t.Fatalf("%s: %d %s", show, code, body)
		}
		for _, e := range a.Events {
			if e.Kind != want {
				t.Errorf("%s has %s %s", show, e.Kind, e.Text)
			}
		}
	}
	// A Viewer of web: its own alert, its own change, no record.
	srv, clk, local = ownSetup(t, map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true, "pods/analytics": true}, 0, timelined)
	clk.set(leakDayZero.Add(30 * time.Minute))
	viewer := signIn(t, srv, "viewer@corp.example")
	code, a, body = askTimeline(t, viewer, srv.URL+path)
	if code != http.StatusOK || len(a.Events) != 1 ||
		a.Events[0].Text != "Watson: kubectl delete pod shop -n web" || a.Events[0].Link != "" || strings.Contains(body, "storageclass") || strings.Contains(body, "engine") {
		t.Fatalf("a Viewer of web: %d %s", code, body)
	}
}

// TestAWatsonCommandOnAnyObjectOfANamespaceMX49: Watson's commands as the
// audit log records them, read by the Tracker. A Viewer of web sees those
// on a ConfigMap and a Secret of web, with no link, and not one on a
// ConfigMap of analytics or on the namespace itself; a SuperAdmin sees them
// all, with their links. A value set on a Secret is never in the answer,
// nor a command Watson does not run.
func TestAWatsonCommandOnAnyObjectOfANamespaceMX49(t *testing.T) {
	var local *source
	var events []audit.Event
	for i, line := range []string{
		"kubectl annotate configmap shop-config -n web note=v2 --overwrite",
		"kubectl annotate secret shop-db -n web --overwrite password=hunter2",
		"kubectl label configmap engine-config -n analytics team=red",
		"kubectl label namespace web team=red",
		"kubectl create secret generic shop-key --from-literal=key=hunter2 -n web",
	} {
		// Newest first, as the log gives them, and as Watson records them.
		events = append([]audit.Event{{Time: leakDayZero.Add(-time.Hour + time.Duration(i)*time.Minute), Action: watson.ActionApprove, Cluster: clusters.LocalID,
			Who: audit.Who{Subject: "ops", Name: "ops"}, Outcome: audit.OutcomeOK, Detail: "command=" + strconv.Quote(watson.MaskLine(line))}}, events...)
	}
	timelined := func(o *Options) {
		tr := planned.New(planned.Options{Audit: func(context.Context) ([]audit.Event, error) { return events, nil }, Now: o.Now})
		o.Timeline = &TimelineOptions{Anomalies: trendStore{}, Builder: timeline.New(timeline.Options{
			Cache: func(string) (platform.Source, bool) { return local, true },
			Acted: tr.Acted,
			Now:   o.Now,
		})}
	}
	from := oom2.Add(3 * time.Minute)
	path := "/api/v1/observability/timeline?cluster=local&show=changes&from=" + from.Format(time.RFC3339) + "&to=" + leakDayZero.Format(time.RFC3339)
	lines := func(a timelineAnswer) []string {
		var out []string
		for _, e := range a.Events {
			if strings.HasPrefix(e.Text, "Watson: ") {
				out = append(out, e.Text+" | "+e.Link)
			}
		}
		return out
	}
	srv, clk, local := ownSetup(t, nil, 0, timelined)
	clk.set(leakDayZero.Add(30 * time.Minute))
	admin := signIn(t, srv, "ops@corp.example")
	code, a, body := askTimeline(t, admin, srv.URL+path)
	audited := "#/observability/activity/audit?action=watson.approve&cluster=local&q="
	want := []string{
		"Watson: kubectl annotate configmap shop-config -n web note=v2 --overwrite | " + audited + "kubectl+annotate+configmap+shop-config+-n+web+note%3Dv2+--overwrite",
		"Watson: kubectl annotate secret shop-db --overwrite password=*** -n web | " + audited + "kubectl+annotate+secret+shop-db+-n+web+--overwrite",
		"Watson: kubectl label configmap engine-config -n analytics team=red | " + audited + "kubectl+label+configmap+engine-config+-n+analytics+team%3Dred",
		"Watson: kubectl label namespace web team=red | " + audited + "kubectl+label+namespace+web+team%3Dred",
	}
	if got := lines(a); code != http.StatusOK || strings.Join(got, "\n") != strings.Join(want, "\n") || strings.Contains(body, "hunter2") || strings.Contains(body, "shop-key") {
		t.Fatalf("a SuperAdmin: %d\n%s\nwant\n%s\n%s", code, strings.Join(got, "\n"), strings.Join(want, "\n"), body)
	}
	// A Viewer of web.
	srv, clk, local = ownSetup(t, map[string]bool{"pods/": true, "pods/default": true, "pods/kube-system": true, "pods/analytics": true}, 0, timelined)
	clk.set(leakDayZero.Add(30 * time.Minute))
	viewer := signIn(t, srv, "viewer@corp.example")
	code, a, body = askTimeline(t, viewer, srv.URL+path)
	want = []string{
		"Watson: kubectl annotate configmap shop-config -n web note=v2 --overwrite | ",
		"Watson: kubectl annotate secret shop-db --overwrite password=*** -n web | ",
	}
	if got := lines(a); code != http.StatusOK || strings.Join(got, "\n") != strings.Join(want, "\n") || strings.Contains(body, "hunter2") || strings.Contains(body, "engine-config") ||
		strings.Contains(body, "namespace web") || strings.Contains(body, "activity/audit") {
		t.Fatalf("a Viewer of web: %d\n%s\nwant\n%s\n%s", code, strings.Join(got, "\n"), strings.Join(want, "\n"), body)
	}
	var on []string
	for _, e := range a.Events {
		if strings.HasPrefix(e.Text, "Watson: ") && e.Object != nil {
			on = append(on, e.Object.Kind+" "+e.Object.Namespace+"/"+e.Object.Name)
		}
	}
	if strings.Join(on, ", ") != "ConfigMap web/shop-config, Secret web/shop-db" {
		t.Errorf("the lines' objects: %v", on)
	}
}
