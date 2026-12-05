package metrics_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/sim"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

type passScoper struct{}

func (passScoper) Scope(_ context.Context, q string) (string, error) { return q, nil }

// simStore is a simulated cluster with a kube-prometheus-stack whose
// store keeps retention and scrapes every interval, its cache listed.
func simStore(t *testing.T, retention, interval time.Duration) (*kube.Cluster, string) {
	t.Helper()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	p, err := promsim.New(promsim.Options{Now: clock, Retention: retention, ScrapeInterval: interval})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(sim.New(sim.Options{Nodes: 3, Pods: 6, Now: clock, Prometheus: p}))
	t.Cleanup(srv.Close)
	cl, err := kube.New(&rest.Config{Host: srv.URL}, kube.Options{Name: "sim", Mode: kube.ModeURL, HealthInterval: time.Hour, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cl.RunWatches(ctx)
	for deadline := time.Now().Add(15 * time.Second); !cl.Complete(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the cache was not listed")
		}
	}
	return cl, srv.URL
}

// role says which names of the service proxy the console's account may
// get, as a Role's resourceNames: none for no Role.
func role(t *testing.T, base string, names ...string) {
	t.Helper()
	body := `{"names":[]}`
	if len(names) > 0 {
		body = `{"names":["` + strings.Join(names, `","`) + `"]}`
	}
	resp, err := http.Post(base+"/sim/prometheus/proxy", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("setting the Role: %s", resp.Status)
	}
}

// steps says a test's steps as "key:tone" in order.
func steps(r metrics.TestResult) string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.Key+":"+s.Tone)
	}
	return strings.Join(out, " ")
}

// MX-03, on the simulator: the objects of the stack the simulator puts in
// a cluster (kube-prometheus-stack, with the Prometheus Operator) yield
// the proposed source, the operator's Service first; its test's steps pass
// in order where the Role names it, and fail in order where it does not,
// where the Service or its port is not there, and where what answers is
// not Prometheus; retention and interval are the simulated store's.
func TestASourceFoundAndTestedOnTheSimulatorMX03(t *testing.T) {
	for _, tc := range []struct {
		retention, interval time.Duration
	}{{15 * 24 * time.Hour, 30 * time.Second}, {3 * 24 * time.Hour, time.Minute}} {
		t.Run(fmt.Sprint(tc.retention, " ", tc.interval), func(t *testing.T) {
			cl, base := simStore(t, tc.retention, tc.interval)
			found := platform.DetectMetrics(cl)
			var got []string
			for _, f := range found {
				got = append(got, fmt.Sprintf("%s %s/%s:%d", f.Stack, f.Namespace, f.Service, f.Port))
			}
			if strings.Join(got, ", ") != "operator monitoring/prometheus-operated:9090, kube-prometheus-stack monitoring/kube-prometheus-stack-prometheus:9090" || found[0].Instances != 1 {
				t.Fatalf("found %v (%+v)", got, found)
			}

			svc := metrics.New(metrics.Options{Enabled: true})
			cfg := &rest.Config{Host: base}
			env := metrics.TestEnv{Objects: cl, Scoper: passScoper{}}
			ctx := context.Background()
			test := func(src metrics.Source) metrics.TestResult { return svc.TestSource(ctx, src, cfg, env) }
			const all = "service:ok access:ok prometheus:ok retention:ok interval:ok"

			// The Role names each candidate as the console asks for it.
			role(t, base, "prometheus-operated:9090", "kube-prometheus-stack-prometheus:9090")
			for _, f := range found {
				r := test(metrics.FromStore("local", f))
				if steps(r) != all || !r.OK || r.Version != promsim.Version {
					t.Fatalf("%s: %s %+v", f.Service, steps(r), r)
				}
				if r.RetentionSeconds != int64(tc.retention/time.Second) || r.ScrapeIntervalSeconds != int(tc.interval/time.Second) {
					t.Errorf("%s: keeps %d s, scrapes every %d s; the store keeps %s and scrapes every %s", f.Service, r.RetentionSeconds, r.ScrapeIntervalSeconds, tc.retention, tc.interval)
				}
			}

			kps := metrics.FromStore("local", found[1])
			for _, c := range []struct {
				name  string
				role  []string
				src   func(metrics.Source) metrics.Source
				steps string
				says  string
			}{
				{"no Role", nil, nil, "service:ok access:err prometheus:muted retention:muted interval:muted", "Apply the Role below"},
				{"a Role for the other Service", []string{"prometheus-operated:9090"}, nil, "service:ok access:err prometheus:muted retention:muted interval:muted", "kube-prometheus-stack-prometheus:9090"},
				{"no such Service", []string{"prometheus:9090"}, func(s metrics.Source) metrics.Source { s.Service = "prometheus"; return s },
					"service:err access:muted prometheus:muted retention:muted interval:muted", "There is no Service prometheus"},
				{"no such port", []string{"kube-prometheus-stack-prometheus:9091"}, func(s metrics.Source) metrics.Source { s.Port = 9091; return s },
					"service:err access:muted prometheus:muted retention:muted interval:muted", "has no port 9091"},
				{"the config reloader's port", []string{"kube-prometheus-stack-prometheus:8080"}, func(s metrics.Source) metrics.Source { s.Port = 8080; return s },
					"service:ok access:ok prometheus:err retention:muted interval:muted", "does not answer as Prometheus"},
			} {
				role(t, base, c.role...)
				src := kps
				if c.src != nil {
					src = c.src(kps)
				}
				r := test(src)
				if steps(r) != c.steps || r.OK || !strings.Contains(r.Error, c.says) || r.RetentionSeconds != 0 || r.ScrapeIntervalSeconds != 0 {
					t.Errorf("%s: %s, %q", c.name, steps(r), r.Error)
				}
			}
		})
	}
}
