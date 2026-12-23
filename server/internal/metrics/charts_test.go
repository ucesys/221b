package metrics

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/promscope"
)

// rangerFunc answers a range query.
type rangerFunc func(query string) (Result, error)

func (f rangerFunc) QueryRange(ctx context.Context, s Scoper, query string, _ Range) (Result, error) {
	q, err := scope(ctx, s, query)
	if err != nil {
		return Result{}, err
	}
	return f(q)
}

func pts(start time.Time, vs ...float64) []Point {
	out := make([]Point, len(vs))
	for i, v := range vs {
		out[i] = Point{T: start.Add(time.Duration(i) * time.Minute), V: v}
	}
	return out
}

// Each chart answers its own state: series when its main line has some
// (a missing request or limit is not "nothing"), what matched nothing,
// what the scoping refused, what was cut off, what failed; what the
// limits cut is said.
func TestEachChartSaysWhatItHas(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	charts, _ := Catalogue(Target{Kind: ChartPod, Namespace: "web", Name: "shop-0"}, w)
	start := w.Start
	answers := Charts(context.Background(), rangerFunc(func(q string) (Result, error) {
		switch {
		case strings.Contains(q, "container_cpu_usage_seconds_total"):
			return Result{Series: []Series{{Labels: map[string]string{}, Points: pts(start, 0.5, 0.6)}}, Cut: []string{"the step was widened"}}, nil
		case strings.Contains(q, "kube_pod_container_resource_requests") && strings.Contains(q, `"cpu"`):
			return Result{Series: []Series{{Points: pts(start, 1, 1)}}}, nil
		case strings.Contains(q, "kube_pod_container_resource_limits"), strings.Contains(q, "kube_pod_container_resource_requests"):
			return Result{}, nil
		case strings.Contains(q, "container_memory_working_set_bytes"):
			return Result{}, nil
		case strings.Contains(q, "restarts"):
			return Result{}, &TimeoutError{After: 20 * time.Second}
		}
		return Result{}, &StoreError{Status: 503, Message: "Service Unavailable"}
	}), allScoper(t), charts, w, nil)
	byKey := map[string]ChartAnswer{}
	for _, a := range answers {
		byKey[a.Key] = a
	}
	cpu := byKey["cpu"]
	if cpu.State != ChartReady || len(cpu.Series) != 2 || cpu.Series[0].Role != RoleUse || cpu.Series[1].Role != RoleRequest || fmt.Sprint(cpu.Cut) != "[the step was widened]" {
		t.Errorf("vCPU: %+v", cpu)
	}
	if len(cpu.Queries) != 3 || cpu.Queries[0] != charts[0].Lines[0].Query {
		t.Errorf("vCPU's queries: %v", cpu.Queries)
	}
	if m := byKey["memory"]; m.State != ChartEmpty || m.Message != "No series matched container_memory_working_set_bytes" || len(m.Series) != 0 {
		t.Errorf("memory: %+v", m)
	}
	if r := byKey["restarts"]; r.State != ChartTimeout || !strings.Contains(r.Message, "Cut off after 20s") {
		t.Errorf("restarts: %+v", r)
	}
	if th := byKey["throttling"]; th.State != ChartFailed || !strings.Contains(th.Message, "503: Service Unavailable") {
		t.Errorf("throttling: %+v", th)
	}
	if m := MetricsOf(charts[3]); fmt.Sprint(m) != "[container_cpu_cfs_throttled_periods_total container_cpu_cfs_periods_total]" {
		t.Errorf("throttling reads %v", m)
	}
}

