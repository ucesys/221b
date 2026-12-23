package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- An anomaly's chart with its usual range, and the early warnings
// beside it (MX-45) ---

// chartAnswer is the chart as the browser reads it: the answer's JSON, not
// the server's own type.
type chartAnswer struct {
	State, Message, Metric, Line, Quantity, Unit, NoUsual string
	Window                                                struct{ From, To time.Time }
	Onset                                                 time.Time
	Points                                                [][2]any
	Usual                                                 *struct {
		Low, High   float64
		Median      *float64
		Kind, Words string
	}
	Limit *struct {
		Value float64
		Text  string
	}
	Ended       *time.Time
	EndedReason string
	NoDataSince *time.Time
}

// keptProfiles is a reader of the profiles a test gives it.
type keptProfiles struct {
	profiles.Reader
	list []stats.Profile
}

func (k keptProfiles) Of(_ context.Context, cluster string, obj firetest.Object) ([]stats.Profile, error) {
	var out []stats.Profile
	for _, p := range k.list {
		if p.Object.Cluster == cluster && p.Object.Kind == obj.Kind && p.Object.Namespace == obj.Namespace && p.Object.Name == obj.Name {
			out = append(out, p)
		}
	}
	return out, nil
}

// seriesStore stands in for a Prometheus: it answers every range query
// with one series of value(t), and keeps the queries it was asked.
type seriesStore struct {
	mu      sync.Mutex
	queries []string
	value   func(query string, t time.Time) float64
	// until, when set, is the last moment the series has points: the
	// object sends nothing after it (MX-55).
	until time.Time
}

