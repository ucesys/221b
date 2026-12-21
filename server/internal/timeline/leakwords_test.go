package timeline

import (
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// A leak's line says what it is and on how many pods (MX-63), not "starts
// to move".
func TestALeaksLineSaysItIsALeakMX63(t *testing.T) {
	o := firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine"}
	f := stats.Finding{Kind: stats.FindingLeak, Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes",
		Peers: &stats.Peers{Of: 3, Showing: 1}}
	got := onsetText(f, o)
	if !strings.Contains(got, "climbing like a leak") || !strings.Contains(got, "on 1 of 3 replicas") {
		t.Fatalf("a leak's line: %q", got)
	}
}
