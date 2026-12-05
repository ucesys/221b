package lestrade

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/fake"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/signatures"
)

// A signature's selector (applies_to) is checked against the cluster's
// cache before a hit becomes a firing: the pod's labels, else its
// workload's; an object the cache does not have passes, since the store
// found it. The cache also completes a hit's node and workload.
func TestTheSelectorIsCheckedAgainstTheCache(t *testing.T) {
	src := fake.New("w-07")
	yes := true
	src.Put(&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "engine", UID: "uid-engine",
		Labels: map[string]string{"app.kubernetes.io/component": "executor"}}})
	src.Put(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "engine-0", Labels: map[string]string{"app": "engine"},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "engine", UID: "uid-engine", Controller: &yes}}},
		Spec: corev1.PodSpec{NodeName: "w-07"}})
	src.Put(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", Name: "executor-3", Labels: map[string]string{"app.kubernetes.io/component": "executor"}},
		Spec: corev1.PodSpec{NodeName: "w-07"}})
	src.Put(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-1", Labels: map[string]string{"app.kubernetes.io/component": "web"}},
		Spec: corev1.PodSpec{NodeName: "w-07"}})
	v := fabVers
	v.AppliesSelector = "app.kubernetes.io/component=executor"
	wd := newWorld(t, signatures.Watched{Signature: fabSig, Version: v})
	wd.w.o.Cache = func(string) platform.Source { return src }
	bare := func(ns, name string) firetest.Object { return firetest.Object{Kind: "Pod", Namespace: ns, Name: name} }
	wd.prom.add(drop{obj: bare("analytics", "executor-3"), at: t0, value: 1}, drop{obj: bare("analytics", "engine-0"), at: t0, value: 1},
		drop{obj: bare("shop", "web-1"), at: t0, value: 1}, drop{obj: bare("analytics", "ghost-9"), at: t0, value: 1})
	wd.lookAt(t0)
	got := map[string]Firing{}
	for _, f := range wd.store.Firings() {
		got[f.Object.Name] = f
	}
	if len(got) != 3 || got["web-1"].ID != "" {
		t.Fatalf("firings: %v", got)
	}
	if o := got["executor-3"].Object; o.Node != "w-07" || o.Cluster != "c1" {
		t.Fatalf("executor-3 is not completed from the cache: %+v", o)
	}
	if o := got["engine-0"].Object; o.Node != "w-07" || o.WorkloadKind != "StatefulSet" || o.WorkloadName != "engine" {
		t.Fatalf("engine-0 (by its workload's labels) is not completed from the cache: %+v", o)
	}
	if o := got["ghost-9"].Object; o.Node != "" {
		t.Fatalf("a pod the cache does not have: %+v", o)
	}
}
