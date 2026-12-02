package views_test

import (
	"encoding/json"
	"fmt"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/views"
)

// indexed is a fake source that answers by namespace and by node as the
// cluster's cache does, from an index: the plain one reads every object
// each time, which would be what these benchmarks measured.
type indexed struct {
	*fake.Source
	byNS   map[string][]runtime.Object
	byNode map[string][]runtime.Object
}

func (s *indexed) Objects(kind, namespace string) []runtime.Object {
	if kind != "pods" || namespace == "" {
		return s.Source.Objects(kind, namespace)
	}
	return append([]runtime.Object(nil), s.byNS[namespace]...)
}

func (s *indexed) ByIndex(kind, index, value string) []runtime.Object {
	if kind == "pods" && index == kube.IndexPodNode {
		return append([]runtime.Object(nil), s.byNode[value]...)
	}
	return nil
}

// cluster makes a source of nodes and namespaces with pods spread over
// both, and in each namespace three ServiceAccounts, a Role and its
// binding, a network policy, a budget and four Deployments.
func bigCluster(nNodes, nNamespaces, podsEach int) *indexed {
	s := &indexed{Source: fake.New(), byNS: map[string][]runtime.Object{}, byNode: map[string][]runtime.Object{}}
	for i := range nNodes {
		s.Put(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("node-%05d", i)}})
	}
	sas := []string{"default", "app", "builder"}
	n := 0
	for i := range nNamespaces {
		ns := fmt.Sprintf("team-%04d", i)
		meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: ns, Name: name} }
		s.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}})
		for _, a := range sas {
			s.Put(&corev1.ServiceAccount{ObjectMeta: meta(a)})
		}
		s.Put(&rbacv1.Role{ObjectMeta: meta("reader"), Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}}})
		s.Put(&rbacv1.RoleBinding{ObjectMeta: meta("reader"), RoleRef: rbacv1.RoleRef{Kind: "Role", Name: "reader"}, Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "app"}}})
		s.Put(&networkingv1.NetworkPolicy{ObjectMeta: meta("deny"), Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}}})
		one := intstr.FromInt32(1)
		s.Put(&policyv1.PodDisruptionBudget{ObjectMeta: meta("web"), Spec: policyv1.PodDisruptionBudgetSpec{MinAvailable: &one, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}}, Status: policyv1.PodDisruptionBudgetStatus{DisruptionsAllowed: 5, CurrentHealthy: 6, DesiredHealthy: 1, ExpectedPods: 6}})
		for d := range 4 {
			s.Put(&appsv1.Deployment{ObjectMeta: meta(fmt.Sprintf("web-%d", d))})
		}
		for p := range podsEach {
			node := fmt.Sprintf("node-%05d", n%max(1, nNodes))
			pd := pod(ns, fmt.Sprintf("web-%05d", p), node)
			pd.Spec.ServiceAccountName = sas[p%len(sas)]
			s.byNS[ns] = append(s.byNS[ns], pd)
			s.byNode[node] = append(s.byNode[node], pd)
			n++
		}
	}
	return s
}

// sizes are the cluster 221B itself runs in, and 15,000 nodes with 150,000
// pods in 500 namespaces (check-22).
var sizes = []struct {
	name               string
	nodes, ns, podsFor int
}{
	{"10-nodes-63-namespaces", 10, 63, 3},
	{"15000-nodes-500-namespaces", 15000, 500, 300},
}

// benchRows builds every row of a view and encodes it, as opening it does.
func benchRows(b *testing.B, keys func(views.Source) []string, start func(views.Source) views.Source, build func(views.Source, string) (any, bool)) {
	for _, size := range sizes {
		b.Run(size.name, func(b *testing.B) {
			src := bigCluster(size.nodes, size.ns, size.podsFor)
			b.ReportAllocs()
			for b.Loop() {
				rows, bytes := 0, 0
				from := start(src)
				for _, k := range keys(src) {
					if row, ok := build(from, k); ok {
						out, err := json.Marshal(row)
						if err != nil {
							b.Fatal(err)
						}
						rows, bytes = rows+1, bytes+len(out)
					}
				}
				b.ReportMetric(float64(rows), "rows")
				b.ReportMetric(float64(bytes)/1024, "KB")
			}
		})
	}
}

func BenchmarkAccessRows(b *testing.B) {
	benchRows(b, views.AccessKeys, func(s views.Source) views.Source { return s }, func(src views.Source, k string) (any, bool) { return views.BuildAccess(src, k, now) })
}

func BenchmarkPolicyRows(b *testing.B) {
	benchRows(b, views.PolicyKeys, func(s views.Source) views.Source { return views.NewPass(s) }, func(src views.Source, k string) (any, bool) { return views.BuildPolicy(src, k, now) })
}
