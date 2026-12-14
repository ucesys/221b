package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// --- Every chart knows how far back its store reaches (MX-09) ---
//
// The drawers' charts, Sherlock's and the metric tools answer with the
// store's reach: a rate that matches nothing in a store too young for two
// scrapes waits, saying when the store started, where it said "No series
// matched"; a window that starts before the store's data carries where it
// begins. The tests read the answers as JSON, so that they run on the code
// before the reach (they fail there). Every name and value is made up.

// youngPodScript is one pod's series as the kubelet and kube-state-metrics
// publish them, a sample a minute from the zero: in its first minute a
// store holds one of each, so a rate matches nothing and a gauge has its
// value.
const youngPodScript = `# One pod of web, scraped every minute.
load 1m
  container_cpu_usage_seconds_total{namespace="web", pod="shop", container="app", job="kubelet"} 10+30x60
  container_memory_working_set_bytes{namespace="web", pod="shop", container="app", job="kubelet"} 300000000x60
  kube_pod_container_status_restarts_total{namespace="web", pod="shop", container="app", job="kube-state-metrics"} 0x60
  container_cpu_cfs_periods_total{namespace="web", pod="shop", container="app", job="kubelet"} 0+600x60
  container_cpu_cfs_throttled_periods_total{namespace="web", pod="shop", container="app", job="kubelet"} 0x60
`

// startedAgo is a simulated Prometheus, on the real clock, that started
// that long ago; script runs with its zero at zero ago, and retention is
// what it keeps (15 days for 0).
func startedAgo(t *testing.T, ago, zero, retention time.Duration, script string) *httptest.Server {
	t.Helper()
	var first atomic.Bool
	first.Store(true)
	clock := func() time.Time {
		// Its first look at the clock is its start.
		if first.Swap(false) {
			return time.Now().Add(-ago)
		}
		return time.Now()
	}
	p, err := promsim.New(promsim.Options{Now: clock, Retention: retention})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Load("pod", script, time.Now().Add(-zero)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	return srv
}

// reachConsole is a console whose local cluster reads srv at a direct
// address, with no cache.
func reachConsole(t *testing.T, srv *httptest.Server) (*httptest.Server, *http.Client) {
	t.Helper()
	m := metrics.New(metrics.Options{Enabled: true, Limits: metrics.Limits{CacheFor: -1}})
	if _, err := m.Repo().Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: srv.URL}, 0); err != nil {
		t.Fatal(err)
	}
	console, admin, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Metrics = m })
	return console, admin
}

// rawChart is a chart's answer as the browser reads it.
type rawChart struct {
	Key     string `json:"key"`
	State   string `json:"state"`
	Message string `json:"message"`
	Series  []struct {
		Points [][2]any `json:"points"`
	} `json:"series"`
	Reach *struct {
		From    time.Time  `json:"from"`
		Basis   string     `json:"basis"`
		Started *time.Time `json:"started"`
	} `json:"reach"`
	WaitSeconds int `json:"waitSeconds"`
}

