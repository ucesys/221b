package views_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/views"
)

// A route with an ingress controller and a backend, both on every node as
// DaemonSets are: three nodes that are up, and three to change.
const (
	upNodes   = 3
	lastNodes = 3
)

type routeNodes struct{ src *fake.Source }

// node is the i-th of the three last nodes' name, and address.
func (routeNodes) node(i int) (name, address string) {
	return fmt.Sprintf("last-%d", i), fmt.Sprintf("10.9.0.%d", 100+i)
}

func newRouteNodes(t *testing.T) routeNodes {
	t.Helper()
	w := routeNodes{src: netSource(t)}
	slice := w.src.Object("endpointslices", "shop", "web-abc").(*discoveryv1.EndpointSlice).DeepCopy()
	slice.Endpoints = nil
	for _, name := range []string{"web-1", "web-2"} {
		w.src.Delete("pods", "shop", name)
	}
	w.src.Delete("pods", "ingress", "controller-1")
	add := func(name, address string, i int) {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
		n.Status.Addresses = []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: address}, {Type: corev1.NodeHostName, Address: name}}
		n.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		w.src.Put(n)
		ctl := pod("ingress", "controller-"+name, name)
		ctl.Labels = map[string]string{"app.kubernetes.io/name": "ingress-nginx", "app.kubernetes.io/component": "controller"}
		ctl.Status.PodIP = fmt.Sprintf("10.1.1.%d", i)
		w.src.Put(ctl)
		web := pod("shop", "web-"+name, name)
		web.Status.PodIP = fmt.Sprintf("10.1.2.%d", i)
		w.src.Put(web)
		slice.Endpoints = append(slice.Endpoints, discoveryv1.Endpoint{Addresses: []string{web.Status.PodIP}, Conditions: discoveryv1.EndpointConditions{Ready: ptr(true)},
			TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: "shop", Name: web.Name}})
	}
	for i := range upNodes {
		add(fmt.Sprintf("up-%d", i), fmt.Sprintf("10.9.0.%d", i), i)
	}
	for i := range lastNodes {
		name, address := w.node(i)
		add(name, address, 100+i)
	}
	w.src.Put(slice)
	return w
}

// down makes a node not Ready, with its mark, and its pods not ready.
func (w routeNodes) down(name string, mark func(*corev1.Node)) {
	n := w.src.Object("nodes", "", name).(*corev1.Node).DeepCopy()
	n.Status.Conditions[0].Status = corev1.ConditionUnknown
	if mark != nil {
		mark(n)
	}
	w.src.Put(n)
	w.notReady(name, true, true)
}

// notReady makes a node's controller pod, its backend pod, or both not
// ready.
func (w routeNodes) notReady(name string, controller, backend bool) {
	for ns, pod := range map[string]string{"ingress": "controller-" + name, "shop": "web-" + name} {
		if (ns == "ingress" && !controller) || (ns == "shop" && !backend) {
			continue
		}
		p := w.src.Object("pods", ns, pod).(*corev1.Pod).DeepCopy()
		p.Status.Conditions[0].Status = corev1.ConditionFalse
		w.src.Put(p)
	}
	if !backend {
		return
	}
	s := w.src.Object("endpointslices", "shop", "web-abc").(*discoveryv1.EndpointSlice).DeepCopy()
	for i, e := range s.Endpoints {
		if e.TargetRef.Name == "web-"+name {
			s.Endpoints[i].Conditions.Ready = ptr(false)
		}
	}
	w.src.Put(s)
}

func (w routeNodes) publish(addresses ...string) {
	ing := w.src.Object("ingresses", "shop", "shop").(*networkingv1.Ingress).DeepCopy()
	ing.Status.LoadBalancer.Ingress = nil
	for _, a := range addresses {
		ing.Status.LoadBalancer.Ingress = append(ing.Status.LoadBalancer.Ingress, networkingv1.IngressLoadBalancerIngress{IP: a})
	}
	w.src.Put(ing)
}

func power(v string) func(*corev1.Node) {
	return func(n *corev1.Node) { n.Annotations = map[string]string{"nodepower/status": v} }
}

func taint(key string) func(*corev1.Node) {
	return func(n *corev1.Node) {
		n.Spec.Taints = []corev1.Taint{{Key: key, Effect: corev1.TaintEffectNoSchedule}}
	}
}

