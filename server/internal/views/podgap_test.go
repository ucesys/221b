package views_test

import (
	"reflect"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/views"
)

// A namespace's row counts the pods that have a container without a probe
// and those with an image of no fixed version, with the workloads that run
// them (PT-13).
func TestANamespaceCountsPodsWithoutProbesAndFixedTags(t *testing.T) {
	src := source()
	src.Put(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "gaps"}})
	probe := &corev1.Probe{}
	put := func(name, image string, ready, alive *corev1.Probe, owners ...metav1.OwnerReference) {
		p := pod("gaps", name, "worker-1")
		p.OwnerReferences = owners
		p.Spec.Containers[0].Image, p.Spec.Containers[0].ReadinessProbe, p.Spec.Containers[0].LivenessProbe = image, ready, alive
		src.Put(p)
	}
	set := metav1.OwnerReference{Kind: "StatefulSet", Name: "db", Controller: ptr(true)}
	put("db-0", "registry.example:5000/db", nil, nil, set)
	put("db-1", "registry.example:5000/db", nil, nil, set)
	put("one-probe", "registry.example/a:latest", nil, probe)
	put("digest", "registry.example/a@sha256:abc", probe, nil)
	put("run", "registry.example/a:1.2", nil, nil, metav1.OwnerReference{Kind: "Job", Name: "nightly", Controller: ptr(true)})
	put("static", "registry.example/a:1.2", nil, nil, metav1.OwnerReference{Kind: "Node", Name: "worker-1", Controller: ptr(true)})
	row, ok := views.BuildPolicy(src, "ns:gaps", now)
	if !ok {
		t.Fatal("no row")
	}
	r := row.(views.PolicyNSRow)
	if want := (&views.PodGap{Pods: 3, Workloads: []string{"StatefulSet/db", "Pod/static"}}); !reflect.DeepEqual(r.NoProbes, want) {
		t.Errorf("without probes: %+v", r.NoProbes)
	}
	if want := (&views.PodGap{Pods: 3, Workloads: []string{"StatefulSet/db", "Pod/one-probe"}}); !reflect.DeepEqual(r.LooseTags, want) {
		t.Errorf("without a fixed tag: %+v", r.LooseTags)
	}
	brief, _ := views.BuildPolicyBrief(src, "ns:gaps", now)
	if b := brief.(views.PolicyNSBrief); b.NoProbes != nil || b.LooseTags != nil {
		t.Errorf("the page's row carries them: %+v", b.PolicyNSRow)
	}
}

// A Deployment is named by the ReplicaSet between it and its pods, and a
// CronJob by its Job: who may not list those is told how many pods, and not
// whose they are.
func TestAGapNamesNoOwnerThatAPodWouldNot(t *testing.T) {
	gap := func() *views.PodGap {
		return &views.PodGap{Pods: 4, Workloads: []string{"Deployment/web", "StatefulSet/db", "CronJob/nightly", "Pod/one"}}
	}
	for _, c := range []struct {
		may  []string
		want []string
	}{
		{[]string{"replicasets", "jobs"}, []string{"Deployment/web", "StatefulSet/db", "CronJob/nightly", "Pod/one"}},
		{[]string{"jobs"}, []string{"StatefulSet/db", "CronJob/nightly", "Pod/one"}},
		{[]string{"replicasets"}, []string{"Deployment/web", "StatefulSet/db", "Pod/one"}},
		{nil, []string{"StatefulSet/db", "Pod/one"}},
	} {
		r := views.PolicyNSRow{NoProbes: gap(), LooseTags: gap()}
		r.Cut(func(resource string) bool {
			return resource != "replicasets" && resource != "jobs" || slices.Contains(c.may, resource)
		})
		for _, g := range []*views.PodGap{r.NoProbes, r.LooseTags} {
			if g.Pods != 4 || !reflect.DeepEqual(g.Workloads, c.want) {
				t.Errorf("with %v: %+v", c.may, g)
			}
		}
	}
}
