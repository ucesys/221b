package firetest

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// TestPastChangesAreRunsOfTheArms: the exported wrapper of the arms gives
// each change as one run, from its first moment to its last, in time order
// (Phase 14 M3, MX-16: the Timeline's generation and replica changes).
func TestPastChangesAreRunsOfTheArms(t *testing.T) {
	const script = `# A Deployment rolling out at the zero, a pod deleted at the zero and again at +10m, a node cordoned from +2m.
history 1h
load 30s
  kube_deployment_metadata_generation{namespace="shop", deployment="api", pod="kube-state-metrics-0"} 4x119 5x40
  kube_deployment_status_observed_generation{namespace="shop", deployment="api", pod="kube-state-metrics-0"} 4x123 5x35
  kube_pod_deletion_timestamp{namespace="shop", pod="api-7c9d-x2", uid="u1"} _x120 1x1 _x18 1x1
  kube_node_spec_unschedulable{node="w-71", namespace="monitoring", pod="kube-state-metrics-0"} 0x123 1x35
`
	s := newStore(t, nil, script)
	got, err := PastChanges(context.Background(), s.q, zero.Add(-30*time.Minute), zero.Add(30*time.Minute), 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, c := range got {
		lines = append(lines, fmt.Sprintf("%s %s/%s %s..%s", c.Kind, c.Namespace, c.Name, c.From.Sub(zero), c.To.Sub(zero)))
	}
	// A series that ends is still read for the store's lookback, 5
	// minutes, as on a real Prometheus.
	want := []string{
		"Deployment shop/api 0s..1m30s",
		"Pod shop/api-7c9d-x2 0s..5m0s",
		"Node /w-71 2m0s..24m0s",
		"Pod shop/api-7c9d-x2 10m0s..15m0s",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("got %v\nwant %v", lines, want)
	}
	// A coarser step still finds each, within a step.
	got, err = PastChanges(context.Background(), s.q, zero.Add(-30*time.Minute), zero.Add(30*time.Minute), 0)
	if err != nil || len(got) != 4 {
		t.Fatalf("%+v %v", got, err)
	}
}