// plainOf is the route as someone who may not see nodes reads it: its
// verdict is the same, and nothing in it names one of the nodes to
// change, or a mark.
func plainOf(t *testing.T, r views.TraceRow) views.TraceRow {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var p views.TraceRow
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	views.PlainTrace(&p)
	if p.Verdict != r.Verdict || p.Tone != r.Tone {
		t.Errorf("for someone who may not see nodes it is %s (%s), not %s (%s)", p.Verdict, p.Tone, r.Verdict, r.Tone)
	}
	for i, h := range p.Hops {
		if h.Tone != r.Hops[i].Tone || h.Plain != nil {
			t.Errorf("the step %s: %+v", h.K, h)
		}
	}
	// The pods' names are theirs to see, and hold the node's name here
	// alone.
	out, _ := json.Marshal(p)
	text := strings.NewReplacer("controller-last-", "", "web-last-", "").Replace(string(out))
	for _, bad := range []string{"last-", "nodepower", "asleep", "sleeping", "shut down", "shutdown", "taint", "out-of-service"} {
		if strings.Contains(text, bad) {
			t.Errorf("someone who may not see nodes reads %q: %s", bad, text)
		}
	}
	return p
}

// owner-55: pods and endpoints that are not ready on nodes asleep or shut
// down on purpose are not missing from a route. Its steps stay green, say
// how many there are, and name them with their nodes.
func TestSleepingNodesDoNotDegradeARoute(t *testing.T) {
	for name, c := range map[string]struct {
		marks []func(*corev1.Node)
		how   string
		mark  string
	}{
		"asleep":         {[]func(*corev1.Node){power("asleep"), power("asleep"), power("asleep")}, "3 on sleeping nodes", "asleep (nodepower/status: asleep)"},
		"one":            {[]func(*corev1.Node){power("asleep")}, "1 on a sleeping node", "asleep (nodepower/status: asleep)"},
		"shut down":      {[]func(*corev1.Node){taint("node.cloudprovider.kubernetes.io/shutdown"), taint("node.cloudprovider.kubernetes.io/shutdown")}, "2 on shut down nodes", "shut down (taint node.cloudprovider.kubernetes.io/shutdown)"},
		"out of service": {[]func(*corev1.Node){taint("node.kubernetes.io/out-of-service")}, "1 on a shut down node", "shut down (taint node.kubernetes.io/out-of-service)"},
		"both":           {[]func(*corev1.Node){power("asleep"), taint("node.kubernetes.io/out-of-service")}, "2 on sleeping or shut down nodes", "asleep (nodepower/status: asleep)"},
	} {
		w := newRouteNodes(t)
		for i, mark := range c.marks {
			n, _ := w.node(i)
			w.down(n, mark)
		}
		count := upNodes + lastNodes - len(c.marks)
		ready := fmt.Sprintf("%d of %d ready", count, count)
		r := trace(t, w.src)
		if r.Verdict != "Works" || r.Tone != "ok" || r.Text != fmt.Sprintf("Requests reach %d endpoints.", count) || r.Endpoints.Tone != "ok" || r.Endpoints.Text != fmt.Sprintf("%d endpoints", count) {
			t.Errorf("%s: %s: %s, %+v", name, r.Verdict, r.Text, r.Endpoints)
		}
		p := plainOf(t, r)
		for _, k := range []string{"Ingress controller", "Endpoints", "Pods"} {
			h, plain := hopOf(t, r, k), hopOf(t, p, k)
			if h.Tone != "ok" || h.S != ready+", "+c.how {
				t.Errorf("%s: the step %s: %s %q", name, k, h.Tone, h.S)
			}
			first, _ := w.node(0)
			if what := map[string]string{"Ingress controller": "controller-", "Endpoints": "web-", "Pods": "web-"}[k] + first; !strings.Contains(h.D, "Not counted, as their nodes are asleep or shut down: "+what+" on "+first+", "+c.mark) {
				t.Errorf("%s: the step %s does not name %s: %q", name, k, what, h.D)
			}
			if strings.Contains(plain.S, ",") || strings.Contains(plain.D, "Not counted") {
				t.Errorf("%s: the step %s for someone who may not see nodes: %+v", name, k, plain)
			}
		}
		if h := hopOf(t, p, "Pods"); h.T != fmt.Sprintf("%d pods", count) || strings.Contains(h.D, "up-0 on up-0") || !strings.Contains(h.D, "web-up-0") {
			t.Errorf("%s: the pods for someone who may not see nodes: %+v", name, h)
		}
		if h := hopOf(t, p, "Ingress controller"); !strings.Contains(h.D, fmt.Sprintf("on %d node", count)) {
			t.Errorf("%s: the controller for someone who may not see nodes: %+v", name, h)
		}
		if h := hopOf(t, r, "Address"); h.Tone != "ok" || h.Plain != nil {
			t.Errorf("%s: the address: %+v", name, h)
		}
	}
}

