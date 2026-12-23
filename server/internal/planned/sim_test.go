package planned

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/watson"
)

// simulated is the simulator with the console's own cache of it, Watson
// on it with a command runner that holds each change until released, and
// an audit log Watson writes and the Tracker reads.
type simulated struct {
	srv     *httptest.Server
	cl      *kube.Cluster
	watson  *watson.Service
	wcl     watson.Cluster
	log     *audit.Log
	release chan struct{}
	tr      *Tracker
	// off moves the Tracker's clock on from the real one, so that a look
	// is "ten seconds later" without waiting.
	off atomic.Int64
}

func (s *simulated) now() time.Time { return time.Now().Add(time.Duration(s.off.Load())) }

// look moves the clock on by d and looks at the cache then.
func (s *simulated) look(d time.Duration) time.Time {
	s.off.Add(int64(d))
	at := s.now()
	s.tr.Scan("local", at)
	return at
}

func startSimulated(t *testing.T) *simulated {
	t.Helper()
	s := &simulated{release: make(chan struct{})}
	s.srv = httptest.NewServer(sim.New(sim.Options{Nodes: 6, Pods: 60, Seed: 7}))
	t.Cleanup(s.srv.Close)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	cl, err := kube.New(&rest.Config{Host: s.srv.URL}, kube.Options{Name: "sim", Mode: kube.ModeURL, HealthInterval: 200 * time.Millisecond, Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	s.cl = cl
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go cl.Run(ctx)
	until(t, "the cache lists everything", func() bool { return cl.Ready() && cl.Complete() })
	s.log = audit.New(audit.Options{Store: &audit.MemoryStore{Keep: 1000}, Now: s.now})
	s.watson = watson.New(watson.Options{Audit: s.log, Logger: quiet, CheckEvery: 50 * time.Millisecond, Run: held(s.release)})
	s.wcl = watson.Cluster{ID: "local", Name: "sim", Env: "development", Config: &rest.Config{Host: s.srv.URL}}
	go s.watson.Watch(ctx, func(id string) (watson.Cluster, bool) { return s.wcl, id == s.wcl.ID })
	t.Cleanup(func() {
		select {
		case <-s.release:
		default:
			close(s.release)
		}
	})
	s.tr = New(Options{
		Objects:  func(id string) (platform.Source, bool) { return cl, id == "local" },
		Clusters: func() []string { return []string{"local"} },
		Audit:    s.log.Events,
		Now:      s.now,
	})
	return s
}

// held runs a dry run at once and holds every change until release.
func held(release <-chan struct{}) func(ctx context.Context, c *watson.Command, tg watson.Target, out, errOut io.Writer, extra ...string) int {
	return func(ctx context.Context, c *watson.Command, tg watson.Target, out, errOut io.Writer, extra ...string) int {
		if len(extra) > 0 {
			return 0
		}
		select {
		case <-ctx.Done():
			return 130
		case <-release:
			return 0
		}
	}
}

func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// call sends a request to the simulated API server; any answer but a
// success fails the test.
func (s *simulated) call(t *testing.T, method, path, contentType, body string) {
	t.Helper()
	if code, b := s.send(t, method, path, contentType, body); code/100 != 2 {
		t.Fatalf("%s %s: %d %s", method, path, code, b)
	}
}

func (s *simulated) send(t *testing.T, method, path, contentType, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, s.srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, string(b)
}

// podsOf are the cache's pods whose controller is named, or that run on a
// node, by name.
func (s *simulated) pods(match func(p *corev1.Pod) bool) []*corev1.Pod {
	var out []*corev1.Pod
	for _, o := range s.cl.Objects("pods", "") {
		if p := o.(*corev1.Pod); match(p) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name })
	return out
}

// ownedBy matches the pods of a namespace whose controller is of a kind
// and named (a ReplicaSet by its Deployment's name), or any of the kind
// anywhere for "".
func ownedBy(kind, ns, name string) func(p *corev1.Pod) bool {
	return func(p *corev1.Pod) bool {
		c := metav1.GetControllerOf(p)
		return c != nil && c.Kind == kind && (name == "" || p.Namespace == ns && (c.Name == name || (kind == "ReplicaSet" && strings.HasPrefix(c.Name, name+"-"))))
	}
}

func asObject(p *corev1.Pod) firetest.Object {
	return firetest.Object{Cluster: "local", Kind: "Pod", Namespace: p.Namespace, Name: p.Name}
}

// workloads are the cache's workloads of a kind outside kube-system that
// have pods, by name.
func (s *simulated) workloads(t *testing.T, kind string) []metav1.Object {
	t.Helper()
	var out []metav1.Object
	for _, o := range s.cl.Objects(strings.ToLower(kind)+"s", "") {
		m := o.(metav1.Object)
		podKind := kind
		if kind == "Deployment" {
			podKind = "ReplicaSet"
		}
		if m.GetNamespace() != "kube-system" && len(s.pods(ownedBy(podKind, m.GetNamespace(), m.GetName()))) > 0 {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].GetNamespace()+"/"+out[i].GetName() < out[j].GetNamespace()+"/"+out[j].GetName()
	})
	if len(out) < 2 {
		t.Fatalf("the simulator has %d %ss with pods", len(out), kind)
	}
	return out
}

