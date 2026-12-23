package planned

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/platform"
)

// The names here are made up: the namespace analytics, the workloads
// engine-executor and web, the nodes w-01 to w-03.

// cache is a cluster's cache for a test: the objects of each kind, and
// whether it has listed them all.
type cache struct {
	objs       map[string][]runtime.Object
	incomplete bool
}

func (c *cache) Objects(kind, _ string) []runtime.Object { return c.objs[kind] }
func (c *cache) Complete() bool                          { return !c.incomplete }

func (c *cache) set(kind string, objs ...runtime.Object) { c.objs[kind] = objs }

// clock is a test's clock.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var t0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func tracker(c *cache, clk *clock, o Options) *Tracker {
	o.Now = clk.now
	o.Objects = func(cluster string) (platform.Source, bool) { return c, cluster == "c1" && c != nil }
	o.Clusters = func() []string { return []string{"c1"} }
	return New(o)
}

func newCache() *cache { return &cache{objs: map[string][]runtime.Object{}} }

func meta(ns, name string, owner ...metav1.OwnerReference) metav1.ObjectMeta {
	return metav1.ObjectMeta{Namespace: ns, Name: name, UID: types.UID(ns + "/" + name), OwnerReferences: owner, Generation: 1}
}

func ctrl(kind, name string) metav1.OwnerReference {
	return metav1.OwnerReference{Kind: kind, Name: name, Controller: ptr.To(true)}
}

func pod(ns, name, node string, owner ...metav1.OwnerReference) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: meta(ns, name, owner...), Spec: corev1.PodSpec{NodeName: node}}
}

func node(name string, cordoned bool) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.NodeSpec{Unschedulable: cordoned}}
}

// deployment is web at rest: three replicas, all updated and ready.
func deployment() *appsv1.Deployment {
	return &appsv1.Deployment{ObjectMeta: meta("analytics", "web"), Spec: appsv1.DeploymentSpec{Replicas: ptr.To[int32](3)},
		Status: appsv1.DeploymentStatus{ObservedGeneration: 1, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3, AvailableReplicas: 3}}
}

// statefulSet is engine-executor at rest.
func statefulSet() *appsv1.StatefulSet {
	return &appsv1.StatefulSet{ObjectMeta: meta("analytics", "engine-executor"), Spec: appsv1.StatefulSetSpec{Replicas: ptr.To[int32](3)},
		Status: appsv1.StatefulSetStatus{ObservedGeneration: 1, Replicas: 3, UpdatedReplicas: 3, ReadyReplicas: 3, CurrentRevision: "r1", UpdateRevision: "r1"}}
}

func rs(name, deploy string) *appsv1.ReplicaSet {
	return &appsv1.ReplicaSet{ObjectMeta: meta("analytics", name, ctrl("Deployment", deploy))}
}

// cluster is web's and engine-executor's pods on w-01 and w-02, and an
// unrelated pod on w-03.
func cluster() *cache {
	c := newCache()
	c.set("deployments", deployment())
	c.set("statefulsets", statefulSet())
	c.set("replicasets", rs("web-7d9", "web"))
	c.set("pods",
		pod("analytics", "web-7d9-a", "w-01", ctrl("ReplicaSet", "web-7d9")),
		pod("analytics", "web-7d9-b", "w-02", ctrl("ReplicaSet", "web-7d9")),
		pod("analytics", "engine-executor-0", "w-01", ctrl("StatefulSet", "engine-executor")),
		pod("analytics", "engine-executor-1", "w-02", ctrl("StatefulSet", "engine-executor")),
		pod("analytics", "other", "w-03"),
	)
	c.set("nodes", node("w-01", false), node("w-02", false), node("w-03", false))
	return c
}

func podObj(name, node string) firetest.Object {
	return firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: name, Node: node}
}

// settles checks that a change is reported at at, until Settle after
// ended, and not after.
func settles(t *testing.T, tr *Tracker, obj firetest.Object, ended time.Time, kind string) {
	t.Helper()
	ctx := context.Background()
	if ch, ok := tr.UnderWay(ctx, obj, ended.Add(Settle-time.Second)); !ok || ch.Kind != kind || !ch.Ended.Equal(ended) {
		t.Fatalf("a second before the settle time ends: %+v %v, want %s ended %v", ch, ok, kind, ended)
	}
	if ch, ok := tr.UnderWay(ctx, obj, ended.Add(Settle)); ok {
		t.Fatalf("after the settle time: %+v", ch)
	}
}