// owner-55: what is down and not marked so is missing, as is a pod that is
// not ready on a node that is up, whatever its mark; with sleeping nodes
// too, only those are. A mark that only looks like one is none.
func TestWhatIsNotAsleepStillDegradesARoute(t *testing.T) {
	first, _ := newRouteNodes(t).node(0)
	second, _ := newRouteNodes(t).node(1)
	for name, change := range map[string]func(w routeNodes){
		"down with no mark": func(w routeNodes) { w.down(first, nil) },
		"off, a guess":      func(w routeNodes) { w.down(first, power("off")) },
		"powered-off":       func(w routeNodes) { w.down(first, power("powered-off")) },
		"another taint":     func(w routeNodes) { w.down(first, taint("node.kubernetes.io/unreachable")) },
		"up, not ready":     func(w routeNodes) { w.notReady(first, true, true) },
		"up, marked asleep": func(w routeNodes) {
			n := w.src.Object("nodes", "", first).(*corev1.Node).DeepCopy()
			power("asleep")(n)
			w.src.Put(n)
			w.notReady(first, true, true)
		},
		"its node is gone": func(w routeNodes) {
			w.down(first, power("asleep"))
			w.src.Delete("nodes", "", first)
		},
	} {
		for _, asleep := range []bool{false, true} {
			w := newRouteNodes(t)
			change(w)
			count := upNodes + lastNodes
			if asleep {
				w.down(second, power("asleep"))
				count--
			}
			r := trace(t, w.src)
			if r.Verdict != "Works, degraded" || r.Tone != "warn" || asleep && strings.Contains(r.Text, second) || strings.Contains(r.Text, "asleep") {
				t.Errorf("%s, another asleep %v: %s: %s", name, asleep, r.Verdict, r.Text)
			}
			want := fmt.Sprintf("%d of %d ready", count-1, count)
			for _, k := range []string{"Ingress controller", "Endpoints", "Pods"} {
				h := hopOf(t, r, k)
				if h.Tone != "warn" || (h.Plain != nil) != asleep || asleep && h.S != want+", 1 on a sleeping node" {
					t.Errorf("%s, another asleep %v: the step %s: %+v", name, asleep, k, h)
				}
				if asleep && strings.Contains(h.Plain.D, second) {
					t.Errorf("%s: the step %s names the node or a pod that does not count: %q", name, k, h.Plain.D)
				}
			}
			if h := hopOf(t, r, "Ingress controller"); !strings.Contains(strings.Split(h.D, "\n")[0], "controller-"+first) || !strings.HasPrefix(h.S, want) {
				t.Errorf("%s: the controller: %+v", name, h)
			}
			if r.Endpoints.Text != want {
				t.Errorf("%s: the endpoints: %+v", name, r.Endpoints)
			}
		}
	}
	// One step alone.
	for step, c := range map[string][2]bool{"Ingress controller": {true, false}, "Endpoints": {false, true}} {
		w := newRouteNodes(t)
		w.down(second, power("asleep"))
		w.notReady("up-1", c[0], c[1])
		if r := trace(t, w.src); r.Verdict != "Works, degraded" || !strings.HasPrefix(r.Text, step+": ") {
			t.Errorf("only %s: %s: %s", step, r.Verdict, r.Text)
		}
	}
}

