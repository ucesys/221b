package sherlocktools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/timeline"
)

// The tools that explain (Phase 14 M3, MX-15) read a simulated Prometheus
// here: the design's leak after a rollout (analytics/query-engine, its
// floor rising toward the 8 GiB limit since its rollout four hours ago),
// one switch failing under forty spark executors of analytics, the
// made-up applications of the metric tools' tests (billing elsewhere), and
// four nodes' node exporter. The statistics, the profiles, the timeline
// and the backtest are stand-ins that record what they were given: what
// is tested is what each tool reads, as whom, and what it returns, never
// the statistics themselves (part A's). Every name and value is made up.

const nodesScript = `# Four nodes' node exporter, in the stack's namespace.
history 1h
meta node_load1 gauge 1m load average.
load 30s
  node_load1{namespace="monitoring", instance="192.0.2.21:9100", job="node-exporter", pod="node-exporter-a"} 0.5x150
  node_load1{namespace="monitoring", instance="192.0.2.22:9100", job="node-exporter", pod="node-exporter-b"} 0.6x150
  node_load1{namespace="monitoring", instance="192.0.2.23:9100", job="node-exporter", pod="node-exporter-c"} 0.5x150
  node_load1{namespace="monitoring", instance="192.0.2.24:9100", job="node-exporter", pod="node-exporter-d"} 9x150
`

// filesScript is an application's own count of its open files.
const filesScript = `history 1h
meta process_open_fds gauge Number of open file descriptors.
load 30s
  process_open_fds{namespace="analytics", pod="web-7c8b5-m9q4z", instance="192.0.2.31:8080", job="web"} 741x150
`

// counting is a store that counts what it was asked.
type counting struct {
	MetricsReader
	mu   sync.Mutex
	asks []string
}

func (c *counting) note(q string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asks = append(c.asks, q)
}

func (c *counting) Query(ctx context.Context, s metrics.Scoper, q string, at time.Time) (metrics.Result, error) {
	c.note(q)
	return c.MetricsReader.Query(ctx, s, q, at)
}

func (c *counting) QueryRange(ctx context.Context, s metrics.Scoper, q string, r metrics.Range) (metrics.Result, error) {
	c.note(q)
	return c.MetricsReader.QueryRange(ctx, s, q, r)
}

func (c *counting) Series(ctx context.Context, s metrics.Scoper, m []string, start, end time.Time) ([]map[string]string, []string, error) {
	c.note(strings.Join(m, " "))
	return c.MetricsReader.Series(ctx, s, m, start, end)
}

func (c *counting) asked() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asks)
}

