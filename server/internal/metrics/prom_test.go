package metrics

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A stand-in for a store that answers as Prometheus v3 does: the shapes of
// its answers were copied from a real one (Prometheus 3.12, Thanos query
// 0.41), every value and name made up.

type promServer struct {
	t        *testing.T
	srv      *httptest.Server
	requests atomic.Int64
	mu       sync.Mutex
	queries  []url.Values
	paths    []string
	// handlers answer a path; the defaults are a healthy Prometheus.
	handlers map[string]http.HandlerFunc
	// delay holds every answer back.
	delay time.Duration
	// prefix is where the API is under the server.
	prefix string
}

const (
	buildInfoBody   = `{"status":"success","data":{"version":"3.12.0","revision":"0123456789abcdef","branch":"HEAD","buildUser":"root@build","buildDate":"20260101-00:00:00","goVersion":"go1.26.3"}}`
	runtimeInfoBody = `{"status":"success","data":{"startTime":"2026-11-23T17:47:25.266865917Z","CWD":"/prometheus","hostname":"prometheus-0","serverTime":"2026-12-05T03:06:28.224496441Z","reloadConfigSuccess":true,"lastConfigTime":"2026-12-04T02:30:30Z","corruptionCount":0,"goroutineCount":423,"GOMAXPROCS":10,"GOMEMLIMIT":15103077580,"GOGC":"75","GODEBUG":"","storageRetention":"15d"}}`
	// Thanos query says no storageRetention.
	thanosRuntimeBody = `{"status":"success","data":{"startTime":"2026-12-04T03:02:09.132705493Z","CWD":"/","goroutineCount":27,"GOMAXPROCS":10,"GOGC":"","GODEBUG":"","GOMEMLIMIT":9223372036854775807}}`
	configBody        = `{"status":"success","data":{"yaml":"global:\n  scrape_interval: 1m\n  scrape_timeout: 10s\n  evaluation_interval: 30s\n"}}`
	vectorOne         = `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1796440004.857,"1"]}]}}`
)

func targetsBody(intervals ...string) string {
	var parts []string
	for i, iv := range intervals {
		parts = append(parts, fmt.Sprintf(`{"discoveredLabels":{"__address__":"192.0.2.%d:9100"},"labels":{"instance":"192.0.2.%d:9100","job":"node-exporter"},"scrapePool":"serviceMonitor/monitoring/node-exporter/0","scrapeUrl":"http://192.0.2.%d:9100/metrics","globalUrl":"http://192.0.2.%d:9100/metrics","lastError":"","lastScrape":"2026-12-05T03:06:28.2Z","lastScrapeDuration":0.01,"health":"up","scrapeInterval":%q,"scrapeTimeout":"10s"}`, i, i, i, i, iv))
	}
	return `{"status":"success","data":{"activeTargets":[` + strings.Join(parts, ",") + `],"droppedTargets":[],"droppedTargetCounts":{}}}`
}

func newProm(t *testing.T) *promServer {
	p := &promServer{t: t, handlers: map[string]http.HandlerFunc{}}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *promServer) handle(path string, h http.HandlerFunc) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.handlers[path] = h
}

func (p *promServer) answer(path, body string) {
	p.handle(path, func(w http.ResponseWriter, r *http.Request) { writeProm(w, http.StatusOK, body) })
}

func writeProm(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	fmt.Fprint(w, body)
}

func (p *promServer) serve(w http.ResponseWriter, r *http.Request) {
	p.requests.Add(1)
	if r.Method != http.MethodGet {
		p.t.Errorf("a %s request: the client sends only GET", r.Method)
	}
	_ = r.ParseForm()
	path := strings.TrimPrefix(r.URL.Path, p.prefix)
	p.mu.Lock()
	p.queries = append(p.queries, r.Form)
	p.paths = append(p.paths, r.URL.Path)
	h := p.handlers[path]
	delay := p.delay
	p.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if h != nil {
		h(w, r)
		return
	}
	switch path {
	case "/api/v1/status/buildinfo":
		writeProm(w, http.StatusOK, buildInfoBody)
	case "/api/v1/status/runtimeinfo":
		writeProm(w, http.StatusOK, runtimeInfoBody)
	case "/api/v1/targets":
		writeProm(w, http.StatusOK, targetsBody("30s", "30s", "30s", "10s", "1m"))
	case "/api/v1/status/config":
		writeProm(w, http.StatusOK, configBody)
	case "/api/v1/query":
		writeProm(w, http.StatusOK, vectorOne)
	default:
		writeProm(w, http.StatusNotFound, `404 page not found`)
	}
}

func (p *promServer) lastQuery() url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queries) == 0 {
		return nil
	}
	return p.queries[len(p.queries)-1]
}

// fakeScoper stands in for promscope: it adds a namespace matcher in words
// the tests can see, or refuses.
type fakeScoper struct {
	refuse string
	calls  atomic.Int64
}

func (f *fakeScoper) Scope(_ context.Context, q string) (string, error) {
	f.calls.Add(1)
	if f.refuse != "" && strings.Contains(q, f.refuse) {
		return "", fmt.Errorf("the family of %s may not be read", f.refuse)
	}
	return "scoped(" + q + ")", nil
}

// direct is a client of a direct source at the stand-in.
func (p *promServer) client(t *testing.T, lim Limits) *Client {
	tr, err := NewDirectTransport(Source{Kind: KindDirect, Address: p.srv.URL + p.prefix}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return NewClient(tr, lim, nil, nil, nil)
}
