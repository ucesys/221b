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
		ID: "11111111-2222-4333-8444-555555555555", Cluster: cluster, Kind: lestrade.AlertKindTrend, Check: "workload.memory-floor", Severity: "warning",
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
		"09:12  metric         Memory floor of engine-executor starts rising, on all 6 replicas (Prometheus)",
		"11:10  trend          Trend raised: reaches the 8 GiB limit in 5 to 7 hours (Observability)",
		"16:25  kubernetes     engine-executor-2 restarted, reason OOMKilled (kube-state-metrics)",
		"16:2?  metric         engine_query_duration_seconds p99 doubles (Prometheus)",
		"16:27  alert          Alert: engine-executor-2, OOMKilled (Observability › Alerts)",
		"16:27  cluster-alert  Prometheus alert ExecutorRestarting firing on engine-executor-2 (Prometheus alert)",
		"17:00  kubernetes     engine-executor-4 restarted, reason OOMKilled (kube-state-metrics)",
		"17:02  cluster-alert  Prometheus alert ExecutorRestarting firing on engine-executor-4 (Prometheus alert)",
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
	// Kubernetes saw and the trend as marks.
	ch := ans.Chart
	if ch == nil || ch.State != metrics.ChartReady || ch.Title != "Memory in use, lowest value in each 20 minutes" || ch.Subtitle != "engine-executor · 6 replicas" || ch.Unit != metrics.UnitBytes {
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
	if want := []string{"09:10 change", "11:10 trend", "16:25 kubernetes", "17:00 kubernetes"}; !slices.Equal(marks, want) {
		t.Errorf("marks %v, want %v", marks, want)
	}
	// Show: the changes, the alerts, the anomalies.
	for show, want := range map[string][]string{ShowChanges: {KindChange, KindKubernetes, KindKubernetes}, ShowAlerts: {KindAlert, KindClusterAlert, KindClusterAlert}, ShowAnomalies: {KindMetric, KindTrend, KindMetric}} {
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