// rawCharts reads a Metrics tab's or an answer's charts by their keys.
func rawCharts(t *testing.T, c *http.Client, url string) (string, map[string]rawChart) {
	t.Helper()
	resp, body := send(t, c, http.MethodGet, url, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s", url, resp.StatusCode, body)
	}
	var v struct {
		State  string     `json:"state"`
		Charts []rawChart `json:"charts"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	out := map[string]rawChart{}
	for _, c := range v.Charts {
		out[c.Key] = c
	}
	return v.State, out
}

// A pod's Metrics tab on a store that started 20 s ago: its rates (vCPU,
// restarts, throttling) wait, saying when the store started and when they
// draw, not "No series matched"; its memory, a gauge, draws.
func TestAYoungStoresRatesWaitAndItsGaugesDraw(t *testing.T) {
	store := startedAgo(t, 20*time.Second, 15*time.Second, 0, youngPodScript)
	console, admin := reachConsole(t, store)
	state, charts := rawCharts(t, admin, console.URL+"/api/v1/metrics/pods/web/shop?window=1h")
	if state != MetricsReady || len(charts) != 4 {
		t.Fatalf("the tab: %s %+v", state, charts)
	}
	// Four scrape intervals and the chart's step: restarts step three.
	for key, wait := range map[string]int{"cpu": 150, "restarts": 210, "throttling": 150} {
		c := charts[key]
		if c.State != "waiting" || c.Reach == nil || c.Reach.Started == nil || time.Since(*c.Reach.Started) < 19*time.Second || time.Since(*c.Reach.Started) > time.Minute {
			t.Errorf("%s: %+v", key, c)
			continue
		}
		if !strings.HasPrefix(c.Message, "Prometheus started ") || !strings.Contains(c.Message, "rates draw from its second scrape, within about ") || strings.Contains(c.Message, "No series matched") || c.WaitSeconds != wait {
			t.Errorf("%s says %q, waits %d s", key, c.Message, c.WaitSeconds)
		}
	}
	if m := charts["memory"]; m.State != "ready" || len(m.Series) != 1 || len(m.Series[0].Points) == 0 || m.Reach == nil || m.Reach.Basis != "started" {
		t.Errorf("memory: %+v", m)
	}
}

// A store an hour old whose rate matches nothing says so: no false
// waiting.
func TestAnHourOldStoreStillSaysNoSeriesMatched(t *testing.T) {
	script := strings.ReplaceAll(youngPodScript, "load 1m", "history 1h\nload 1m")
	script = strings.ReplaceAll(script, `container_cpu_usage_seconds_total{namespace="web", pod="shop"`, `container_cpu_usage_seconds_total{namespace="web", pod="other"`)
	store := startedAgo(t, time.Hour, 0, 0, script)
	console, admin := reachConsole(t, store)
	_, charts := rawCharts(t, admin, console.URL+"/api/v1/metrics/pods/web/shop?window=1h")
	if c := charts["cpu"]; c.State != "empty" || c.Message != "No series matched container_cpu_usage_seconds_total" || c.WaitSeconds != 0 {
		t.Errorf("vCPU of an hour-old store: %+v", c)
	}
	if c := charts["throttling"]; c.State != "ready" {
		t.Errorf("throttling of an hour-old store: %+v", c)
	}
}

// A window that starts before the store's reach carries it, and its series
// are what the store holds: none before it.
func TestAWindowBeforeTheStoresReachCarriesIt(t *testing.T) {
	// A store that keeps two hours, of a script that wrote five.
	script := strings.ReplaceAll(youngPodScript, "load 1m", "history 5h\nload 1m")
	script = strings.ReplaceAll(script, "x60", "x400")
	store := startedAgo(t, 6*time.Hour, 0, 2*time.Hour, script)
	console, admin := reachConsole(t, store)
	_, charts := rawCharts(t, admin, console.URL+"/api/v1/metrics/pods/web/shop?window=6h")
	m := charts["memory"]
	if m.State != "ready" || m.Reach == nil || m.Reach.Basis != "retention" && m.Reach.Basis != "oldest" || m.Reach.Started != nil {
		t.Fatalf("memory: %+v", m)
	}
	if age := time.Since(m.Reach.From); age < 2*time.Hour-time.Minute || age > 2*time.Hour+time.Minute {
		t.Errorf("the reach is %s back", age)
	}
	for _, s := range m.Series {
		first := time.Unix(int64(s.Points[0][0].(float64)), 0)
		if first.Before(m.Reach.From.Add(-time.Second)) {
			t.Errorf("a point at %s, before the reach %s", first, m.Reach.From)
		}
	}
}

// A store that says nothing of its start or reach answers as today: no
// reach, no waiting.
func TestAStoreThatSaysNothingOfItsReachAnswersAsToday(t *testing.T) {
	srv, admin, _, _, _ := metricsSetup(t, "ops@corp.example", nil, "", "")
	resp, body := send(t, admin, http.MethodGet, srv.URL+"/api/v1/metrics/pods/web/shop?window=1h", "")
	if resp.StatusCode != http.StatusOK || strings.Contains(body, `"reach"`) || strings.Contains(body, `"waiting"`) {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	_, charts := rawCharts(t, admin, srv.URL+"/api/v1/metrics/pods/web/shop?window=1h")
	if c := charts["cpu"]; c.State != "ready" || c.Reach != nil {
		t.Errorf("vCPU: %+v", c)
	}
}

// Sherlock's chart answers with the store's reach too: an answer over a
// window that starts before the store's data carries where it begins.
func TestAnAnswersChartCarriesTheStoresReach(t *testing.T) {
	script := strings.ReplaceAll(youngPodScript, "load 1m", "history 5h\nload 1m")
	script = strings.ReplaceAll(script, "x60", "x400")
	store := startedAgo(t, 6*time.Hour, 0, 2*time.Hour, script)
	m := metrics.New(metrics.Options{Enabled: true, Limits: metrics.Limits{CacheFor: -1}})
	if _, err := m.Repo().Save(context.Background(), metrics.Source{Cluster: clusters.LocalID, Kind: metrics.KindDirect, Address: store.URL}, 0); err != nil {
		t.Fatal(err)
	}
	srv, ops, _, _, _, svc, _, _ := sherlockConsole(t, "ops@corp.example", map[string]bool{}, nil, func(o *Options) { o.Metrics = m })
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	in, _ := json.Marshal(map[string]any{"query": `container_memory_working_set_bytes{namespace="web"}`, "window": "4h"})
	a := askAndRead(t, srv, ops, svc, "Show me [[query_metrics "+string(in)+"]]")
	if len(a.Charts) != 1 {
		t.Fatalf("the answer's charts: %+v", a)
	}
	_, charts := rawCharts(t, ops, fmt.Sprintf("%s/api/v1/sherlock/charts/%d/0", srv.URL, a.ID))
	c := charts["answer"]
	if c.State != "ready" || c.Reach == nil || c.Reach.Basis != "retention" && c.Reach.Basis != "oldest" || time.Since(c.Reach.From) < 2*time.Hour-time.Minute || time.Since(c.Reach.From) > 2*time.Hour+time.Minute {
		t.Errorf("the answer's chart: %+v", c)
	}
}

// The metric tools say the same in words: a rate that matches nothing in
// a young store is not "no data", and a window before the store's reach
// says where its data begins.
func TestTheMetricToolsSayAYoungStoreIsNotNoData(t *testing.T) {
	store := startedAgo(t, 20*time.Second, 15*time.Second, 0, youngPodScript)
	s, _ := metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: store.URL})
	ops := toolSession("ops@corp.example")
	text, failed := runMetricTool(t, s, clusters.LocalID, &ops, "query_metrics", map[string]any{"query": `sum(rate(container_cpu_usage_seconds_total{namespace="web"}[2m]))`, "window": "1h"})
	if failed || !strings.Contains(text, "the store has just started") || !strings.Contains(text, "rates draw from its second scrape") || !strings.Contains(text, "not an absence of data") {
		t.Errorf("a rate in a young store: %s", text)
	}
	if !strings.Contains(text, "The window starts before the store's reach: Prometheus started at ") {
		t.Errorf("the window before the young store's reach: %s", text)
	}
	text, _ = runMetricTool(t, s, clusters.LocalID, &ops, "query_metrics", map[string]any{"query": `container_memory_working_set_bytes{namespace="web"}`, "window": "1h"})
	if !strings.Contains(text, `"total":1`) || strings.Contains(text, "just started") {
		t.Errorf("a gauge in a young store: %s", text)
	}
	text, _ = runMetricTool(t, s, clusters.LocalID, &ops, "list_metrics", map[string]any{"namespace": "web", "pod": "shop", "window": "1h"})
	if !strings.Contains(text, "container_memory_working_set_bytes") || !strings.Contains(text, "The window starts before the store's reach") {
		t.Errorf("listed in a young store: %s", text)
	}
	// An hour-old store's empty rate is the usual note.
	script := strings.ReplaceAll(youngPodScript, "load 1m", "history 1h\nload 1m")
	old := startedAgo(t, time.Hour, 0, 0, script)
	s, _ = metricToolServer(t, nil, metrics.Source{Kind: metrics.KindDirect, Address: old.URL})
	text, _ = runMetricTool(t, s, clusters.LocalID, &ops, "query_metrics", map[string]any{"query": `sum(rate(nothing_here_total[2m]))`, "window": "30m"})
	if !strings.Contains(text, "No series matched in this window") || strings.Contains(text, "just started") || strings.Contains(text, "reach") {
		t.Errorf("an hour-old store: %s", text)
	}
}
