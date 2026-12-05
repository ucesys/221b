package sherlocktools

import (
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// --- query_metrics' chart, which the answer draws (Phase 14; MX-09, MX-15) ---

// A query's chart is titled in the tool's own words, the metric and the
// object it names; its unit is read from the metric's name as the
// drawers' application charts read it; the query as it ran is kept beside
// the one asked. Names and values are made up.
func TestTheChartOfAQuery(t *testing.T) {
	end := time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC)
	w := window{Start: end.Add(-6 * time.Hour), End: end}
	for _, tc := range []struct {
		query, title, about, unit string
		object                    *sherlock.Ref
	}{
		{`sum by (pod) (rate(container_cpu_usage_seconds_total{namespace="shop"}[5m]))`, "container_cpu_usage_seconds_total", "namespace shop", metrics.UnitVCPU, nil},
		{`container_memory_working_set_bytes{namespace="shop", pod="api-0", container!=""}`, "container_memory_working_set_bytes", "pod shop/api-0", metrics.UnitBytes, &sherlock.Ref{Kind: "Pod", Namespace: "shop", Name: "api-0"}},
		{`rate(node_network_receive_bytes_total{node="worker-3"}[5m])`, "node_network_receive_bytes_total", "node worker-3", metrics.UnitBytesPerSec, &sherlock.Ref{Kind: "Node", Name: "worker-3"}},
		{`kubelet_volume_stats_used_bytes{namespace="shop", persistentvolumeclaim="data"}`, "kubelet_volume_stats_used_bytes", "claim shop/data", metrics.UnitBytes, &sherlock.Ref{Kind: "PersistentVolumeClaim", Namespace: "shop", Name: "data"}},
		{`kube_deployment_status_replicas_available{namespace="shop", deployment="api"}`, "kube_deployment_status_replicas_available", "deployment shop/api", "", &sherlock.Ref{Kind: "Deployment", Namespace: "shop", Name: "api"}},
		{`histogram_quantile(0.99, sum by (le) (rate(http_request_duration_seconds_bucket{namespace="shop"}[5m])))`, "http_request_duration_seconds_bucket", "namespace shop", metrics.UnitSeconds, nil},
		{`sum(rate(fabric_connections_dropped_total[5m]))`, "fabric_connections_dropped_total", "", metrics.UnitPerSec, nil},
		{`sum(increase(kube_pod_container_status_restarts_total{namespace="shop"}[1h]))`, "kube_pod_container_status_restarts_total", "namespace shop", "", nil},
		{`container_memory_working_set_bytes{namespace="shop"} / container_spec_memory_limit_bytes{namespace="shop"}`, "container_memory_working_set_bytes and container_spec_memory_limit_bytes", "namespace shop", "", nil},
		{`node_memory_MemAvailable_bytes / 1024`, "node_memory_MemAvailable_bytes", "", metrics.UnitBytes, nil},
		{`count(up == 0)`, "up", "", "", nil},
		{`node_load1`, "node_load1", "", "", nil},
		{`sum(rate({__name__=~"app_.+_total"}[5m]))`, "The query", "", "", nil},
		// Two pods named: no one object, no link.
		{`rate(app_requests_total{namespace="shop", pod="a"}[5m]) + rate(app_requests_total{namespace="shop", pod="b"}[5m])`, "app_requests_total", "namespace shop", metrics.UnitPerSec, nil},
		{`a_bytes + b_seconds + c_total`, "a_bytes and 2 more", "", "", nil},
	} {
		ch := chartOf(tc.query, tc.query+" narrowed", w, 90*time.Second)
		if ch == nil {
			t.Errorf("%s: no chart", tc.query)
			continue
		}
		if ch.Title != tc.title || ch.About != tc.about || ch.Unit != tc.unit || ch.Query != tc.query || ch.Run != tc.query+" narrowed" || !ch.Start.Equal(w.Start) || !ch.End.Equal(end) || ch.StepSeconds != 90 {
			t.Errorf("%s:\n got %+v\nwant title %q about %q unit %q", tc.query, ch, tc.title, tc.about, tc.unit)
		}
		if (ch.Object == nil) != (tc.object == nil) || ch.Object != nil && *ch.Object != *tc.object {
			t.Errorf("%s: the object %+v, want %+v", tc.query, ch.Object, tc.object)
		}
	}
	// No chart for a query that was not sent, that does not parse, or that
	// carries what looks like a credential: a chart's query is shown to
	// everyone who reads the answer.
	for _, q := range []string{`up`, `rate(x[5m]`, `up{token="ghp_` + "Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7Zq7" + `"}`} {
		ran := q + " narrowed"
		if q == `up` {
			ran = ""
		}
		if ch := chartOf(q, ran, w, time.Minute); ch != nil {
			t.Errorf("%s: a chart %+v", q, ch)
		}
	}
	// A long title is cut.
	long := `a_very_long_metric_name_that_goes_on_and_on_and_on_total{namespace="a-namespace-with-a-long-name-a-namespace-with-a-long-name", pod="a-pod-with-a-long-name-that-goes-on-abcdef-12345"}`
	if ch := chartOf(long, long, w, time.Minute); ch == nil || len(ch.Title) > maxChartTitle || len(ch.About) > maxChartTitle || !strings.HasSuffix(ch.About, "…") {
		t.Errorf("the long title: %+v", ch)
	}
}
