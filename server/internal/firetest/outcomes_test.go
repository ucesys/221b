package firetest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/views"
)

// The outcomes of a pod and its node, as kube-state-metrics leaves them in
// the store: db-0 restarts at 3 minutes, killed for memory; db-1 stops
// being ready at 2; db-2 is deleted after 3.5; the node of db-3 stops being
// ready at 5; db-4's own query matches at 5.5.
const outcomesScript = `# Outcomes of the pods of shop.
history 1h
load 30s
  kube_pod_container_status_restarts_total{namespace="shop", pod="db-0", container="db", uid="u-db0"} 0x125 1x74
  kube_pod_container_status_last_terminated_reason{namespace="shop", pod="db-0", container="db", uid="u-db0", reason="OOMKilled"} _x126 1x73
  kube_pod_container_status_restarts_total{namespace="shop", pod="db-1", container="db", uid="u-db1"} 0x200
  kube_pod_status_ready{namespace="shop", pod="db-1", condition="true", uid="u-db1"} 1x123 0x76
  kube_pod_info{namespace="shop", pod="db-2", node="w-51", uid="u-db2", created_by_kind="StatefulSet", created_by_name="db"} 1x127 stale
  kube_pod_info{namespace="shop", pod="db-3", node="w-52", uid="u-db3", created_by_kind="StatefulSet", created_by_name="db"} 1x200
  kube_node_status_condition{node="w-52", condition="Ready", status="true"} 1x129 0x70
  queue_stuck{namespace="shop", pod="db-4"} _x131 1x68
  queue_stuck{namespace="shop", pod="db-5"} 1x200
`

func pod(name string) Object { return Object{Kind: "Pod", Namespace: "shop", Name: name} }

