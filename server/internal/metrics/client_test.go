package metrics

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/certpin"
	"github.com/ucesys/221b/server/internal/credentials"
)

func ctxT(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// A value now, a range, series and metadata are read in the shapes
// Prometheus sends; each query went out as the scoper narrowed it.
func TestClientReadsTheFourKindsOfRequest(t *testing.T) {
	p := newProm(t)
	p.answer("/api/v1/query", `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up","namespace":"shop","pod":"web-1"},"value":[1796440004.857,"1"]},{"metric":{"__name__":"up","namespace":"shop","pod":"web-2"},"value":[1796440004.857,"NaN"]}]},"warnings":["a warning of the store's"]}`)
	p.answer("/api/v1/query_range", `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"web-1"},"values":[[1796440000,"1"],[1796440030,"2.5"],[1796440060,"+Inf"]]}]}}`)
	p.answer("/api/v1/series", `{"status":"success","data":[{"__name__":"up","job":"web","namespace":"shop"}]}`)
	p.answer("/api/v1/metadata", `{"status":"success","data":{"up":[{"type":"gauge","help":"Whether the target answered.","unit":""}]}}`)
	c, s, ctx := p.client(t, Limits{}), &fakeScoper{}, ctxT(t)

	r, err := c.Query(ctx, s, `up{job="web"}`, time.Time{})
	if err != nil || r.Type != "vector" || len(r.Series) != 2 || r.Series[0].Labels["pod"] != "web-1" || r.Series[0].Points[0].V != 1 || !math.IsNaN(r.Series[1].Points[0].V) {
		t.Fatalf("vector: %+v %v", r, err)
	}
	if len(r.Warnings) != 1 || len(r.Cut) != 0 {
		t.Errorf("warnings %v, cut %v", r.Warnings, r.Cut)
	}
	if got := r.Series[0].Points[0].T; !got.Equal(time.UnixMilli(1796440004857).UTC()) {
		t.Errorf("time %v", got)
	}
	q := p.lastQuery()
	if q.Get("query") != `scoped(up{job="web"})` || q.Get("timeout") != "20s" || q.Get("limit") != "1001" || q.Get("time") != "" {
		t.Errorf("sent %v", q)
	}
	at := time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC)
	if _, err := c.Query(ctx, s, "up", at); err != nil || p.lastQuery().Get("time") != "1796392800" {
		t.Errorf("at a moment: %v %v", p.lastQuery(), err)
	}

	r, err = c.QueryRange(ctx, s, "rate(x[5m])", Range{Start: at, End: at.Add(time.Hour), Step: 30 * time.Second})
	if err != nil || r.Type != "matrix" || len(r.Series[0].Points) != 3 || r.Series[0].Points[1].V != 2.5 || !math.IsInf(r.Series[0].Points[2].V, 1) {
		t.Fatalf("matrix: %+v %v", r, err)
	}
	if q := p.lastQuery(); q.Get("query") != "scoped(rate(x[5m]))" || q.Get("step") != "30s" || q.Get("start") != "1796392800" || q.Get("end") != "1796396400" {
		t.Errorf("range sent %v", q)
	}

	ser, _, err := c.Series(ctx, s, []string{`up{job="web"}`, "kube_pod_info"}, time.Time{}, time.Time{})
	if err != nil || len(ser) != 1 || ser[0]["namespace"] != "shop" {
		t.Fatalf("series: %v %v", ser, err)
	}
	if m := p.lastQuery()["match[]"]; len(m) != 2 || m[0] != `scoped(up{job="web"})` || m[1] != "scoped(kube_pod_info)" {
		t.Errorf("series sent %v", m)
	}

	md, err := c.Metadata(ctx, s, "up")
	if err != nil || len(md) != 1 || md[0].Type != "gauge" {
		t.Fatalf("metadata: %v %v", md, err)
	}
	if _, err := c.Metadata(ctx, s, `up{job="x"}`); err == nil {
		t.Error("metadata of a selector, not a name")
	}
}