// reported checks that a change of kind is reported on obj at at, on the
// object named on (Kind/Name) and on its node or not.
func reported(t *testing.T, tr *Tracker, obj firetest.Object, at time.Time, kind, on string, onNode bool) Change {
	t.Helper()
	ch, ok := tr.UnderWay(context.Background(), obj, at)
	if !ok || ch.Kind != kind || ch.On.Kind+"/"+ch.On.Name != on || ch.OnNode != onNode {
		t.Fatalf("%s/%s at %v: %+v %v, want %s on %s (on its node %v)", obj.Kind, obj.Name, at, ch, ok, kind, on, onNode)
	}
	return ch
}

// settled checks that a change that ended at ended is reported until
// Settle after it and not after: none at all then, or none of kind.
func settled(t *testing.T, tr *Tracker, obj firetest.Object, ended time.Time, kind string) {
	t.Helper()
	ctx := context.Background()
	if ch, ok := tr.UnderWay(ctx, obj, ended.Add(Settle-time.Second)); !ok || ch.Kind != kind {
		t.Fatalf("%s a second before the settle time ends: %+v %v", obj.Name, ch, ok)
	}
	if ch, ok := tr.UnderWay(ctx, obj, ended.Add(Settle)); ok && ch.Kind == kind {
		t.Fatalf("%s after the settle time: %+v", obj.Name, ch)
	}
}