func seen(t *testing.T, o Outcomes, obj Object, kinds ...string) (Seen, bool) {
	t.Helper()
	var specs []OutcomeSpec
	for _, k := range kinds {
		sp := OutcomeSpec{Kind: k}
		if k == OutcomeQuery {
			sp.Query = "queue_stuck > 0"
		}
		specs = append(specs, sp)
	}
	s, ok, err := o.Seen(context.Background(), "c", obj, specs, zero, zero.Add(20*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	return s, ok
}

// The outcomes of the past, from kube-state-metrics' history in the store.
func TestOutcomesInTheStore(t *testing.T) {
	s := newStore(t, nil, outcomesScript)
	o := StoreOutcomes(s.q, 30*time.Second)
	cases := []struct {
		obj   Object
		kinds []string
		kind  string
		after time.Duration
	}{
		{pod("db-0"), []string{OutcomeRestarted}, OutcomeRestarted, 3 * time.Minute},
		{pod("db-0"), []string{OutcomeOOMKilled}, OutcomeOOMKilled, 3 * time.Minute},
		{pod("db-1"), []string{OutcomeNotReady}, OutcomeNotReady, 2 * time.Minute},
		{pod("db-2"), []string{OutcomeGone}, OutcomeGone, 4 * time.Minute},
		{pod("db-3"), []string{OutcomeNodeNotReady}, OutcomeNodeNotReady, 5 * time.Minute},
		{Object{Kind: "Node", Name: "w-52"}, []string{OutcomeNotReady}, OutcomeNotReady, 5 * time.Minute},
		{pod("db-4"), []string{OutcomeQuery}, OutcomeQuery, 5*time.Minute + 30*time.Second},
		// Any one seen counts, and the first is the answer.
		{pod("db-0"), []string{OutcomeGone, OutcomeRestarted, OutcomeNotReady}, OutcomeRestarted, 3 * time.Minute},
	}
	for _, c := range cases {
		got, ok := seen(t, o, c.obj, c.kinds...)
		if !ok || got.Kind != c.kind || !got.At.Equal(zero.Add(c.after)) || got.Detail == "" {
			t.Errorf("%s %v: %+v %v, want %s after %s", c.obj.Name, c.kinds, got, ok, c.kind, c.after)
		}
	}
	// What did not happen is not seen: db-1 did not restart, db-3 is not
	// gone, db-0 has no readiness to lose, db-2's node no condition, and
	// the query's series are about db-4 and db-5, not db-9.
	for _, c := range []struct {
		obj  Object
		kind string
	}{{pod("db-1"), OutcomeRestarted}, {pod("db-1"), OutcomeOOMKilled}, {pod("db-3"), OutcomeGone}, {pod("db-0"), OutcomeNotReady}, {pod("db-2"), OutcomeNodeNotReady}, {pod("db-9"), OutcomeQuery}} {
		if got, ok := seen(t, o, c.obj, c.kind); ok {
			t.Errorf("%s %s seen: %+v", c.obj.Name, c.kind, got)
		}
	}
	// Outside the window nothing counts: db-0's restart at 3 minutes is
	// after a window that ends at 2.
	if _, ok, err := o.Seen(context.Background(), "c", pod("db-0"), []OutcomeSpec{{Kind: OutcomeRestarted}}, zero, zero.Add(2*time.Minute)); ok || err != nil {
		t.Errorf("a restart after the window: %v %v", ok, err)
	}
}

// A node's outcome query matches its node though its series carry the
// exporter's own namespace and pod, as kube-state-metrics' do on a
// kube-prometheus-stack (part E of M3 found it; the node's outcome never
// matched before).
func TestANodesOutcomeQueryIsJudgedByItsNode(t *testing.T) {
	s := newStore(t, nil, `# A node's condition, by kube-state-metrics.
history 1h
load 30s
  node_pressure{namespace="monitoring", pod="kube-state-metrics-0", node="w-61"} _x131 1x68
  node_pressure{namespace="monitoring", pod="kube-state-metrics-0", node="w-62"} 0x200
`)
	o := StoreOutcomes(s.q, 30*time.Second)
	specs := []OutcomeSpec{{Kind: OutcomeQuery, Query: "node_pressure > 0"}}
	got, ok, err := o.Seen(context.Background(), "c", Object{Kind: "Node", Name: "w-61"}, specs, zero, zero.Add(20*time.Minute))
	if err != nil || !ok || !got.At.Equal(zero.Add(5*time.Minute+30*time.Second)) {
		t.Errorf("w-61: %+v %v %v, want its query matched after 5m30s", got, ok, err)
	}
	if got, ok, err := o.Seen(context.Background(), "c", Object{Kind: "Node", Name: "w-62"}, specs, zero, zero.Add(20*time.Minute)); ok || err != nil {
		t.Errorf("w-62 seen: %+v %v %v", got, ok, err)
	}
	// A pod's outcome is still judged by its pod.
	if got, ok, err := o.Seen(context.Background(), "c", Object{Kind: "Pod", Namespace: "shop", Name: "db-0"}, specs, zero, zero.Add(20*time.Minute)); ok || err != nil {
		t.Errorf("a pod of shop seen in the exporter's series: %+v %v %v", got, ok, err)
	}
}

// fakeHistory is the history of alerts.
type fakeHistory struct{ alerts []alerthistory.Alert }

func (f fakeHistory) Between(_ context.Context, cluster string, from, to time.Time) ([]alerthistory.Alert, error) {
	var out []alerthistory.Alert
	for _, a := range f.alerts {
		if a.Cluster == cluster && within(a.Began, from, to) {
			out = append(out, a)
		}
	}
	return out, nil
}

// The outcomes the console saw itself, in its history of alerts.
func TestOutcomesInTheHistoryOfAlerts(t *testing.T) {
	h := fakeHistory{alerts: []alerthistory.Alert{
		{Cluster: "c", Kind: views.AlertPod, Namespace: "shop", Name: "db-0", Reason: "OOMKilled", Began: zero.Add(4 * time.Minute)},
		{Cluster: "c", Kind: views.AlertPod, Namespace: "shop", Name: "db-1", Reason: "Unhealthy", Began: zero.Add(6 * time.Minute)},
		{Cluster: "c", Kind: views.AlertNode, Name: "w-52", Reason: "Not ready", Began: zero.Add(7 * time.Minute)},
		{Cluster: "other", Kind: views.AlertPod, Namespace: "shop", Name: "db-1", Reason: "CrashLoopBackOff", Began: zero.Add(time.Minute)},
		{Cluster: "c", Kind: views.AlertPod, Namespace: "shop", Name: "db-1", Reason: "CrashLoopBackOff", Began: zero.Add(30 * time.Minute)},
	}}
	o := &Finder{History: h}
	for _, c := range []struct {
		obj   Object
		kind  string
		after time.Duration
	}{
		{pod("db-0"), OutcomeOOMKilled, 4 * time.Minute},
		{pod("db-0"), OutcomeRestarted, 4 * time.Minute},
		{pod("db-0"), OutcomeNotReady, 4 * time.Minute},
		{pod("db-1"), OutcomeNotReady, 6 * time.Minute},
		{Object{Kind: "Pod", Namespace: "shop", Name: "db-3", Node: "w-52"}, OutcomeNodeNotReady, 7 * time.Minute},
		{Object{Kind: "Node", Name: "w-52"}, OutcomeNotReady, 7 * time.Minute},
	} {
		got, ok := seen(t, o, c.obj, c.kind)
		if !ok || got.Kind != c.kind || !got.At.Equal(zero.Add(c.after)) {
			t.Errorf("%s %s: %+v %v", c.obj.Name, c.kind, got, ok)
		}
	}
	// db-1's CrashLoopBackOff is another cluster's, or after the window.
	if got, ok := seen(t, o, pod("db-1"), OutcomeRestarted); ok {
		t.Errorf("db-1 restarted: %+v", got)
	}
}

// fakeCache is a cluster's cache.
type fakeCache struct {
	pods     map[string]*corev1.Pod
	nodes    map[string]*corev1.Node
	complete bool
}

func (f fakeCache) Complete() bool                         { return f.complete }
func (f fakeCache) Pod(namespace, name string) *corev1.Pod { return f.pods[namespace+"/"+name] }
func (f fakeCache) Node(name string) *corev1.Node          { return f.nodes[name] }
func at(d time.Duration) metav1.Time                       { return metav1.NewTime(zero.Add(d)) }
func atp(d time.Duration) *metav1.Time                     { t := at(d); return &t }
func cachePod(name string, mod func(p *corev1.Pod)) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, CreationTimestamp: at(-24 * time.Hour)}, Spec: corev1.PodSpec{NodeName: "w-61"}}
	mod(p)
	return p
}

