package main

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/stats"
)

// secretsOnly is a cluster's cache that holds Secrets.
type secretsOnly []runtime.Object

func (s secretsOnly) Objects(kind, _ string) []runtime.Object {
	if kind != "secrets" {
		return nil
	}
	return s
}

// A Helm revision deployed in the window is a change on each workload its
// manifest names, from when the record says it was deployed; one before
// the window, a Secret of another type and what is not a workload are
// not (decision 21, as on the design's day of a leak: the upgrade changes
// no generation that kube-state-metrics keeps).
func TestAHelmRevisionIsAChangeOnTheWorkloadsItNames(t *testing.T) {
	to := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	from := to.Add(-24 * time.Hour)
	at := to.Add(-(8*time.Hour + 50*time.Minute))
	old := to.Add(-6 * 24 * time.Hour)
	rec := func(rev int, deployed time.Time, res ...kube.ReleaseResource) runtime.Object {
		return &kube.SecretSummary{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics", CreationTimestamp: metav1.NewTime(deployed.Add(-time.Minute))},
			Type: kube.HelmSecretType, Release: &kube.HelmRelease{Name: "engine", Namespace: "analytics", Revision: rev, Status: "deployed", Deployed: &deployed, Resources: res}}
	}
	src := secretsOnly{
		rec(40, old, kube.ReleaseResource{Kind: "StatefulSet", Name: "engine-executor"}),
		rec(41, at, kube.ReleaseResource{Kind: "StatefulSet", Name: "engine-executor"}, kube.ReleaseResource{Kind: "ConfigMap", Name: "engine-config"},
			kube.ReleaseResource{Kind: "Deployment", Name: "engine-api", Namespace: "analytics-api"}),
		&kube.SecretSummary{ObjectMeta: metav1.ObjectMeta{Namespace: "analytics"}, Type: corev1.SecretTypeOpaque},
	}
	got := helmChanges(src, from, to, 30*time.Second)
	if len(got) != 2 {
		t.Fatalf("changes: %+v", got)
	}
	want := stats.Span{From: at, To: at.Add(planned.Settle), Reason: stats.SpanChange, Ref: "Helm release engine revision 41"}
	for i, o := range []struct{ kind, ns, name string }{{"StatefulSet", "analytics", "engine-executor"}, {"Deployment", "analytics-api", "engine-api"}} {
		c := got[i]
		if c.Object.Kind != o.kind || c.Object.Namespace != o.ns || c.Object.Name != o.name || c.Span != want {
			t.Fatalf("change %d: %+v, want %s %s/%s %+v", i, c, o.kind, o.ns, o.name, want)
		}
	}
	// Deployed at the window's end: still under way, with no end.
	if got := helmChanges(secretsOnly{rec(42, to, kube.ReleaseResource{Kind: "StatefulSet", Name: "engine-executor"})}, from, to, 30*time.Second); len(got) != 1 || !got[0].Span.To.IsZero() {
		t.Fatalf("a revision under way: %+v", got)
	}
	if helmChanges(nil, from, to, 30*time.Second) != nil {
		t.Fatal("no cache, yet changes")
	}
}