func (s *seriesStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !strings.HasSuffix(r.URL.Path, "/query_range") {
		fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		return
	}
	s.mu.Lock()
	s.queries = append(s.queries, q.Get("query"))
	s.mu.Unlock()
	at := func(name string) float64 {
		f, _ := strconv.ParseFloat(strings.TrimSuffix(q.Get(name), "s"), 64)
		return f
	}
	var pts []string
	for t := at("start"); t <= at("end"); t += at("step") {
		if !s.until.IsZero() && time.Unix(int64(t), 0).After(s.until) {
			break
		}
		pts = append(pts, fmt.Sprintf(`[%d,"%g"]`, int64(t), s.value(q.Get("query"), time.Unix(int64(t), 0))))
	}
	fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[%s]}]}}`, strings.Join(pts, ","))
}

func (s *seriesStore) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.queries...)
}

// chartWorld is a console with a stand-in store, anomalies and profiles.
func chartWorld(t *testing.T, deny map[string]bool, store *seriesStore, list []lestrade.Anomaly, kept []stats.Profile) (*httptest.Server, *httptest.Server, *http.Client) {
	t.Helper()
	prom := httptest.NewServer(store)
	t.Cleanup(prom.Close)
	repo := metrics.NewMemoryRepo()
	if _, err := repo.Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: prom.URL}, 0); err != nil {
		t.Fatal(err)
	}
	srv, c, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", deny, func(o *Options) {
		o.Metrics = metrics.New(metrics.Options{Enabled: true, Repo: repo, Limits: metrics.Limits{CacheFor: -1}})
		o.Observations = Observations{Anomalies: trendStore{list: list}, Profiles: keptProfiles{list: kept}}
	})
	return srv, prom, c
}

func askChart(t *testing.T, c *http.Client, srv *httptest.Server, id string) (int, chartAnswer, string) {
	t.Helper()
	resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/"+id+"/chart", "")
	var a chartAnswer
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &a); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
	}
	return resp.StatusCode, a, body
}

func near(a, b float64) bool { return a-b < 1e-6 && b-a < 1e-6 }

// The band and the line are one quantity, in one unit: a gauge's median
// across the pods with its percentiles, a counter's increase in an hour
// with the most it rose by in one, and a constant's furthest pod with the
// constant; the profile is the anomaly's own, its kind and the span of its
// history in words; with too little history, or no profile, there is no
// band and the answer says so (MX-45).
func TestAnAnomalysChartAndItsUsualRange(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	onset := now.Add(-time.Hour)
	shop := firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "web", Name: "shop", WorkloadKind: "Deployment", WorkloadName: "shop"}
	pod := firetest.Object{Cluster: "local", Kind: "Pod", Namespace: "web", Name: "shop-1", WorkloadKind: "Deployment", WorkloadName: "shop"}
	history := func(p stats.Profile, id string, d time.Duration) stats.Profile {
		p.ID, p.Object, p.HistoryStart, p.HistoryEnd = id, shop, now.Add(-d), now
		return p
	}
	zero := 0.0
	kept := []stats.Profile{
		// Another profile of the same object, which is not the anomaly's.
		history(stats.Profile{Kind: stats.ProfileNoisy, Low: 1, High: 2, Median: 1.5}, "p-other", 14*24*time.Hour),
		history(stats.Profile{Kind: stats.ProfileOscillating, Low: 2e9, High: 4e9, Median: 3e9}, "p-gauge", 14*24*time.Hour),
		history(stats.Profile{Kind: stats.ProfileQuietCounter, Counter: true, Low: 100, High: 220, Median: 160, MaxHourlyIncrease: 2}, "p-counter", 9*24*time.Hour),
		history(stats.Profile{Kind: stats.ProfileConstant, Counter: true, Constant: &zero}, "p-constant", 30*time.Hour),
		history(stats.Profile{Kind: stats.ProfileTooLittleHistory, Low: 2e9, High: 4e9, Median: 3e9}, "p-young", 5*time.Hour),
	}
	memory := `sum by (namespace, pod) (container_memory_working_set_bytes{namespace="web",pod=~"shop-.+"})`
	restarts := `sum by (namespace, pod) (kube_pod_container_status_restarts_total{namespace="web",pod=~"shop-.+"})`
	a := func(id, check, profile, query, metric, kind string, o firetest.Object) lestrade.Anomaly {
		return lestrade.Anomaly{ID: id, Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: check, Object: o, Confirmed: true, Began: onset.Add(10 * time.Minute), Seen: now, ProfileID: profile,
			Finding: stats.Finding{Kind: kind, Check: check, Object: o, Metric: metric, Query: query, Onset: onset, Value: 5e9, Baseline: 3e9, Limit: &stats.Limit{Value: 8 << 30, Text: "8 GiB (container memory limit)"}}}
	}
	ended := a("c-ended", "workload.memory-floor", "p-gauge", memory, "container_memory_working_set_bytes", stats.FindingLevelShift, shop)
	end := now.Add(-20 * time.Minute)
	ended.Ended = &end
	constant := a("c-constant", profiles.CheckConstantBreak, "p-constant", `minio_errors_total{namespace="web",pod=~"shop-.+"}`, "minio_errors_total", stats.FindingConstantBreak, shop)
	constant.Finding.Limit = nil
	list := []lestrade.Anomaly{
		a("c-gauge", "workload.memory-floor", "p-gauge", memory, "container_memory_working_set_bytes", stats.FindingLevelShift, pod),
		a("c-counter", "workload.restarts", "p-counter", restarts, "kube_pod_container_status_restarts_total", stats.FindingRateAboveHistory, shop),
		a("c-young", "workload.memory-floor", "p-young", memory, "container_memory_working_set_bytes", stats.FindingLevelShift, shop),
		a("c-gone", "workload.memory-floor", "p-swept", memory, "container_memory_working_set_bytes", stats.FindingLevelShift, shop),
		constant, ended,
	}
	// The counter rises by 1 an hour, and by 12 an hour from the onset.
	store := &seriesStore{value: func(q string, at time.Time) float64 {
		switch {
		case strings.Contains(q, "restarts_total"):
			v := at.Sub(now.Add(-24 * time.Hour)).Hours()
			if at.After(onset) {
				v += 11 * at.Sub(onset).Hours()
			}
			return 100 + v
		case strings.Contains(q, "minio"):
			return 7
		}
		return 3.1e9
	}}
	srv, prom, c := chartWorld(t, nil, store, list, kept)
	code, g, body := askChart(t, c, srv, "c-gauge")
	if code != http.StatusOK || g.State != "ready" || len(g.Points) < 30 {
		t.Fatalf("the gauge: %d %s", code, body)
	}
	if g.Unit != metrics.UnitBytes || g.Quantity != "level" || g.Usual == nil || g.Usual.Low != 2e9 || g.Usual.High != 4e9 || g.Usual.Median == nil || *g.Usual.Median != 3e9 ||
		g.Usual.Words != "oscillating, from 14 days" || g.NoUsual != "" || g.Limit == nil || g.Limit.Value != 8<<30 {
		t.Errorf("the gauge's usual range: %s", body)
	}
	if !g.Onset.Equal(onset) || !g.Window.From.Equal(onset.Add(-2*time.Hour)) || g.Window.To.Before(now) {
		t.Errorf("the gauge's window: %+v, onset %s", g.Window, g.Onset)
	}
	if q := store.asked()[0]; !strings.HasPrefix(q, "quantile(0.5, ") && !strings.HasPrefix(q, "quantile (0.5, ") || !strings.Contains(q, "avg_over_time(container_memory_working_set_bytes{") || !strings.Contains(q, "[5m]") {
		t.Errorf("the gauge is not read as its profile was worked out: %s", q)
	}
	// The counter: what it rose by in each hour, not its running total.
	code, n, body := askChart(t, c, srv, "c-counter")
	if code != http.StatusOK || n.State != "ready" || n.Quantity != "hourly-increase" || n.Unit != metrics.UnitCount || n.Usual == nil || n.Usual.Low != 0 || n.Usual.High != 2 || n.Usual.Median != nil ||
		n.Usual.Words != "quiet counter, from 9 days" || n.Limit != nil || !strings.HasPrefix(n.Line, "increase in an hour") {
		t.Fatalf("the counter: %d %s", code, body)
	}
	num := func(p [2]any) float64 { f, _ := strconv.ParseFloat(p[1].(string), 64); return f }
	first, last := num(n.Points[0]), num(n.Points[len(n.Points)-1])
	if !near(first, 1) || last < 11 || last > 12.001 {
		t.Errorf("the counter's line begins at %v and ends at %v, not 1 and about 12", first, last)
	}
	if at := time.Unix(int64(n.Points[0][0].(float64)), 0); at.Before(n.Window.From) {
		t.Errorf("the hour read before the window is drawn: %s", at)
	}
	// The constant: the series as it is, its furthest pod, at the constant.
	code, k, body := askChart(t, c, srv, "c-constant")
	if code != http.StatusOK || k.State != "ready" || k.Quantity != "level" || k.Usual == nil || k.Usual.Low != 0 || k.Usual.High != 0 || k.Usual.Median == nil || *k.Usual.Median != 0 ||
		k.Usual.Words != "constant, from 30 hours" || num(k.Points[0]) != 7 || k.Unit != metrics.UnitCount {
		t.Fatalf("the constant: %d %s", code, body)
	}
	if qs := store.asked(); !strings.HasPrefix(strings.ReplaceAll(qs[len(qs)-1], "max (", "max("), "max(max_over_time(") {
		t.Errorf("the constant's query: %s", qs[len(qs)-1])
	}
	// No band without a profile that has one, and it is said.
	if _, y, body := askChart(t, c, srv, "c-young"); y.State != "ready" || y.Usual != nil || y.NoUsual != "Too little history for a usual range: 5 hours." {
		t.Errorf("too little history: %s", body)
	}
	if _, y, body := askChart(t, c, srv, "c-gone"); y.State != "ready" || y.Usual != nil || !strings.Contains(y.NoUsual, "no longer kept") {
		t.Errorf("no profile: %s", body)
	}
	// One that ended is drawn on past its end, to now, its end and why
	// said for the chart to mark (MX-56).
	if _, e, body := askChart(t, c, srv, "c-ended"); e.Window.To.Before(now) || !e.Window.From.Equal(onset.Add(-2*time.Hour)) ||
		e.Ended == nil || !e.Ended.Equal(end) || e.EndedReason != lestrade.AnomalyReturned || e.NoDataSince != nil {
		t.Errorf("the ended one's window: %s", body)
	}
	if _, g, body := askChart(t, c, srv, "c-gauge"); g.Ended != nil || g.EndedReason != "" {
		t.Errorf("one that holds is said to have ended: %s", body)
	}
	if code, _, _ := askChart(t, c, srv, "nope"); code != http.StatusNotFound {
		t.Errorf("one that is none: %d", code)
	}
	// The store away: the drawer's answer is whole, and the chart says why
	// with the usual range still told.
	prom.Close()
	resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/c-gauge", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"anomalyId":"c-gauge"`) {
		t.Fatalf("the anomaly with the store away: %s %s", resp.Status, body)
	}
	if code, u, body := askChart(t, c, srv, "c-gauge"); code != http.StatusOK || u.State != "unreachable" || u.Message == "" || len(u.Points) != 0 || u.Usual == nil {
		t.Errorf("the chart with the store away: %d %s", code, body)
	}
}

