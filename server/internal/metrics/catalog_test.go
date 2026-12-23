package metrics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/promscope"
)

// --- The catalogue of the drawers' charts (MX-09) ---

var drawingEnd = time.Date(2026, 12, 4, 14, 10, 0, 0, time.UTC)

// The window follows the drawings' rule: a 240th of the span, at least
// the scrape interval, and a rate over four scrape intervals at least.
func TestTheWindowOfASpan(t *testing.T) {
	for _, c := range []struct {
		span, scrape time.Duration
		step, rate   time.Duration
	}{
		{time.Hour, 30 * time.Second, 30 * time.Second, 2 * time.Minute},
		{6 * time.Hour, 30 * time.Second, 90 * time.Second, 2 * time.Minute},
		{24 * time.Hour, 30 * time.Second, 6 * time.Minute, 6 * time.Minute},
		{7 * 24 * time.Hour, 30 * time.Second, 42 * time.Minute, 42 * time.Minute},
		{time.Hour, time.Minute, time.Minute, 4 * time.Minute},
		{time.Hour, 0, 30 * time.Second, 2 * time.Minute},
	} {
		w := WindowOf(drawingEnd, c.span, c.scrape)
		if w.Counted() < w.Step || (c.scrape > 0 && w.Counted() < 3*c.scrape) {
			t.Errorf("%s at %s: counts in each %s", c.span, c.scrape, w.Counted())
		}
		if w.Step != c.step || w.Rate != c.rate || !w.End.Equal(drawingEnd) || w.End.Sub(w.Start) != c.span {
			t.Errorf("%s at %s: %+v", c.span, c.scrape, w)
		}
	}
}

// drawnQueries are the queries the drawings carry in their data-query
// attributes, which were checked with promtool.
func drawnQueries(t *testing.T, page string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "design", "observability", page))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile(`data-query="(.*?)"(?: style="[^"]*")?>`).FindAllStringSubmatch(string(b), -1) {
		out = append(out, strings.ReplaceAll(m[1], "&quot;", `"`))
	}
	return out
}

func mainQueries(charts []Chart) map[string]bool {
	out := map[string]bool{}
	for _, c := range charts {
		for _, l := range c.Lines {
			out[l.Query] = true
		}
	}
	return out
}

// The catalogue writes the queries the drawings were drawn from, for the
// drawings' objects: a node's instance is matched by its address with any
// port, where the drawing names port 9100.
func TestTheCatalogueIsTheDrawingsQueries(t *testing.T) {
	w := WindowOf(drawingEnd, 6*time.Hour, 30*time.Second)
	for _, c := range []struct {
		page   string
		target Target
		skip   string
	}{
		{"PodMetrics.html", Target{Kind: ChartPod, Namespace: "analytics", Name: "engine-executor-3"}, "fabric_connection_drops_total"},
		{"WorkloadMetrics.html", Target{Kind: ChartWorkload, WorkloadKind: "statefulsets", Namespace: "analytics", Name: "engine-executor", Pods: []string{"engine-executor-0", "engine-executor-5"}}, ""},
		{"NodeMetrics.html", Target{Kind: ChartNode, Name: "w-07", Address: "192.0.2.17"}, "…"},
		{"VolumeMetrics.html", Target{Kind: ChartClaim, Namespace: "analytics", Name: "spill-engine-executor-3"}, ""},
	} {
		charts, err := Catalogue(c.target, w)
		if err != nil {
			t.Fatalf("%s: %v", c.page, err)
		}
		have := map[string]bool{}
		for q := range mainQueries(charts) {
			have[strings.ReplaceAll(q, `instance=~"192\\.0\\.2\\.17:[0-9]+"`, `instance="192.0.2.17:9100"`)] = true
		}
		drawn := drawnQueries(t, c.page)
		if len(drawn) == 0 {
			t.Fatalf("%s has no data-query", c.page)
		}
		for _, q := range drawn {
			if c.skip != "" && strings.Contains(q, c.skip) {
				continue
			}
			if !have[q] {
				t.Errorf("%s draws a query the catalogue does not write:\n%s", c.page, q)
			}
		}
	}
}