// A rollout whose new pods are not all there is under way on each of the
// workload's pods and on the workload, not on another pod, and for the
// settle time after it ends (MX-14).
func TestARolloutUnderWayIsAChangeOnItsPodsForTheSettleTimeAfter(t *testing.T) {
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	d := deployment()
	d.Generation, d.Status.ObservedGeneration = 2, 2
	d.Status.Replicas, d.Status.UpdatedReplicas = 4, 1
	c.set("deployments", d)
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	ctx := context.Background()
	ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), clk.t)
	if !ok || ch.Kind != KindRollout || ch.On.Kind != "Deployment" || ch.On.Name != "web" || ch.OnNode || ch.Words != "rollout of Deployment web" || !ch.Ended.IsZero() {
		t.Fatalf("on a pod of the workload: %+v %v", ch, ok)
	}
	// It began after the look that did not see it.
	if !ch.Began.Equal(t0) {
		t.Fatalf("began %v", ch.Began)
	}
	if ch, ok := tr.UnderWay(ctx, firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "analytics", Name: "web"}, clk.t); !ok || ch.Kind != KindRollout || ch.On.Kind != "Deployment" {
		t.Fatalf("on the workload: %+v %v", ch, ok)
	}
	for _, other := range []firetest.Object{podObj("other", "w-03"), podObj("engine-executor-0", ""), {Cluster: "c2", Kind: "Pod", Namespace: "analytics", Name: "web-7d9-a"}} {
		if ch, ok := tr.UnderWay(ctx, other, clk.t); ok {
			t.Fatalf("%+v: %+v", other, ch)
		}
	}
	// Done: it ended at the look that found it done.
	c.set("deployments", func() *appsv1.Deployment {
		d := deployment()
		d.Generation, d.Status.ObservedGeneration = 2, 2
		return d
	}())
	clk.t = t0.Add(70 * time.Second)
	tr.Scan("c1", clk.t)
	settles(t, tr, podObj("web-7d9-a", ""), clk.t, KindRollout)
}

// A StatefulSet whose revisions differ rolls out; one with OnDelete does
// not until its pods are deleted; one that has not moved for the deadline
// is stuck, and is under way again once it moves.
func TestAStatefulSetRollsOutWhileItsRevisionsDifferUnlessStuck(t *testing.T) {
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	s := statefulSet()
	s.Status.UpdateRevision, s.Status.UpdatedReplicas = "r2", 1
	c.set("statefulsets", s)
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	ctx := context.Background()
	obj := podObj("engine-executor-1", "w-02")
	if ch, ok := tr.UnderWay(ctx, obj, clk.t); !ok || ch.Kind != KindRollout || ch.On.Name != "engine-executor" {
		t.Fatalf("revisions differ: %+v %v", ch, ok)
	}
	// Nothing moves for the deadline: stuck, so it counts from its last
	// move and is over Settle after it.
	moved := clk.t
	clk.t = moved.Add(ProgressDeadline)
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, obj, clk.t); ok {
		t.Fatalf("stuck: %+v", ch)
	}
	if ch, ok := tr.UnderWay(ctx, obj, moved.Add(time.Minute)); !ok || !ch.Ended.Equal(moved) {
		t.Fatalf("stuck, a minute after its last move: %+v %v", ch, ok)
	}
	// It moves: under way again.
	s = s.DeepCopy()
	s.Status.UpdatedReplicas = 2
	c.set("statefulsets", s)
	clk.t = clk.t.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, obj, clk.t); !ok || !ch.Ended.IsZero() {
		t.Fatalf("moving again: %+v %v", ch, ok)
	}

	// OnDelete: revisions that differ wait for someone to delete the pods.
	c2, clk2 := cluster(), &clock{t0}
	tr2 := tracker(c2, clk2, Options{})
	s = statefulSet()
	s.Spec.UpdateStrategy.Type = appsv1.OnDeleteStatefulSetStrategyType
	s.Status.UpdateRevision, s.Status.UpdatedReplicas = "r2", 0
	c2.set("statefulsets", s)
	tr2.Scan("c1", t0)
	if ch, ok := tr2.UnderWay(ctx, obj, t0); ok {
		t.Fatalf("OnDelete: %+v", ch)
	}
}

