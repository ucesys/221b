package kube_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// monitorCluster is a cluster of a simulator, its monitors watched or
// not, and how many requests asked for the operator's resources.
func monitorCluster(t *testing.T, prometheus, monitors bool, wrap func(http.Handler) http.Handler) (*kube.Cluster, *atomic.Int64) {
	t.Helper()
	o := sim.Options{Nodes: 3, Pods: 6}
	if prometheus {
		p, err := promsim.New(promsim.Options{})
		if err != nil {
			t.Fatal(err)
		}
		o.Prometheus = p
	}
	var h http.Handler = sim.New(o)
	if wrap != nil {
		h = wrap(h)
	}
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/apis/monitoring.coreos.com/") {
			asked.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	cl, err := kube.New(&rest.Config{Host: srv.URL}, kube.Options{Name: "sim", Mode: kube.ModeURL, HealthInterval: time.Hour, Monitors: monitors,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cl.RunWatches(ctx)
	return cl, &asked
}

func waitState(t *testing.T, cl *kube.Cluster, want string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		got, text := cl.MonitorsState()
		if got == want {
			return text
		}
		if time.Now().After(deadline) {
			t.Fatalf("the monitors are %s (%s), want %s", got, text, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The Prometheus Operator's monitors are listed and watched beside the
// kinds, read only, kept as summaries, and listed by no tab: with the
// simulator's kube-prometheus-stack, kube-state-metrics' and the kubelet's
// monitors honour labels on purpose, and the application's honours them
// too; node exporter's and the API server's do not (the trap "The scoping
// trusts the namespace label").
func TestMonitorsAreListed(t *testing.T) {
	cl, asked := monitorCluster(t, true, true, nil)
	waitState(t, cl, kube.MonitorsListed)
	if n := len(cl.Objects("servicemonitors", "")); n != 5 {
		t.Fatalf("%d ServiceMonitors cached", n)
	}
	if _, ok := cl.Objects("servicemonitors", "monitoring")[0].(*platform.MonitorSummary); !ok {
		t.Fatalf("cached as %T", cl.Objects("servicemonitors", "monitoring")[0])
	}
	var names []string
	for _, m := range platform.HonouringMonitors(cl, []string{"kube-system", "monitoring"}) {
		names = append(names, m.Namespace+"/"+m.Name+map[bool]string{true: " (expected)", false: ""}[m.Expected])
	}
	if got := strings.Join(names, ", "); got != "monitoring/kube-prometheus-stack-kube-state-metrics (expected), monitoring/kube-prometheus-stack-kubelet (expected), analytics/exporter" {
		t.Fatalf("honouring: %s", got)
	}
	for _, k := range cl.Kinds() {
		if k.Name == "servicemonitors" || k.Name == "podmonitors" {
			t.Errorf("%s is among the kinds the tabs list", k.Name)
		}
	}
	waitFor(t, "every kind listed", cl.Complete)
	if asked.Load() == 0 {
		t.Error("the operator's resources were not asked for")
	}
	for _, w := range cl.Info().Warnings {
		if strings.Contains(w, "monitor") {
			t.Errorf("a warning: %s", w)
		}
	}
}

// A cluster with no operator serves no such API: that is said on the
// page, not as the cluster's warning, and the cluster is complete. With
// metrics off in the chart they are never asked for. Refused, the page
// says what the console's account needs.
func TestMonitorsWhereThereAreNone(t *testing.T) {
	cl, _ := monitorCluster(t, false, true, nil)
	text := waitState(t, cl, kube.MonitorsAbsent)
	if !strings.Contains(text, "no Prometheus Operator") {
		t.Errorf("absent: %q", text)
	}
	waitFor(t, "every kind listed", cl.Complete)
	for _, w := range cl.Info().Warnings {
		if strings.Contains(strings.ToLower(w), "monitor") {
			t.Errorf("a warning: %s", w)
		}
	}
	if got := platform.HonouringMonitors(cl, nil); len(got) != 0 {
		t.Errorf("listed %v", got)
	}

	off, asked := monitorCluster(t, true, false, nil)
	waitFor(t, "every kind listed", off.Complete)
	if state, text := off.MonitorsState(); state != kube.MonitorsOff || !strings.Contains(text, "metrics.enabled") || asked.Load() != 0 {
		t.Errorf("off: %s %q after %d requests", state, text, asked.Load())
	}

	refuse := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/apis/monitoring.coreos.com/") {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"servicemonitors.monitoring.coreos.com is forbidden"}`)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	refused, _ := monitorCluster(t, true, true, refuse)
	if text := waitState(t, refused, kube.MonitorsRefused); !strings.Contains(text, "list and watch") {
		t.Errorf("refused: %q", text)
	}
	waitFor(t, "every kind listed", refused.Complete)
}