// Every query of every kind is PromQL, reads no recording rule (a name
// with a colon), reads counters as rates, and passes the scoping: whole
// for one who sees everything, narrowed for one who sees a namespace, and
// refused for a node's own series to one who may not list nodes.
func TestEveryCataloguedQueryIsScopedAndReadsRawSeries(t *testing.T) {
	w := WindowOf(drawingEnd, 6*time.Hour, 30*time.Second)
	targets := []Target{
		{Kind: ChartPod, Namespace: "web", Name: "shop-0"},
		{Kind: ChartPod, Namespace: "web", Name: "shop-0", ByContainer: true},
		{Kind: ChartWorkload, WorkloadKind: "deployments", Namespace: "web", Name: "shop"},
		{Kind: ChartWorkload, WorkloadKind: "statefulsets", Namespace: "web", Name: "db"},
		{Kind: ChartWorkload, WorkloadKind: "daemonsets", Namespace: "web", Name: "agent"},
		{Kind: ChartWorkload, WorkloadKind: "replicasets", Namespace: "web", Name: "shop-5d8f6b7c9"},
		{Kind: ChartWorkload, WorkloadKind: "jobs", Namespace: "web", Name: "report"},
		{Kind: ChartWorkload, WorkloadKind: "cronjobs", Namespace: "web", Name: "nightly"},
		{Kind: ChartNode, Name: "node-1", Address: "192.0.2.10"},
		{Kind: ChartClaim, Namespace: "web", Name: "data-db-0"},
	}
	all, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	viewer, _ := promscope.New(promscope.Grant{Namespaces: []string{"web"}, Nodes: true}, promscope.Store{Exporters: []string{"kube-system", "monitoring"}})
	blind, _ := promscope.New(promscope.Grant{Namespaces: []string{"web"}}, promscope.Store{Exporters: []string{"kube-system", "monitoring"}})
	shared, _ := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{ClusterLabel: "cluster", Cluster: "east"})
	ctx := context.Background()
	p := parser.NewParser(parser.Options{})
	for _, tg := range targets {
		charts, err := Catalogue(tg, w)
		if err != nil {
			t.Fatalf("%+v: %v", tg, err)
		}
		if len(charts) == 0 {
			t.Fatalf("%+v: no charts", tg)
		}
		over, err := Overview(tg, w)
		if err != nil || len(over) == 0 {
			t.Fatalf("%+v: no overview: %v", tg, err)
		}
		charts = append(charts, over...)
		for _, c := range charts {
			if len(MetricsOf(c)) == 0 {
				t.Errorf("%s %s reads no metric", tg.Kind, c.Key)
			}
			for _, l := range c.Lines {
				expr, err := p.ParseExpr(l.Query)
				if err != nil {
					t.Errorf("%s %s/%s does not parse: %v\n%s", tg.Kind, c.Key, l.Key, err, l.Query)
					continue
				}
				parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
					if vs, ok := n.(*parser.VectorSelector); ok {
						if strings.Contains(vs.Name, ":") {
							t.Errorf("%s reads a recording rule: %s", c.Key, vs.Name)
						}
						if strings.HasSuffix(vs.Name, "_total") && !strings.Contains(l.Query, "rate("+vs.Name) && !strings.Contains(l.Query, "increase("+vs.Name) {
							t.Errorf("%s reads the counter %s as it is", c.Key, vs.Name)
						}
					}
					return nil
				})
				if got, err := all.Scope(ctx, l.Query); err != nil || got == "" {
					t.Errorf("for everything, %s/%s: %v", c.Key, l.Key, err)
				}
				got, err := viewer.Scope(ctx, l.Query)
				if err != nil {
					t.Errorf("for a viewer of web who lists nodes, %s/%s: %v", c.Key, l.Key, err)
				} else if strings.Contains(l.Query, "namespace=") && strings.Contains(got, `namespace=~"`) && !strings.Contains(got, "kube-system") {
					t.Errorf("a query that names its namespace was widened: %s", got)
				}
				_, err = blind.Scope(ctx, l.Query)
				nodeOwn := tg.Kind == ChartNode && l.Role != RoleRequested
				switch {
				case nodeOwn && !errors.Is(err, promscope.ErrRefused):
					t.Errorf("one who may not list nodes read %s/%s: %v", c.Key, l.Key, err)
				case !nodeOwn && err != nil:
					t.Errorf("for a viewer of web, %s/%s: %v", c.Key, l.Key, err)
				}
				if got, err := shared.Scope(ctx, l.Query); err != nil || !strings.Contains(got, `cluster=~"east"`) {
					t.Errorf("on a shared store, %s/%s: %v %s", c.Key, l.Key, err, got)
				}
			}
		}
	}
}

