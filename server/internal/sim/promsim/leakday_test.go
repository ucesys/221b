package promsim

import (
	"math"
	"strings"
	"testing"
	"time"
)

// TestScenarioLeakDay replays leak-day, the design's day of the leak
// (docs/observability.md, "The incident timeline"), which ends at the zero
// (Phase 14 M3, MX-16).
func TestScenarioLeakDay(t *testing.T) {
	p, c, srv := newProm(t, Options{}, "leak-day")
	const gib = 1 << 30
	var (
		onset = zero.Add(-(8*time.Hour + 48*time.Minute))
		oom2  = zero.Add(-(time.Hour + 35*time.Minute))
		oom4  = zero.Add(-time.Hour)
	)
	value := func(expr string, at time.Time) float64 {
		t.Helper()
		v := query(t, srv.URL, expr, at)
		if len(v) != 1 {
			t.Fatalf("%s at %s: %d samples", expr, at, len(v))
		}
		return v[0].float(t)
	}
	floor := func(pod string, at time.Time) float64 {
		return value(`min_over_time(container_memory_working_set_bytes{namespace="analytics", pod="`+pod+`", container="executor"}[20m])`, at)
	}
	pods := []string{"engine-executor-0", "engine-executor-1", "engine-executor-2", "engine-executor-3", "engine-executor-4", "engine-executor-5"}
	// Six replicas of one StatefulSet, each with its memory limit of 8 GiB.
	if got := value(`count(kube_pod_info{namespace="analytics", created_by_kind="StatefulSet", created_by_name="engine-executor"})`, zero); got != 6 {
		t.Fatalf("%v executors", got)
	}
	if got := value(`max(kube_statefulset_replicas{statefulset="engine-executor"})`, zero); got != 6 {
		t.Fatalf("the StatefulSet wants %v replicas", got)
	}
	if got := value(`min(kube_pod_container_resource_limits{namespace="analytics", pod=~"engine-executor-.*", resource="memory"})`, zero); got != 8*gib {
		t.Fatalf("the limit is %.2f GiB", got/gib)
	}
	for _, pod := range pods {
		// Before the onset the floor stays where it is; after it, it rises
		// 0.6 GiB an hour, until a restart.
		a, b := floor(pod, onset.Add(-3*time.Hour)), floor(pod, onset)
		if math.Abs(a-b) > 0.01*gib {
			t.Errorf("%s: the floor moved before the onset: %.2f to %.2f GiB", pod, a/gib, b/gib)
		}
		from, to := onset.Add(time.Hour), onset.Add(6*time.Hour)
		if rate := (floor(pod, to) - floor(pod, from)) / 5 / gib; math.Abs(rate-0.6) > 0.02 {
			t.Errorf("%s: the floor rises %.3f GiB an hour, want 0.6", pod, rate)
		}
		// It saws: a cycle of 20 minutes rises well above its floor.
		if top := value(`max_over_time(container_memory_working_set_bytes{pod="`+pod+`"}[20m])`, onset.Add(-time.Hour)); top-a < 0.25*gib {
			t.Errorf("%s: the saw rises %.2f GiB in a cycle", pod, (top-a)/gib)
		}
		// Never at the limit.
		if top := value(`max_over_time(container_memory_working_set_bytes{pod="`+pod+`"}[1d])`, zero); top >= 8*gib {
			t.Errorf("%s: at the limit, %.3f GiB", pod, top/gib)
		}
	}
	// engine-executor-2 and -4 are killed for memory at their limit, and
	// restart with a low floor.
	for pod, at := range map[string]time.Time{"engine-executor-2": oom2, "engine-executor-4": oom4} {
		if got := value(`container_memory_working_set_bytes{pod="`+pod+`"}`, at.Add(-30*time.Second)); got < 7.9*gib {
			t.Errorf("%s: %.2f GiB before it was killed", pod, got/gib)
		}
		restarts := `kube_pod_container_status_restarts_total{namespace="analytics", pod="` + pod + `"}`
		if a, b := value(restarts, at.Add(-30*time.Second)), value(restarts, at); a != 0 || b != 1 {
			t.Errorf("%s: restarts %v then %v", pod, a, b)
		}
		reason := `kube_pod_container_status_last_terminated_reason{namespace="analytics", pod="` + pod + `", reason="OOMKilled"}`
		if got := query(t, srv.URL, reason, at.Add(-30*time.Second)); len(got) != 0 {
			t.Errorf("%s: a last reason before it was killed", pod)
		}
		if got := value(reason, at); got != 1 {
			t.Errorf("%s: no OOMKilled at its restart", pod)
		}
		if got := floor(pod, at.Add(30*time.Minute)); got > 2.5*gib {
			t.Errorf("%s: the floor after its restart is %.2f GiB", pod, got/gib)
		}
	}
	if got := value(`sum(kube_pod_container_status_restarts_total{namespace="analytics", pod=~"engine-executor-.*"})`, zero); got != 2 {
		t.Errorf("%v restarts in the day, want 2", got)
	}
	// The other four floors reach the limit within the hour after the zero.
	for _, pod := range []string{"engine-executor-0", "engine-executor-1", "engine-executor-3", "engine-executor-5"} {
		if hours := (8*gib - floor(pod, zero)) / gib / 0.6; hours <= 0 || hours >= 1 {
			t.Errorf("%s: the limit is %.2f hours away at the zero", pod, hours)
		}
	}
	// The query latency's p99 doubles at the first OOMKilled.
	p99 := `histogram_quantile(0.99, sum by (le) (rate(engine_query_duration_seconds_bucket{namespace="analytics"}[5m])))`
	before, after := value(p99, oom2.Add(-10*time.Minute)), value(p99, oom2.Add(10*time.Minute))
	if math.Abs(before-0.1833) > 0.001 || math.Abs(after/before-2) > 0.01 {
		t.Errorf("p99 %.4f s before, %.4f s after", before, after)
	}
	if got := value(p99, oom2.Add(-6*time.Hour)); math.Abs(got-before) > 0.001 {
		t.Errorf("p99 %.4f s in the morning", got)
	}
	// The Helm release: revision 41 at -8h50m, 40 days before.
	rel := p.ScenarioReleases("leak-day")
	if len(rel) != 2 || rel[1] != (Release{Namespace: "analytics", Name: "engine", Revision: 41, At: zero.Add(-(8*time.Hour + 50*time.Minute)), Chart: "engine", Version: "4.1.0"}) || rel[0].Revision != 40 || !rel[0].At.Equal(zero.Add(-6*24*time.Hour)) {
		t.Fatalf("releases %+v", rel)
	}
	// The rule ExecutorRestarting: pending at the restart, firing two
	// minutes after it, and quiet in the morning.
	c.set(oom2.Add(30 * time.Second))
	if a := alertsNow(t, srv.URL); len(a) != 1 || a[0].State != "pending" || a[0].Labels["pod"] != "engine-executor-2" {
		t.Fatalf("at the restart: %+v", a)
	}
	c.set(oom2.Add(3 * time.Minute))
	if a := alertsNow(t, srv.URL); len(a) != 1 || a[0].State != "firing" || a[0].Labels["alertname"] != "ExecutorRestarting" || a[0].Labels["severity"] != "warning" {
		t.Fatalf("three minutes after: %+v", a)
	}
	c.set(zero.Add(-3 * time.Hour))
	if a := alertsNow(t, srv.URL); len(a) != 0 {
		t.Fatalf("in the afternoon: %+v", a)
	}
}

