package views_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/views"
)

func named(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: "shop", Name: name} }

func everything(string, string) bool { return true }

// rowsOf are the rows of shop by key, in a source of these objects.
func rowsOf(objs ...runtime.Object) (map[string]views.ObjectRow, *fake.Source) {
	src := fake.New("worker-1")
	for _, o := range objs {
		src.Put(o)
	}
	out := map[string]views.ObjectRow{}
	for _, r := range views.BuildObjectRows(src, "shop", now) {
		out[r.Key] = r
	}
	return out, src
}

func relatedTo(t *testing.T, src *fake.Source, kind, name string) *views.Related {
	t.Helper()
	k, ok := kube.KindByName(kind)
	if !ok {
		t.Fatalf("no kind %s", kind)
	}
	var from views.Source = src
	if views.Reads(k) {
		from = views.WithObject(src, k, src.WholeEndpoints("shop", name), "shop", name)
	}
	r := views.BuildRelated(from, k, "shop", name, everything, now)
	if r == nil {
		t.Fatalf("nothing related to %s/%s", kind, name)
	}
	return r
}

func TestEndpointsSayTheirAddressesAndPorts(t *testing.T) {
	var many []corev1.EndpointAddress
	for i := 0; i < 1000; i++ {
		many = append(many, corev1.EndpointAddress{IP: fmt.Sprintf("10.0.%d.%d", i/250, i%250)})
	}
	slice := func(name string, eps []discoveryv1.Endpoint, ports []discoveryv1.EndpointPort) *discoveryv1.EndpointSlice {
		return &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, Labels: map[string]string{discoveryv1.LabelServiceName: "web"}}, Endpoints: eps, Ports: ports}
	}
	rows, src := rowsOf(
		&corev1.Endpoints{ObjectMeta: named("empty")},
		&corev1.Endpoints{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "large", Annotations: map[string]string{corev1.EndpointsOverCapacity: "truncated"}}, Subsets: []corev1.EndpointSubset{{Addresses: many, Ports: []corev1.EndpointPort{{Name: "http", Port: 8080, Protocol: corev1.ProtocolTCP}, {Port: 53, Protocol: corev1.ProtocolUDP}}}}},
		&corev1.Endpoints{ObjectMeta: named("mixed"), Subsets: []corev1.EndpointSubset{
			{Addresses: []corev1.EndpointAddress{{IP: "10.0.0.1"}}, Ports: []corev1.EndpointPort{{Port: 80}}},
			{NotReadyAddresses: []corev1.EndpointAddress{{IP: "fd00::2"}}, Ports: []corev1.EndpointPort{{Port: 81}}},
		}},
		slice("unusual", []discoveryv1.Endpoint{
			{Addresses: []string{"10.0.0.1"}},
			{Addresses: []string{"10.0.0.2"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr(false), Terminating: ptr(true)}},
			{Addresses: []string{"db.example.com"}, Conditions: discoveryv1.EndpointConditions{Ready: ptr(false)}},
		}, []discoveryv1.EndpointPort{{}}),
		slice("no-addresses", nil, []discoveryv1.EndpointPort{{Name: ptr("http"), Port: ptr(int32(8080))}}),
	)
	for key, want := range map[string]struct{ status, tone, details string }{
		"Endpoints/empty":            {"0/0 ready", "warn", ""},
		"Endpoints/large":            {"1000/1000 ready", "ok", "10.0.0.0, 10.0.0.1, 10.0.0.2 +997 · http 8080/TCP, 53/UDP"},
		"Endpoints/mixed":            {"1/2 ready", "warn", "10.0.0.1, fd00::2 · 80/TCP, 81/TCP"},
		"EndpointSlice/unusual":      {"1/3 ready", "warn", "Service web · 10.0.0.1, 10.0.0.2, db.example.com · any port/TCP"},
		"EndpointSlice/no-addresses": {"0/0 ready", "warn", "Service web · http 8080/TCP"},
	} {
		if r := rows[key]; r.Status != want.status || r.Tone != want.tone || r.Details != want.details {
			t.Errorf("%s: %q %q %q, want %+v", key, r.Status, r.Tone, r.Details, want)
		}
	}
	large := relatedTo(t, src, "endpoints", "large").Endpoints
	if len(large.Addresses) != 1000 || !large.Truncated || large.Service != "" {
		t.Errorf("large: %d addresses, truncated %v, Service %q", len(large.Addresses), large.Truncated, large.Service)
	}
	// Each address has the ports of its own subset.
	mixed := relatedTo(t, src, "endpoints", "mixed").Endpoints.Addresses
	if !reflect.DeepEqual(mixed[0].Ports, []string{"80/TCP"}) || !reflect.DeepEqual(mixed[1].Ports, []string{"81/TCP"}) || mixed[1].State != "not ready" {
		t.Errorf("mixed: %+v", mixed)
	}
	ek, _ := kube.KindByName("endpoints")
	if unread := views.BuildRelated(src, ek, "shop", "large", everything, now); unread.Endpoints.Error == "" {
		t.Error("Endpoints that were not read say they have no addresses")
	}
	var states []string
	for _, a := range relatedTo(t, src, "endpointslices", "unusual").Endpoints.Addresses {
		states = append(states, a.State)
	}
	if !reflect.DeepEqual(states, []string{"ready", "terminating", "not ready"}) {
		t.Errorf("states %v", states)
	}
}

