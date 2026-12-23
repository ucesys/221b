package metrics

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/fake"
)

func service(ns, name string, labels map[string]string, ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: labels}, Spec: corev1.ServiceSpec{Ports: ports}}
}

func slice(ns, svc string, ready ...bool) *discoveryv1.EndpointSlice {
	s := &discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: svc + "-abcde", Labels: map[string]string{discoveryv1.LabelServiceName: svc}}}
	for i, r := range ready {
		r := r
		s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{Addresses: []string{"198.51.100." + strconv.Itoa(i+1)}, Conditions: discoveryv1.EndpointConditions{Ready: &r}})
	}
	return s
}

// cacheWith is a cluster's cache holding the store's Service.
func cacheWith(objs ...any) *fake.Source {
	src := fake.New("node-a")
	for _, o := range objs {
		switch v := o.(type) {
		case *corev1.Service:
			src.Put(v)
		case *discoveryv1.EndpointSlice:
			src.Put(v)
		}
	}
	return src
}

func allow(context.Context, string, string) (bool, string, error) { return true, "", nil }

func keys(steps []Step) string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Key+":"+s.Tone)
	}
	return strings.Join(out, " ")
}

var operated = service("monitoring", "prometheus-operated", map[string]string{"operated-prometheus": "true"}, corev1.ServicePort{Name: "http-web", Port: 9090})

// Every step passes in order, and the retention and interval the store
// says are recorded (MX-03).
func TestSourceTestPassesInOrder(t *testing.T) {
	p := newProm(t)
	src := Source{Cluster: "lab", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090}
	var asked []string
	review := func(_ context.Context, ns, name string) (bool, string, error) {
		asked = append(asked, ns+"/"+name)
		return true, "", nil
	}
	r := Test(ctxT(t), src, TestEnv{Objects: cacheWith(operated, slice("monitoring", "prometheus-operated", true)), Review: review, Client: p.client(t, Limits{}), Scoper: &fakeScoper{}})
	if keys(r.Steps) != "service:ok access:ok prometheus:ok retention:ok interval:ok" || !r.OK {
		t.Fatalf("steps %s: %+v", keys(r.Steps), r)
	}
	if r.RetentionSeconds != 15*24*3600 || r.ScrapeIntervalSeconds != 30 || r.Version != "3.12.0" {
		t.Errorf("found %d s, every %d s, version %q", r.RetentionSeconds, r.ScrapeIntervalSeconds, r.Version)
	}
	if len(asked) != 1 || asked[0] != "monitoring/prometheus-operated:9090" {
		t.Errorf("the access review asked %v", asked)
	}
	if r.Summary != "Ready, version 3.12.0, keeps 15 days, scrapes every 30 s." {
		t.Errorf("summary %q", r.Summary)
	}
	if !strings.Contains(r.Steps[4].Text, "every 30 s (3 of 5)") || !strings.Contains(r.Steps[3].Text, "15 days (15d)") {
		t.Errorf("texts: %q, %q", r.Steps[3].Text, r.Steps[4].Text)
	}
	lt := r.LastTest(time.Unix(0, 0), "ops@corp.example")
	if !lt.OK || lt.RetentionSeconds != r.RetentionSeconds || lt.ScrapeIntervalSeconds != 30 || lt.FailedStep != "" {
		t.Errorf("kept %+v", lt)
	}
}

