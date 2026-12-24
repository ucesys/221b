package timeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/views"
)

// The design's day (docs/observability.md, "The incident timeline"),
// leak-day's, ending at the zero: 18:00 here, so the moments read as the
// design's do.
var (
	zero  = time.Date(2026, 12, 4, 18, 0, 0, 0, time.UTC)
	gib   = float64(int64(1) << 30)
	trend = zero.Add(-(6*time.Hour + 50*time.Minute)) // 11:10
	oom2  = zero.Add(-(time.Hour + 35*time.Minute))   // 16:25
	alert = zero.Add(-(time.Hour + 33*time.Minute))   // 16:27
)

const cluster = "lakehouse-prod"

// engine is the StatefulSet of the design's day.
var engine = firetest.Object{Cluster: cluster, Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}

// anomalyStore is part B's AnomalyStore, as its Memory store answers
// Between, until the join: the anomalies and trends seeded.
type anomalyStore struct{ list []lestrade.Anomaly }

func (a *anomalyStore) Anomalies(context.Context, lestrade.AnomalyQuery) ([]lestrade.Anomaly, error) {
	return a.list, nil
}
func (a *anomalyStore) Anomaly(_ context.Context, id string) (lestrade.Anomaly, bool, error) {
	for _, x := range a.list {
		if x.ID == id {
			return x, true, nil
		}
	}
	return lestrade.Anomaly{}, false, nil
}
func (a *anomalyStore) EndAnomaly(context.Context, string, time.Time, string) (bool, error) {
	return false, nil
}
func (a *anomalyStore) Between(_ context.Context, c string, objs []firetest.Object, from, to time.Time) ([]lestrade.Anomaly, error) {
	var out []lestrade.Anomaly
	for _, x := range a.list {
		if x.Cluster == c && !x.Began.Before(from.Add(-24*time.Hour)) && !x.Began.After(to) {
			out = append(out, x)
		}
	}
	return out, nil
}

// profileReader is part B's Reader until the join: the executors' memory
// saws every 20 minutes.
type profileReader struct{}

func (profileReader) Profile(_ context.Context, _ string, key, metric string, obj firetest.Object) (stats.Profile, bool, error) {
	if key == "workload.memory-floor" && obj.Name == "engine-executor" {
		return stats.Profile{Object: obj, CatalogueKey: key, Metric: metric, Kind: stats.ProfileOscillating, Cycle: 20 * time.Minute}, true, nil
	}
	return stats.Profile{}, false, nil
}
func (profileReader) Of(context.Context, string, firetest.Object) ([]stats.Profile, error) {
	return nil, nil
}
func (profileReader) Watched(context.Context, string) (int, *profiles.Pass, error) {
	return 0, nil, nil
}

var _ profiles.Reader = profileReader{}

// day is the design's day: the simulator with leak-day running at its
// start (its release Secrets and pods in the cluster), the console's cache
// of it, the store asked as the console or as a grant, and the 221B
// records the live run cannot make seeded in Memory stores: the trend
// raised at 11:10, the pod alert at 16:27.
type day struct {
	svc       *Service
	anomalies *anomalyStore
	client    *metrics.Client
	cache     *kube.Cluster
	history   *alerthistory.Memory
}