func TestANetworkPolicySaysItsRulesInWords(t *testing.T) {
	tcp := corev1.ProtocolTCP
	port := intstr.FromInt32(443)
	labelled := pod("shop", "api-1", "worker-1")
	host := pod("shop", "host", "worker-1")
	host.Spec.HostNetwork = true
	done := pod("shop", "done", "worker-1")
	done.Status.Phase = corev1.PodSucceeded
	rows, src := rowsOf(labelled, host, done,
		&networkingv1.NetworkPolicy{ObjectMeta: named("deny"), Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}}},
		&networkingv1.NetworkPolicy{ObjectMeta: named("rules"), Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "nothing-has-this"}},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{From: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "10.0.0.0/8", Except: []string{"10.1.0.0/16"}}}}, Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}}},
				{},
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}}}},
		}},
		// Egress rules without Egress in policyTypes do nothing.
		&networkingv1.NetworkPolicy{ObjectMeta: named("in-only"), Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}, Egress: []networkingv1.NetworkPolicyEgressRule{{}}}},
	)
	for key, want := range map[string]string{
		"NetworkPolicy/deny":    "every pod · in and out · 0 rules · blocks everything in and out",
		"NetworkPolicy/rules":   "app=nothing-has-this · in and out · 3 rules",
		"NetworkPolicy/in-only": "every pod · in · 0 rules · blocks everything in",
	} {
		if got := rows[key].Details; got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
	// Live pods off their node's network, and only those.
	if n := rows["NetworkPolicy/deny"].Linked.Pods; n == nil || *n != 1 {
		t.Errorf("pods selected: %v", n)
	}
	if n := rows["NetworkPolicy/rules"].Linked.Pods; n == nil || *n != 0 {
		t.Errorf("pods selected by a selector nothing has: %v", n)
	}
	d := relatedTo(t, src, "networkpolicies", "rules").NetPol
	if want := []string{"from 10.0.0.0/8 except 10.1.0.0/16 on TCP 443", "from anywhere on any port"}; !reflect.DeepEqual(d.In, want) {
		t.Errorf("in: %q", d.In)
	}
	if want := []string{"to every namespace on any port"}; !reflect.DeepEqual(d.Out, want) {
		t.Errorf("out: %q", d.Out)
	}
	if d := relatedTo(t, src, "networkpolicies", "deny").NetPol; len(d.Pods) != 1 || d.Pods[0].Name != "api-1" {
		t.Errorf("pods %+v", d.Pods)
	}
}