// Each step fails in its turn, says what failed and what to do, and the
// steps after it are not reached (MX-03).
func TestSourceTestFailsInOrder(t *testing.T) {
	p := newProm(t)
	src := Source{Cluster: "lab", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090}
	ctx := ctxT(t)
	cases := []struct {
		name  string
		env   TestEnv
		steps string
		says  string
	}{
		{"not running", TestEnv{Review: allow}, "service:err access:muted prometheus:muted retention:muted interval:muted", "not running"},
		{"no Service", TestEnv{Objects: cacheWith(), Review: allow}, "service:err access:muted prometheus:muted retention:muted interval:muted", "There is no Service prometheus-operated in the namespace monitoring"},
		{"another port", TestEnv{Objects: cacheWith(service("monitoring", "prometheus-operated", nil, corev1.ServicePort{Name: "web", Port: 8080}, corev1.ServicePort{Port: 10901})), Review: allow},
			"service:err access:muted prometheus:muted retention:muted interval:muted", "has no port 9090: it has 8080 (web), 10901"},
		{"forbidden", TestEnv{Objects: cacheWith(operated), Review: func(context.Context, string, string) (bool, string, error) { return false, "", nil }},
			"service:ok access:err prometheus:muted retention:muted interval:muted", "Forbidden: its account may not get services/proxy for prometheus-operated:9090 in the namespace monitoring. Apply the Role below"},
		{"review fails", TestEnv{Objects: cacheWith(operated), Review: func(context.Context, string, string) (bool, string, error) {
			return false, "", errors.New("connection refused")
		}},
			"service:ok access:err prometheus:muted retention:muted interval:muted", "failed: Connection refused."},
		{"no client", TestEnv{Objects: cacheWith(operated), Review: allow, ClientErr: errors.New("the connection to this cluster is not running")},
			"service:ok access:ok prometheus:err retention:muted interval:muted", "not running"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.env.Scoper = &fakeScoper{}
			if c.env.ClientErr == nil {
				c.env.Client = p.client(t, Limits{})
			}
			r := Test(ctx, src, c.env)
			if keys(r.Steps) != c.steps || r.OK || !strings.Contains(r.Error, c.says) || r.Summary != r.Error {
				t.Errorf("%s: %+v", keys(r.Steps), r)
			}
			want := ""
			for _, f := range strings.Fields(c.steps) {
				if k, tone, _ := strings.Cut(f, ":"); tone == "err" {
					want = k
					break
				}
			}
			if r.FailedStep != want {
				t.Errorf("failed step %q, want %q", r.FailedStep, want)
			}
		})
	}
	// A pod that is not ready is a warning: the next steps say the rest.
	r := Test(ctx, src, TestEnv{Objects: cacheWith(operated, slice("monitoring", "prometheus-operated", false)), Review: allow, Client: p.client(t, Limits{}), Scoper: &fakeScoper{}})
	if keys(r.Steps) != "service:warn access:ok prometheus:ok retention:ok interval:ok" || !r.OK {
		t.Errorf("not ready: %s", keys(r.Steps))
	}
	// The API server refusing the request itself: the Role is not in effect.
	p.handle("/api/v1/status/buildinfo", func(w http.ResponseWriter, r *http.Request) {
		writeProm(w, http.StatusForbidden, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`)
	})
	r = Test(ctx, src, TestEnv{Objects: cacheWith(operated), Review: allow, Client: p.client(t, Limits{}), Scoper: &fakeScoper{}})
	if keys(r.Steps) != "service:ok access:ok prometheus:err retention:muted interval:muted" || !strings.Contains(r.Error, "403") {
		t.Errorf("forbidden by the API server: %s %q", keys(r.Steps), r.Error)
	}
	// Something that is not Prometheus.
	p.handle("/api/v1/status/buildinfo", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusOK, "<html>Grafana</html>") })
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusOK, "<html>Grafana</html>") })
	r = Test(ctx, src, TestEnv{Objects: cacheWith(operated), Review: allow, Client: p.client(t, Limits{}), Scoper: &fakeScoper{}})
	if keys(r.Steps) != "service:ok access:ok prometheus:err retention:muted interval:muted" || !strings.Contains(r.Error, "does not answer as Prometheus") {
		t.Errorf("not Prometheus: %s %q", keys(r.Steps), r.Error)
	}
}

// A store that does not say its build, its retention or its configuration
// (Thanos query, VictoriaMetrics) is proved by a query, its oldest sample
// is found by asking, and its interval read from its targets.
func TestSourceTestOfAStoreThatSaysLess(t *testing.T) {
	p := newProm(t)
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	p.answer("/api/v1/status/buildinfo", `404 page not found`)
	p.handle("/api/v1/status/buildinfo", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusNotFound, "404 page not found") })
	p.answer("/api/v1/status/runtimeinfo", thanosRuntimeBody)
	// It holds 30 days: count(up) answers up to 30 days back, then nothing.
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("time") == "" {
			writeProm(w, http.StatusOK, vectorOne)
			return
		}
		sec, _ := strconv.ParseFloat(r.Form.Get("time"), 64)
		if now.Sub(time.Unix(int64(sec), 0)) <= 30*24*time.Hour {
			writeProm(w, http.StatusOK, vectorOne)
			return
		}
		writeProm(w, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
	})
	p.handle("/api/v1/targets", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusNotFound, "404 page not found") })
	src := Source{Cluster: "edge", Kind: KindDirect, Address: p.srv.URL}
	s := &fakeScoper{}
	r := Test(ctxT(t), src, TestEnv{Client: p.client(t, Limits{}), Scoper: s, Now: func() time.Time { return now }})
	if keys(r.Steps) != "address:ok access:ok prometheus:ok retention:ok interval:ok" || !r.OK {
		t.Fatalf("%s %+v", keys(r.Steps), r)
	}
	if r.RetentionSeconds != 30*24*3600 || r.ScrapeIntervalSeconds != 60 || r.Version != "" {
		t.Errorf("found %d s, every %d s, version %q", r.RetentionSeconds, r.ScrapeIntervalSeconds, r.Version)
	}
	if !strings.Contains(r.Steps[3].Text, "from 30 days back") || !strings.Contains(r.Steps[4].Text, "as its configuration says") {
		t.Errorf("texts %q %q", r.Steps[3].Text, r.Steps[4].Text)
	}
	if s.calls.Load() == 0 {
		t.Error("the test's queries did not pass the scoper")
	}
	// Without a scoper the oldest sample is not asked for, and the step
	// says why rather than that it holds nothing.
	p.answer("/api/v1/status/buildinfo", buildInfoBody)
	r = Test(ctxT(t), src, TestEnv{Client: p.client(t, Limits{}), Now: func() time.Time { return now }})
	if r.Steps[3].Tone != "warn" || !strings.Contains(r.Steps[3].Text, "asking for its oldest sample failed") || r.RetentionSeconds != 0 {
		t.Errorf("no scoper: %+v", r.Steps[3])
	}
	// A Thanos query lists targets without their interval and has no
	// configuration: the intervals of the Prometheus behind it are asked.
	p.handle("/api/v1/status/config", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusNotFound, "404 page not found") })
	p.answer("/api/v1/targets", `{"status":"success","data":{"activeTargets":[{"labels":{"job":"a"},"scrapePool":"a","health":"up"}],"droppedTargets":[]}}`)
	intervals := func(names ...string) {
		p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.Form.Get("query"), "prometheus_target_interval_length_seconds") {
				var parts []string
				for _, n := range names {
					parts = append(parts, `{"metric":{"interval":"`+n+`"},"value":[1796441868.321,"1"]}`)
				}
				writeProm(w, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[`+strings.Join(parts, ",")+`]}}`)
				return
			}
			writeProm(w, http.StatusOK, vectorOne)
		})
	}
	intervals("30s")
	r = Test(ctxT(t), src, TestEnv{Client: p.client(t, Limits{CacheFor: -1}), Scoper: s, Now: func() time.Time { return now }})
	if r.ScrapeIntervalSeconds != 30 || !strings.Contains(r.Steps[4].Text, "as the Prometheus behind it say") {
		t.Errorf("one interval behind: %d %q", r.ScrapeIntervalSeconds, r.Steps[4].Text)
	}
	intervals("10s", "1m0s", "30s")
	r = Test(ctxT(t), src, TestEnv{Client: p.client(t, Limits{CacheFor: -1}), Scoper: s, Now: func() time.Time { return now }})
	if r.ScrapeIntervalSeconds != 0 || r.Steps[4].Tone != "warn" || !strings.Contains(r.Steps[4].Text, "10 s, 30 s, 1 min") {
		t.Errorf("several behind: %d %q", r.ScrapeIntervalSeconds, r.Steps[4].Text)
	}
	// Nothing it says: warnings, not failures.
	p.handle("/api/v1/status/config", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusNotFound, "404 page not found") })
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		if r.Form.Get("time") != "" {
			writeProm(w, http.StatusOK, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		writeProm(w, http.StatusOK, vectorOne)
	})
	r = Test(ctxT(t), src, TestEnv{Client: p.client(t, Limits{}), Scoper: s, Now: func() time.Time { return now }})
	if keys(r.Steps) != "address:ok access:ok prometheus:ok retention:warn interval:warn" || !r.OK || r.RetentionSeconds != 0 || r.ScrapeIntervalSeconds != 0 {
		t.Errorf("says nothing: %s %+v", keys(r.Steps), r)
	}
}

