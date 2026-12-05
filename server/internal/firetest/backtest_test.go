package firetest

import (
	"context"
	"testing"
	"time"
)

// MX-18: on the simulator's fifteen days, the fabric-drop signature gives
// the four numbers its scenario was made to give, as the Signature screen
// draws them: 6 times it would have fired, 1 during a change and left out,
// 4 of the 5 followed by the outcome, an 11-minute median warning.
func TestTheBacktestGivesTheDrawnNumbersMX18(t *testing.T) {
	s := newStore(t, []string{"fabric-drop-history"})
	now := zero.Add(time.Minute)
	s.c.set(now)
	r, err := Backtest(context.Background(), s.q, fabricDrop(), StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Fired: 6, DuringChange: 1, Followed: 4, MedianLead: 11 * time.Minute}
	if r != want {
		t.Fatalf("the backtest gave %+v, want %+v", r, want)
	}
	// Asked in chunks, none over the 11,000 points a series the store and
	// the client allow (decision 12).
	chunks := 0
	for _, rg := range s.rec.ranges {
		if n := int(rg.End.Sub(rg.Start)/rg.Step) + 1; n > MaxPoints {
			t.Errorf("a range of %d points: %+v", n, rg)
		}
		if rg.End.Sub(rg.Start) > 24*time.Hour {
			chunks++
		}
	}
	if chunks != 12 {
		t.Errorf("%d long chunks asked; fifteen days at 30 s are four for each of the three queries", chunks)
	}
	// A signature that names no outcome is never followed, and its
	// firings still count.
	bare := fabricDrop()
	bare.Outcomes = nil
	r, err = Backtest(context.Background(), s.q, bare, StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil || r != (Result{Fired: 6, DuringChange: 1}) {
		t.Fatalf("with no outcome: %+v %v", r, err)
	}
	// Within ten minutes, only the warnings of 9 and 10 minutes followed.
	r, err = Backtest(context.Background(), s.q, fabricDrop(), StoreOutcomes(s.q, 30*time.Second), 10*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil || r != (Result{Fired: 6, DuringChange: 1, Followed: 2, MedianLead: (9*time.Minute + 10*time.Minute) / 2}) {
		t.Fatalf("within ten minutes: %+v %v", r, err)
	}
}

// MX-18: a store that holds too little history is told so, with how much
// it holds.
func TestTooLittleHistoryIsSaidMX18(t *testing.T) {
	s := newStore(t, []string{"fabric-drop"})
	now := s.c.now()
	r, err := Backtest(context.Background(), s.q, fabricDrop(), StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !r.TooLittle || r.Fired != 0 || r.Reason != "the store holds 2 hours of fabric_connection_drops_total in this window, and a backtest needs 12 hours at least" {
		t.Fatalf("%+v", r)
	}
	none := Spec{Detector: DetectorInvariantBreak, Metric: "engine_heartbeats_missed_total"}
	r, err = Backtest(context.Background(), s.q, none, StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-24*time.Hour), now, 30*time.Second)
	if err != nil || !r.TooLittle || r.Reason != "the store holds no engine_heartbeats_missed_total in this window" {
		t.Fatalf("no series: %+v %v", r, err)
	}
	if _, err := Backtest(context.Background(), s.q, fabricDrop(), StoreOutcomes(s.q, 0), 0, now.Add(-time.Hour), now, 0); err == nil {
		t.Fatal("a backtest with no within ran")
	}
	if _, err := Backtest(context.Background(), s.q, fabricDrop(), StoreOutcomes(s.q, 0), time.Minute, now, now.Add(-time.Hour), 0); err == nil {
		t.Fatal("a backtest of no window ran")
	}
}

// The changes of the past, read from kube-state-metrics: the rollout of
// fabric-drop-rollout is under way from the zero to ten minutes after, and
// then settles for five.
func TestPastChangesFromKubeStateMetrics(t *testing.T) {
	s := newStore(t, []string{"fabric-drop-rollout"})
	ix, err := pastChanges(context.Background(), s.q, zero.Add(-30*time.Minute), zero.Add(30*time.Minute), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	sts := changeKey("StatefulSet", "ingest", "executor")
	executor := func(at time.Time) []Hit {
		return []Hit{{At: at, Object: Object{Kind: "Pod", Namespace: "ingest", Name: "executor-2", WorkloadKind: "StatefulSet", WorkloadName: "executor"}}}
	}
	if !ix.at(sts, zero, zero) || ix.at(sts, zero.Add(-30*time.Minute), zero.Add(-30*time.Second)) {
		t.Fatalf("the rollout: %v", ix[sts])
	}
	for d, want := range map[time.Duration]bool{-time.Minute: false, 0: true, 5 * time.Minute: true, 14 * time.Minute: true, 17 * time.Minute: false} {
		if got := ix.underWay(executor(zero.Add(d))); got != want {
			t.Errorf("at %s under way %v, want %v", d, got, want)
		}
	}
	const script = `# A Deployment rolling out, a pod being deleted and a node cordoned, from the zero.
history 1h
load 30s
  kube_deployment_metadata_generation{namespace="shop", deployment="api", pod="kube-state-metrics-0"} 4x119 5x40
  kube_deployment_status_observed_generation{namespace="shop", deployment="api", pod="kube-state-metrics-0"} 4x120 5x39
  kube_deployment_spec_replicas{namespace="shop", deployment="api"} 3x159
  kube_deployment_status_replicas{namespace="shop", deployment="api"} 3x119 4x6 3x33
  kube_deployment_status_replicas_updated{namespace="shop", deployment="api"} 3x119 0x2 1x2 2x2 3x33
  kube_pod_deletion_timestamp{namespace="shop", pod="api-7c9d-x2", uid="u1"} _x120 1x3
  kube_node_spec_unschedulable{node="w-71", namespace="monitoring", pod="kube-state-metrics-0"} 0x119 1x40
`
	s = newStore(t, nil, script)
	ix, err = pastChanges(context.Background(), s.q, zero.Add(-30*time.Minute), zero.Add(30*time.Minute), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{changeKey("Deployment", "shop", "api"), changeKey("Pod", "shop", "api-7c9d-x2"), changeKey("Node", "", "w-71")} {
		if !ix.at(k, zero, zero.Add(30*time.Second)) || ix.at(k, zero.Add(-30*time.Minute), zero.Add(-30*time.Second)) {
			t.Errorf("%s: %v", k, ix[k])
		}
	}
	// kube-state-metrics' own pod is on the node's series, and is no pod
	// being deleted.
	if _, ok := ix[changeKey("Pod", "monitoring", "kube-state-metrics-0")]; ok || len(ix) != 3 {
		t.Errorf("the changes: %v", ix)
	}
	// A pod on the cordoned node fires during a change.
	onNode := []Hit{{At: zero.Add(10 * time.Minute), Object: Object{Kind: "Pod", Namespace: "web", Name: "w", Node: "w-71"}}}
	if !ix.underWay(onNode) {
		t.Error("a firing on the cordoned node was not during a change")
	}
}

// A firing joins a warning within two minutes of its first, on an object
// that shares a workload or a node (decision 6).
func TestFiringsAreGroupedAsTheWatchGroupsThem(t *testing.T) {
	hit := func(d time.Duration, name, node, workload string) Hit {
		return Hit{At: zero.Add(d), Object: Object{Kind: "Pod", Namespace: "a", Name: name, Node: node, WorkloadKind: "StatefulSet", WorkloadName: workload}}
	}
	gs := group([]Hit{
		hit(0, "e-0", "w-1", "e"),
		hit(30*time.Second, "e-1", "w-2", "e"), // the workload
		hit(time.Minute, "x-0", "w-1", "x"),    // the node
		hit(90*time.Second, "y-0", "w-9", "y"), // neither
		hit(3*time.Minute, "e-2", "w-1", "e"),  // too late
		hit(3*time.Minute+10*time.Second, "y-1", "w-9", "y"),
	})
	var sizes []int
	for _, g := range gs {
		sizes = append(sizes, len(g))
	}
	if len(gs) != 3 || sizes[0] != 3 || sizes[1] != 2 || sizes[2] != 1 || gs[1][0].Object.Name != "y-0" || gs[2][0].Object.Name != "e-2" {
		t.Fatalf("groups of %v", sizes)
	}
	if median([]time.Duration{9, 10, 12, 14}) != 11 || median([]time.Duration{3, 1, 2}) != 2 || median(nil) != 0 {
		t.Fatal("median")
	}
	if words(150*time.Minute) != "2 hours" || words(3*24*time.Hour) != "3 days" || words(time.Minute) != "1 minute" {
		t.Fatal("words")
	}
}