func TestAClaimSaysItsSpaceAndWhoUsesIt(t *testing.T) {
	size := func(s string) corev1.ResourceList {
		return corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(s)}
	}
	claim := func(name string, phase corev1.PersistentVolumeClaimPhase, has, asks string) *corev1.PersistentVolumeClaim {
		c := &corev1.PersistentVolumeClaim{ObjectMeta: named(name), Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: ptr("longhorn"), AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce}, Resources: corev1.VolumeResourceRequirements{Requests: size(asks)}}, Status: corev1.PersistentVolumeClaimStatus{Phase: phase}}
		if has != "" {
			c.Status.Capacity = size(has)
		}
		return c
	}
	block := claim("block", corev1.ClaimBound, "1Gi", "1Gi")
	block.Spec.VolumeMode = ptr(corev1.PersistentVolumeBlock)
	user := pod("shop", "user", "worker-1")
	for _, name := range []string{"data", "block"} {
		user.Spec.Volumes = append(user.Spec.Volumes, corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: name}}})
	}
	objs := []runtime.Object{user, claim("data", corev1.ClaimBound, "10Gi", "20Gi"), claim("idle", corev1.ClaimBound, "5Gi", "5Gi"), claim("pending", corev1.ClaimPending, "", "2Gi"), block, &corev1.PersistentVolumeClaim{ObjectMeta: named("bare")}}
	src := fake.New("worker-1")
	for _, o := range objs {
		src.Put(o)
	}
	for _, name := range []string{"data", "idle", "block"} {
		src.SetVolumeStats("shop", name, kube.VolumeStats{UsedBytes: 5 << 30, CapacityBytes: 10 << 30, Node: "worker-1"})
	}
	rows := map[string]views.ObjectRow{}
	for _, r := range views.BuildObjectRows(src, "shop", now) {
		rows[r.Name] = r
	}
	data := rows["data"]
	if data.Details != "10Gi · longhorn · RWO · resizing" || data.Linked.Usage == nil || data.Linked.Usage.Pct != 50 || !reflect.DeepEqual(data.Linked.PodNames, []string{"user"}) {
		t.Errorf("data: %q %+v %+v", data.Details, data.Claim, data.Linked)
	}
	// Space used is known as on the Storage page: while a running pod
	// mounts it, and not for a block volume.
	for _, name := range []string{"idle", "pending", "block", "bare"} {
		if rows[name].Linked.Usage != nil {
			t.Errorf("%s says what is used: %+v", name, rows[name].Linked.Usage)
		}
	}
	if got := rows["pending"].Details; got != "2Gi requested · longhorn · RWO" {
		t.Errorf("pending: %q", got)
	}
	if got := rows["bare"]; got.Details != "" || *got.Linked.Pods != 0 {
		t.Errorf("bare: %q %+v", got.Details, got.Linked)
	}
	if r := relatedTo(t, src, "persistentvolumeclaims", "data").Claim; r.Usage == nil || r.Usage.Used != 5<<30 || r.Usage.Capacity != 10<<30 {
		t.Errorf("the drawer's space used: %+v", r)
	}
	// Both pages say the same.
	if pair, ok := views.StorageClaim(src, "shop", "data", now); !ok || !pair.Resizing || pair.Usage == nil || pair.Usage.Used != data.Linked.Usage.Used {
		t.Errorf("the Storage page says otherwise: %+v", pair)
	}
}