func newDay(t *testing.T) *day {
	t.Helper()
	now := func() time.Time { return zero }
	p, err := promsim.New(promsim.Options{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start("leak-day", zero); err != nil {
		t.Fatal(err)
	}
	cl := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 6, Now: now, Prometheus: p}))
	t.Cleanup(cl.Close)
	cache, err := kube.New(&rest.Config{Host: cl.URL}, kube.Options{Name: cluster, Mode: kube.ModeURL, SecretsRead: true, HealthInterval: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cache.RunWatches(ctx)
	for deadline := time.Now().Add(15 * time.Second); !cache.Complete(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the cache was not listed")
		}
	}
	store := httptest.NewServer(p)
	t.Cleanup(store.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: store.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	client := metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, now)
	// The 221B records.
	history := alerthistory.NewMemorySince(zero.Add(-48 * time.Hour))
	if err := history.Look(ctx, cluster, alert, func([]alerthistory.Alert) alerthistory.Changes {
		return alerthistory.Changes{Begin: []alerthistory.Alert{{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "analytics", Name: "engine-executor-2", Severity: views.SevFailed, Reason: "OOMKilled", Message: "Back-off restarting failed container executor"}}}
	}); err != nil {
		t.Fatal(err)
	}
	limit := stats.Limit{Value: 8 * gib, Text: "the container's memory limit"}
	anomalies := &anomalyStore{list: []lestrade.Anomaly{{
		ID: "11111111-2222-4333-8444-555555555555", Number: 12, Cluster: cluster, Kind: lestrade.AlertKindTrend, Check: "workload.memory-floor", Severity: "warning",
		Sentence: "engine-executor: the memory floor reaches the 8 GiB limit in 5 to 7 hours.", Object: engine, Began: trend, Seen: zero,
		Finding: stats.Finding{Kind: stats.FindingRisingFloor, Check: "workload.memory-floor", Object: engine, Metric: "container_memory_working_set_bytes",
			Query:  `sum by (pod) (container_memory_working_set_bytes{namespace="analytics", pod=~"engine-executor-[0-9]+", container!="", container!="POD"})`,
			Window: stats.Span{From: trend.Add(-2 * time.Hour), To: trend}, Onset: zero.Add(-(8*time.Hour + 48*time.Minute)),
			Slope: &stats.Slope{PerHour: 0.6 * gib, Low: 0.5 * gib, High: 0.7 * gib}, Limit: &limit,
			Arrives: &stats.Span{From: trend.Add(5 * time.Hour), To: trend.Add(7 * time.Hour)}, Peers: &stats.Peers{Of: 6, Showing: 6, Words: "on all 6 replicas"}, Severity: "warning"},
	}}}
	svc := New(Options{
		Cache:       func(string) (platform.Source, bool) { return cache, true },
		History:     history.Between,
		Anomalies:   anomalies,
		Profiles:    profileReader{},
		RankChanges: stats.RankChanges,
		Store: func(context.Context, string) (time.Duration, clusteralerts.Store) {
			return 30 * time.Second, clusteralerts.Store{}
		},
		Reach: func(ctx context.Context, _ string) *metrics.Reach { return client.Fresh().Reach(ctx, nil) },
		Now:   now,
	})
	return &day{svc: svc, anomalies: anomalies, client: client, cache: cache, history: history}
}

// as is the store asked through a grant's scoper.
func (d *day) as(t *testing.T, g promscope.Grant) firetest.Querier {
	t.Helper()
	sc, err := promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	return firetest.Bind(d.client, sc)
}

var consoleGrant = promscope.Grant{All: true, Nodes: true, Volumes: true}

func everyone(firetest.Object) bool { return true }

// line is a line as the test reads it: the time of day, its kind, what it
// says and where it is from.
func line(e Event) string {
	return fmt.Sprintf("%s  %-14s %s (%s)", e.At.Format("15:04"), e.Kind, e.Text, e.Source)
}