// A Deployment that Kubernetes says stopped progressing is not under way;
// one that completed less than Settle before the first look is settling.
func TestADeploymentsConditionSaysWhenItStoppedOrCompleted(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	d := deployment()
	d.Status.UpdatedReplicas, d.Status.Replicas = 1, 4
	d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionFalse, Reason: "ProgressDeadlineExceeded", LastUpdateTime: metav1.NewTime(t0.Add(-time.Hour))}}
	c.set("deployments", d)
	tr.Scan("c1", t0)
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0); ok {
		t.Fatalf("stopped progressing: %+v", ch)
	}

	c, clk = cluster(), &clock{t0}
	tr = tracker(c, clk, Options{})
	done := t0.Add(-2 * time.Minute)
	d = deployment()
	d.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentProgressing, Status: corev1.ConditionTrue, Reason: "NewReplicaSetAvailable", LastUpdateTime: metav1.NewTime(done)}}
	c.set("deployments", d)
	tr.Scan("c1", t0)
	settles(t, tr, podObj("web-7d9-b", ""), done, KindRollout)
	// Long done: nothing.
	c, clk = cluster(), &clock{t0}
	tr = tracker(c, clk, Options{})
	d = d.DeepCopy()
	d.Status.Conditions[0].LastUpdateTime = metav1.NewTime(t0.Add(-40 * 24 * time.Hour))
	c.set("deployments", d)
	tr.Scan("c1", t0)
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-b", ""), t0); ok {
		t.Fatalf("a rollout of long ago: %+v", ch)
	}
}

// What changed between two looks, as the simulator's controllers and a
// quick rollout do it, is a change that began at the first look and ended
// at the second: a new revision, a change of replicas.
func TestAChangeBetweenTwoLooksBeganAtTheFirstAndEndedAtTheSecond(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	d := deployment()
	d.Generation, d.Status.ObservedGeneration = 2, 2
	d.Annotations = map[string]string{"deployment.kubernetes.io/revision": "2"}
	c.set("deployments", d)
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0.Add(time.Second))
	if !ok || ch.Kind != KindRollout || !ch.Began.Equal(t0) || !ch.Ended.Equal(clk.t) {
		t.Fatalf("a new revision: %+v %v", ch, ok)
	}
	settles(t, tr, podObj("web-7d9-a", ""), clk.t, KindRollout)

	s := statefulSet()
	s.Generation, s.Status.ObservedGeneration = 2, 2
	s.Spec.Replicas, s.Status.Replicas, s.Status.ReadyReplicas, s.Status.UpdatedReplicas = ptr.To[int32](5), 5, 5, 5
	c.set("statefulsets", s)
	clk.t = t0.Add(20 * time.Second)
	tr.Scan("c1", clk.t)
	ch, ok = tr.UnderWay(ctx, podObj("engine-executor-0", ""), clk.t)
	if !ok || ch.Kind != KindReplicas || ch.Words != "replicas of StatefulSet engine-executor changed from 3 to 5" || ch.On.Kind != "StatefulSet" {
		t.Fatalf("replicas changed: %+v %v", ch, ok)
	}
	settles(t, tr, podObj("engine-executor-0", ""), clk.t, KindReplicas)
}

// Replicas being changed are under way until the workload has them all
// ready; a pod that does not get ready on a workload at rest is no change.
func TestReplicasBeingChangedAreUnderWayUntilAllAreReady(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	d := deployment()
	d.Spec.Replicas = ptr.To[int32](5)
	c.set("deployments", d)
	tr.Scan("c1", t0)
	ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0)
	if !ok || ch.Kind != KindReplicas || ch.Words != "replicas of Deployment web changing to 5" {
		t.Fatalf("scaling: %+v %v", ch, ok)
	}
	// The pods are there, two not ready yet: still under way.
	d = d.DeepCopy()
	d.Status.Replicas, d.Status.UpdatedReplicas, d.Status.ReadyReplicas = 5, 5, 3
	c.set("deployments", d)
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), clk.t); !ok || ch.Kind != KindReplicas || !ch.Ended.IsZero() {
		t.Fatalf("pods not ready yet: %+v %v", ch, ok)
	}
	d = d.DeepCopy()
	d.Status.ReadyReplicas, d.Status.AvailableReplicas = 5, 5
	c.set("deployments", d)
	clk.t = t0.Add(20 * time.Second)
	tr.Scan("c1", clk.t)
	settles(t, tr, podObj("web-7d9-a", ""), clk.t, KindReplicas)

	// At rest, one pod crashing: nothing is under way.
	c, clk = cluster(), &clock{t0}
	tr = tracker(c, clk, Options{})
	d = deployment()
	d.Status.ReadyReplicas, d.Status.AvailableReplicas = 2, 2
	c.set("deployments", d)
	tr.Scan("c1", t0)
	tr.Scan("c1", t0.Add(10*time.Second))
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0.Add(10*time.Second)); ok {
		t.Fatalf("a crashing pod: %+v", ch)
	}
}