// A direct source's address and credential are its first steps.
func TestSourceTestOfADirectAddress(t *testing.T) {
	p := newProm(t)
	ctx := ctxT(t)
	src := Source{Cluster: "edge", Kind: KindDirect, Address: p.srv.URL, Credential: "c-1"}
	r := Test(ctx, src, TestEnv{ClientErr: errors.New("the credential mimir read cannot be used for https://other.example.com")})
	if keys(r.Steps) != "address:err access:muted prometheus:muted retention:muted interval:muted" {
		t.Errorf("a credential that does not fit: %s", keys(r.Steps))
	}
	p.handle("/api/v1/status/buildinfo", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusUnauthorized, "unauthorized") })
	r = Test(ctx, src, TestEnv{Client: p.client(t, Limits{}), Scoper: &fakeScoper{}})
	if keys(r.Steps) != "address:ok access:err prometheus:muted retention:muted interval:muted" || !strings.Contains(r.Error, "refused the console (401)") {
		t.Errorf("refused: %s %q", keys(r.Steps), r.Error)
	}
	if !strings.Contains(r.Steps[0].Text, "with its credential") {
		t.Errorf("address step %q", r.Steps[0].Text)
	}
	r = Test(ctx, Source{Cluster: "edge", Kind: KindNone}, TestEnv{})
	if len(r.Steps) != 0 || r.OK || !strings.Contains(r.Summary, "nothing to test") {
		t.Errorf("none: %+v", r)
	}
}

