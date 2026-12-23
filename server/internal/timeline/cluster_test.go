package timeline

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The whole cluster's charts (MX-72) and the charts' words (MX-76) ---

// seriesNames are a chart's lines by their names in the legend.
func seriesNames(ch *metrics.ChartAnswer) []string {
	var out []string
	for _, s := range ch.Series {
		out = append(out, s.Name)
	}
	return out
}

// scopedStore is a store asked through a person's scoper, as the API's
// Querier asks: each query is narrowed, kept, and answered by the first
// part of canned it contains; one the scoper refuses is never asked.
type scopedStore struct {
	sc     *promscope.Scoper
	canned canned
	mu     sync.Mutex
	asked  []string
}

func (s *scopedStore) Query(ctx context.Context, q string, _ time.Time) (metrics.Result, error) {
	_, err := s.sc.Scope(ctx, q)
	return metrics.Result{}, err
}

func (s *scopedStore) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	scoped, err := s.sc.Scope(ctx, q)
	if err != nil {
		return metrics.Result{}, err
	}
	s.mu.Lock()
	s.asked = append(s.asked, scoped)
	s.mu.Unlock()
	return s.canned.QueryRange(ctx, scoped, r)
}

// TestTheWholeClusterIsChartedMX72: a whole cluster's window with no metric
// moment charts the cluster itself, its memory and then its vCPU in use by
// its pods against what its nodes can give, and says so. A person who may
// not see every namespace gets the pods they may see, named so, and one who
// may not list nodes no allocatable; a window with a metric moment charts
// that moment first, as before.
func TestTheWholeClusterIsChartedMX72(t *testing.T) {
	d := newDay(t)
	quiet := Request{Cluster: cluster, From: zero.Add(-11 * time.Hour), To: zero.Add(-10 * time.Hour)}
	build := func(svc *Service, v Viewer, req Request) Answer {
		t.Helper()
		ans, err := svc.Build(context.Background(), v, req)
		if err != nil {
			t.Fatal(err)
		}
		return ans
	}
	// leak-day's store: the executors' memory and vCPU (it has no
	// allocatable of its nodes).
	all := build(d.svc, Viewer{Querier: d.as(t, consoleGrant), May: everyone}, quiet)
	if all.Chart == nil || len(all.More) != 1 || all.NoChart != "" || all.Shaded != nil {
		t.Fatalf("the console's whole cluster: chart %+v, more %d, %q", all.Chart, len(all.More), all.NoChart)
	}
	if all.ChartWords != "No metric finding in this window: memory of the whole cluster, with its vCPU below." {
		t.Errorf("words %q", all.ChartWords)
	}
	if all.Chart.Key != "memory" || all.Chart.Title != "Memory of the cluster" || all.More[0].Key != "cpu" || all.More[0].Title != "vCPU of the cluster" {
		t.Errorf("charts %s %q, %s %q", all.Chart.Key, all.Chart.Title, all.More[0].Key, all.More[0].Title)
	}
	for _, ch := range []*metrics.ChartAnswer{all.Chart, &all.More[0]} {
		if ch.State != metrics.ChartReady || !slices.Equal(seriesNames(ch), []string{"in use"}) || ch.Subtitle != "in use by its pods, against what its nodes can give" {
			t.Errorf("%s: %s %s %v %q", ch.Key, ch.State, ch.Message, seriesNames(ch), ch.Subtitle)
		}
	}
	// Six executors, each between 2 GiB and its 8 GiB limit.
	if pts := all.Chart.Series[0].Points; pts[len(pts)-1].V < 6*2*gib || pts[len(pts)-1].V > 6*8*gib {
		t.Errorf("the cluster's memory %v", pts[len(pts)-1].V)
	}
	// What each person is drawn, through their scoper.
	at := quiet.From.Add(30 * time.Minute)
	pts := []metrics.Point{{T: at, V: 4 * gib}, {T: at.Add(time.Minute), V: 5 * gib}}
	svc := New(Options{Store: func(context.Context, string) (time.Duration, clusteralerts.Store) {
		return 30 * time.Second, clusteralerts.Store{}
	}})
	store := func(g promscope.Grant) *scopedStore {
		sc, err := promscope.New(g, promscope.Store{Exporters: []string{"monitoring", "kube-system"}})
		if err != nil {
			t.Fatal(err)
		}
		return &scopedStore{sc: sc, canned: canned{"container_": {{Points: pts}}, "kube_node_status_allocatable": {{Points: pts}}}}
	}
	for _, tc := range []struct {
		name  string
		grant promscope.Grant
		may   func(firetest.Object) bool
		lines []string
		words string
		scope string
	}{
		{"the console", consoleGrant, everyone, []string{"in use", "allocatable"}, "No metric finding in this window: memory of the whole cluster, with its vCPU below.", ""},
		{"a viewer of analytics", promscope.Grant{Namespaces: []string{"analytics"}}, func(o firetest.Object) bool { return o.Kind != "" && o.Namespace == "analytics" }, []string{"in use by the pods you may see"},
			"No metric finding in this window: memory of the pods you may see, with their vCPU below. What its nodes can give is shown to people who may list nodes.", `namespace=~"analytics"`},
		{"one who lists nodes too", promscope.Grant{Namespaces: []string{"analytics"}, Nodes: true}, func(o firetest.Object) bool { return o.Kind == "Node" || o.Kind != "" && o.Namespace == "analytics" },
			[]string{"in use by the pods you may see", "allocatable"}, "No metric finding in this window: memory of the pods you may see, with their vCPU below.", `namespace=~"analytics"`},
	} {
		st := store(tc.grant)
		ans := build(svc, Viewer{Querier: st, May: tc.may}, quiet)
		if ans.Chart == nil || ans.Chart.State != metrics.ChartReady || !slices.Equal(seriesNames(ans.Chart), tc.lines) || len(ans.More) != 1 || !slices.Equal(seriesNames(&ans.More[0]), tc.lines) || ans.ChartWords != tc.words {
			t.Errorf("%s: %+v %q %q", tc.name, ans.Chart, ans.ChartWords, ans.NoChart)
			continue
		}
		for _, q := range st.asked {
			if strings.Contains(q, "container_") && !strings.Contains(q, tc.scope) {
				t.Errorf("%s: asked %s", tc.name, q)
			}
			if strings.Contains(q, "allocatable") && len(tc.lines) == 1 {
				t.Errorf("%s: asked what the nodes give: %s", tc.name, q)
			}
		}
	}
	// One who may see no namespace: why, in one line.
	none := build(svc, Viewer{Querier: store(promscope.Grant{}), May: func(firetest.Object) bool { return false }}, quiet)
	if none.Chart != nil || none.NoChart != "No chart: You may see no namespace of this cluster." {
		t.Errorf("a viewer of no namespace: %+v %q", none.Chart, none.NoChart)
	}
	// The design's day has the trend's onset: its chart, as before.
	day := build(d.svc, Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, From: zero.Add(-9 * time.Hour), To: zero})
	if day.Chart == nil || day.Chart.Key != "finding" || day.ChartWords != "" || day.Shaded == nil {
		t.Errorf("the whole cluster's day: %+v %q", day.Chart, day.ChartWords)
	}
}