// No query leaves without a scoper, and one the scoper refuses is not
// sent: the store is not even asked.
func TestClientSendsNoQueryItCannotScope(t *testing.T) {
	p := newProm(t)
	c, ctx := p.client(t, Limits{}), ctxT(t)
	if _, err := c.Query(ctx, nil, "up", time.Time{}); !errors.Is(err, ErrNoScoper) {
		t.Errorf("query without a scoper: %v", err)
	}
	if _, err := c.QueryRange(ctx, nil, "up", Range{Start: time.Unix(0, 0), End: time.Unix(60, 0), Step: time.Second}); !errors.Is(err, ErrNoScoper) {
		t.Errorf("range without a scoper: %v", err)
	}
	if _, _, err := c.Series(ctx, nil, []string{"up"}, time.Time{}, time.Time{}); !errors.Is(err, ErrNoScoper) {
		t.Errorf("series without a scoper: %v", err)
	}
	if _, err := c.Metadata(ctx, nil, "up"); !errors.Is(err, ErrNoScoper) {
		t.Errorf("metadata without a scoper: %v", err)
	}
	s := &fakeScoper{refuse: "node_"}
	if _, err := c.Query(ctx, s, "node_load1", time.Time{}); err == nil || !strings.Contains(err.Error(), "may not be read") {
		t.Errorf("refused: %v", err)
	}
	if _, _, err := c.Series(ctx, s, []string{"up", "node_load1"}, time.Time{}, time.Time{}); err == nil {
		t.Error("a series selector the scoper refuses")
	}
	if _, err := c.Metadata(ctx, s, "node_load1"); err == nil {
		t.Error("metadata of a family the scoper refuses")
	}
	// A query too long for a URL is refused, not sent another way: a POST
	// through the service proxy would need create on services/proxy.
	var se *StoreError
	long := "up{job=\"" + strings.Repeat("x", 9000) + "\"}"
	if _, err := c.Query(ctx, &fakeScoper{}, long, time.Time{}); !errors.As(err, &se) || se.Status != http.StatusRequestURITooLong || !strings.Contains(err.Error(), "at most 8192") {
		t.Errorf("an over-long query: %v", err)
	}
	if n := p.requests.Load(); n != 0 {
		t.Errorf("the store was asked %d times", n)
	}
}

// A query past its time is cut off and says so, whether the console's
// clock or the store's own timeout ends it (MX-07).
func TestClientCutsOffAQueryPastItsTime(t *testing.T) {
	p := newProm(t)
	p.delay = 2 * time.Second
	c, ctx := p.client(t, Limits{Timeout: 150 * time.Millisecond}), ctxT(t)
	start := time.Now()
	_, err := c.Query(ctx, &fakeScoper{}, "up", time.Time{})
	var te *TimeoutError
	if !errors.As(err, &te) || te.After != 150*time.Millisecond || !strings.Contains(err.Error(), "cut off") {
		t.Fatalf("slow store: %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("cut off after %s", took)
	}
	if q := p.lastQuery(); q.Get("timeout") != "0.15s" {
		t.Errorf("the store was told %q", q.Get("timeout"))
	}
	p.delay = 0
	p.answer("/api/v1/query", `{"status":"error","errorType":"timeout","error":"query timed out in expression evaluation"}`)
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		writeProm(w, http.StatusServiceUnavailable, `{"status":"error","errorType":"timeout","error":"query timed out in expression evaluation"}`)
	})
	if _, err := c.Query(ctx, &fakeScoper{}, "up", time.Time{}); !errors.As(err, &te) {
		t.Errorf("the store's timeout: %v", err)
	}
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		writeProm(w, http.StatusBadRequest, `{"status":"error","errorType":"bad_data","error":"1:5: parse error: unexpected end of input"}`)
	})
	var se *StoreError
	if _, err := c.Query(ctx, &fakeScoper{}, "sum(", time.Time{}); !errors.As(err, &se) || se.Type != "bad_data" || !strings.Contains(err.Error(), "parse error") {
		t.Errorf("a bad query: %v", err)
	}
}