// The chart is read as the person: one who may not see the anomaly gets no
// chart, and nothing is asked of the store for them; one who may list pods
// in its namespace alone has the query narrowed to what they may see.
func TestAnAnomalysChartIsReadAsThePerson(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obj := func(ns string) firetest.Object {
		return firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: ns, Name: "shop"}
	}
	an := func(id, ns string) lestrade.Anomaly {
		return lestrade.Anomaly{ID: id, Cluster: "local", Kind: lestrade.AlertKindTrend, Check: "workload.memory-floor", Object: obj(ns), Began: now.Add(-time.Hour), Seen: now,
			Finding: stats.Finding{Kind: stats.FindingRisingFloor, Metric: "container_memory_working_set_bytes", Query: `sum by (pod) (container_memory_working_set_bytes)`, Onset: now.Add(-time.Hour)}}
	}
	store := &seriesStore{value: func(string, time.Time) float64 { return 1 }}
	srv, _, c := chartWorld(t, map[string]bool{"pods/": true, "pods/kube-system": true, "nodes/": true}, store, []lestrade.Anomaly{an("mine", "web"), an("theirs", "kube-system")}, nil)
	if code, _, body := askChart(t, c, srv, "theirs"); code != http.StatusNotFound || len(store.asked()) != 0 {
		t.Fatalf("one they may not see: %d %s, the store was asked %v", code, body, store.asked())
	}
	code, a, body := askChart(t, c, srv, "mine")
	if code != http.StatusOK || a.State != "ready" {
		t.Fatalf("theirs: %d %s", code, body)
	}
	for _, q := range store.asked() {
		if !strings.Contains(q, "namespace") || strings.Contains(q, "kube-system") {
			t.Errorf("the query is not narrowed to the person: %s", q)
		}
	}
}