// The outcomes the cluster's cache still shows: when a container last
// stopped, a condition changed, a pod was made again, or that it is gone.
func TestOutcomesInTheCache(t *testing.T) {
	c := fakeCache{complete: true, pods: map[string]*corev1.Pod{
		"shop/db-0": cachePod("db-0", func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "db", RestartCount: 1, LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", FinishedAt: at(8 * time.Minute)}}}}
		}),
		"shop/db-1": cachePod("db-1", func(p *corev1.Pod) {
			p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse, LastTransitionTime: at(9 * time.Minute)}}
		}),
		"shop/db-2": cachePod("db-2", func(p *corev1.Pod) { p.CreationTimestamp = at(10 * time.Minute) }),
		"shop/db-3": cachePod("db-3", func(p *corev1.Pod) {
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "db", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled", FinishedAt: at(11 * time.Minute)}}}}
		}),
		"shop/db-4": cachePod("db-4", func(p *corev1.Pod) {
			// It restarted, but before the firing.
			p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "db", RestartCount: 3, LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Error", FinishedAt: at(-time.Minute)}}}}
		}),
	}, nodes: map[string]*corev1.Node{"w-61": {ObjectMeta: metav1.ObjectMeta{Name: "w-61"}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionUnknown, LastTransitionTime: at(12 * time.Minute)}}}}}}
	now := zero.Add(15 * time.Minute)
	o := &Finder{Cache: func(cluster string) Cache {
		if cluster != "c" {
			return nil
		}
		return c
	}, Now: func() time.Time { return now }}
	for _, x := range []struct {
		obj   Object
		kind  string
		after time.Duration
	}{
		{pod("db-0"), OutcomeRestarted, 8 * time.Minute},
		{pod("db-0"), OutcomeOOMKilled, 8 * time.Minute},
		{pod("db-1"), OutcomeNotReady, 9 * time.Minute},
		{pod("db-2"), OutcomeGone, 10 * time.Minute},
		{pod("db-3"), OutcomeOOMKilled, 11 * time.Minute},
		{pod("db-0"), OutcomeNodeNotReady, 12 * time.Minute},
		{Object{Kind: "Node", Name: "w-61"}, OutcomeNotReady, 12 * time.Minute},
		// Gone from the cache while the window is open: seen now.
		{pod("db-9"), OutcomeGone, 15 * time.Minute},
	} {
		got, ok := seen(t, o, x.obj, x.kind)
		if !ok || got.Kind != x.kind || !got.At.Equal(zero.Add(x.after)) {
			t.Errorf("%s %s: %+v %v", x.obj.Name, x.kind, got, ok)
		}
	}
	if got, ok := seen(t, o, pod("db-4"), OutcomeRestarted); ok {
		t.Errorf("a restart before the firing: %+v", got)
	}
	// Once the window is over, a pod missing now says nothing of when.
	now = zero.Add(time.Hour)
	if got, ok := seen(t, o, pod("db-9"), OutcomeGone); ok {
		t.Errorf("gone after the window: %+v", got)
	}
	// A cache not yet listed says nothing.
	c.complete = false
	now = zero.Add(15 * time.Minute)
	if got, ok := seen(t, o, pod("db-9"), OutcomeGone); ok {
		t.Errorf("a cache not listed: %+v", got)
	}
}