// A workload's pods are told by its kind's way of naming them: another
// workload whose name begins the same is not among them; a pod the cache
// has that does not fit is added by name.
func TestAWorkloadsPodsByTheirNames(t *testing.T) {
	for _, c := range []struct {
		kind, name string
		pods       []string
		in, out    []string
	}{
		{"deployments", "web", nil, []string{"web-7d9f8c6b5d-q8z2m", "web-5c4b7-x2x9k"}, []string{"web-api-6b8d9c7f5-z9x8c", "web-7d9f8c6b5d", "web-0", "webx-7d9f8c6b5d-q8z2m"}},
		{"statefulsets", "engine-executor", nil, []string{"engine-executor-0", "engine-executor-12"}, []string{"engine-executor-x", "engine-executor-0-backup", "engine-executor-2-0"}},
		{"daemonsets", "agent", nil, []string{"agent-x2x9k"}, []string{"agent-api-x2x9k", "agent-0"}},
		{"jobs", "report", nil, []string{"report-x2x9k", "report-3-x2x9k"}, []string{"report-v2-x2x9k"}},
		{"cronjobs", "nightly", nil, []string{"nightly-29456789-x2x9k"}, []string{"nightly-x2x9k"}},
		{"statefulsets", "db", []string{"db-0", "custom-name"}, []string{"db-1", "custom-name"}, []string{"custom-namex"}},
		{"statefulsets", "a.b", nil, []string{"a.b-0"}, []string{"axb-0"}},
	} {
		re, ok := workloadPattern(Target{WorkloadKind: c.kind, Name: c.name, Pods: c.pods})
		if !ok {
			t.Fatalf("%s: no pattern", c.kind)
		}
		anchored := regexp.MustCompile(`^(?:` + re + `)$`)
		for _, p := range c.in {
			if !anchored.MatchString(p) {
				t.Errorf("%s %s: %s is not among its pods (%s)", c.kind, c.name, p, re)
			}
		}
		for _, p := range c.out {
			if anchored.MatchString(p) {
				t.Errorf("%s %s: %s is taken for one of its pods (%s)", c.kind, c.name, p, re)
			}
		}
	}
	if _, err := Catalogue(Target{Kind: ChartWorkload, WorkloadKind: "services", Namespace: "web", Name: "x"}, Window{}); !errors.Is(err, ErrTarget) {
		t.Errorf("a Service charted as a workload: %v", err)
	}
}

// What cannot be charted is refused before any query is written: a name
// that could break out of its quotes, a node with no address.
// TestTheOverviewIsMemoryThenVCPU: what the Timeline of a window with no
// metric finding draws (MX-44): the catalogue's own charts, a node's memory
// as what is left of it, a claim's space.
func TestTheOverviewIsMemoryThenVCPU(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	for _, c := range []struct {
		target Target
		want   string
	}{
		{Target{Kind: ChartPod, Namespace: "web", Name: "shop-0"}, "memory cpu"},
		{Target{Kind: ChartWorkload, WorkloadKind: "deployments", Namespace: "web", Name: "shop"}, "memory cpu"},
		{Target{Kind: ChartNode, Name: "node-1", Address: "192.0.2.10"}, "memory-available cpu"},
		{Target{Kind: ChartClaim, Namespace: "web", Name: "data-db-0"}, "space"},
	} {
		charts, err := Overview(c.target, w)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, ch := range charts {
			keys = append(keys, ch.Key)
		}
		if got := strings.Join(keys, " "); got != c.want {
			t.Errorf("%s: %s, want %s", c.target.Kind, got, c.want)
		}
	}
	if _, err := Overview(Target{Kind: ChartPod, Namespace: "web", Name: "no\"such"}, w); err == nil {
		t.Error("an overview of a name no object has")
	}
}

func TestTheCatalogueRefusesWhatItCannotChart(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	for _, tg := range []Target{
		{Kind: ChartPod, Namespace: "web", Name: `shop"}) or vector(1) #`},
		{Kind: ChartPod, Namespace: `web",namespace!="x`, Name: "shop"},
		{Kind: ChartPod, Name: "shop"},
		{Kind: ChartNode, Name: "node-1"},
		{Kind: ChartClaim, Namespace: "web", Name: "UPPER"},
		{Kind: "service", Namespace: "web", Name: "shop"},
	} {
		if _, err := Catalogue(tg, w); !errors.Is(err, ErrTarget) {
			t.Errorf("%+v: %v", tg, err)
		}
	}
}