// statsStore is the simulated Prometheus of these tests.
func statsStore(t *testing.T) *metrics.Client {
	t.Helper()
	p, err := promsim.New(promsim.Options{Now: func() time.Time { return metricsNow }})
	if err != nil {
		t.Fatal(err)
	}
	for name, zero := range map[string]time.Time{"leak-after-rollout": metricsNow.Add(-4 * time.Hour), "switch-failure": metricsNow.Add(-30 * time.Minute), "level-shift": metricsNow} {
		if err := p.Start(name, zero); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Load("apps", appsScript, metricsNow.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := p.Load("nodes", nodesScript, metricsNow.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := p.Load("files", filesScript, metricsNow.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Cluster: "c", Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return metrics.NewClient(tr, metrics.Limits{CacheFor: -1}, nil, nil, func() time.Time { return metricsNow })
}

// mayOf is who may see what under a grant, as the API says it.
func mayOf(g promscope.Grant) func(firetest.Object) bool {
	return func(o firetest.Object) bool {
		switch {
		case o.Kind == "Node":
			return g.Nodes
		case o.Kind == "Cluster" || o.Namespace == "":
			return g.All
		}
		return g.All || slices.Contains(g.Namespaces, o.Namespace)
	}
}

// fakes are the stand-ins of the statistics, the profiles, the timeline
// and the backtest, and what each was given.
type fakes struct {
	mu         sync.Mutex
	classified []int
	ranked     [][]metrics.Series
	peers      []metrics.Series
	peersBy    string
	correlated []metrics.Series
	trendIn    *stats.Input
	viewer     *timeline.Viewer
	request    *timeline.Request
	timelineNS []string
	backtested []string
	// untested is a source never tested (its scrape interval not known);
	// btScrape the interval the backtest was given.
	untested bool
	// moved is the metric of the first line of the timeline.
	moved     string
	btScrape  time.Duration
	profiles  []stats.Profile
	signature Signature
	events    int
}

func (f *fakes) observe(g promscope.Grant) *Observe {
	return &Observe{
		May:      mayOf(g),
		Profiles: f,
		Catalogue: func() []profiles.Item {
			return []profiles.Item{{Key: "workload.memory-floor", Title: "Memory floor", ObjectKind: profiles.ObjectWorkload, Metric: "container_memory_working_set_bytes"}}
		},
		Classify: func(pts []metrics.Point, step time.Duration, counter bool, _ []stats.Span, now time.Time) stats.Profile {
			f.mu.Lock()
			f.classified = append(f.classified, len(pts))
			f.mu.Unlock()
			return stats.Profile{Kind: stats.ProfileTrending, Median: 3 << 30, Low: 2 << 30, High: 4 << 30, Min: 2 << 30, Max: 4 << 30, Cycle: 20 * time.Minute, SlopePerHour: 0.6 * (1 << 30)}
		},
		Tests: map[string]stats.TestFunc{stats.FindingTrendToLimit: func(in stats.Input) stats.Result {
			f.mu.Lock()
			f.trendIn = &in
			f.mu.Unlock()
			return stats.Result{State: stats.Fired, Finding: &stats.Finding{Kind: stats.FindingTrendToLimit, Object: in.Object, Metric: in.Metric, Detail: "The lowest value in each 20 minutes rose in each of the last 6 periods.", Basis: "6 of 6 periods rising; trend test passed"}}
		}},
		RankChanges: func(window, baseline []metrics.Series, step time.Duration) []stats.Change {
			f.mu.Lock()
			f.ranked = append(f.ranked, window)
			f.mu.Unlock()
			var out []stats.Change
			for i, s := range window {
				out = append(out, stats.Change{Labels: s.Labels, Size: float64(10 + i), Direction: stats.Up, Before: 1, After: 2, Onset: s.Points[0].T})
			}
			return out
		},
		ComparePeers: func(series []metrics.Series, by string) []stats.Odd {
			f.mu.Lock()
			f.peers, f.peersBy = series, by
			f.mu.Unlock()
			return []stats.Odd{{Name: series[len(series)-1].Labels[by], Value: 9, PeersMedian: 0.5, Z: 12, Direction: stats.Up}}
		},
		Correlate: func(target metrics.Series, others []metrics.Series, step time.Duration, lag int) []stats.Correlation {
			f.mu.Lock()
			f.correlated = others
			f.mu.Unlock()
			if len(others) == 0 {
				return nil
			}
			return []stats.Correlation{{Labels: others[0].Labels, Rho: 0.9, Lag: 2 * time.Minute}}
		},
		Timeline: f,
		Backtest: func(ctx context.Context, q firetest.Querier, spec firetest.Spec, _ firetest.Outcomes, within time.Duration, from, to time.Time, scrape time.Duration) (firetest.Result, error) {
			res, err := q.QueryRange(ctx, spec.Metric, metrics.Range{Start: to.Add(-time.Hour), End: to, Step: time.Minute})
			if err != nil {
				return firetest.Result{}, err
			}
			f.mu.Lock()
			f.btScrape = scrape
			for _, s := range res.Series {
				f.backtested = append(f.backtested, s.Labels["namespace"])
			}
			f.mu.Unlock()
			return firetest.Result{Fired: 6, DuringChange: 1, Followed: 4, MedianLead: 11 * time.Minute}, nil
		},
		Signature: func(_ context.Context, check string) (Signature, bool, error) {
			return f.signature, check == f.signature.Check, nil
		},
	}
}

// The profiles' stand-in: Of answers every profile it holds, whatever is
// asked, so that the tool's own filter is what is tested.
func (f *fakes) Profile(context.Context, string, string, string, firetest.Object) (stats.Profile, bool, error) {
	return stats.Profile{}, false, nil
}

func (f *fakes) Of(context.Context, string, firetest.Object) ([]stats.Profile, error) {
	return f.profiles, nil
}

func (f *fakes) Watched(context.Context, string) (int, *profiles.Pass, error) {
	return len(f.profiles), nil, nil
}

// Build is the timeline's stand-in: it asks the store through the viewer's
// Querier, and answers f.events lines, one on an object elsewhere.
func (f *fakes) Build(ctx context.Context, v timeline.Viewer, req timeline.Request) (timeline.Answer, error) {
	f.mu.Lock()
	f.viewer, f.request = &v, &req
	f.mu.Unlock()
	res, err := v.Querier.Query(ctx, "kube_pod_info", req.To)
	if err != nil {
		return timeline.Answer{Request: req, Cut: []string{"kube-state-metrics: " + err.Error()}}, nil
	}
	f.mu.Lock()
	for _, s := range res.Series {
		f.timelineNS = append(f.timelineNS, s.Labels["namespace"])
	}
	f.mu.Unlock()
	a := timeline.Answer{Request: req, Chart: &metrics.ChartAnswer{}}
	for i := range f.events {
		e := timeline.Event{At: req.From.Add(time.Duration(i) * time.Minute), Kind: timeline.KindKubernetes, Text: fmt.Sprintf("query-engine restarted, reason OOMKilled (%d)", i), Source: timeline.SourceKubeStateMetrics,
			Object: firetest.Object{Kind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z"}}
		if i == 1 {
			e.Object, e.Text = firetest.Object{Kind: "Pod", Namespace: "billing", Name: "billing-0"}, "billing-0 restarted"
		}
		if i == 0 && f.moved != "" {
			e.Kind, e.Metric, e.Text = timeline.KindAnomaly, f.moved, f.moved+" went from 812 to 4091"
		}
		a.Events = append(a.Events, e)
	}
	return a, nil
}

// statsBox is a toolbox whose store is read under a grant, with the
// stand-ins, and whether application metrics are hidden.
func statsBox(t *testing.T, g promscope.Grant, hide bool, f *fakes) (*Toolbox, *counting) {
	t.Helper()
	sc, err := promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	store := &counting{MetricsReader: statsStore(t)}
	return New(Console{
		Metrics: func(context.Context) (Metrics, error) {
			scrape := 30 * time.Second
			if f.untested {
				scrape = 0
			}
			return Metrics{Client: store, Scoper: sc, Scrape: scrape, Retention: 15 * 24 * time.Hour, Now: func() time.Time { return metricsNow }}, nil
		},
		HideAppMetrics: func(context.Context) bool { return hide },
		Observe:        func(context.Context) (*Observe, error) { return f.observe(g), nil },
	}, "c", auth.Session{}, false), store
}

var analyticsOnly = promscope.Grant{Namespaces: []string{"analytics"}}

func decode(t *testing.T, text string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return out
}

// noSamples fails when an answer holds a run of numbers: a tool returns
// findings, never samples.
func noSamples(t *testing.T, name, text string) {
	t.Helper()
	for _, k := range []string{`"points"`, `"values"`, `"series":[{`} {
		if strings.Contains(text, k) {
			t.Errorf("%s returns samples (%s): %s", name, k, text)
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			nums := 0
			for _, e := range x {
				if _, ok := e.(float64); ok {
					nums++
				}
				walk(e)
			}
			if nums > 3 {
				t.Errorf("%s returns a run of %d numbers: %s", name, nums, text)
			}
		case map[string]any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(decode(t, text))
}

// MX-15: asked as a person bound to one namespace, each tool refuses an
// object elsewhere, and a node to one who may not list nodes, before it
// asks the store anything; the refusal says why.
func TestEveryExplainingToolRefusesWhatThePersonMayNotSee(t *testing.T) {
	f := &fakes{signature: Signature{Check: "billing.drop", Spec: firetest.Spec{Check: "billing.drop", Detector: firetest.DetectorInvariantBreak, Metric: "billing_invoices_total", AppliesNamespace: "billing"}, Within: 20 * time.Minute}}
	tb, store := statsBox(t, analyticsOnly, false, f)
	elsewhere := map[string]any{"kind": "Deployment", "namespace": "billing", "name": "billing"}
	node := map[string]any{"kind": "Node", "name": "w-02"}
	for _, c := range []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"describe_metric", elsewhere, "its namespace billing is not one they may see"},
		{"describe_metric", node, "needs list nodes"},
		{"find_changes", elsewhere, "its namespace billing"},
		{"find_changes", node, "needs list nodes"},
		{"find_changes", map[string]any{"kind": "Pod", "namespace": "billing", "name": "billing-0"}, "its namespace billing"},
		{"compare_peers", withKey(elsewhere, "metric", "billing_invoices_total"), "its namespace billing"},
		{"compare_peers", map[string]any{"kind": "Node", "metric": "node_load1"}, "needs list nodes"},
		{"correlate_metrics", withKey(elsewhere, "metric", "billing_invoices_total"), "its namespace billing"},
		{"correlate_metrics", withKey(node, "metric", "node_load1"), "needs list nodes"},
		{"backtest_signature", map[string]any{"check": "billing.drop"}, "applies to the namespace billing"},
		{"incident_timeline", elsewhere, "its namespace billing"},
		{"incident_timeline", node, "needs list nodes"},
		{"incident_timeline", map[string]any{}, "the cluster as a whole"},
	} {
		text, failed := call(t, tb, c.tool, c.in)
		if !failed || !strings.Contains(text, "Refused") || !strings.Contains(text, c.want) {
			t.Errorf("%s %v: %v %s", c.tool, c.in, failed, text)
		}
	}
	if got := store.asked(); len(got) > 0 {
		t.Errorf("a refusal asked the store: %v", got)
	}
	if len(f.ranked)+len(f.classified)+len(f.backtested) > 0 || f.viewer != nil || f.peers != nil || f.correlated != nil {
		t.Errorf("a refusal reached the statistics: %+v", f)
	}
}

// Each tool refuses what it is not given, saying what it needs, and says
// so when the part it needs is not wired.
func TestEveryExplainingToolSaysWhatItNeeds(t *testing.T) {
	tb, _ := statsBox(t, promscope.Grant{All: true, Nodes: true}, false, &fakes{})
	wl := map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine"}
	for _, c := range []struct {
		tool string
		in   map[string]any
		want string
	}{
		{"describe_metric", map[string]any{}, "give the object's kind"},
		{"describe_metric", map[string]any{"kind": "Secret", "name": "x"}, "is not a kind"},
		{"describe_metric", map[string]any{"kind": "Deployment", "name": "x"}, "give the namespace"},
		{"describe_metric", map[string]any{"kind": "Node", "namespace": "a", "name": "x"}, "a node has no namespace"},
		{"describe_metric", map[string]any{"kind": "Pod", "namespace": "analytics", "name": "x"}, "profiled as its workload's"},
		{"describe_metric", withKey(wl, "metric", "rate(x[5m])"), "is not a metric's name"},
		{"describe_metric", withKey(wl, "end", "2099-01-01T00:00:00Z"), "later than now"},
		{"find_changes", withKey(wl, "window", "a while"), "window is a duration"},
		{"compare_peers", map[string]any{"kind": "Pod", "namespace": "analytics", "name": "x", "metric": "up"}, "Give a workload"},
		{"compare_peers", wl, "Give the metric"},
		{"correlate_metrics", wl, "Give the metric"},
		{"backtest_signature", map[string]any{}, "Give the signature's check name"},
		{"backtest_signature", map[string]any{"check": "nope"}, "no signature has the check name nope"},
		{"incident_timeline", withKey(wl, "show", "logs"), "show is everything"},
	} {
		if text, failed := call(t, tb, c.tool, c.in); !failed || !strings.Contains(strings.ToLower(text), strings.ToLower(c.want)) {
			t.Errorf("%s %v: %v %s", c.tool, c.in, failed, text)
		}
	}
	// Nothing wired: each says so.
	none := New(Console{
		Metrics: func(context.Context) (Metrics, error) {
			return Metrics{Client: statsStore(t), Scoper: mustScoper(t, promscope.Grant{All: true, Nodes: true, Volumes: true}), Now: func() time.Time { return metricsNow }}, nil
		},
		Observe: func(context.Context) (*Observe, error) {
			return &Observe{May: mayOf(promscope.Grant{All: true, Nodes: true})}, nil
		},
	}, "c", auth.Session{}, false)
	for tool, in := range map[string]map[string]any{"find_changes": wl, "compare_peers": withKey(wl, "metric", "up"), "correlate_metrics": withKey(wl, "metric", "up"), "backtest_signature": {"check": "x"}, "incident_timeline": wl} {
		if text, failed := call(t, none, tool, in); !failed || !strings.Contains(text, "not wired") {
			t.Errorf("%s with nothing wired: %v %s", tool, failed, text)
		}
	}
	if text, _ := call(t, none, "describe_metric", withKey(wl, "metric", "container_memory_working_set_bytes")); !strings.Contains(text, "cannot make one now") {
		t.Errorf("describe_metric with no profile and no statistics: %s", text)
	}
	// No Observe at all, and no metrics at all.
	bare := New(Console{Metrics: func(context.Context) (Metrics, error) {
		return Metrics{Client: statsStore(t), Scoper: mustScoper(t, promscope.Grant{All: true, Nodes: true, Volumes: true})}, nil
	}}, "c", auth.Session{}, false)
	if text, failed := call(t, bare, "find_changes", wl); !failed || !strings.Contains(text, "does not explain metrics") {
		t.Errorf("no Observe: %v %s", failed, text)
	}
	failing := New(Console{Metrics: bare.c.Metrics, Observe: func(context.Context) (*Observe, error) { return nil, errors.New("the review failed") }}, "c", auth.Session{}, false)
	if text, failed := call(t, failing, "find_changes", wl); !failed || !strings.Contains(text, "the review failed") {
		t.Errorf("a failed review: %v %s", failed, text)
	}
	if text, failed := call(t, New(Console{}, "c", auth.Session{}, false), "describe_metric", wl); !failed || !strings.Contains(text, "reads no metrics") {
		t.Errorf("no metrics: %v %s", failed, text)
	}
}

func mustScoper(t *testing.T, g promscope.Grant) *promscope.Scoper {
	t.Helper()
	sc, err := promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// describe_metric: the profiles kept of the object, only those of objects
// the person may see and of the object asked; with none, one made now over
// what the store holds, saying so, with the limit the store has beside
// the metric, the time to it, and the trend test on the window.
func TestDescribeMetric(t *testing.T) {
	engine := firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "analytics", Name: "query-engine"}
	limit := &stats.Limit{Value: 8 << 30, Text: "container memory limit"}
	f := &fakes{profiles: []stats.Profile{
		{Object: engine, Metric: "container_memory_working_set_bytes", CatalogueKey: "workload.memory-floor", Kind: stats.ProfileOscillating, Median: 2.5 * (1 << 30), Low: 2 << 30, High: 3 << 30, Cycle: 20 * time.Minute, SlopePerHour: 0.6 * (1 << 30), Limit: limit, HistoryStart: metricsNow.Add(-6 * time.Hour), HistoryEnd: metricsNow, Samples: 720, Series: 2},
		{Object: firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "billing", Name: "query-engine"}, Metric: "container_memory_working_set_bytes", Kind: stats.ProfileNoisy},
		{Object: firetest.Object{Cluster: "c", Kind: "Node", Name: "w-02"}, Metric: "node_load1", Kind: stats.ProfileNoisy},
		{Object: engine, Metric: "app_requests_total", Kind: stats.ProfileQuietCounter, Counter: true},
	}}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "describe_metric", map[string]any{"kind": "deployment", "namespace": "analytics", "name": "query-engine"})
	if failed {
		t.Fatal(text)
	}
	noSamples(t, "describe_metric", text)
	type view struct {
		profileView
		Course map[string]any `json:"onCourse"`
	}
	var out struct {
		Object   string `json:"object"`
		Profiles []view `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out.Object != "Deployment analytics/query-engine" || len(out.Profiles) != 2 {
		t.Fatalf("the object's own profiles, of what the person may see: %s", text)
	}
	mem := out.Profiles[0]
	if mem.Kind != stats.ProfileOscillating || mem.Cycle != "20m" || mem.Limit["text"] != "container memory limit" || mem.Now == nil || !strings.Contains(mem.ToLimit, "at its trend") || mem.Course == nil || mem.MadeNow != "" {
		t.Errorf("the memory profile: %+v", mem)
	}
	if in := f.trendIn; in == nil || in.Limit == nil || len(in.Points) == 0 || len(in.Floors) == 0 || in.Object.Name != "query-engine" {
		t.Errorf("the trend test's input: %+v", f.trendIn)
	}
	// The catalogue's key names the metric.
	text, _ = call(t, tb, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "metric": "workload.memory-floor"})
	if !strings.Contains(text, `"catalogueKey":"workload.memory-floor"`) || strings.Contains(text, "app_requests_total") {
		t.Errorf("by its catalogue key: %s", text)
	}
	// None kept: made now, over what the store holds of the workload's
	// pods (both, pooled), with the memory limit beside it.
	f.profiles = nil
	text, failed = call(t, tb, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "metric": "container_memory_working_set_bytes"})
	if failed || !strings.Contains(text, "this one was made now") {
		t.Fatalf("made now: %s", text)
	}
	noSamples(t, "describe_metric", text)
	if len(f.classified) != 1 || f.classified[0] < 60 {
		t.Errorf("the points classified: %v", f.classified)
	}
	if !strings.Contains(text, `"text":"container memory limit"`) || !strings.Contains(text, `"value":8589930000`) {
		t.Errorf("the limit the store has beside it: %s", text)
	}
	// Without a metric and none kept, it says how to have one made.
	if text, _ := call(t, tb, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine"}); !strings.Contains(text, "Give a metric to have one made now") {
		t.Errorf("none kept: %s", text)
	}
	// Nothing on the object: said, nothing made.
	if text, _ := call(t, tb, "describe_metric", map[string]any{"kind": "StatefulSet", "namespace": "analytics", "name": "nothing-here", "metric": "container_memory_working_set_bytes"}); !strings.Contains(text, "No series of container_memory_working_set_bytes") {
		t.Errorf("nothing there: %s", text)
	}
}

// Open files the store has only from the application (process_open_fds):
// a kept profile gets its level now, one is made now, and with application
// metrics hidden from AI neither gives a figure.
func TestDescribeMetricReadsOpenFilesFromTheApplication(t *testing.T) {
	web := firetest.Object{Cluster: "c", Kind: "Deployment", Namespace: "analytics", Name: "web"}
	kept := []stats.Profile{{Object: web, Metric: "container_file_descriptors", CatalogueKey: "workload.open-files", Kind: stats.ProfileNoisy, Median: 733, Low: 700, High: 760, HistoryStart: metricsNow.Add(-6 * time.Hour), HistoryEnd: metricsNow}}
	in := map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "web", "metric": "container_file_descriptors"}
	for _, c := range []struct {
		name string
		kept []stats.Profile
		hide bool
		want []string
		not  []string
	}{
		{"kept", kept, false, []string{`"readFrom":"process_open_fds"`, `"value":741`}, nil},
		{"made now", nil, false, []string{"this one was made now", "read from process_open_fds", `"metric":"container_file_descriptors"`, `"value":741`}, nil},
		{"kept and hidden", kept, true, []string{"hidden from AI"}, []string{"733", "741", "700"}},
		{"none kept and hidden", nil, true, []string{"No series of container_file_descriptors"}, []string{"741", "made now, over"}},
	} {
		tb, _ := statsBox(t, analyticsOnly, c.hide, &fakes{profiles: c.kept})
		text, failed := call(t, tb, "describe_metric", in)
		if failed {
			t.Errorf("%s: %s", c.name, text)
		}
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in %s", c.name, w, text)
			}
		}
		for _, w := range c.not {
			if strings.Contains(text, w) {
				t.Errorf("%s: %q in %s", c.name, w, text)
			}
		}
	}
}

// find_changes: the object's series, as the person may see them, ranked
// against the hours before and the same hours a week earlier where the
// store reaches; the ten largest, with no samples.
func TestFindChanges(t *testing.T) {
	f := &fakes{}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "find_changes", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "window": "2h"})
	if failed {
		t.Fatal(text)
	}
	noSamples(t, "find_changes", text)
	out := decode(t, text)
	changes, _ := out["changes"].([]any)
	if len(changes) == 0 || len(changes) > maxFindings {
		t.Fatalf("the changes: %s", text)
	}
	first := changes[0].(map[string]any)
	if first["metric"] == "" || first["onset"] == "" || first["baseline"] == "" || first["direction"] != stats.Up {
		t.Errorf("a change says its metric, onset, baseline and direction: %v", first)
	}
	if len(f.ranked) == 0 {
		t.Fatal("nothing was ranked")
	}
	for _, list := range f.ranked {
		for _, s := range list {
			if s.Labels["namespace"] != "analytics" || !strings.HasPrefix(s.Labels["pod"], "query-engine-") || s.Labels["__name__"] == "" {
				t.Errorf("a series ranked that is not the object's: %v", s.Labels)
			}
		}
	}
	// With application metrics hidden, only the catalogue's are read.
	f2 := &fakes{}
	hidden, store := statsBox(t, analyticsOnly, true, f2)
	if text, failed := call(t, hidden, "find_changes", map[string]any{"kind": "Pod", "namespace": "analytics", "name": "executor-0", "window": "30m"}); failed {
		t.Fatal(text)
	}
	for _, list := range f2.ranked {
		for _, s := range list {
			if !catalogueName(s.Labels["__name__"]) {
				t.Errorf("an application's metric was read with them hidden: %v", s.Labels)
			}
		}
	}
	for _, q := range store.asked() {
		if strings.Contains(q, "app_requests_total") {
			t.Errorf("the store was asked for an application's metric with them hidden: %s", q)
		}
	}
}

// compare_peers: a workload's pods, by pod, or every node, by node
// exporter's instance; at least three; the odd ones with their z.
func TestComparePeers(t *testing.T) {
	f := &fakes{}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "compare_peers", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "spark-executor", "metric": "fabric_connection_drops_total"})
	if failed {
		t.Fatal(text)
	}
	noSamples(t, "compare_peers", text)
	if f.peersBy != "pod" || len(f.peers) != 40 {
		t.Fatalf("the peers: %d by %s", len(f.peers), f.peersBy)
	}
	for _, s := range f.peers {
		if !strings.HasPrefix(s.Labels["pod"], "spark-executor-") {
			t.Errorf("a peer that is not the workload's: %v", s.Labels)
		}
	}
	if out := decode(t, text); out["peers"] != float64(40) || len(out["odd"].([]any)) != 1 {
		t.Errorf("the answer: %s", text)
	}
	// Nodes, for one who may list them: by node exporter's instance.
	nodes, _ := statsBox(t, promscope.Grant{Namespaces: []string{"analytics"}, Nodes: true}, false, f)
	text, failed = call(t, nodes, "compare_peers", map[string]any{"kind": "Node", "metric": "node_load1"})
	if failed || f.peersBy != "instance" || len(f.peers) != 5 || !strings.Contains(text, "192.0.2.24:9100") {
		t.Fatalf("the nodes: %v %s by %s", failed, text, f.peersBy)
	}
	// Too few siblings: said, nothing compared.
	f.peers = nil
	text, _ = call(t, tb, "compare_peers", map[string]any{"kind": "StatefulSet", "namespace": "analytics", "name": "executor", "metric": "app_requests_total"})
	if !strings.Contains(text, "at least 3 are needed") || f.peers != nil {
		t.Errorf("too few: %s", text)
	}
	// An application's metric with them hidden.
	hidden, _ := statsBox(t, analyticsOnly, true, f)
	if text, failed := call(t, hidden, "compare_peers", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "spark-executor", "metric": "fabric_connection_drops_total"}); !failed || !strings.Contains(text, "hidden from AI") {
		t.Errorf("hidden: %v %s", failed, text)
	}
}

// correlate_metrics: the object's other series against one of its
// metrics, which moved first.
func TestCorrelateMetrics(t *testing.T) {
	f := &fakes{}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "correlate_metrics", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "metric": "container_memory_working_set_bytes", "window": "3h"})
	if failed {
		t.Fatal(text)
	}
	noSamples(t, "correlate_metrics", text)
	if len(f.correlated) == 0 {
		t.Fatal("nothing was held against it")
	}
	for _, s := range f.correlated {
		if s.Labels["__name__"] == "container_memory_working_set_bytes" || s.Labels["namespace"] != "analytics" {
			t.Errorf("held against it: %v", s.Labels)
		}
	}
	if !strings.Contains(text, `"first":"it moved first"`) || !strings.Contains(text, `"lag":"2m"`) {
		t.Errorf("which moved first: %s", text)
	}
	hidden, _ := statsBox(t, analyticsOnly, true, f)
	if text, failed := call(t, hidden, "correlate_metrics", map[string]any{"kind": "Pod", "namespace": "analytics", "name": "executor-0", "metric": "app_requests_total"}); !failed || !strings.Contains(text, "hidden from AI") {
		t.Errorf("hidden: %v %s", failed, text)
	}
}

// backtest_signature: replayed through the asker's own Scoper, nothing
// saved; with application metrics hidden, only a live signature's own
// metric beside the catalogue's.
func TestBacktestSignature(t *testing.T) {
	f := &fakes{signature: Signature{Check: "analytics.requests", Title: "Requests", State: "pilot", Version: 2,
		Spec: firetest.Spec{Check: "analytics.requests", Detector: firetest.DetectorInvariantBreak, Metric: "app_requests_total"}, Within: 20 * time.Minute}}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "backtest_signature", map[string]any{"check": "analytics.requests"})
	if failed {
		t.Fatal(text)
	}
	out := decode(t, text)
	if out["fired"] != float64(6) || out["duringChange"] != float64(1) || out["followed"] != float64(4) || out["notFollowed"] != float64(1) || out["medianWarning"] != "11m" || !strings.Contains(fmt.Sprint(out["saved"]), "nothing") {
		t.Errorf("the four numbers: %s", text)
	}
	if len(f.backtested) == 0 {
		t.Fatal("the backtest read nothing")
	}
	for _, ns := range f.backtested {
		if ns != "analytics" {
			t.Errorf("the backtest read %s, which the person may not see", ns)
		}
	}
	// Hidden: a signature in pilot on an application's metric is refused,
	// a live one is read.
	hidden, _ := statsBox(t, analyticsOnly, true, f)
	if text, failed := call(t, hidden, "backtest_signature", map[string]any{"check": "analytics.requests"}); !failed || !strings.Contains(text, "hidden from AI") {
		t.Errorf("a pilot's application metric, hidden: %v %s", failed, text)
	}
	f.signature.Live, f.signature.State = true, "live"
	if text, failed := call(t, hidden, "backtest_signature", map[string]any{"check": "analytics.requests"}); failed {
		t.Errorf("a live signature's own metric, hidden: %s", text)
	}
}

// A source detected and never tested does not say how often its store
// scrapes: the backtest takes the usual 30 s, as Lestrade's lanes and the
// rates do, and its answer says so, where it refused before (the M3
// grading's backtest question, on a console whose source was detected).
func TestABacktestOnAnUntestedSourceTakesTheUsualScrape(t *testing.T) {
	f := &fakes{untested: true, signature: Signature{Check: "analytics.requests", Title: "Requests", State: "pilot", Version: 2,
		Spec: firetest.Spec{Check: "analytics.requests", Detector: firetest.DetectorInvariantBreak, Metric: "app_requests_total"}, Within: 20 * time.Minute}}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "backtest_signature", map[string]any{"check": "analytics.requests"})
	if failed {
		t.Fatal(text)
	}
	if f.btScrape != firetest.DefaultScrape {
		t.Errorf("the backtest was given a scrape of %s", f.btScrape)
	}
	if out := decode(t, text); !strings.Contains(fmt.Sprint(out["scrape"]), "taken as 30s") || out["fired"] != float64(6) {
		t.Errorf("the answer: %s", text)
	}
}

// incident_timeline: built through the asker's Querier and May, at most
// 50 lines, and a line on an object they may not see left out; the
// chart's points are never returned.
func TestIncidentTimeline(t *testing.T) {
	f := &fakes{events: 80}
	tb, _ := statsBox(t, analyticsOnly, false, f)
	text, failed := call(t, tb, "incident_timeline", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "window": "30d"})
	if failed {
		t.Fatal(text)
	}
	noSamples(t, "incident_timeline", text)
	out := decode(t, text)
	lines, _ := out["lines"].([]any)
	if len(lines) != maxTimelineLines || out["total"] != float64(79) || !strings.Contains(fmt.Sprint(out["cut"]), "50 of 79") {
		t.Errorf("the lines: %d of %v, %v", len(lines), out["total"], out["cut"])
	}
	if strings.Contains(text, "billing") {
		t.Errorf("a line on an object elsewhere: %s", text)
	}
	if f.request == nil || f.request.To.Sub(f.request.From) != maxTimelineWindow || f.request.Show != timeline.ShowEverything || f.request.Object.Name != "query-engine" {
		t.Errorf("the request: %+v", f.request)
	}
	if f.viewer == nil || f.viewer.May(firetest.Object{Kind: "Pod", Namespace: "billing", Name: "x"}) || !f.viewer.May(firetest.Object{Kind: "Pod", Namespace: "analytics", Name: "x"}) {
		t.Error("the viewer's May is not the person's")
	}
	for _, ns := range f.timelineNS {
		if ns != "analytics" {
			t.Errorf("the timeline read %s through the asker's Querier", ns)
		}
	}
	// The whole cluster, for one who sees it all.
	all, _ := statsBox(t, promscope.Grant{All: true, Nodes: true}, false, &fakes{events: 3})
	if text, failed := call(t, all, "incident_timeline", map[string]any{"show": "changes"}); failed || !strings.Contains(text, "the whole cluster") {
		t.Errorf("the whole cluster: %v %s", failed, text)
	}
	// Hidden: the Querier refuses an application's metric, and the
	// timeline says what it could not read.
	f3 := &fakes{events: 1}
	hidden, _ := statsBox(t, analyticsOnly, true, f3)
	if _, failed := call(t, hidden, "incident_timeline", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine"}); failed {
		t.Fatal("hidden")
	}
	// An anomaly's words hold the figures of its metric: those that may be
	// the application's own are left out, and only when hidden.
	for _, c := range []struct {
		metric string
		hide   bool
		told   bool
	}{{"container_file_descriptors", true, false}, {"container_file_descriptors", false, true}, {"container_memory_working_set_bytes", true, true}} {
		box, _ := statsBox(t, analyticsOnly, c.hide, &fakes{events: 1, moved: c.metric})
		text, failed := call(t, box, "incident_timeline", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine"})
		if failed || strings.Contains(text, "4091") != c.told || !strings.Contains(text, c.metric) {
			t.Errorf("%s, hidden %v: %s", c.metric, c.hide, text)
		}
	}
	if err := (asker{hide: true}).guardOnly("app_requests_total"); !errors.Is(err, ErrAppMetricsHidden) {
		t.Errorf("the hidden Querier lets an application's metric through: %v", err)
	}
}

// guardOnly is the asker's check alone.
func (a asker) guardOnly(q string) error { return guard(q, a.allow...) }

// guard keeps the catalogue's metrics, and the names allowed beside them.
func TestGuard(t *testing.T) {
	for q, ok := range map[string]bool{
		`rate(container_cpu_usage_seconds_total{namespace="a"}[5m])`: true,
		`app_requests_total`:    false,
		`{namespace="a"}`:       false,
		`{__name__=~"kube_.*"}`: false,
		`kube_pod_info and on (pod) fabric_connection_drops_total`:             false,
		`increase(fabric_connection_drops_total[5m]) > 0 and on (pod) up == 1`: false,
	} {
		if err := guard(q); (err == nil) != ok {
			t.Errorf("%s: %v", q, err)
		}
	}
	if err := guard(`increase(fabric_connection_drops_total[5m]) > 0 and on (pod) kube_pod_info`, "fabric_connection_drops_total"); err != nil {
		t.Errorf("the allowed name: %v", err)
	}
	if err := guard(`fabric_connection_drops_total + app_requests_total`, "fabric_connection_drops_total"); err == nil {
		t.Error("another name beside the allowed one")
	}
	if err := guard(`(`, "x"); err == nil {
		t.Error("not a query")
	}
}

// The time to a limit, rising and falling.
func TestToLimit(t *testing.T) {
	l := &stats.Limit{Value: 8, Text: "limit"}
	for _, c := range []struct {
		now, slope float64
		l          *stats.Limit
		want       string
	}{
		{5, 0.5, l, "about 6h at its trend"},
		{8, 0.5, l, "at its limit now"},
		{5, -1, l, "not on course"},
		{5, 1, &stats.Limit{Value: 0, Below: true}, "not on course"},
		{5, -2, &stats.Limit{Value: 0, Below: true}, "about 2h30m at its trend"},
		{5, 1e-9, l, "more than a year"},
		{5, 1, nil, ""},
	} {
		if got := toLimit(c.now, c.slope, c.l); !strings.Contains(got, c.want) || c.want == "" && got != "" {
			t.Errorf("%v at %v toward %+v: %q", c.now, c.slope, c.l, got)
		}
	}
}

// The store's reach (part R's, metrics.Client.Reach) bounds what a
// profile made on the fly reads, and an answer whose window starts
// before it says so, in query_metrics' words.
func TestTheExplainingToolsKeepToTheStoresReach(t *testing.T) {
	f := &fakes{}
	sc := mustScoper(t, analyticsOnly)
	store := &counting{MetricsReader: statsStore(t)}
	reach := &metrics.Reach{From: metricsNow.Add(-3 * time.Hour), Basis: metrics.ReachOldest}
	tb := New(Console{
		Metrics: func(context.Context) (Metrics, error) {
			return Metrics{Client: store, Scoper: sc, Scrape: 30 * time.Second, Retention: 15 * 24 * time.Hour, Reach: reach, Now: func() time.Time { return metricsNow }}, nil
		},
		Observe: func(context.Context) (*Observe, error) { return f.observe(analyticsOnly), nil },
	}, "c", auth.Session{}, false)
	text, failed := call(t, tb, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "metric": "container_memory_working_set_bytes", "window": "6h"})
	if failed || !strings.Contains(text, "The window starts before the store's reach") || !strings.Contains(text, "over 3h") {
		t.Errorf("describe_metric within the reach: %v %s", failed, text)
	}
	if text, _ := call(t, tb, "find_changes", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "window": "2h"}); !strings.Contains(text, "before the store's reach") || !strings.Contains(text, "does not reach a week back") {
		t.Errorf("find_changes: %s", text)
	}
	if text, _ := call(t, tb, "compare_peers", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "spark-executor", "metric": "fabric_connection_drops_total", "window": "1h"}); strings.Contains(text, "reach") {
		t.Errorf("a window within the reach says nothing of it: %s", text)
	}
}

// With the statistics themselves (part A's), on the scenarios: the leak
// after a rollout is a rising floor on course to its 8 GiB limit within
// hours; the ledger's p99 latency, which stepped from 50 to 150 ms an
// hour ago, is what find_changes finds risen; and 14 of the 40 spark
// executors differ from their siblings in fabric drops.
func TestTheExplainingToolsWithTheStatistics(t *testing.T) {
	g := promscope.Grant{Namespaces: []string{"analytics", "payments"}}
	sc := mustScoper(t, g)
	store := statsStore(t)
	o := &Observe{May: mayOf(g), Classify: stats.Classify, Tests: stats.Tests, RankChanges: stats.RankChanges,
		ComparePeers: stats.ComparePeers, Correlate: stats.Correlate, TrendOf: stats.TrendOf, Arrival: stats.Arrival}
	tb := New(Console{
		Metrics: func(context.Context) (Metrics, error) {
			return Metrics{Client: store, Scoper: sc, Scrape: 30 * time.Second, Retention: 15 * 24 * time.Hour, Now: func() time.Time { return metricsNow }}, nil
		},
		Observe: func(context.Context) (*Observe, error) { return o, nil },
	}, "c", auth.Session{}, false)
	text, failed := call(t, tb, "describe_metric", map[string]any{"kind": "Deployment", "namespace": "analytics", "name": "query-engine", "metric": "container_memory_working_set_bytes", "window": "3h"})
	if failed {
		t.Fatal(text)
	}
	noSamples(t, "describe_metric", text)
	// The finding marshals as the design writes it (part A's MarshalJSON).
	var out struct {
		Profiles []struct {
			Limit  map[string]any `json:"limit"`
			Trend  map[string]any `json:"trendInWindow"`
			Course map[string]any `json:"onCourse"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Profiles) != 1 {
		t.Fatalf("%v: %s", err, text)
	}
	p := out.Profiles[0]
	reaches, _ := p.Trend["reachesLimit"].(map[string]any)
	if p.Trend["significant"] != true || reaches == nil || p.Limit["value"] == nil || p.Course["kind"] != stats.FindingTrendToLimit || p.Course["reachesLimitIn"] == nil {
		t.Fatalf("the leak's trend and arrival: %s", text)
	}
	from, _ := time.Parse(time.RFC3339, fmt.Sprint(reaches["from"]))
	if d := from.Sub(metricsNow); d < time.Hour || d > 24*time.Hour {
		t.Errorf("the leak reaches its limit in %s: %s", d, text)
	}
	t.Logf("describe_metric: %s", text)
	text, failed = call(t, tb, "compare_peers", map[string]any{"kind": "StatefulSet", "namespace": "analytics", "name": "spark-executor", "metric": "fabric_connection_drops_total", "window": "1h"})
	if failed || !strings.Contains(text, `"peers":40`) || !strings.Contains(text, "10 most different of 14") {
		t.Errorf("compare_peers: %s", text)
	}
	text, failed = call(t, tb, "find_changes", map[string]any{"kind": "Deployment", "namespace": "payments", "name": "ledger-api", "window": "1h"})
	if failed || !strings.Contains(text, `"metric":"http_request_duration_seconds"`) || !strings.Contains(text, `"direction":"up"`) {
		t.Errorf("find_changes: %s", text)
	}
	t.Logf("find_changes: %s", text)
}

// metadataOnly is a store that knows only its metrics' types.
type metadataOnly struct {
	MetricsReader
	types map[string]string
}

func (s metadataOnly) Metadata(_ context.Context, _ metrics.Scoper, name string) ([]metrics.Metadata, error) {
	if t, ok := s.types[name]; ok {
		return []metrics.Metadata{{Type: t}}, nil
	}
	return nil, errors.New("no metadata")
}

// A counter is known by the store's metadata first, by its name only
// where the store does not say.
func TestACounterIsKnownByItsType(t *testing.T) {
	m := Metrics{Client: metadataOnly{types: map[string]string{"requests_served": "counter", "queue_total": "gauge", "odd_total": "unknown"}}}
	for name, want := range map[string]bool{"requests_served": true, "queue_total": false, "odd_total": true, "nothing_known_total": true, "nothing_known": false} {
		if got := isCounter(context.Background(), m, name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