// TestAChartsTitleNamesItsMetricAndItsObjectMX76: a Timeline's chart is
// titled by its metric and its object, with the object's namespace and
// workload under it; a line with a series for each pod names each "pod …";
// a metric line says what moved in its chart's title's words.
func TestAChartsTitleNamesItsMetricAndItsObjectMX76(t *testing.T) {
	d := newDay(t)
	pod := overviewOf(t, d, firetest.Object{Kind: "Pod", Namespace: "analytics", Name: "engine-executor-1"})
	if pod.Chart == nil || len(pod.More) != 1 {
		t.Fatalf("the pod's charts: %+v %q", pod.Chart, pod.NoChart)
	}
	if pod.Chart.Title != "Memory of pod engine-executor-1" || pod.Chart.Subtitle != "analytics · StatefulSet engine-executor" || pod.More[0].Title != "vCPU of pod engine-executor-1" || pod.More[0].Subtitle != "analytics · StatefulSet engine-executor" {
		t.Errorf("the pod's: %q %q, %q %q", pod.Chart.Title, pod.Chart.Subtitle, pod.More[0].Title, pod.More[0].Subtitle)
	}
	if !slices.Contains(seriesNames(pod.Chart), "working set") {
		t.Errorf("the pod's memory: %v", seriesNames(pod.Chart))
	}
	set := overviewOf(t, d, engine)
	if set.Chart == nil || set.Chart.Title != "Memory of StatefulSet engine-executor" || set.Chart.Subtitle != "analytics" {
		t.Fatalf("the StatefulSet's: %+v", set.Chart)
	}
	pods := 0
	for _, s := range set.Chart.Series {
		if s.Role == metrics.RoleUse {
			if !strings.HasPrefix(s.Name, "pod engine-executor-") {
				t.Errorf("a pod's line is named %q", s.Name)
			}
			pods++
		}
	}
	if pods != 6 {
		t.Errorf("%d pods' lines", pods)
	}
	// The day: the finding's chart names its pods so too, and a moment's
	// line is in the words of its chart's title.
	ans, err := d.svc.Build(context.Background(), Viewer{Querier: d.as(t, consoleGrant), May: everyone}, Request{Cluster: cluster, Object: engine, From: zero.Add(-9 * time.Hour), To: zero})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ans.Chart.Series {
		if s.Role == metrics.RoleUse && !strings.HasPrefix(s.Name, "pod engine-executor-") {
			t.Errorf("the finding's line is named %q", s.Name)
		}
	}
	if !slices.ContainsFunc(ans.Events, func(e Event) bool {
		return e.Kind == KindMetric && e.Text == "engine_query_duration_seconds p99 of StatefulSet engine-executor doubles"
	}) {
		t.Errorf("no moment in the chart's words: %v", ans.Events)
	}
	// A pod's own moment names the pod, as its chart is titled.
	if got := momentText(ofObject("vCPU", firetest.Object{Kind: "Pod", Name: "engine-7c8b5-m9q4z"}), stats.Change{Direction: stats.Up, Before: 1, After: 1.4}, metrics.UnitCount); got != "vCPU of pod engine-7c8b5-m9q4z rises from 1 to 1.4" {
		t.Errorf("a pod's moment: %q", got)
	}
}