// owner-55: when no pod is ready at all the route fails, whatever the
// nodes' marks.
func TestNoReadyPodStillFailsARoute(t *testing.T) {
	all := []string{}
	for i := range upNodes {
		all = append(all, fmt.Sprintf("up-%d", i))
	}
	for i := range lastNodes {
		n, _ := newRouteNodes(t).node(i)
		all = append(all, n)
	}
	// Every node asleep.
	w := newRouteNodes(t)
	for _, n := range all {
		w.down(n, power("asleep"))
	}
	r := trace(t, w.src)
	if h := hopOf(t, r, "Ingress controller"); r.Verdict != "Fails" || !strings.HasPrefix(r.Text, "Fails at ingress controller: No controller pod is ready") || h.Tone != "err" || h.S != "0 of 6 ready" || !strings.Contains(h.D, "Their nodes are asleep or shut down: controller-") {
		t.Errorf("every node asleep: %s: %s, %+v", r.Verdict, r.Text, h)
	}
	if h := hopOf(t, r, "Endpoints"); h.Tone != "err" || h.S != "none ready" || h.T != "0 of 6 ready" || !strings.Contains(h.D, "None of the 6 endpoints is ready") {
		t.Errorf("every node asleep: %+v", h)
	}
	if h := hopOf(t, r, "Pods"); h.Tone != "err" || h.S != "0 ready" || h.T != "6 pods" {
		t.Errorf("every node asleep: %+v", h)
	}
	for _, h := range r.Hops {
		if h.Plain != nil && (strings.Contains(h.Plain.D, "asleep") || strings.Contains(h.Plain.D, " on ")) {
			t.Errorf("%s for someone who may not see nodes: %+v", h.K, h.Plain)
		}
	}
	// One step with none ready, its last pods on a sleeping node and on one
	// that is up.
	for step, c := range map[string][2]bool{"ingress controller": {true, false}, "endpoints": {false, true}} {
		w := newRouteNodes(t)
		for i, n := range all {
			if i < upNodes {
				w.notReady(n, c[0], c[1])
			} else {
				w.down(n, power("asleep"))
			}
		}
		r := trace(t, w.src)
		if r.Verdict != "Fails" || !strings.HasPrefix(r.Text, "Fails at "+step+": ") {
			t.Errorf("no %s: %s: %s", step, r.Verdict, r.Text)
		}
		plainOf(t, r)
	}
}

// owner-55: an address the Ingress publishes that is a sleeping node's is
// a warning of its own, which names it, though every step works. Another
// node's that is down, or one an awake node has too, is not.
func TestAPublishedAddressOnASleepingNodeWarns(t *testing.T) {
	w := newRouteNodes(t)
	first, address := w.node(0)
	second, other := w.node(1)
	w.down(first, power("asleep"))
	w.publish("10.9.0.0", address)
	r := trace(t, w.src)
	h := hopOf(t, r, "Address")
	if r.Verdict != "Works, degraded" || h.Tone != "warn" || h.S != "2 addresses, 1 on a sleeping node" || !strings.Contains(strings.Split(h.D, "\n")[0], address+" on "+first+", asleep (nodepower/status: asleep)") ||
		!strings.HasPrefix(r.Text, "Address: ") || !strings.Contains(r.Text, first) {
		t.Errorf("%s: %s, %+v", r.Verdict, r.Text, h)
	}
	p := plainOf(t, r)
	if h := hopOf(t, p, "Address"); h.S != "2 addresses, 1 may not answer" || p.Text != "Address: 1 of them may not answer now, and a request sent there then fails." {
		t.Errorf("for someone who may not see nodes: %q, %+v", p.Text, h)
	}
	if h := hopOf(t, r, "Ingress controller"); h.Tone != "ok" {
		t.Errorf("the controller: %+v", h)
	}

	w.publish("10.9.0.0", "192.0.2.10")
	if r := trace(t, w.src); r.Verdict != "Works" {
		t.Errorf("with no such address: %s: %s", r.Verdict, r.Text)
	}
	w.publish(address)
	n := w.src.Object("nodes", "", "up-0").(*corev1.Node).DeepCopy()
	n.Status.Addresses = append(n.Status.Addresses, corev1.NodeAddress{Type: corev1.NodeExternalIP, Address: address})
	w.src.Put(n)
	if h := hopOf(t, trace(t, w.src), "Address"); h.Tone != "ok" {
		t.Errorf("an address an awake node has too: %+v", h)
	}
	w.down(second, nil)
	w.publish(other)
	if h := hopOf(t, trace(t, w.src), "Address"); h.Tone != "ok" {
		t.Errorf("a node that is down with no mark: %+v", h)
	}
}

// The routes of a pass read the nodes once, and give the rows they give
// alone, with sleeping nodes too.
func TestARoutePassReadsTheNodesOnce(t *testing.T) {
	w := newRouteNodes(t)
	first, _ := w.node(0)
	w.down(first, power("asleep"))
	counted := &countingSource{Source: w.src, reads: map[string]int{}}
	pass := views.NewPass(counted)
	want, _ := json.Marshal(trace(t, w.src))
	for range 5 {
		row, ok := views.BuildNetwork(pass, "route:shop/shop/0/0", now)
		if got, _ := json.Marshal(row); !ok || string(got) != string(want) {
			t.Fatalf("through a pass: %s\nalone: %s", got, want)
		}
	}
	if n := counted.reads["nodes/"]; n != 1 {
		t.Errorf("the nodes were listed %d times", n)
	}
}