func TestARoleAndItsBindingsSayWhatTheyGrant(t *testing.T) {
	rule := func(verbs, resources string) rbacv1.PolicyRule {
		return rbacv1.PolicyRule{Verbs: strings.Fields(verbs), Resources: strings.Fields(resources)}
	}
	var subjects []rbacv1.Subject
	for i := 0; i < 5; i++ {
		subjects = append(subjects, rbacv1.Subject{Kind: "User", Name: fmt.Sprintf("u%d", i)})
	}
	bind := func(name, kind, role string, subs ...rbacv1.Subject) *rbacv1.RoleBinding {
		return &rbacv1.RoleBinding{ObjectMeta: named(name), RoleRef: rbacv1.RoleRef{Kind: kind, Name: role}, Subjects: subs}
	}
	rows, src := rowsOf(
		&rbacv1.Role{ObjectMeta: named("none")},
		&rbacv1.Role{ObjectMeta: named("many"), Rules: []rbacv1.PolicyRule{rule("get list", "configmaps"), {Verbs: []string{"*"}, Resources: []string{"*"}, ResourceNames: []string{"one"}}, rule("get", "a b c d"), rule("get", "pods")}},
		bind("to-role", "Role", "many", rbacv1.Subject{Kind: "ServiceAccount", Name: "bot"}),
		bind("gone", "Role", "no-such-role", subjects...),
		bind("nobody", "ClusterRole", "view"),
	)
	for key, want := range map[string]string{
		"Role/none":           "no rules: it grants nothing",
		"Role/many":           "get, list on configmaps; all verbs on all resources named one; 2 more",
		"RoleBinding/to-role": "Role many · ServiceAccount shop/bot",
		"RoleBinding/gone":    "Role no-such-role · User u0, User u1, User u2 +2",
		"RoleBinding/nobody":  "ClusterRole view · no subjects",
	} {
		if got := rows[key].Details; got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
	if n := rows["Role/many"].Linked.Bindings; n == nil || *n != 1 {
		t.Errorf("bindings of many: %v", n)
	}
	if e := rows["RoleBinding/gone"].Linked; e == nil || e.RoleExists == nil || *e.RoleExists {
		t.Errorf("a missing role: %+v", e)
	}
	if e := rows["RoleBinding/to-role"].Linked; e == nil || e.RoleExists == nil || !*e.RoleExists {
		t.Errorf("a role that is there: %+v", e)
	}
	// With no ClusterRole to be seen the console may not read them: it does
	// not say the role is missing.
	if e := rows["RoleBinding/nobody"].Linked; e != nil {
		t.Errorf("a role of a kind not read: %+v", e)
	}
	role := relatedTo(t, src, "roles", "many").RBAC
	if len(role.Rules) != 4 || len(role.Bindings) != 1 || role.Bindings[0].Subjects[0].Namespace != "shop" {
		t.Errorf("%+v", role)
	}
	if b := relatedTo(t, src, "rolebindings", "gone").RBAC; len(b.Subjects) != 5 || len(b.Rules) != 0 {
		t.Errorf("%+v", b)
	}
}

func TestABudgetSaysWhatADrainMayDo(t *testing.T) {
	budget := func(name string, spec policyv1.PodDisruptionBudgetSpec, st policyv1.PodDisruptionBudgetStatus) *policyv1.PodDisruptionBudget {
		spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}
		return &policyv1.PodDisruptionBudget{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: name, Generation: 2}, Spec: spec, Status: st}
	}
	two, quarter := intstr.FromInt32(2), intstr.FromString("25%")
	status := func(allowed, healthy, wanted, expected int32) policyv1.PodDisruptionBudgetStatus {
		return policyv1.PodDisruptionBudgetStatus{ObservedGeneration: 2, DisruptionsAllowed: allowed, CurrentHealthy: healthy, DesiredHealthy: wanted, ExpectedPods: expected}
	}
	stale := status(1, 3, 2, 3)
	stale.ObservedGeneration = 1
	rows, src := rowsOf(pod("shop", "web-1", "worker-1"),
		budget("some", policyv1.PodDisruptionBudgetSpec{MinAvailable: &two}, status(1, 3, 2, 3)),
		budget("none", policyv1.PodDisruptionBudgetSpec{MaxUnavailable: &quarter}, status(0, 2, 2, 4)),
		budget("all", policyv1.PodDisruptionBudgetSpec{MinAvailable: &two}, status(0, 2, 2, 2)),
		budget("empty", policyv1.PodDisruptionBudgetSpec{MinAvailable: &two}, status(0, 0, 0, 0)),
		budget("stale", policyv1.PodDisruptionBudgetSpec{MinAvailable: &two}, stale),
		&policyv1.PodDisruptionBudget{ObjectMeta: named("unset")},
	)
	for name, want := range map[string]struct{ status, tone, details, drain string }{
		"some":  {"1 allowed", "ok", "min available 2 · 3 healthy of 2 wanted", "A drain may evict 1 healthy pod it covers now"},
		"none":  {"none allowed", "warn", "max unavailable 25% · 2 healthy of 2 wanted", "No healthy pod it covers may be evicted now: 2 healthy, and 2 must stay."},
		"all":   {"none allowed", "warn", "min available 2 · 2 healthy of 2 wanted", "needs all 2 of them"},
		"empty": {"none allowed", "warn", "min available 2 · 0 healthy of 0 wanted", "counts no pods now"},
		"stale": {"1 allowed", "ok", "min available 2 · 3 healthy of 2 wanted", "has not worked out its latest change"},
		"unset": {"none allowed", "warn", "no limit set · 0 healthy of 0 wanted", "counts no pods now"},
	} {
		r := rows["PodDisruptionBudget/"+name]
		drain := relatedTo(t, src, "poddisruptionbudgets", name).Budget.Drain
		if want.drain = strings.TrimSuffix(want.drain, "."); r.Status != want.status || r.Tone != want.tone || r.Details != want.details || !strings.Contains(drain, want.drain) {
			t.Errorf("%s: %q %q %q %q, want %+v", name, r.Status, r.Tone, r.Details, drain, want)
		}
	}
	// The drawer has its conditions (spec (f)).
	withCondition := budget("conditioned", policyv1.PodDisruptionBudgetSpec{MinAvailable: &two}, status(0, 1, 2, 3))
	withCondition.Status.Conditions = []metav1.Condition{{Type: policyv1.DisruptionAllowedCondition, Status: metav1.ConditionFalse, Reason: policyv1.InsufficientPodsReason, Message: "too few", LastTransitionTime: ts(time.Minute)}}
	src.Put(withCondition)
	k, _ := kube.KindByName("poddisruptionbudgets")
	if d, ok := views.BuildObjectDetails(src, k, "shop", "conditioned", everything, now); !ok || len(d.Conditions) != 1 || d.Conditions[0].Type != "DisruptionAllowed" || d.Conditions[0].Status != "False" || d.Conditions[0].Reason != "InsufficientPods" || d.Conditions[0].Since == nil {
		t.Errorf("conditions: %+v", d.Conditions)
	}
	src.Delete("poddisruptionbudgets", "shop", "conditioned")
	// Several budgets select the pod, so the eviction API refuses it.
	if b := relatedTo(t, src, "poddisruptionbudgets", "some").Budget; len(b.Pods) != 1 || !reflect.DeepEqual(b.Overlap, []string{"web-1"}) {
		t.Errorf("%+v", b)
	}
}