// The early warnings beside an anomaly: those raised on its object, its
// workload or its node, active at any moment from a little before its
// onset to its end or now; only those the person may see, and of nothing
// else (MX-45).
func TestTheEarlyWarningsBesideAnAnomaly(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	onset := now.Add(-3 * time.Hour)
	m := lestrade.NewMemory()
	m.Watch(ewSig, ewVer)
	end := now.Add(-time.Hour)
	node := firetest.Object{Cluster: "local", Kind: "Node", Name: "n1", Node: "n1"}
	shop := firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "web", Name: "shop", WorkloadKind: "Deployment", WorkloadName: "shop"}
	obs := &obsStore{list: []lestrade.Anomaly{
		{ID: "on-shop", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.restarts", Object: shop, Confirmed: true, Began: onset.Add(10 * time.Minute), Seen: end, Ended: &end,
			EndedReason: lestrade.AnomalyReturned, Finding: stats.Finding{Kind: stats.FindingRateAboveHistory, Onset: onset}},
		{ID: "on-node", Cluster: "local", Kind: lestrade.AlertKindTrend, Check: "node.conntrack", Object: node, Confirmed: true, Began: onset, Seen: now, Finding: stats.Finding{Kind: stats.FindingTrendToLimit, Onset: onset}},
	}}
	srv, c, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{"pods/kube-system": true}, withAnomalies(m), func(o *Options) { o.Observations = Observations{Anomalies: obs} })
	fire := func(id, ns, name, workload, node string, at time.Time) lestrade.Firing {
		f := ewFiring(id, id, ns, name, node, at)
		f.Object.WorkloadKind, f.Object.WorkloadName = "Deployment", workload
		return f
	}
	recorded := fire("recorded", "web", "shop-2", "shop", "n2", onset.Add(5*time.Minute))
	recorded.Raised, recorded.DuringChange, recorded.ChangeKind, recorded.Ended = false, true, "rollout", &recorded.Began
	if err := m.Add(context.Background(), []lestrade.Firing{
		// Its hold of 30 minutes passed 5 minutes before the onset: still
		// active a little before it.
		fire("before", "web", "shop-1", "shop", "n2", onset.Add(-35*time.Minute)),
		fire("during", "web", "shop-1", "shop", "n1", onset.Add(time.Hour)),
		fire("long-before", "web", "shop-1", "shop", "n2", onset.Add(-3*time.Hour)),
		fire("after", "web", "shop-1", "shop", "n2", now.Add(-10*time.Minute)),
		fire("other-workload", "web", "api-1", "api", "n3", onset.Add(time.Hour)),
		fire("hidden", "kube-system", "dns-1", "dns", "n1", onset.Add(time.Hour)),
		recorded,
	}); err != nil {
		t.Fatal(err)
	}
	beside := func(id string) (string, string) {
		t.Helper()
		resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/"+id, "")
		var v struct {
			Warnings []struct {
				EarlyWarningID, Title, Object, State string
				Began                                time.Time
				Ended                                *time.Time
			}
		}
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &v) != nil {
			t.Fatalf("%s: %s %s", id, resp.Status, body)
		}
		ids := []string{}
		for _, w := range v.Warnings {
			ids = append(ids, w.EarlyWarningID)
			if w.Title != ewVer.Title || !strings.HasPrefix(w.Object, "Pod web/shop-1") || w.State != lestrade.StateHeld && w.EarlyWarningID != "after" || w.Began.IsZero() {
				t.Errorf("%s: %+v", id, w)
			}
		}
		return fmt.Sprint(ids), body
	}
	if ids, body := beside("on-shop"); ids != "[during before]" {
		t.Errorf("beside the workload's: %s %s", ids, body)
	}
	ids, body := beside("on-node")
	if ids != "[during]" {
		t.Errorf("beside the node's: %s %s", ids, body)
	}
	if strings.Contains(body, "dns") || strings.Contains(body, "kube-system") {
		t.Errorf("a warning the person may not see is told: %s", body)
	}
}