// TestReleaseLines: a release line names a revision of a Helm release at
// an offset from the zero; anything else is refused with its line.
func TestReleaseLines(t *testing.T) {
	const tail = "load 30s\n  up{job=\"x\"} 1x3\n"
	bad := map[string]string{
		"release engine revision=1 at=-1h chart=c version=1":          "not <namespace>/<name>",
		"release a/Engine revision=1 at=-1h chart=c version=1":        "not <namespace>/<name>",
		"release a/b revision=0 at=-1h chart=c version=1":             "whole number",
		"release a/b revision=1 at=soon chart=c version=1":            `at "soon"`,
		"release a/b revision=1 at=-1h chart=c":                       "needs version=",
		"release a/b revision=1 at=-1h chart=c version=1 colour=blue": "unknown key",
		"release a/b revision=1 at=-1h chart=C_1 version=1":           "not a chart",
	}
	p, _, _ := newProm(t, Options{})
	for line, want := range bad {
		if err := p.Load("x", line+"\n"+tail, zero); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "line 1") {
			t.Errorf("%s: %v, want %q", line, err, want)
		}
	}
	if err := p.Load("x", "release a/b revision=3 at=2h chart=c version=1.0.0\n"+tail, zero); err != nil {
		t.Fatal(err)
	}
	if got := p.ScenarioReleases("x"); len(got) != 1 || !got[0].At.Equal(zero.Add(2*time.Hour)) || got[0].Revision != 3 {
		t.Fatalf("%+v", got)
	}
	if p.ScenarioReleases("none") != nil {
		t.Fatal("a scenario not running has releases")
	}
}
