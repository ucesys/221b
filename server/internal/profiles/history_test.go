package profiles

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
)

// An application that is new is not known to be constant: its metric is
// watched once it has a profile's least history, over which it is said to
// be constant, not over the whole of the store's.
func TestAConstantNeedsHistory(t *testing.T) {
	c := &clock{t: t0}
	pods := slices.Concat(made("shop", "StatefulSet", "old", 1, 1, t0), made("shop", "StatefulSet", "days", 1, 1, t0), made("shop", "StatefulSet", "new", 1, 1, t0),
		// Its pods are of today, the workload is not.
		made("shop", "Deployment", "rolled", 1, 40, t0))
	for i := range pods {
		switch pods[i].owner {
		case "days":
			pods[i].from = t0.Add(-72 * time.Hour)
		case "new":
			pods[i].from = t0.Add(-20 * time.Minute)
		}
	}
	gens := madeSeries(pods, t0, Step)
	capped, _ := madeStore(gens)
	for name, q := range map[string]firetest.Querier{"made": capped, "engine": engineStore(t, c, gens)} {
		_, list := passOver(t, c, q, PassOptions{Catalogue: itemsOf(), Watched: func(context.Context, string) ([]string, error) { return []string{"shop"}, nil }}, nil)
		since := map[string]time.Duration{}
		for _, p := range list {
			if p.Metric == "drops_total" && p.Kind == stats.ProfileConstant {
				since[p.Object.Name] = p.HistoryEnd.Sub(p.HistoryStart)
			}
		}
		if _, ok := since["new"]; ok || len(since) != 3 {
			t.Fatalf("%s: constant: %v", name, since)
		}
		if since["old"] != History || since["rolled"] < History-3*time.Hour || since["days"] > 72*time.Hour || since["days"] < 71*time.Hour {
			t.Errorf("%s: over %v", name, since)
		}
	}
}

// A pod is measured against its containers' limits only where every one of
// them has one: an application beside a sidecar with a limit is not near
// the sidecar's.
func TestAPodsLimitNeedsEveryContainers(t *testing.T) {
	c := &clock{t: t0}
	pods := slices.Concat(made("shop", "StatefulSet", "bounded", 1, 1, t0), made("shop", "StatefulSet", "sidecar", 1, 1, t0))
	gens := madeSeries(pods, t0, Step)
	from := t0.Truncate(Step).Add(-History - time.Hour)
	one := func(v float64) func(time.Time) (float64, bool) {
		return func(time.Time) (float64, bool) { return v, true }
	}
	add := func(pod, container string, limited bool) {
		for metric, res := range map[string]string{"container_memory_working_set_bytes": "memory", "container_cpu_usage_seconds_total": "cpu"} {
			gens = append(gens, promsim.Generated{Labels: map[string]string{"__name__": metric, "namespace": "shop", "pod": pod, "container": container}, From: from, Step: Step, Value: one(1e9)})
			if limited {
				gens = append(gens, promsim.Generated{Labels: map[string]string{"__name__": "kube_pod_container_resource_limits", "namespace": "shop", "pod": pod, "container": container, "resource": res},
					From: from, Step: Step, Value: one(2e9)})
			}
		}
	}
	add("bounded-0", "second", true)
	add("sidecar-0", "unbounded", false)
	q := engineStore(t, c, gens)
	it, _ := ItemOf("workload.memory-floor")
	cpu, _ := ItemOf("workload.cpu")
	threads, _ := ItemOf("workload.threads")
	for _, it := range []Item{it, cpu, threads} {
		res, err := q.Query(context.Background(), Fill(it.LimitQuery, "shop"), t0)
		if err != nil {
			t.Fatalf("%s: %v", it.Key, err)
		}
		got := map[string]float64{}
		for _, s := range res.Series {
			got[s.Labels["pod"]] = s.Points[0].V
		}
		if it.Key == "workload.threads" {
			continue // it reads: no container of these has a limit of threads
		}
		if _, ok := got["sidecar-0"]; ok || got["bounded-0"] < 2e9 {
			t.Errorf("%s: limits %v", it.Key, got)
		}
	}
}