// MX-14's Done when, on the simulator: a rollout, a change of replicas, a
// drain and a Watson command in flight each report a change on the object
// and on its node, and through the settle time. The rollout and the
// replicas are made through the API as kubectl would, the drain with the
// simulator's cordon and the eviction API, the Watson commands through
// Watson itself, held running.
func TestARolloutReplicasADrainAndAWatsonCommandAreChangesOnTheObjectAndItsNode(t *testing.T) {
	s := startSimulated(t)
	s.look(0)
	deps := s.workloads(t, "Deployment")
	// StatefulSets at rest, away from the Deployment rolled out: the
	// simulator works out a namespace's statuses again when anything in it
	// changes, and one it seeded with pods not ready is a change of
	// replicas that has not finished.
	var sets []*appsv1.StatefulSet
	for _, o := range s.workloads(t, "StatefulSet") {
		st := o.(*appsv1.StatefulSet)
		n := replicasOf(st.Spec.Replicas)
		if st.Namespace != deps[0].GetNamespace() && st.Status.ObservedGeneration == st.Generation && st.Status.Replicas == n && st.Status.ReadyReplicas == n {
			sets = append(sets, st)
		}
	}
	if len(sets) < 2 {
		t.Fatalf("the simulator has %d StatefulSets at rest", len(sets))
	}

	// A rollout: the template changes, as kubectl rollout restart does it.
	d := deps[0]
	was := d.GetAnnotations()["deployment.kubernetes.io/revision"]
	s.call(t, http.MethodPatch, fmt.Sprintf("/apis/apps/v1/namespaces/%s/deployments/%s", d.GetNamespace(), d.GetName()), "application/merge-patch+json",
		`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"2026-12-05T10:00:00Z"}}}}}`)
	// The cache hears of the Deployment, its ReplicaSets and their pods
	// apart: the look waits for the new revision's pods, and for the
	// Deployment's status to say the rollout is done, as a look reads it.
	// The look is when the rollout ended: one that still saw it under way
	// would leave it open for the next look to end, which this test does
	// not make.
	var pods []*corev1.Pod
	until(t, "the new revision's pods and the rollout done, in the cache", func() bool {
		o, ok := s.cl.Object("deployments", d.GetNamespace(), d.GetName()).(*appsv1.Deployment)
		if !ok || o.Annotations["deployment.kubernetes.io/revision"] == was || rolloutState(o, true, false).rollout {
			return false
		}
		rev := o.Annotations["deployment.kubernetes.io/revision"]
		pods = s.pods(func(p *corev1.Pod) bool {
			c := metav1.GetControllerOf(p)
			if c == nil || c.Kind != "ReplicaSet" || p.Namespace != d.GetNamespace() {
				return false
			}
			r, ok := s.cl.Object("replicasets", p.Namespace, c.Name).(*appsv1.ReplicaSet)
			return ok && r.Annotations["deployment.kubernetes.io/revision"] == rev && metav1.IsControlledBy(r, o)
		})
		return len(pods) > 0
	})
	at := s.look(10 * time.Second)
	reported(t, s.tr, asObject(pods[0]), at, KindRollout, "Deployment/"+d.GetName(), false)
	settled(t, s.tr, asObject(pods[0]), at, KindRollout)

	// A change of replicas, through the scale subresource.
	st := sets[0]
	n := replicasOf(st.Spec.Replicas)
	s.call(t, http.MethodPatch, fmt.Sprintf("/apis/apps/v1/namespaces/%s/statefulsets/%s/scale", st.Namespace, st.Name), "application/merge-patch+json",
		fmt.Sprintf(`{"spec":{"replicas":%d}}`, n+1))
	// The look after the simulator's controller made the pod: between two
	// looks (a look while the status lags says "changing", as the unit
	// tests show).
	until(t, "the new replicas in the cache", func() bool {
		o, ok := s.cl.Object("statefulsets", st.Namespace, st.Name).(*appsv1.StatefulSet)
		return ok && replicasOf(o.Spec.Replicas) == n+1 && o.Status.Replicas == n+1
	})
	at = s.look(10 * time.Second)
	sp := s.pods(ownedBy("StatefulSet", st.Namespace, st.Name))
	ch := reported(t, s.tr, asObject(sp[0]), at, KindReplicas, "StatefulSet/"+st.Name, false)
	if want := fmt.Sprintf("replicas of StatefulSet %s changed from %d to %d", st.Name, n, n+1); ch.Words != want {
		t.Fatalf("words %q, want %q", ch.Words, want)
	}
	settled(t, s.tr, asObject(sp[0]), at, KindReplicas)

	// A drain: cordoned, then its pods evicted, then uncordoned. Asked of
	// a pod known only from kube-state-metrics (as the scenarios' are) and
	// of one the cache has there.
	var drained string
	var evict []*corev1.Pod
	for _, nd := range s.cl.NodeNames() {
		on := s.pods(func(p *corev1.Pod) bool {
			return p.Spec.NodeName == nd && !ownedBy("DaemonSet", "", "")(p) && p.Namespace != "kube-system"
		})
		if len(on) > 0 && !s.cl.Node(nd).Spec.Unschedulable {
			drained, evict = nd, on
			break
		}
	}
	if drained == "" {
		t.Fatal("no node with pods to drain")
	}
	known := firetest.Object{Cluster: "local", Kind: "Pod", Namespace: "analytics", Name: "executor-3", Node: drained, WorkloadKind: "StatefulSet", WorkloadName: "executor"}
	s.call(t, http.MethodPost, "/sim/nodes/"+drained+"/cordon", "", "")
	until(t, "the cordon in the cache", func() bool { return s.cl.Node(drained).Spec.Unschedulable })
	at = s.look(10 * time.Second)
	reported(t, s.tr, known, at, KindNodeCordoned, "Node/"+drained, true)
	// A disruption budget may refuse one (429), as a drain meets it.
	var evicted []*corev1.Pod
	for _, p := range evict {
		code, b := s.send(t, http.MethodPost, fmt.Sprintf("/api/v1/namespaces/%s/pods/%s/eviction", p.Namespace, p.Name), "application/json",
			fmt.Sprintf(`{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":%q,"namespace":%q}}`, p.Name, p.Namespace))
		switch {
		case code/100 == 2:
			evicted = append(evicted, p)
		case code != http.StatusTooManyRequests:
			t.Fatalf("evicting %s: %d %s", p.Name, code, b)
		}
	}
	if len(evicted) == 0 {
		t.Fatal("every eviction was refused")
	}
	until(t, "the evictions in the cache", func() bool {
		for _, p := range evicted {
			if q := s.cl.Pod(p.Namespace, p.Name); q != nil && q.UID == p.UID {
				return false
			}
		}
		return true
	})
	at = s.look(10 * time.Second)
	reported(t, s.tr, known, at, KindNodeDraining, "Node/"+drained, true)
	s.call(t, http.MethodPost, "/sim/nodes/"+drained+"/cordon?on=false", "", "")
	until(t, "the uncordon in the cache", func() bool { return !s.cl.Node(drained).Spec.Unschedulable })
	at = s.look(10 * time.Second)
	settled(t, s.tr, known, at, KindNodeDraining)

	// Watson commands in flight: a restart of another StatefulSet, and a
	// cordon of another node, approved and held running (the second
	// queued behind the first).
	other := sets[1]
	var node2 string
	for _, nd := range s.cl.NodeNames() {
		// Not a node of the restarted StatefulSet's pods: the cordon, which
		// ends later, would still be settling on their node when the
		// restart's settle time ends.
		if nd != drained && len(s.pods(func(p *corev1.Pod) bool { return p.Spec.NodeName == nd })) > 0 &&
			len(s.pods(func(p *corev1.Pod) bool {
				return p.Spec.NodeName == nd && ownedBy("StatefulSet", other.Namespace, other.Name)(p)
			})) == 0 {
			node2 = nd
			break
		}
	}
	alice := watson.Who{Session: "s-alice", User: "alice@example.com", Name: "Alice", Person: kube.Person{User: "alice@example.com"}, Audit: audit.Who{Subject: "alice", Email: "alice@example.com", Name: "Alice"}}
	var ids []string
	for _, line := range []string{
		fmt.Sprintf("kubectl rollout restart statefulset/%s -n %s", other.Name, other.Namespace),
		"kubectl cordon " + node2,
	} {
		it := s.watson.Submit(context.Background(), s.wcl, alice, line, "typed", "", true)[0]
		until(t, "the card of "+line, func() bool { i, _, ok := s.watson.Snapshot(it.ID, -1); return ok && i.Plan != nil && i.Plan.Ready })
		if _, err := s.watson.Approve(context.Background(), s.wcl, alice, it.ID); err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		ids = append(ids, it.ID)
	}
	until(t, "the commands in flight", func() bool {
		a, _, _ := s.watson.Snapshot(ids[0], -1)
		b, _, _ := s.watson.Snapshot(ids[1], -1)
		return a.Status == watson.StatusRunning && b.Status == watson.StatusQueued
	})
	at = s.look(10 * time.Second)
	op := s.pods(ownedBy("StatefulSet", other.Namespace, other.Name))
	reported(t, s.tr, asObject(op[0]), at, KindWatsonCommand, "StatefulSet/"+other.Name, false)
	on2 := firetest.Object{Cluster: "local", Kind: "Pod", Namespace: "analytics", Name: "executor-5", Node: node2}
	reported(t, s.tr, on2, at, KindWatsonCommand, "Node/"+node2, true)
	close(s.release)
	// Each command's end is its own result in the audit log, found by its
	// command line: Watson writes some records from goroutines, so their
	// order in the log is not the order they ended in.
	var restartEnded, cordonEnded time.Time
	until(t, "the results in the audit log", func() bool {
		ev, _ := s.log.Events(context.Background())
		restartEnded, cordonEnded = time.Time{}, time.Time{}
		for _, e := range ev {
			if e.Action != watson.ActionResult {
				continue
			}
			switch {
			case strings.Contains(e.Detail, "rollout restart statefulset/"+other.Name):
				restartEnded = e.Time
			case strings.Contains(e.Detail, "cordon "+node2):
				cordonEnded = e.Time
			}
		}
		return !restartEnded.IsZero() && !cordonEnded.IsZero()
	})
	s.off.Add(int64(recordsFor))
	settled(t, s.tr, asObject(op[0]), restartEnded, KindWatsonCommand)
	settled(t, s.tr, on2, cordonEnded, KindWatsonCommand)
}
