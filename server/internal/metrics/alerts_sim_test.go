package metrics_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
)

// TestTheStoresAlertsThroughTheServiceProxy: on the simulator, the
// store's alerts answer a GET under the Service through the API server's
// service proxy where the Role names the Service, as a query does, and
// are refused where it does not (MX-27; parts.md, What was not verified 2).
func TestTheStoresAlertsThroughTheServiceProxy(t *testing.T) {
	cl, base := simStore(t, 0, 0)
	resp, err := http.Post(base+"/sim/prometheus/scenarios/fabric-drop?at=-14m", "", nil)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("starting fabric-drop: %v %v", resp, err)
	}
	resp.Body.Close()
	found := platform.DetectMetrics(cl)
	src := metrics.FromStore("local", found[1])
	svc := metrics.New(metrics.Options{Enabled: true})
	ctx := context.Background()
	client := func() *metrics.Client {
		c, err := svc.ClientFor(ctx, src, &rest.Config{Host: base})
		if err != nil {
			t.Fatal(err)
		}
		return c.Fresh()
	}
	role(t, base, metrics.ProxyResourceName(src.Service, src.Port))
	got, err := client().Alerts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Labels["alertname"] != "ExecutorRestarted" || got[0].State != metrics.AlertFiring || got[0].Labels["pod"] != "executor-3" || got[0].Annotations["summary"] != "An executor restarted." {
		t.Fatalf("%+v", got)
	}
	role(t, base)
	if _, err := client().Alerts(ctx); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("without the Role: %v", err)
	}
}