// TestTheDesignsDayInOrderMX16: over leak-day, with the 221B records
// seeded, the timeline of analytics/engine-executor from 09:00 to 18:00
// lists the design's seven moments in order, each with its source, and
// beside them the cluster's own alert, which decision 27 adds.
func TestTheDesignsDayInOrderMX16(t *testing.T) {
	d := newDay(t)
	req := Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero}
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, req)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ans.Events {
		got = append(got, line(e))
	}
	want := []string{
		"09:10  change         Helm release engine revision 41 deployed (chart engine 4.1.0) (221B record)",
		"09:12  metric         Memory floor of StatefulSet engine-executor starts rising, on all 6 replicas (Prometheus)",
		"11:10  trend          Trend A-12 raised: reaches the 8 GiB limit in 5 to 7 hours (Observability)",
		"16:25  kubernetes     engine-executor-2 restarted, reason OOMKilled (kube-state-metrics)",
		"16:2?  metric         engine_query_duration_seconds p99 of StatefulSet engine-executor doubles (Prometheus)",
		"16:27  alert          Alert: engine-executor-2, OOMKilled (Kubernetes)",
		"16:27  cluster-alert  Prometheus alert ExecutorRestarting firing on engine-executor-2 (Prometheus)",
		"17:00  kubernetes     engine-executor-4 restarted, reason OOMKilled (kube-state-metrics)",
		"17:02  cluster-alert  Prometheus alert ExecutorRestarting firing on engine-executor-4 (Prometheus)",
	}
	matches := len(got) == len(want)
	for i := 0; matches && i < len(want); i++ {
		w := want[i]
		if strings.HasPrefix(w, "16:2?") {
			// The latency's onset is within the minute after the restart
			// at the store's 30 s, before the alert.
			matches = (strings.HasPrefix(got[i], "16:25") || strings.HasPrefix(got[i], "16:26")) && got[i][5:] == w[5:]
			continue
		}
		matches = got[i] == w
	}
	if !matches {
		t.Fatalf("got\n%s\nwant\n%s\ncut %v", strings.Join(got, "\n"), strings.Join(want, "\n"), ans.Cut)
	}
	if len(ans.Cut) != 0 {
		t.Errorf("cut: %v", ans.Cut)
	}
	// Each with its record or where it opens.
	for _, e := range ans.Events {
		if e.Object.Cluster != cluster {
			t.Errorf("%s: of cluster %q", line(e), e.Object.Cluster)
		}
		switch e.Kind {
		case KindTrend, KindAlert, KindChange:
			if e.Ref == "" || e.Link == "" {
				t.Errorf("%s: ref %q link %q", line(e), e.Ref, e.Link)
			}
		case KindKubernetes, KindClusterAlert:
			if !e.About || e.Link == "" {
				t.Errorf("%s: about %v link %q", line(e), e.About, e.Link)
			}
		}
	}
	if l := ans.Events[0].Link; l != "#/c/lakehouse-prod/helm/analytics/engine" {
		t.Errorf("the release's link %s", l)
	}
	if l := ans.Events[2].Link; l != "#/observability/timeline/11111111-2222-4333-8444-555555555555" {
		t.Errorf("the trend's link %s", l)
	}
	// The chart: the floors of the earliest metric moment, the trend's,
	// with its limit, shaded from its onset to the end; the changes, what
	// Kubernetes saw, the trend and the alerts as marks (MX-74). Its title
	// names the metric and the object, the line under it the namespace
	// (MX-76).
	ch := ans.Chart
	if ch == nil || ch.State != metrics.ChartReady || ch.Title != "Memory of StatefulSet engine-executor, lowest value in each 20 minutes" || ch.Subtitle != "analytics · 6 replicas" || ch.Unit != metrics.UnitBytes {
		t.Fatalf("chart %+v", ch)
	}
	pods, limits := 0, 0
	for _, s := range ch.Series {
		switch s.Role {
		case metrics.RoleUse:
			pods++
		case metrics.RoleLimit:
			limits++
			if s.Points[0].V != 8*gib {
				t.Errorf("the limit line at %v", s.Points[0].V)
			}
		}
	}
	if pods != 6 || limits != 1 || !strings.Contains(ch.Queries[0], "min_over_time((sum by (pod) (container_memory_working_set_bytes") || !strings.Contains(ch.Queries[0], "[20m:30s]") {
		t.Errorf("%d lines, %d limits: %v", pods, limits, ch.Queries)
	}
	// The store's reach: before the window (the store keeps 15 days).
	if ans.Reach == nil || ans.Reach.From.After(req.From) || ch.Reach == nil {
		t.Errorf("reach %+v, the chart's %+v", ans.Reach, ch.Reach)
	}
	if ans.Shaded == nil || !ans.Shaded.From.Equal(zero.Add(-(8*time.Hour + 48*time.Minute))) || !ans.Shaded.To.Equal(zero) {
		t.Errorf("shaded %+v", ans.Shaded)
	}
	var marks []string
	for _, m := range ans.Marks {
		marks = append(marks, m.At.Format("15:04")+" "+m.Kind)
	}
	if want := []string{"09:10 change", "11:10 trend", "16:25 kubernetes", "16:27 alert", "16:27 cluster-alert", "17:00 kubernetes", "17:02 cluster-alert"}; !slices.Equal(marks, want) {
		t.Errorf("marks %v, want %v", marks, want)
	}
	// Show: the changes, which a restart is not, what Kubernetes saw, the
	// alerts, the anomalies.
	for show, want := range map[string][]string{ShowChanges: {KindChange}, "kubernetes": {KindKubernetes, KindKubernetes}, ShowAlerts: {KindAlert, KindClusterAlert, KindClusterAlert}, ShowAnomalies: {KindMetric, KindTrend, KindMetric}} {
		r := req
		r.Show = show
		a, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, r)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []string
		for _, e := range a.Events {
			kinds = append(kinds, e.Kind)
		}
		if !slices.Equal(kinds, want) {
			t.Errorf("%s: %v", show, kinds)
		}
	}
}

