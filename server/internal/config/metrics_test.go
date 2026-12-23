package config

import "testing"

// --- Observability (Phase 14, MX-04) ---

// The chart's metrics.enabled and metrics.source reach the console as
// METRICS_ENABLED and METRICS_SOURCE_*: on, with no source, unless set;
// a source is named whole or not at all.
func TestMetricsSettings(t *testing.T) {
	for _, k := range []string{"METRICS_ENABLED", "METRICS_SOURCE_NAMESPACE", "METRICS_SOURCE_SERVICE", "METRICS_SOURCE_PORT"} {
		t.Setenv(k, "")
	}
	t.Setenv("METRICS_ENABLED", "")
	c, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.MetricsEnabled || c.MetricsSourceService != "" || c.MetricsSourcePort != 0 {
		t.Fatalf("defaults: %v %q %d", c.MetricsEnabled, c.MetricsSourceService, c.MetricsSourcePort)
	}
	t.Setenv("METRICS_ENABLED", "false")
	t.Setenv("METRICS_SOURCE_NAMESPACE", "monitoring")
	t.Setenv("METRICS_SOURCE_SERVICE", "prometheus-server")
	t.Setenv("METRICS_SOURCE_PORT", "80")
	if c, err = Parse(nil); err != nil || c.MetricsEnabled || c.MetricsSourceNamespace != "monitoring" || c.MetricsSourceService != "prometheus-server" || c.MetricsSourcePort != 80 {
		t.Fatalf("set: %+v %v", c, err)
	}
	for _, args := range [][]string{
		{"-metrics-source-service", ""},
		{"-metrics-source-port", "0"},
		{"-metrics-source-namespace", ""},
		{"-metrics-source-port", "70000"},
	} {
		if _, err := Parse(args); err == nil {
			t.Errorf("%v: a source named in part passed", args)
		}
	}
	t.Setenv("METRICS_SOURCE_NAMESPACE", "")
	t.Setenv("METRICS_SOURCE_SERVICE", "")
	t.Setenv("METRICS_SOURCE_PORT", "")
	if _, err := Parse(nil); err != nil {
		t.Errorf("none: %v", err)
	}
}