func matrixBody(series, points int) string {
	var b strings.Builder
	b.WriteString(`{"status":"success","data":{"resultType":"matrix","result":[`)
	for i := 0; i < series; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"metric":{"pod":"p-%d"},"values":[`, i)
		for j := 0; j < points; j++ {
			if j > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `[%d,"%d"]`, 1796440000+j*30, j)
		}
		b.WriteString("]}")
	}
	b.WriteString(`]},"warnings":["results truncated due to limit"]}`)
	return b.String()
}

// An answer over the caps is cut to them, and says what was cut; a step
// that would give too many points is widened, and says so (MX-07).
func TestClientCutsAnAnswerToItsCaps(t *testing.T) {
	p := newProm(t)
	ctx, s := ctxT(t), &fakeScoper{}
	at := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	rng := Range{Start: at, End: at.Add(time.Hour), Step: time.Minute}

	p.answer("/api/v1/query_range", matrixBody(5, 10))
	c := p.client(t, Limits{MaxSeries: 3})
	r, err := c.QueryRange(ctx, s, "x", rng)
	if err != nil || len(r.Series) != 3 || len(r.Cut) != 1 || !strings.Contains(r.Cut[0], "first 3 series") {
		t.Fatalf("series cap: %d series, cut %v, %v", len(r.Series), r.Cut, err)
	}
	if len(r.Warnings) != 0 {
		t.Errorf("the store's own truncation is said once, by the cut: %v", r.Warnings)
	}
	if p.lastQuery().Get("limit") != "4" {
		t.Errorf("the store was asked for %q series", p.lastQuery().Get("limit"))
	}

	c = p.client(t, Limits{MaxPoints: 25})
	r, err = c.QueryRange(ctx, s, "x", rng)
	total := 0
	for _, ser := range r.Series {
		total += len(ser.Points)
	}
	if err != nil || total != 25 || len(r.Series) != 3 || len(r.Series[2].Points) != 5 || len(r.Cut) != 1 || !strings.Contains(r.Cut[0], "25 points") {
		t.Fatalf("points cap: %d points in %d series, cut %v, %v", total, len(r.Series), r.Cut, err)
	}

	c = p.client(t, Limits{MaxPointsPerSeries: 61})
	week := Range{Start: at, End: at.Add(7 * 24 * time.Hour), Step: 15 * time.Second}
	r, err = c.QueryRange(ctx, s, "x", week)
	if err != nil {
		t.Fatal(err)
	}
	step, _ := time.ParseDuration(p.lastQuery().Get("step"))
	if n := int(week.End.Sub(week.Start)/step) + 1; n > 61 || step != 168*time.Minute {
		t.Errorf("a week at 15 s: step %s gives %d points", step, n)
	}
	if len(r.Cut) == 0 || !strings.Contains(r.Cut[0], "step was widened from 15s to 2h48m0s") {
		t.Errorf("not said: %v", r.Cut)
	}

	// Native histograms are not read, and that is said.
	p.answer("/api/v1/query", `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"rpc_duration_seconds"},"histogram":[1796440004.857,{"count":"3","sum":"1.5","buckets":[[0,"0.5","1","3"]]}]}]}}`)
	r, err = p.client(t, Limits{}).Query(ctx, s, "rpc_duration_seconds", time.Time{})
	if err != nil || len(r.Series) != 0 || len(r.Cut) != 1 || !strings.Contains(r.Cut[0], "native histogram") {
		t.Errorf("histograms: %+v %v", r, err)
	}
}

// A cluster has a limit on requests in flight: one over it waits for a
// turn, and gives up when none comes in time (MX-07).
func TestClientWaitsForATurnThenGivesUp(t *testing.T) {
	p := newProm(t)
	release := make(chan struct{})
	var started sync.WaitGroup
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		started.Done()
		select {
		case <-release:
		case <-r.Context().Done():
		}
		writeProm(w, http.StatusOK, vectorOne)
	})
	lim := Limits{InFlight: 2, Wait: 200 * time.Millisecond, CacheFor: -1}
	c := p.client(t, lim)
	ctx, s := ctxT(t), &fakeScoper{}
	started.Add(2)
	errs := make(chan error, 2)
	for i := range 2 {
		go func() {
			_, err := c.Query(ctx, s, fmt.Sprintf("q%d", i), time.Time{})
			errs <- err
		}()
	}
	started.Wait()
	// Both turns are taken: the third waits, then gives up.
	begin := time.Now()
	_, err := c.Query(ctx, s, "q3", time.Time{})
	var be *BusyError
	if !errors.As(err, &be) || !errors.Is(err, ErrBusy) || time.Since(begin) < 180*time.Millisecond {
		t.Fatalf("over the limit: %v after %s", err, time.Since(begin))
	}
	// One that waits while a turn frees gets it.
	started.Add(1)
	done := make(chan error, 1)
	go func() {
		_, err := NewClient(c.t, lim, c.gate, c.cache, nil).Query(ctx, s, "q4", time.Time{})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("a query in flight: %v", err)
		}
	}
	if err := <-done; err != nil {
		t.Errorf("the one that waited: %v", err)
	}
	if n := p.requests.Load(); n != 3 {
		t.Errorf("the store was asked %d times, want 3", n)
	}
}

// An answer is reused for a short while, for the same request narrowed
// the same way, and asked again after (MX-07).
func TestClientCachesBriefly(t *testing.T) {
	p := newProm(t)
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tr, _ := NewDirectTransport(Source{Kind: KindDirect, Address: p.srv.URL}, nil, 0)
	c := NewClient(tr, Limits{CacheFor: 15 * time.Second}, nil, nil, func() time.Time { return now })
	ctx := ctxT(t)
	for range 3 {
		if _, err := c.Query(ctx, &fakeScoper{}, "up", time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := p.requests.Load(); n != 1 {
		t.Fatalf("asked %d times within the cache's time", n)
	}
	// Another narrowing is another question.
	other := scoperFunc(func(_ context.Context, q string) (string, error) { return q + `{namespace="billing"}`, nil })
	if _, err := c.Query(ctx, other, "up", time.Time{}); err != nil || p.requests.Load() != 2 {
		t.Fatalf("another scope: %d %v", p.requests.Load(), err)
	}
	now = now.Add(16 * time.Second)
	if _, err := c.Query(ctx, &fakeScoper{}, "up", time.Time{}); err != nil || p.requests.Load() != 3 {
		t.Fatalf("after the cache's time: %d %v", p.requests.Load(), err)
	}
	// An error is not kept.
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusBadGateway, "bad gateway") })
	for range 2 {
		if _, err := c.Query(ctx, &fakeScoper{}, "down", time.Time{}); err == nil {
			t.Fatal("no error")
		}
	}
	if n := p.requests.Load(); n != 5 {
		t.Errorf("errors were cached: %d requests", n)
	}
}

// matchScoper narrows series selectors its own way, as promscope does.
type matchScoper struct{ fakeScoper }

func (m *matchScoper) ScopeMatch(_ context.Context, sel string) (string, error) {
	if strings.Contains(sel, "node_") {
		return "", errors.New("refused")
	}
	return "match(" + sel + ")", nil
}

// A scoper with its own way for series selectors is used for the series
// and metadata endpoints, and its Scope for queries.
func TestClientUsesAScopersMatchForSeries(t *testing.T) {
	p := newProm(t)
	p.answer("/api/v1/series", `{"status":"success","data":[]}`)
	p.answer("/api/v1/metadata", `{"status":"success","data":{}}`)
	c, ctx, s := p.client(t, Limits{}), ctxT(t), &matchScoper{}
	if _, _, err := c.Series(ctx, s, []string{"up"}, time.Time{}, time.Time{}); err != nil || p.lastQuery()["match[]"][0] != "match(up)" {
		t.Errorf("series: %v %v", p.lastQuery(), err)
	}
	if _, err := c.Metadata(ctx, s, "node_load1"); err == nil {
		t.Error("metadata of a refused family")
	}
	if _, err := c.Query(ctx, s, "up", time.Time{}); err != nil || p.lastQuery().Get("query") != "scoped(up)" {
		t.Errorf("query: %v %v", p.lastQuery(), err)
	}
}

type scoperFunc func(context.Context, string) (string, error)

func (f scoperFunc) Scope(ctx context.Context, q string) (string, error) { return f(ctx, q) }

// A direct source sends its credential to its own address only, and
// follows no redirect that could take it elsewhere.
func TestDirectSourceSendsItsCredential(t *testing.T) {
	var auth []string
	var mu sync.Mutex
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, "elsewhere:"+r.Header.Get("Authorization"))
		mu.Unlock()
		writeProm(w, http.StatusOK, buildInfoBody)
	}))
	defer elsewhere.Close()
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path == "/prometheus/api/v1/status/buildinfo" {
			http.Redirect(w, r, elsewhere.URL+"/api/v1/status/buildinfo", http.StatusFound)
			return
		}
		writeProm(w, http.StatusOK, vectorOne)
	}))
	defer store.Close()
	creds := credentials.New(credentials.Options{})
	ctx := ctxT(t)
	cr, err := creds.Create(ctx, credentials.Credential{Name: "mimir read", Kind: credentials.KindToken, Endpoint: store.URL}, credentials.Secret{Token: "fake-token-for-tests"}, "ops@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	src := Source{Cluster: "edge", Kind: KindDirect, Address: store.URL + "/prometheus", Credential: cr.ID}
	svc := New(Options{Enabled: true, Credentials: creds})
	c, err := svc.ClientFor(ctx, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(ctx, &fakeScoper{}, "up", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.buildInfo(ctx); err == nil {
		t.Error("a redirect was followed")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auth) != 2 || auth[0] != "Bearer fake-token-for-tests" || auth[1] != "Bearer fake-token-for-tests" {
		t.Errorf("sent %q", auth)
	}
	// A credential for another address is not used.
	other := src
	other.Address = "https://metrics.example.com"
	if _, err := svc.ClientFor(ctx, other, nil); err == nil {
		t.Error("a credential sent outside its endpoint")
	}
}

// A proxy source reads an answer to its limit and no further, and says it
// was too large.
func TestAProxySourceStopsReadingAtItsLimit(t *testing.T) {
	const max = 64 << 10
	var sent atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		block := []byte(strings.Repeat("x", 32<<10))
		for range 2048 { // 64 MiB
			n, err := w.Write(block)
			sent.Add(int64(n))
			if err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	tr, err := NewProxyTransport(&rest.Config{Host: srv.URL}, Source{Cluster: "lab", Kind: KindProxy, Namespace: "monitoring", Service: "p", Port: 9090}, max)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tr.Get(ctxT(t), "/api/v1/query", nil)
	if err != nil || len(resp.Body) != max+1 {
		t.Fatalf("read %d bytes, want %d: %v", len(resp.Body), max+1, err)
	}
	var se *StoreError
	if _, err := NewClient(tr, Limits{MaxBody: max}, nil, nil, nil).Query(ctxT(t), &fakeScoper{}, "up", time.Time{}); !errors.As(err, &se) || !se.TooLarge {
		t.Fatalf("not said too large: %v", err)
	}
	srv.Close()
	if n := sent.Load(); n >= 1024*32<<10 {
		t.Fatalf("the whole answer was read: %d bytes", n)
	}
}

// The clients made for one store, look after look, share its connections;
// what is trusted otherwise does not.
func TestDirectClientsShareTheirConnections(t *testing.T) {
	var conns atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "{}") }))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	for range 5 {
		tr, err := NewDirectTransport(Source{Kind: KindDirect, Address: srv.URL}, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Get(ctxT(t), "/api/v1/query", nil); err != nil {
			t.Fatal(err)
		}
	}
	if n := conns.Load(); n != 1 {
		t.Fatalf("%d connections for 5 requests one after the other, want 1", n)
	}
	p := &clientPool{by: map[clientKey]*http.Client{}}
	plain := p.of(certpin.Trust{}, nil)
	if p.of(certpin.Trust{}, nil) != plain || p.of(certpin.Trust{Pin: "AA"}, nil) == plain ||
		p.of(certpin.Trust{}, &tls.Certificate{Certificate: [][]byte{{1}}}) == p.of(certpin.Trust{}, &tls.Certificate{Certificate: [][]byte{{2}}}) {
		t.Fatal("a client is shared by what it trusts and the certificate it shows, and by those alone")
	}
	for i := range 2 * maxDirectClients {
		p.of(certpin.Trust{Pin: strconv.Itoa(i)}, nil)
	}
	if len(p.by) != maxDirectClients {
		t.Fatalf("%d clients kept", len(p.by))
	}
}

// A proxy source asks through the API server's service proxy, in the one
// form the Role names, with GET alone.
func TestProxySourceGoesThroughTheServiceProxy(t *testing.T) {
	p := newProm(t)
	p.prefix = "/api/v1/namespaces/monitoring/services/prometheus-operated:9090/proxy"
	src := Source{Cluster: "lab", Kind: KindProxy, Namespace: "monitoring", Service: "prometheus-operated", Port: 9090}
	tr, err := NewProxyTransport(&rest.Config{Host: p.srv.URL}, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	c, ctx := NewClient(tr, Limits{}, nil, nil, nil), ctxT(t)
	r, err := c.Query(ctx, &fakeScoper{}, "up", time.Time{})
	if err != nil || len(r.Series) != 1 {
		t.Fatalf("through the proxy: %+v %v", r, err)
	}
	if b, err := c.buildInfo(ctx); err != nil || b.Version != "3.12.0" {
		t.Fatalf("build: %+v %v", b, err)
	}
	p.mu.Lock()
	path := p.paths[0]
	p.mu.Unlock()
	if path != "/api/v1/namespaces/monitoring/services/prometheus-operated:9090/proxy/api/v1/query" {
		t.Errorf("path %s", path)
	}
	if ProxyResourceName("prometheus-operated", 9090) != "prometheus-operated:9090" {
		t.Error("the resource name's form")
	}
	// A store's error comes back through the proxy as its own.
	p.handle("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		writeProm(w, http.StatusUnprocessableEntity, `{"status":"error","errorType":"execution","error":"many-to-many matching not allowed"}`)
	})
	var se *StoreError
	if _, err := c.Query(ctx, &fakeScoper{}, "a * b", time.Time{}); !errors.As(err, &se) || se.Type != "execution" {
		t.Errorf("an error through the proxy: %v", err)
	}
	// VictoriaMetrics' vmselect has its API under a path.
	p.answer("/api/v1/query", vectorOne)
	src.PathPrefix = "/select/0/prometheus"
	p.prefix = "/api/v1/namespaces/monitoring/services/prometheus-operated:9090/proxy/select/0/prometheus"
	tr, _ = NewProxyTransport(&rest.Config{Host: p.srv.URL}, src, 0)
	if _, err := NewClient(tr, Limits{}, nil, nil, nil).Query(ctx, &fakeScoper{}, "up", time.Time{}); err != nil {
		t.Errorf("under a path: %v", err)
	}
}