// The first outcome any source saw is the answer, and a source that fails
// is an error only when no other saw one.
func TestTheFirstOutcomeOfAnySource(t *testing.T) {
	s := newStore(t, nil, outcomesScript)
	h := fakeHistory{alerts: []alerthistory.Alert{{Cluster: "c", Kind: views.AlertPod, Namespace: "shop", Name: "db-0", Reason: "CrashLoopBackOff", Began: zero.Add(2 * time.Minute)}}}
	o := &Finder{Store: func(context.Context, string) (Querier, time.Duration, error) { return s.q, 30 * time.Second, nil }, History: h}
	if got, ok := seen(t, o, pod("db-0"), OutcomeRestarted); !ok || !got.At.Equal(zero.Add(2*time.Minute)) || !strings.Contains(got.Detail, "CrashLoopBackOff") {
		t.Fatalf("the history saw it first: %+v %v", got, ok)
	}
	broken := errors.New("the store did not answer")
	o.Store = func(context.Context, string) (Querier, time.Duration, error) { return nil, 0, broken }
	if got, ok, err := o.Seen(context.Background(), "c", pod("db-0"), []OutcomeSpec{{Kind: OutcomeRestarted}}, zero, zero.Add(20*time.Minute)); !ok || err != nil || !got.At.Equal(zero.Add(2*time.Minute)) {
		t.Fatalf("the history, with the store broken: %+v %v %v", got, ok, err)
	}
	if _, ok, err := o.Seen(context.Background(), "c", pod("db-1"), []OutcomeSpec{{Kind: OutcomeRestarted}}, zero, zero.Add(20*time.Minute)); ok || !errors.Is(err, broken) {
		t.Fatalf("nothing seen, the store broken: %v %v", ok, err)
	}
	o.Store = func(context.Context, string) (Querier, time.Duration, error) { return nil, 0, metrics.ErrNoSource }
	if _, ok, err := o.Seen(context.Background(), "c", pod("db-1"), []OutcomeSpec{{Kind: OutcomeRestarted}}, zero, zero.Add(20*time.Minute)); ok || err != nil {
		t.Fatalf("no source is no error: %v %v", ok, err)
	}
}

// A profile test judges a workload, so its warning is about the workload,
// and what follows is seen on its pods: the kill of one executor is the
// StatefulSet's, and so is its backtest's count. Such a warning was never
// followed, and its backtest counted none.
func TestAWorkloadsOutcomeIsSeenOnItsPods(t *testing.T) {
	s := newStore(t, []string{"leak-day"})
	s.c.set(zero)
	f := StoreOutcomes(s.q, 30*time.Second)
	from := zero.Add(-6 * time.Hour)
	engine := Object{Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}
	for _, kind := range []string{OutcomeOOMKilled, OutcomeRestarted} {
		pod, ok, err := f.Seen(context.Background(), "", Object{Kind: "Pod", Namespace: "analytics", Name: "engine-executor-2"}, []OutcomeSpec{{Kind: kind}}, from, zero)
		if err != nil || !ok {
			t.Fatalf("%s on the pod: %v %v", kind, ok, err)
		}
		got, ok, err := f.Seen(context.Background(), "", engine, []OutcomeSpec{{Kind: kind}}, from, zero)
		if err != nil || !ok || !got.At.Equal(pod.At) || got.Kind != kind {
			t.Errorf("%s on the workload: %+v %v %v, want the pod's at %s", kind, got, ok, err, pod.At)
		}
	}
	other := engine
	other.Name = "engine"
	if got, ok, err := f.Seen(context.Background(), "", other, []OutcomeSpec{{Kind: OutcomeOOMKilled}}, from, zero); err != nil || ok {
		t.Errorf("a workload with no such pod: %+v %v %v", got, ok, err)
	}
	// The backtest of a warning on the workload itself.
	spec := Spec{Detector: DetectorRisingFloor, Metric: "container_memory_working_set_bytes", AppliesKind: "StatefulSet", AppliesNamespace: "analytics", Outcomes: []OutcomeSpec{{Kind: OutcomeOOMKilled}}}
	hook := func(context.Context, Querier, Spec, time.Time, time.Time, time.Duration, time.Duration) ([]Hit, error) {
		return []Hit{{Object: engine, At: from}}, nil
	}
	r, err := BacktestOptions{ProfileTest: hook}.Backtest(context.Background(), s.q, spec, f, 5*time.Hour, zero.Add(-20*time.Hour), zero, 30*time.Second)
	if err != nil || r.Fired != 1 || r.Followed != 1 || r.MedianLead < 4*time.Hour {
		t.Errorf("the backtest: %+v %v, want one, followed", r, err)
	}
}