func allScoper(t *testing.T) Scoper {
	t.Helper()
	s, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A node's own series refused by the scoping make its charts refused, with
// the right they need; nothing refused is sent.
func TestARefusedChartSaysTheRightItNeeds(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	charts, _ := Catalogue(Target{Kind: ChartNode, Name: "node-1", Address: "192.0.2.10"}, w)
	blind, _ := promscope.New(promscope.Grant{Namespaces: []string{"web"}}, promscope.Store{Exporters: []string{"monitoring"}})
	var mu sync.Mutex
	var sent []string
	answers := Charts(context.Background(), rangerFunc(func(q string) (Result, error) {
		mu.Lock()
		sent = append(sent, q)
		mu.Unlock()
		return Result{Series: []Series{{Points: pts(w.Start, 3)}}}, nil
	}), blind, charts, w, nil)
	for _, a := range answers {
		if a.State != ChartRefused || !strings.Contains(a.Message, "list nodes") {
			t.Errorf("%s: %s %s", a.Key, a.State, a.Message)
		}
	}
	for _, q := range sent {
		if strings.Contains(q, "node_") || !strings.Contains(q, `namespace=~"web"`) {
			t.Errorf("sent for one who may not list nodes: %s", q)
		}
	}
	if len(sent) != 2 {
		t.Errorf("the pods' requests on the node are theirs to read, narrowed: %v", sent)
	}
}

// A workload of more than ten pods draws the highest, the median and the
// lowest at each moment; ten or fewer, a line each, by name.
func TestManyPodsAreDrawnAsTheirSpread(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	charts, _ := Catalogue(Target{Kind: ChartWorkload, WorkloadKind: "statefulsets", Namespace: "web", Name: "db"}, w)
	for _, n := range []int{3, 11} {
		answers := Charts(context.Background(), rangerFunc(func(q string) (Result, error) {
			if !strings.Contains(q, "container_cpu_usage_seconds_total") {
				return Result{}, nil
			}
			var ss []Series
			for i := n - 1; i >= 0; i-- {
				ss = append(ss, Series{Labels: map[string]string{"pod": fmt.Sprintf("db-%02d", i)}, Points: pts(w.Start, float64(i), float64(2*i))})
			}
			return Result{Series: ss}, nil
		}), allScoper(t), charts, w, nil)
		cpu := answers[0]
		var names []string
		for _, s := range cpu.Series {
			names = append(names, s.Name)
		}
		switch n {
		case 3:
			if fmt.Sprint(names) != "[db-00 db-01 db-02]" || cpu.Spread != 0 {
				t.Errorf("three pods: %v", names)
			}
		case 11:
			if fmt.Sprint(names) != "[highest median lowest]" || cpu.Spread != 11 {
				t.Fatalf("eleven pods: %v %d", names, cpu.Spread)
			}
			hi, med, lo := cpu.Series[0].Points, cpu.Series[1].Points, cpu.Series[2].Points
			if hi[0].V != 10 || med[0].V != 5 || lo[0].V != 0 || hi[1].V != 20 || med[1].V != 10 {
				t.Errorf("the spread: %v %v %v", hi, med, lo)
			}
		}
	}
}

// A line Labelled names each series by its label and value, "pod db-00",
// as the Timeline's charts do (MX-76); the drawers' name it by the value.
func TestALabelledLineNamesItsSeriesByTheLabel(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	ranger := rangerFunc(func(string) (Result, error) {
		return Result{Series: []Series{{Labels: map[string]string{"pod": "db-00"}, Points: pts(w.Start, 1)}, {Labels: map[string]string{"pod": "db-01"}, Points: pts(w.Start, 2)}}}, nil
	})
	for labelled, want := range map[bool]string{false: "[db-00 db-01]", true: "[pod db-00 pod db-01]"} {
		ch := Chart{Key: "cpu", Title: "vCPU", Unit: UnitVCPU, Lines: []Line{{Key: "use", Name: "in use", Role: RoleUse, Main: true, By: "pod", Labelled: labelled, Query: "sum by (pod) (x)"}}}
		var names []string
		for _, s := range Charts(context.Background(), ranger, allScoper(t), []Chart{ch}, w, nil)[0].Series {
			names = append(names, s.Name)
		}
		if fmt.Sprint(names) != want {
			t.Errorf("labelled %v: %v", labelled, names)
		}
	}
}

// A query refused as a whole by the scoping is never sent, and a client
// with no scoper sends nothing.
func TestNoChartQueryLeavesUnscoped(t *testing.T) {
	w := WindowOf(drawingEnd, time.Hour, 30*time.Second)
	charts, _ := Catalogue(Target{Kind: ChartPod, Namespace: "web", Name: "shop-0"}, w)
	answers := Charts(context.Background(), rangerFunc(func(q string) (Result, error) {
		t.Errorf("sent with no scoper: %s", q)
		return Result{}, nil
	}), nil, charts, w, nil)
	for _, a := range answers {
		if a.State != ChartFailed || a.Message != ErrNoScoper.Error() {
			t.Errorf("%s: %s %s", a.Key, a.State, a.Message)
		}
	}
}