// A pod being deleted is a change on it and on its siblings (their
// workload), and so is one gone between two looks; one held Terminating
// past the deadline is stuck.
func TestAPodBeingDeletedIsAChangeOnItAndItsSiblings(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	p := pod("analytics", "engine-executor-1", "w-02", ctrl("StatefulSet", "engine-executor"))
	p.DeletionTimestamp = ptr.To(metav1.NewTime(t0.Add(30 * time.Second)))
	pods := c.objs["pods"]
	c.set("pods", pods[0], pods[1], pods[2], p, pods[4])
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	ch, ok := tr.UnderWay(ctx, podObj("engine-executor-1", ""), clk.t)
	if !ok || ch.Kind != KindPodDeleting || ch.On.Kind != "Pod" || ch.On.Name != "engine-executor-1" || ch.Words != "pod analytics/engine-executor-1 being deleted" {
		t.Fatalf("on the pod: %+v %v", ch, ok)
	}
	ch, ok = tr.UnderWay(ctx, podObj("engine-executor-0", ""), clk.t)
	if !ok || ch.Kind != KindPodDeleting || ch.On.Kind != "StatefulSet" || ch.On.Name != "engine-executor" || ch.OnNode {
		t.Fatalf("on a sibling: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-b", "w-02"), clk.t); ok {
		t.Fatalf("a pod of another workload on the same node: %+v", ch)
	}
	// Gone: the pod made again under its name is the same object.
	c.set("pods", pods...)
	c.objs["pods"][3].(*corev1.Pod).UID = "new"
	clk.t = t0.Add(20 * time.Second)
	tr.Scan("c1", clk.t)
	settles(t, tr, podObj("engine-executor-1", ""), clk.t, KindPodDeleting)

	// Held by a finalizer: stuck after the deadline.
	c, clk = cluster(), &clock{t0}
	tr = tracker(c, clk, Options{})
	pods = c.objs["pods"]
	c.set("pods", pods[0], pods[1], pods[2], p, pods[4])
	tr.Scan("c1", t0)
	clk.t = t0.Add(ProgressDeadline)
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, podObj("engine-executor-0", ""), clk.t); ok {
		t.Fatalf("Terminating for the deadline: %+v", ch)
	}
}

// A cordoned node is a change on it and on what runs on it; losing pods
// while cordoned, it is draining; uncordoned, both settle.
func TestACordonedNodeAndADrainAreChangesOnWhatRunsThere(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	c.set("nodes", node("w-01", false), node("w-02", true), node("w-03", false))
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	// A pod known only from kube-state-metrics, on w-02.
	known := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "executor-7", Node: "w-02", WorkloadKind: "StatefulSet", WorkloadName: "executor"}
	ch, ok := tr.UnderWay(ctx, known, clk.t)
	if !ok || ch.Kind != KindNodeCordoned || !ch.OnNode || ch.On.Kind != "Node" || ch.On.Name != "w-02" || ch.Words != "node w-02 cordoned" {
		t.Fatalf("on a pod on the node: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, firetest.Object{Cluster: "c1", Kind: "Node", Name: "w-02"}, clk.t); !ok || ch.OnNode || ch.On.Name != "w-02" {
		t.Fatalf("on the node: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", "w-01"), clk.t); ok {
		t.Fatalf("on another node: %+v", ch)
	}
	// Its pods leave: draining, named before the cordon.
	pods := c.objs["pods"]
	c.set("pods", pods[0], pods[2], pods[4])
	clk.t = t0.Add(20 * time.Second)
	tr.Scan("c1", clk.t)
	ch, ok = tr.UnderWay(ctx, known, clk.t)
	if !ok || ch.Kind != KindNodeDraining || !ch.OnNode || ch.Words != "node w-02 draining" {
		t.Fatalf("draining: %+v %v", ch, ok)
	}
	// Uncordoned.
	c.set("nodes", node("w-01", false), node("w-02", false), node("w-03", false))
	clk.t = t0.Add(30 * time.Second)
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, known, clk.t.Add(Settle-time.Second)); !ok || !ch.Ended.Equal(clk.t) {
		t.Fatalf("settling: %+v %v", ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, known, clk.t.Add(Settle)); ok {
		t.Fatalf("settled: %+v", ch)
	}
}

