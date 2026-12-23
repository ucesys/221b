package metrics

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/promscope"
)

// fakeLister answers the series of an object and the metadata of some.
type fakeLister struct {
	mu       sync.Mutex
	sets     []map[string]string
	meta     map[string]Metadata
	matched  []string
	metaAsks []string
}

func (f *fakeLister) Series(ctx context.Context, s Scoper, match []string, _, _ time.Time) ([]map[string]string, []string, error) {
	for _, m := range match {
		q, err := scopeMatch(ctx, s, m)
		if err != nil {
			return nil, nil, err
		}
		f.matched = append(f.matched, q)
	}
	return f.sets, nil, nil
}

func (f *fakeLister) Metadata(ctx context.Context, s Scoper, metric string) ([]Metadata, error) {
	if _, err := scopeMatch(ctx, s, metric); err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.metaAsks = append(f.metaAsks, metric)
	f.mu.Unlock()
	if m, ok := f.meta[metric]; ok {
		return []Metadata{m}, nil
	}
	return nil, nil
}

func set(name string, kv ...string) map[string]string {
	out := map[string]string{"__name__": name, "namespace": "analytics", "pod": "engine-executor-3", "job": "engine"}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

// An object's application metrics are its series less the catalogue's,
// a classic histogram's or a summary's parts one metric, listed a page at
// a time with the store's type and help text, searched by name.
func TestAnApplicationsMetricsAreListed(t *testing.T) {
	f := &fakeLister{
		sets: []map[string]string{
			set("container_cpu_usage_seconds_total"), set("kube_pod_info"), set("up"), set("scrape_duration_seconds"),
			set("fabric_connection_drops_total", "peer", "1"), set("fabric_connection_drops_total", "peer", "2"),
			set("engine_tasks_running"),
			set("engine_task_duration_seconds_bucket", "le", "0.1"), set("engine_task_duration_seconds_bucket", "le", "+Inf"),
			set("engine_task_duration_seconds_sum"), set("engine_task_duration_seconds_count"),
			set("rpc_latency_seconds", "quantile", "0.5"), set("rpc_latency_seconds", "quantile", "0.9"), set("rpc_latency_seconds_sum"), set("rpc_latency_seconds_count"),
			set("jvm_memory_used_bytes", "area", "heap"), set("jvm_memory_used_bytes", "area", "nonheap"),
			set("orders_count"),
		},
		meta: map[string]Metadata{
			"fabric_connection_drops_total": {Type: "counter", Help: "Connections to a peer executor dropped on the fabric network"},
			"engine_tasks_running":          {Type: "gauge", Help: "Tasks this executor is running now"},
		},
	}
	w := WindowOf(drawingEnd, 6*time.Hour, 30*time.Second)
	pod := Target{Kind: ChartPod, Namespace: "analytics", Name: "engine-executor-3"}
	got, err := ListAppMetrics(context.Background(), f, allScoper(t), pod, w, "", 0, 5)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range got.Metrics {
		names = append(names, fmt.Sprintf("%s:%s:%d", m.Name, m.Type, m.Series))
	}
	if got.Total != 6 || fmt.Sprint(names) != "[engine_task_duration_seconds:histogram:2 engine_tasks_running:gauge:1 fabric_connection_drops_total:counter:2 jvm_memory_used_bytes:gauge:2 orders_count:gauge:1]" {
		t.Errorf("%d: %v", got.Total, names)
	}
	if got.Metrics[2].Help != "Connections to a peer executor dropped on the fabric network" {
		t.Errorf("help: %+v", got.Metrics[2])
	}
	if len(f.metaAsks) != 5 {
		t.Errorf("metadata asked for %v: only the page's", f.metaAsks)
	}
	if fmt.Sprint(f.matched) != `[{namespace="analytics",pod="engine-executor-3"}]` {
		t.Errorf("matched: %v", f.matched)
	}
	next, _ := ListAppMetrics(context.Background(), f, allScoper(t), pod, w, "", 5, 5)
	if len(next.Metrics) != 1 || next.Metrics[0].Name != "rpc_latency_seconds" || next.Metrics[0].Type != "summary" || next.Metrics[0].Series != 2 {
		t.Errorf("the next page: %+v", next)
	}
	found, _ := ListAppMetrics(context.Background(), f, allScoper(t), pod, w, "ENGINE", 0, 5)
	if found.Total != 2 {
		t.Errorf("searched: %+v", found)
	}
	// A viewer of the namespace: the selector is theirs; of another, refused.
	viewer, _ := promscope.New(promscope.Grant{Namespaces: []string{"analytics"}}, promscope.Store{})
	f.matched = nil
	if _, err := ListAppMetrics(context.Background(), f, viewer, pod, w, "", 0, 5); err != nil || !strings.Contains(f.matched[0], `__name__!~`) {
		t.Errorf("for a viewer: %v %v", err, f.matched)
	}
	other, _ := promscope.New(promscope.Grant{Namespaces: []string{"web"}}, promscope.Store{})
	if _, err := ListAppMetrics(context.Background(), f, other, pod, w, "", 0, 5); !errors.Is(err, promscope.ErrRefused) {
		t.Errorf("for a viewer of another namespace: %v", err)
	}
}

// An application metric is charted by its kind: a counter as a rate, a
// gauge as it is, a histogram of either kind as p50, p90 and p99, a
// summary by its quantiles; each query parses and is scoped; a name that
// is not an application's is refused.
func TestAnApplicationMetricIsChartedByItsKind(t *testing.T) {
	w := WindowOf(drawingEnd, 6*time.Hour, 30*time.Second)
	pod := Target{Kind: ChartPod, Namespace: "analytics", Name: "engine-executor-3"}
	work := Target{Kind: ChartWorkload, WorkloadKind: "statefulsets", Namespace: "analytics", Name: "engine-executor"}
	p := parser.NewParser(parser.Options{})
	viewer, _ := promscope.New(promscope.Grant{Namespaces: []string{"analytics"}}, promscope.Store{})
	for _, c := range []struct {
		target       Target
		metric, kind string
		unit         string
		want         []string
	}{
		{pod, "fabric_connection_drops_total", "counter", UnitPerSec, []string{`sum (rate(fabric_connection_drops_total{namespace="analytics",pod="engine-executor-3"}[2m]))`}},
		{work, "engine_spill_bytes_total", "counter", UnitBytesPerSec, []string{`sum by (pod) (rate(engine_spill_bytes_total{namespace="analytics",pod=~"engine-executor-[0-9]+"}[2m]))`}},
		{pod, "jvm_memory_used_bytes", "gauge", UnitBytes, []string{`jvm_memory_used_bytes{namespace="analytics",pod="engine-executor-3"}`}},
		{pod, "engine_task_duration_seconds", "histogram", UnitSeconds, []string{
			`histogram_quantile(0.5, sum by (le) (rate(engine_task_duration_seconds_bucket{namespace="analytics",pod="engine-executor-3"}[2m]))) or histogram_quantile(0.5, sum(rate(engine_task_duration_seconds{namespace="analytics",pod="engine-executor-3"}[2m])))`,
			`histogram_quantile(0.9, sum by (le) (rate(engine_task_duration_seconds_bucket{namespace="analytics",pod="engine-executor-3"}[2m]))) or histogram_quantile(0.9, sum(rate(engine_task_duration_seconds{namespace="analytics",pod="engine-executor-3"}[2m])))`,
			`histogram_quantile(0.99, sum by (le) (rate(engine_task_duration_seconds_bucket{namespace="analytics",pod="engine-executor-3"}[2m]))) or histogram_quantile(0.99, sum(rate(engine_task_duration_seconds{namespace="analytics",pod="engine-executor-3"}[2m])))`,
		}},
		{pod, "rpc_latency_seconds", "summary", UnitSeconds, []string{`max by (quantile) (rpc_latency_seconds{namespace="analytics",pod="engine-executor-3",quantile=~"0.5|0.9|0.99"})`}},
	} {
		ch, err := AppChart(c.target, w, c.metric, c.kind)
		if err != nil {
			t.Fatalf("%s: %v", c.metric, err)
		}
		var qs []string
		for _, l := range ch.Lines {
			qs = append(qs, l.Query)
			if _, err := p.ParseExpr(l.Query); err != nil {
				t.Errorf("%s does not parse: %v", l.Query, err)
			}
			if _, err := viewer.Scope(context.Background(), l.Query); err != nil {
				t.Errorf("%s for a viewer: %v", l.Query, err)
			}
		}
		if strings.Join(qs, "\n") != strings.Join(c.want, "\n") || ch.Unit != c.unit || !ch.Wide {
			t.Errorf("%s:\n%s\n%s", c.metric, strings.Join(qs, "\n"), ch.Unit)
		}
	}
	for _, bad := range []string{"node_cpu_seconds_total", "job:requests:rate5m", `x{namespace="other"}`, "up", "kube_pod_info"} {
		if _, err := AppChart(pod, w, bad, "gauge"); !errors.Is(err, ErrTarget) {
			t.Errorf("%s charted: %v", bad, err)
		}
	}
}

// An application's gauge of many unlike series keeps the ten highest and
// says so; its series are named by the labels in which they differ.
func TestAnApplicationsManySeriesAreCutToTheHighest(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	ch, _ := AppChart(Target{Kind: ChartPod, Namespace: "analytics", Name: "engine-executor-3"}, w, "jvm_memory_used_bytes", "gauge")
	answers := Charts(context.Background(), rangerFunc(func(q string) (Result, error) {
		var ss []Series
		for i := range 46 {
			ss = append(ss, Series{Labels: map[string]string{"__name__": "jvm_memory_used_bytes", "pod": "engine-executor-3", "area": fmt.Sprintf("pool-%02d", i)}, Points: pts(w.Start, float64(i))})
		}
		return Result{Series: ss}, nil
	}), allScoper(t), []Chart{ch}, w, nil)
	a := answers[0]
	if len(a.Series) != 10 || a.Series[0].Name != "area=pool-45" || fmt.Sprint(a.Cut) != "[10 of 46 series: the answer was cut to 10, the highest first]" {
		t.Errorf("%+v", a)
	}
}