// An anomaly whose object stopped sending: its chart runs to now, and says
// since when the store has no point of it (MX-55, MX-56).
func TestAnAnomalysChartSaysWhenItsSeriesStoppedMX56(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	onset := now.Add(-5 * time.Hour)
	stopped := now.Add(-3 * time.Hour)
	shop := firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "web", Name: "shop", WorkloadKind: "Deployment", WorkloadName: "shop"}
	memory := `sum by (namespace, pod) (container_memory_working_set_bytes{namespace="web",pod=~"shop-.+"})`
	end := now.Add(-time.Hour)
	a := lestrade.Anomaly{ID: "c-stopped", Cluster: "local", Kind: lestrade.AlertKindAnomaly, Check: "workload.memory-floor", Object: shop, Confirmed: true, Began: onset, Seen: stopped,
		Ended: &end, EndedReason: lestrade.AnomalyNoData,
		Finding: stats.Finding{Kind: stats.FindingRisingFloor, Check: "workload.memory-floor", Object: shop, Metric: "container_memory_working_set_bytes", Query: memory, Onset: onset}}
	store := &seriesStore{value: func(string, time.Time) float64 { return 3e9 }, until: stopped}
	srv, _, c := chartWorld(t, nil, store, []lestrade.Anomaly{a}, nil)
	_, got, body := askChart(t, c, srv, "c-stopped")
	if got.State != "ready" || got.Window.To.Before(now) || got.Ended == nil || got.EndedReason != lestrade.AnomalyNoData {
		t.Fatalf("the chart of one whose series stopped: %s", body)
	}
	if got.NoDataSince == nil || got.NoDataSince.After(stopped) || stopped.Sub(*got.NoDataSince) > 5*time.Minute {
		t.Fatalf("no data since %v, the series' last point near %v: %s", got.NoDataSince, stopped, body)
	}
	// A line that goes on to now says nothing of the kind.
	store.mu.Lock()
	store.until = time.Time{}
	store.mu.Unlock()
	if _, on, body := askChart(t, c, srv, "c-stopped"); on.NoDataSince != nil {
		t.Fatalf("a line that goes on is said to have stopped: %s", body)
	}
}

// The chart's window: from two hours before the onset to now, at most
// seven days; longer, one that holds keeps the seven days to now, one that
// ended its start, or the seven days to its end (MX-56).
func TestAnAnomalysChartWindowMX56(t *testing.T) {
	now := time.Date(2026, 12, 18, 18, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	at := func(d time.Duration) time.Time { return now.Add(d) }
	ptr := func(t time.Time) *time.Time { return &t }
	for _, c := range []struct {
		name     string
		onset    time.Time
		ended    *time.Time
		from, to time.Time
	}{
		{"holds", at(-5 * time.Hour), nil, at(-7 * time.Hour), now},
		{"ended an hour ago", at(-5 * time.Hour), ptr(at(-time.Hour)), at(-7 * time.Hour), now},
		{"holds for ten days", at(-10 * day), nil, at(-7 * day), now},
		{"ended nine days ago, after a day", at(-10 * day), ptr(at(-9 * day)), at(-10*day - 2*time.Hour), at(-3*day - 2*time.Hour)},
		{"lasted nine days", at(-10 * day), ptr(at(-day)), at(-8 * day), at(-day)},
	} {
		from, to := chartWindow(c.onset, c.ended, now)
		if !from.Equal(c.from) || !to.Equal(c.to) {
			t.Errorf("%s: %v to %v, want %v to %v", c.name, from, to, c.from, c.to)
		}
	}
}