// A test asks the store itself, never the cluster's cache of recent
// answers: a credential revoked a moment ago fails the test at once, where
// the cache's 15 s answered for it and the test passed.
func TestATestReadsPastTheCache(t *testing.T) {
	p := newProm(t)
	p.answer("/api/v1/status/buildinfo", buildInfoBody)
	svc := New(Options{Enabled: true})
	ctx := ctxT(t)
	src := Source{Cluster: "edge", Kind: KindDirect, Address: p.srv.URL}
	access := func(r TestResult) string {
		for _, s := range r.Steps {
			if s.Key == StepAccess {
				return s.Tone
			}
		}
		return ""
	}
	if r := svc.TestSource(ctx, src, nil, TestEnv{}); access(r) != "ok" {
		t.Fatalf("first: %+v", r)
	}
	p.handle("/api/v1/status/buildinfo", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusUnauthorized, "unauthorized") })
	if r := svc.TestSource(ctx, src, nil, TestEnv{}); access(r) != "err" {
		t.Fatalf("after the credential was revoked: %+v", r)
	}
}

// With metrics.enabled off, neither a client nor a test asks anything:
// not the store, not the API server (MX-04).
func TestMetricsOffAsksNothing(t *testing.T) {
	p := newProm(t)
	svc := New(Options{Enabled: false, Chart: Source{Cluster: "local", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-server", Port: 80}})
	ctx := ctxT(t)
	cfg := &rest.Config{Host: p.srv.URL}
	if _, _, err := svc.Client(ctx, "local", cfg); !errors.Is(err, ErrDisabled) {
		t.Errorf("client: %v", err)
	}
	if _, err := svc.ClientFor(ctx, Source{Cluster: "edge", Kind: KindDirect, Address: p.srv.URL}, nil); !errors.Is(err, ErrDisabled) {
		t.Errorf("client for: %v", err)
	}
	reviewed := false
	r := svc.TestSource(ctx, Source{Cluster: "local", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-server", Port: 80}, cfg, TestEnv{
		Objects: cacheWith(operated), Review: func(context.Context, string, string) (bool, string, error) { reviewed = true; return true, "", nil }})
	if r.OK || !strings.Contains(r.Error, "metrics.enabled") || reviewed {
		t.Errorf("test: %+v, reviewed %v", r, reviewed)
	}
	if n := p.requests.Load(); n != 0 {
		t.Errorf("%d requests with metrics off", n)
	}
	if svc.Enabled() {
		t.Error("enabled")
	}
}

// The source a cluster reads from: the saved one, else the chart's for
// the console's own cluster, else none; a detected store is not read.
func TestEffectiveSource(t *testing.T) {
	ctx := ctxT(t)
	repo := NewMemoryRepo()
	chart := Source{Cluster: "local", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-server", Port: 80}
	svc := New(Options{Enabled: true, Chart: chart, Repo: repo})
	if s, from, err := svc.Effective(ctx, "local"); err != nil || from != FromChart || s.Service != "prometheus-server" {
		t.Errorf("chart: %+v %s %v", s, from, err)
	}
	if s, from, err := svc.Effective(ctx, "lab"); err != nil || from != FromNone || s.Kind != KindNone {
		t.Errorf("none: %+v %s %v", s, from, err)
	}
	if _, _, err := svc.Client(ctx, "lab", nil); !errors.Is(err, ErrNoSource) {
		t.Errorf("no source: %v", err)
	}
	saved := Source{Cluster: "local", Kind: KindNone, ConfirmedBy: "ops@corp.example"}
	if _, err := repo.Save(ctx, saved, 0); err != nil {
		t.Fatal(err)
	}
	if s, from, _ := svc.Effective(ctx, "local"); from != FromSaved || s.Kind != KindNone {
		t.Errorf("saved over the chart's: %+v %s", s, from)
	}
	if _, _, err := svc.Client(ctx, "local", nil); !errors.Is(err, ErrNoSource) {
		t.Errorf("saved none: %v", err)
	}
	// A proxy source needs the cluster's connection.
	if _, err := svc.ClientFor(ctx, chart, nil); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("no connection: %v", err)
	}
	// A chart source that is not valid is no source.
	if s, from, _ := New(Options{Enabled: true, Chart: Source{Cluster: "local", Kind: KindProxy, Service: "x"}}).Effective(ctx, "local"); from != FromNone || s.Kind != KindNone {
		t.Errorf("an invalid chart source: %+v %s", s, from)
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"30s": 30 * time.Second, "1m30s": 90 * time.Second, "15d": 15 * 24 * time.Hour, "2w": 14 * 24 * time.Hour, "1y": 365 * 24 * time.Hour, "500ms": 500 * time.Millisecond, "1h5m": 65 * time.Minute} {
		if got, err := ParseDuration(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "1", "s", "1x", "1.5h", "-1d"} {
		if _, err := ParseDuration(in); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
	for in, want := range map[string]time.Duration{"15d": 15 * 24 * time.Hour, "1d or 50GiB": 24 * time.Hour, "50GiB or 10d": 10 * 24 * time.Hour} {
		if got, ok := retentionOf(in); !ok || got != want {
			t.Errorf("retention %q: %v", in, got)
		}
	}
	if _, ok := retentionOf("50GiB"); ok {
		t.Error("a size is no time")
	}
}