// A cordon counts from the look that first finds it until Settle after,
// however long the node stays cordoned: on a real cluster nodes stayed
// cordoned for 10 to 24 hours, and every signature on their pods only
// recorded meanwhile. Draining covers the evictions; a node cordoned
// again later is a new cordon.
func TestACordonCountsUntilItSettlesNotForAsLongAsItLasts(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	c.set("nodes", node("w-01", false), node("w-02", true), node("w-03", false))
	seen := t0.Add(10 * time.Second)
	clk.t = seen
	tr.Scan("c1", clk.t)
	known := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "executor-7", Node: "w-02"}
	for at := seen.Add(30 * time.Second); at.Before(seen.Add(Settle)); at = at.Add(30 * time.Second) {
		clk.t = at
		tr.Scan("c1", at)
	}
	if ch, ok := tr.UnderWay(ctx, known, seen.Add(Settle-time.Second)); !ok || ch.Kind != KindNodeCordoned || !ch.Ended.Equal(seen) {
		t.Fatalf("within the settle time: %+v %v", ch, ok)
	}
	// Still cordoned an hour on: no change under way.
	for at := seen.Add(Settle); !at.After(seen.Add(time.Hour)); at = at.Add(time.Minute) {
		clk.t = at
		tr.Scan("c1", at)
	}
	if ch, ok := tr.UnderWay(ctx, known, clk.t); ok {
		t.Fatalf("cordoned an hour: %+v", ch)
	}
	// Uncordoned, then cordoned again: a new cordon.
	c.set("nodes", node("w-01", false), node("w-02", false), node("w-03", false))
	clk.t = clk.t.Add(time.Minute)
	tr.Scan("c1", clk.t)
	c.set("nodes", node("w-01", false), node("w-02", true), node("w-03", false))
	clk.t = clk.t.Add(time.Minute)
	again := clk.t
	tr.Scan("c1", again)
	if ch, ok := tr.UnderWay(ctx, known, again.Add(time.Minute)); !ok || ch.Kind != KindNodeCordoned || !ch.Began.Equal(again) {
		t.Fatalf("cordoned again: %+v %v", ch, ok)
	}
}

// A cache that has not listed everything is not looked at: its missing
// pods never read as deleted.
func TestACacheNotCompleteSaysNothingIsDeleted(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	tr.Scan("c1", t0)
	c.incomplete = true
	c.set("pods")
	clk.t = t0.Add(10 * time.Second)
	tr.Scan("c1", clk.t)
	c.incomplete = false
	c.objs = cluster().objs
	clk.t = t0.Add(20 * time.Second)
	tr.Scan("c1", clk.t)
	if ch, ok := tr.UnderWay(ctx, podObj("engine-executor-0", ""), clk.t); ok {
		t.Fatalf("%+v", ch)
	}
	// A cluster no longer connected: what was under way has ended.
	s := statefulSet()
	s.Spec.Replicas = ptr.To[int32](4)
	c.set("statefulsets", s)
	clk.t = t0.Add(30 * time.Second)
	tr.Scan("c1", clk.t)
	tr.o.Objects = func(string) (platform.Source, bool) { return nil, false }
	clk.t = t0.Add(40 * time.Second)
	tr.Scan("c1", clk.t)
	settles(t, tr, podObj("engine-executor-0", "w-01"), clk.t, KindReplicas)
}

// UnderWay looks again when its last look is older than a moment, and
// Run looks on the replica that leads only.
func TestUnderWayLooksAgainAndRunLooksOnTheLeaderOnly(t *testing.T) {
	ctx := context.Background()
	c, clk := cluster(), &clock{t0}
	tr := tracker(c, clk, Options{})
	if _, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), t0); ok {
		t.Fatal("at rest")
	}
	c.set("nodes", node("w-01", true))
	clk.t = t0.Add(fresh)
	if ch, ok := tr.UnderWay(ctx, podObj("web-7d9-a", ""), clk.t); !ok || ch.Kind != KindNodeCordoned {
		t.Fatalf("looked again: %+v %v", ch, ok)
	}

	var leads atomic.Bool
	c2 := cluster()
	tr2 := tracker(c2, &clock{t0}, Options{Leads: leads.Load, Every: time.Millisecond})
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { tr2.Run(run); close(done) }()
	time.Sleep(20 * time.Millisecond)
	tr2.mu.Lock()
	looked := tr2.clusters["c1"] != nil
	tr2.mu.Unlock()
	if looked {
		t.Fatal("a standby looked")
	}
	leads.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for {
		tr2.mu.Lock()
		looked = tr2.clusters["c1"] != nil && tr2.clusters["c1"].prev != nil
		tr2.mu.Unlock()
		if looked || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if !looked {
		t.Fatal("the leader did not look")
	}
}