// Two findings with the same onset, the leak's trend toward its limit and
// its rising floor as Lestrade raises them: the chart is the first metric
// line's, whichever the store lists first (the browser tests found no
// chart once the leak was raised).
func TestTheChartIsTheFirstMetricLinesWhenTwoShareAnOnset(t *testing.T) {
	d := newDay(t)
	floor := d.anomalies.list[0]
	toward := floor
	toward.ID, toward.Check = "00000000-2222-4333-8444-555555555555", "workload.memory"
	toward.Finding.Kind, toward.Finding.Check = stats.FindingTrendToLimit, "workload.memory"
	for _, list := range [][]lestrade.Anomaly{{toward, floor}, {floor, toward}} {
		d.anomalies.list = list
		req := Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero}
		ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, req)
		if err != nil {
			t.Fatal(err)
		}
		var first *Event
		for i := range ans.Events {
			if ans.Events[i].Kind == KindMetric {
				first = &ans.Events[i]
				break
			}
		}
		if first == nil {
			t.Fatal("no metric line")
		}
		if ans.Chart == nil || ans.Chart.State != metrics.ChartReady || ans.Shaded == nil || ans.Shaded.Ref != first.Ref {
			t.Fatalf("listed %s first: the first line %q (%s), chart %+v, shaded %+v", list[0].ID, first.Text, first.Ref, ans.Chart, ans.Shaded)
		}
	}
}

// TestTheTimelineIsTheViewersOwn: a person of another namespace may not
// open the executors' timeline; the whole cluster's shows them none of
// analytics, from the store (their scoper) or from the console's records
// (May); the console's catalogue-only read leaves the application's
// histograms out.
func TestTheTimelineIsTheViewersOwn(t *testing.T) {
	d := newDay(t)
	webOnly := func(o firetest.Object) bool { return o.Kind != "" && o.Namespace == "web" }
	v := Viewer{Querier: d.as(t, promscope.Grant{Namespaces: []string{"web"}}), May: webOnly}
	req := Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero}
	if _, err := d.svc.Build(context.Background(), v, req); !errors.Is(err, ErrNotYours) {
		t.Fatalf("another namespace's object: %v", err)
	}
	if _, err := d.svc.Build(context.Background(), Viewer{Querier: v.Querier}, req); !errors.Is(err, ErrNotYours) {
		t.Fatalf("no May: %v", err)
	}
	req.Object = firetest.Object{}
	ans, err := d.svc.Build(context.Background(), v, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ans.Events {
		if e.Object.Namespace == "analytics" || strings.Contains(e.Text, "engine") {
			t.Errorf("shown to a viewer of web: %s", line(e))
		}
	}
	// The console sees the whole cluster's.
	all, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, req)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range all.Events {
		if e.Object.Namespace == "analytics" {
			n++
		}
	}
	// The day's but the latency's: the whole cluster has no application
	// histograms of its own.
	if n != 8 {
		t.Errorf("the console's whole cluster has %d lines of analytics", n)
	}
	// Catalogue only: no application histogram is read.
	req.Object, req.CatalogueOnly = engine, true
	ans, err = d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ans.Events {
		if strings.Contains(e.Text, "engine_query_duration_seconds") {
			t.Errorf("an application's metric read with the catalogue only: %s", line(e))
		}
	}
}

// TestAWindowIsAtMostAWeek: the window and Show are checked; a source that
// cannot be read is cut, saying so, and the rest still answers.
func TestAWindowIsAtMostAWeek(t *testing.T) {
	svc := New(Options{})
	v := Viewer{May: everyone}
	for _, r := range []Request{
		{Cluster: cluster, From: zero, To: zero},
		{Cluster: cluster, From: zero.Add(-8 * 24 * time.Hour), To: zero},
	} {
		if _, err := svc.Build(context.Background(), v, r); !errors.Is(err, ErrWindow) {
			t.Errorf("%v: %v", r, err)
		}
	}
	if _, err := svc.Build(context.Background(), v, Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero, Show: "most"}); !errors.Is(err, ErrShow) {
		t.Error("an unknown show")
	}
	failing := New(Options{History: func(context.Context, string, time.Time, time.Time) ([]alerthistory.Alert, error) {
		return nil, errors.New("the database is away")
	}})
	ans, err := failing.Build(context.Background(), Viewer{May: everyone}, Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(ans.Cut, func(c string) bool { return strings.Contains(c, "the history of alerts: the database is away") }) ||
		!slices.ContainsFunc(ans.Cut, func(c string) bool { return strings.Contains(c, "the cluster's store") }) || ans.Events == nil {
		t.Fatalf("%+v", ans)
	}
}