func TestALeaseSaysWhetherItIsHeld(t *testing.T) {
	lease := func(name, holder string, seconds *int32, renewed time.Duration) *coordinationv1.Lease {
		l := &coordinationv1.Lease{ObjectMeta: named(name), Spec: coordinationv1.LeaseSpec{LeaseDurationSeconds: seconds}}
		if holder != "" {
			l.Spec.HolderIdentity = &holder
		}
		if renewed > 0 {
			l.Spec.RenewTime = ptr(metav1.NewMicroTime(now.Add(-renewed)))
		}
		return l
	}
	rows, src := rowsOf(
		lease("held", "a", ptr(int32(40)), 10*time.Second),
		lease("expired", "a", ptr(int32(40)), 41*time.Second),
		lease("forever", "a", nil, 24*time.Hour),
		lease("free", "", ptr(int32(40)), time.Hour),
		lease("never", "a", ptr(int32(40)), 0),
	)
	for name, want := range map[string][2]string{"held": {"held", "ok"}, "expired": {"expired", "warn"}, "forever": {"held", "ok"}, "free": {"not held", "muted"}, "never": {"unknown", "muted"}} {
		if r := rows["Lease/"+name]; r.Status != want[0] || r.Tone != want[1] {
			t.Errorf("%s: %q %q, want %v", name, r.Status, r.Tone, want)
		}
	}
	if d := relatedTo(t, src, "leases", "held").Lease; d.Renewed == nil || !d.Renewed.Equal(now.Add(-10*time.Second)) || d.Seconds != 40 {
		t.Errorf("%+v", d)
	}
	// A renewal changes nothing of the row (owner-47).
	before := rows["Lease/held"]
	src.Put(lease("held", "a", ptr(int32(40)), time.Second))
	for _, r := range views.BuildObjectRows(src, "shop", now) {
		if r.Key == before.Key && !reflect.DeepEqual(r, before) {
			t.Errorf("a renewal changed the row:\n%+v\n%+v", before, r)
		}
	}
}