// TestTheOrderOfOneMinute: at the same minute a change comes before what
// Kubernetes saw, a metric, what the watch raised, an alert and a case,
// then by object (decision 28); more than 200 lines are cut, and said.
func TestTheOrderOfOneMinute(t *testing.T) {
	at := zero.Add(-time.Hour)
	es := []Event{
		{At: at.Add(50 * time.Second), Kind: KindCase, Object: firetest.Object{Name: "a"}},
		{At: at.Add(40 * time.Second), Kind: KindClusterAlert, Object: firetest.Object{Name: "a"}},
		{At: at.Add(30 * time.Second), Kind: KindAlert, Object: firetest.Object{Name: "a"}},
		{At: at.Add(20 * time.Second), Kind: KindEarlyWarning, Object: firetest.Object{Name: "a"}},
		{At: at.Add(15 * time.Second), Kind: KindMetric, Object: firetest.Object{Name: "b"}},
		{At: at.Add(10 * time.Second), Kind: KindMetric, Object: firetest.Object{Name: "a"}},
		{At: at.Add(5 * time.Second), Kind: KindKubernetes, Object: firetest.Object{Name: "a"}},
		{At: at.Add(59 * time.Second), Kind: KindChange, Object: firetest.Object{Name: "z"}},
		{At: at.Add(-time.Second), Kind: KindCase, Object: firetest.Object{Name: "z"}},
	}
	b := &building{events: es}
	var got []string
	for _, e := range b.ordered() {
		got = append(got, e.Kind+":"+e.Object.Name)
	}
	want := []string{"case:z", "change:z", "kubernetes:a", "metric:a", "metric:b", "early-warning:a", "alert:a", "cluster-alert:a", "case:a"}
	if !slices.Equal(got, want) {
		t.Fatalf("%v\nwant %v", got, want)
	}
	var many []alerthistory.Alert
	for i := range MaxLines + 5 {
		many = append(many, alerthistory.Alert{ID: fmt.Sprint(i), Cluster: cluster, Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "web", Name: fmt.Sprintf("p-%03d", i), Severity: views.SevFailed, Began: zero.Add(-time.Duration(i+1) * time.Second)})
	}
	svc := New(Options{History: func(context.Context, string, time.Time, time.Time) ([]alerthistory.Alert, error) { return many, nil }})
	ans, err := svc.Build(context.Background(), Viewer{May: everyone}, Request{Cluster: cluster, From: zero.Add(-time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Events) != MaxLines || !slices.ContainsFunc(ans.Cut, func(c string) bool { return strings.HasPrefix(c, "5 more lines") }) {
		t.Fatalf("%d lines, cut %v", len(ans.Events), ans.Cut)
	}
}

// --- A window with no metric finding (MX-44) ---

// overviewOf builds the timeline of an object over a quiet hour of leak-day, two
// hours before its release, as the console sees it.
func overviewOf(t *testing.T, d *day, o firetest.Object) Answer {
	t.Helper()
	o.Cluster = cluster
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, Object: o, From: zero.Add(-11 * time.Hour), To: zero.Add(-10 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ans.Events {
		if e.Kind == KindMetric {
			t.Fatalf("the quiet hour has a metric finding: %s", line(e))
		}
	}
	return ans
}

// TestAWindowWithNoFindingHasTheObjectsOwnCharts: with no metric finding
// in the window a pod and a workload are charted by their memory, then
// their vCPU; a node by its available memory and vCPU; a claim by its
// space used, each as the drawers ask them, unshaded, and the answer says
// what it shows (MX-44). Until then it was the vCPU alone, unexplained.
func TestAWindowWithNoFindingHasTheObjectsOwnCharts(t *testing.T) {
	d := newDay(t)
	node := ""
	for _, n := range d.cache.Objects("nodes", "") {
		node = n.(*corev1.Node).Name
		break
	}
	// A claim some pod mounts: the store has its space.
	res, err := d.as(t, consoleGrant).Query(context.Background(), "kubelet_volume_stats_used_bytes", zero)
	if err != nil || len(res.Series) == 0 {
		t.Fatalf("no claim in the store: %v", err)
	}
	claim := res.Series[0].Labels["namespace"] + "/" + res.Series[0].Labels["persistentvolumeclaim"]
	ns, name, _ := strings.Cut(claim, "/")
	for _, tc := range []struct {
		object firetest.Object
		words  string
		charts []string
		query  string
	}{
		{firetest.Object{Kind: "Pod", Namespace: "analytics", Name: "engine-executor-1"}, "No metric finding in this window: memory of analytics/engine-executor-1, with its vCPU below.", []string{"memory", "cpu"},
			`sum(container_memory_working_set_bytes{namespace="analytics",pod="engine-executor-1",container!="",container!="POD"})`},
		{engine, "No metric finding in this window: memory of StatefulSet analytics/engine-executor, with its vCPU below.", []string{"memory", "cpu"}, `container_memory_working_set_bytes{namespace="analytics"`},
		{firetest.Object{Kind: "Node", Name: node}, "No metric finding in this window: available memory of node " + node + ", with its vCPU below.", []string{"memory-available", "cpu"}, `node_memory_MemAvailable_bytes{instance=~`},
		{firetest.Object{Kind: "PersistentVolumeClaim", Namespace: ns, Name: name}, "No metric finding in this window: space used of volume claim " + claim + ".", []string{"space"}, `max(kubelet_volume_stats_used_bytes{namespace=`},
	} {
		ans := overviewOf(t, d, tc.object)
		if ans.Chart == nil {
			t.Errorf("%s %s: no chart: %q", tc.object.Kind, tc.object.Name, ans.NoChart)
			continue
		}
		got := []string{ans.Chart.Key}
		for _, m := range ans.More {
			got = append(got, m.Key)
		}
		if !slices.Equal(got, tc.charts) || ans.ChartWords != tc.words || ans.NoChart != "" || ans.Shaded != nil {
			t.Errorf("%s %s: charts %v, %q, %q, shaded %v", tc.object.Kind, tc.object.Name, got, ans.ChartWords, ans.NoChart, ans.Shaded)
		}
		if ans.Chart.State != metrics.ChartReady || !strings.Contains(ans.Chart.Queries[0], tc.query) {
			t.Errorf("%s %s: %s %s %v", tc.object.Kind, tc.object.Name, ans.Chart.State, ans.Chart.Message, ans.Chart.Queries)
		}
	}
}

// A window with a finding has its chart alone, as before, and no words of
// its own; its restarts and the other moments are the marks either way.
func TestAWindowWithAFindingIsItsChartAlone(t *testing.T) {
	d := newDay(t)
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Chart == nil || ans.Chart.Key != "finding" || len(ans.More) != 0 || ans.ChartWords != "" || ans.NoChart != "" || ans.Shaded == nil {
		t.Fatalf("chart %+v, more %d, %q %q", ans.Chart, len(ans.More), ans.ChartWords, ans.NoChart)
	}
	// The hour of the first restart: the trend's onset is before it, so no
	// finding begins here unless another series moved; its restart is a mark.
	d.anomalies.list[0].Began = oom2.Add(-10 * time.Minute)
	d.svc.o.RankChanges = func(_, _ []metrics.Series, _ time.Duration) []stats.Change { return nil }
	pod := firetest.Object{Cluster: cluster, Kind: "Pod", Namespace: "analytics", Name: "engine-executor-2"}
	ans, err = d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, Object: pod, From: oom2.Add(-30 * time.Minute), To: oom2.Add(30 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if ans.Chart == nil || ans.Chart.Key != "memory" || len(ans.More) != 1 || !strings.HasSuffix(ans.ChartWords, ": memory of analytics/engine-executor-2, with its vCPU below.") {
		t.Fatalf("chart %+v, %q %q", ans.Chart, ans.ChartWords, ans.NoChart)
	}
	if !slices.ContainsFunc(ans.Marks, func(e Event) bool {
		return e.Kind == KindKubernetes && strings.Contains(e.Text, "restarted, reason OOMKilled")
	}) {
		t.Errorf("its restart is no mark: %+v", ans.Marks)
	}
}

// With nothing to draw the answer says why, in one line: no store, the
// whole cluster's included (it has charts of its own since MX-72), a node
// of no address, a kind with no charts, a window before the store's data,
// an object the store knows nothing of.
func TestATimelineWithNoChartSaysWhy(t *testing.T) {
	d := newDay(t)
	q := d.as(t, consoleGrant)
	for name, tc := range map[string]struct {
		object firetest.Object
		q      firetest.Querier
		from   time.Time
		want   string
	}{
		"no store":              {engine, nil, zero.Add(-time.Hour), "No chart: the cluster's store cannot be asked."},
		"the cluster, no store": {firetest.Object{}, nil, zero.Add(-time.Hour), "No chart: the cluster's store cannot be asked."},
		"a node not listed":     {firetest.Object{Kind: "Node", Name: "gone-1"}, q, zero.Add(-time.Hour), "No chart: the cluster lists no address of node gone-1 now"},
		"a kind not charted":    {firetest.Object{Kind: "Namespace", Name: "web"}, q, zero.Add(-time.Hour), "No chart: the console charts pods, workloads, nodes and volume claims, and this is a Namespace."},
		"before the store's":    {engine, q, zero.Add(-40 * 24 * time.Hour), "No chart: the cluster's store holds data from "},
		"nothing in the store":  {firetest.Object{Kind: "Pod", Namespace: "web", Name: "never-ran-0"}, q, zero.Add(-time.Hour), "No chart: the cluster's store holds no memory or vCPU of web/never-ran-0 in this window."},
		"no claim in the store": {firetest.Object{Kind: "PersistentVolumeClaim", Namespace: "web", Name: "never-was"}, q, zero.Add(-time.Hour), "No chart: the cluster's store holds no space used of volume claim web/never-was in this window."},
	} {
		v := Viewer{May: everyone}
		if tc.q != nil {
			v.Querier = tc.q
		}
		ans, err := d.svc.Build(context.Background(), v, Request{Cluster: cluster, Object: tc.object, From: tc.from, To: tc.from.Add(time.Hour)})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ans.Chart != nil || len(ans.More) != 0 || ans.ChartWords != "" || !strings.HasPrefix(ans.NoChart, tc.want) || strings.Contains(ans.NoChart, "\n") {
			t.Errorf("%s: %q, chart %+v", name, ans.NoChart, ans.Chart)
		}
	}
}

// A person's charts are asked with their own rights: one whose scoper
// refuses what is charted is told so, and sees no series.
func TestTheObjectsOwnChartsAreTheViewers(t *testing.T) {
	d := newDay(t)
	v := Viewer{Querier: d.as(t, promscope.Grant{Namespaces: []string{"web"}}), May: everyone}
	for _, o := range []firetest.Object{engine, {Kind: "Node", Name: d.cache.Objects("nodes", "")[0].(*corev1.Node).Name}} {
		ans, err := d.svc.Build(context.Background(), v, Request{Cluster: cluster, Object: o, From: zero.Add(-11 * time.Hour), To: zero.Add(-10 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		if ans.Chart != nil || !strings.HasPrefix(ans.NoChart, "No chart: ") {
			t.Errorf("%s: drawn for a viewer of web: %+v %q", o.Kind, ans.Chart, ans.NoChart)
		}
	}
}

// cutStore answers every range cut.
type cutStore struct{ firetest.Querier }

func (c cutStore) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	res, err := c.Querier.QueryRange(ctx, q, r)
	res.Cut = []string{"the answer was cut to 250000 points"}
	return res, err
}

// A timeline drawn from answers that were cut says which, so that a
// restart that is missing is not taken for none.
func TestATimelineSaysWhatWasCut(t *testing.T) {
	d := newDay(t)
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: cutStore{d.as(t, consoleGrant)}, May: everyone}, Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"part of the restarts in kube-state-metrics", "part of why containers stopped", "part of the nodes' conditions", "part of Prometheus' alerts"} {
		if !slices.ContainsFunc(ans.Cut, func(c string) bool {
			return strings.HasPrefix(c, what) && strings.Contains(c, "(the answer was cut to 250000 points)")
		}) {
			t.Errorf("%s: not said in %v", what, ans.Cut)
		}
	}
}
