package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// --- The store's reach (MX-09) ---

var reachNow = time.Date(2026, 12, 4, 14, 10, 0, 0, time.UTC)

// The reach is the later of the store's oldest data and now less its
// retention, from what each kind of store says; a store's start only
// where it holds nothing older; nothing where nothing says it.
func TestTheReachOfEachKindOfStore(t *testing.T) {
	ago := func(d time.Duration) time.Time { return reachNow.Add(-d) }
	day := 24 * time.Hour
	for _, tc := range []struct {
		name    string
		st      storeStatus
		last    *LastTest
		from    time.Time
		basis   string
		started bool
	}{
		// Prometheus 3.12 as read on a real one: it keeps a day, its
		// oldest block a little older, its start days ago.
		{"a Prometheus that keeps a day", storeStatus{Started: ago(112 * time.Hour), Retention: "1d", HasRetention: true, BlocksKnown: true, Blocks: []time.Time{ago(25 * time.Hour), ago(20 * time.Hour)}}, nil, ago(day), ReachRetention, false},
		{"a retention by size as well", storeStatus{Started: ago(112 * time.Hour), Retention: "15d or 50GiB", HasRetention: true, BlocksKnown: true, Blocks: []time.Time{ago(3 * day)}}, nil, ago(3 * day), ReachOldest, false},
		{"a Prometheus installed two days ago", storeStatus{Started: ago(2 * time.Hour), Retention: "15d", HasRetention: true, BlocksKnown: true, Blocks: []time.Time{ago(2 * day)}}, nil, ago(2 * day), ReachOldest, false},
		// Its first hours: no block, its head from its first scrape.
		{"a Prometheus started 40 s ago", storeStatus{Started: ago(40 * time.Second), Retention: "15d", HasRetention: true, BlocksKnown: true, HeadKnown: true, HeadSeries: 120, HeadMin: ago(25 * time.Second)}, nil, ago(25 * time.Second), ReachStarted, true},
		{"before its first scrape", storeStatus{Started: ago(5 * time.Second), Retention: "15d", HasRetention: true, BlocksKnown: true, HeadKnown: true}, nil, ago(5 * time.Second), ReachStarted, true},
		{"started two hours ago", storeStatus{Started: ago(2 * time.Hour), Retention: "15d", HasRetention: true, BlocksKnown: true, HeadKnown: true, HeadSeries: 120, HeadMin: ago(2*time.Hour - 20*time.Second)}, nil, ago(2*time.Hour - 20*time.Second), ReachStarted, true},
		// Restarted on its volume: it replays its head, and is not young.
		{"a Prometheus restarted a minute ago", storeStatus{Started: ago(time.Minute), Retention: "15d", HasRetention: true, BlocksKnown: true, HeadKnown: true, HeadSeries: 120, HeadMin: ago(90 * time.Minute)}, nil, ago(90 * time.Minute), ReachOldest, false},
		// A Prometheus that cannot list its Blocks: its head counts only
		// where it began with its start.
		{"no list of blocks, fresh", storeStatus{Started: ago(time.Minute), Retention: "15d", HasRetention: true, HeadKnown: true, HeadSeries: 9, HeadMin: ago(30 * time.Second)}, nil, ago(30 * time.Second), ReachStarted, true},
		{"no list of blocks, restarted", storeStatus{Started: ago(time.Minute), Retention: "15d", HasRetention: true, HeadKnown: true, HeadSeries: 9, HeadMin: ago(time.Hour)}, nil, ago(15 * day), ReachRetention, false},
		// Thanos query 0.41 as read on a real one: a start of its own, no
		// retention, no blocks, an empty head; its test's probe.
		{"a Thanos query and its probe", storeStatus{Started: ago(time.Minute)}, &LastTest{RetentionSeconds: int64(14 * day / time.Second), ScrapeIntervalSeconds: 30}, ago(14 * day), ReachProbe, false},
		{"a Thanos query never tested", storeStatus{Started: ago(time.Minute)}, nil, time.Time{}, "", false},
		{"a store that says nothing", storeStatus{}, nil, time.Time{}, "", false},
		// A Prometheus that cannot be asked now: its last test's figure.
		{"a Prometheus not answering its status", storeStatus{}, &LastTest{RetentionSeconds: int64(3 * day / time.Second)}, ago(3 * day), ReachProbe, false},
	} {
		r := reachOf(tc.st, tc.last, reachNow)
		if tc.basis == "" {
			if r != nil {
				t.Errorf("%s: a reach %+v", tc.name, r)
			}
			continue
		}
		if r == nil || !r.From.Equal(tc.from) || r.Basis != tc.basis || (r.Started != nil) != tc.started {
			t.Errorf("%s: %+v, want from %s (%s), started %v", tc.name, r, tc.from, tc.basis, tc.started)
		}
	}
}

// A young store's chart that matched nothing waits for as long as its
// rates could still be coming: four scrape intervals and a step after its
// start, not after; an old store's never does.
func TestAYoungStoresChartWaitsOnlyWhileItIsYoung(t *testing.T) {
	started := reachNow.Add(-40 * time.Second)
	young := &Reach{From: started, Basis: ReachStarted, Started: &started, Scrape: 30 * time.Second, at: reachNow}
	step := 90 * time.Second
	if young.WaitFor(step) != 210*time.Second {
		t.Fatalf("waits for %s", young.WaitFor(step))
	}
	for _, tc := range []struct {
		end  time.Time
		want bool
	}{
		{reachNow, true},
		{started.Add(209 * time.Second), true},
		{started.Add(210 * time.Second), false},
		{started.Add(-time.Second), false},
	} {
		if got := young.Waiting(tc.end, step); got != tc.want {
			t.Errorf("a window to %s: waiting %v", tc.end, got)
		}
	}
	old := &Reach{From: reachNow.Add(-time.Hour), Basis: ReachOldest, Scrape: 30 * time.Second}
	if old.Waiting(reachNow, step) || (*Reach)(nil).Waiting(reachNow, step) {
		t.Error("a store an hour old, or one that says nothing, waits")
	}
	if got := young.WaitingText(reachNow, step); got != "Prometheus started 40 s ago and holds nothing older: rates draw from its second scrape, within about 4 min of its start" {
		t.Errorf("the words: %s", got)
	}
	if got := young.WaitingText(reachNow.Add(-2*time.Minute), step); !strings.HasPrefix(got, "Prometheus started 1 s before this window ended") {
		t.Errorf("the words of a past window: %s", got)
	}
}

// statusStore is a store that answers its status as given, counting what
// it is asked.
type statusStore struct {
	mu    sync.Mutex
	asked map[string]int
	paths map[string]string
}

func (s *statusStore) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.asked[r.URL.Path]++
		body, ok := s.paths[r.URL.Path]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The reach is read through the cluster's cache: a drawer and the next
// within the cache's time ask the store once; the head is read only where
// no block is older; a store that is not a Prometheus is asked nothing
// more than its runtime information.
func TestTheReachIsAskedOnceThroughTheCache(t *testing.T) {
	st := &statusStore{asked: map[string]int{}, paths: map[string]string{
		"/api/v1/status/runtimeinfo": `{"status":"success","data":{"startTime":"2026-12-04T14:09:20.5Z","storageRetention":"15d"}}`,
		"/api/v1/status/tsdb/blocks": `{"status":"success","data":{"blocks":[]}}`,
		"/api/v1/status/tsdb":        `{"status":"success","data":{"headStats":{"numSeries":3,"minTime":1796393380000,"maxTime":1796393400000}}}`,
	}}
	srv := st.serve(t)
	tr, err := NewDirectTransport(Source{Kind: KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(tr, Limits{}, nil, nil, func() time.Time { return reachNow })
	for range 3 {
		r := c.Reach(context.Background(), &LastTest{ScrapeIntervalSeconds: 15})
		if r == nil || r.Started == nil || !r.Started.Equal(time.Date(2026, 12, 4, 14, 9, 20, 500_000_000, time.UTC)) || !r.From.Equal(time.UnixMilli(1796393380000)) || r.Scrape != 15*time.Second {
			t.Fatalf("the reach %+v", r)
		}
	}
	for path, n := range st.asked {
		if n != 1 {
			t.Errorf("%s asked %d times", path, n)
		}
	}
	// A Thanos query: no retention, so nothing more is asked of it.
	th := &statusStore{asked: map[string]int{}, paths: map[string]string{
		"/api/v1/status/runtimeinfo": `{"status":"success","data":{"startTime":"2026-12-04T14:09:20Z"}}`,
		"/api/v1/status/tsdb":        `{"status":"success","data":{"headStats":{"numSeries":0,"minTime":0,"maxTime":0}}}`,
	}}
	tr, _ = NewDirectTransport(Source{Kind: KindDirect, Address: th.serve(t).URL}, nil, 0)
	c = NewClient(tr, Limits{}, nil, nil, func() time.Time { return reachNow })
	if r := c.Reach(context.Background(), nil); r != nil {
		t.Errorf("a Thanos query never tested has a reach: %+v", r)
	}
	if len(th.asked) != 1 || th.asked["/api/v1/status/runtimeinfo"] != 1 {
		t.Errorf("asked of a Thanos query: %v", th.asked)
	}
}

// Charts carry the reach; one that matched nothing in a young store waits
// with the store's start, a gauge that drew still draws, and one whose
// window ends before the store's data begins says so.
func TestChartsCarryTheReach(t *testing.T) {
	w := WindowOf(reachNow, 6*time.Hour, 30*time.Second)
	charts, _ := Catalogue(Target{Kind: ChartPod, Namespace: "web", Name: "shop-0"}, w)
	ranger := rangerFunc(func(q string) (Result, error) {
		if strings.Contains(q, "container_memory_working_set_bytes") {
			return Result{Series: []Series{{Labels: map[string]string{}, Points: []Point{{T: reachNow, V: 1 << 30}}}}}, nil
		}
		return Result{}, nil
	})
	started := reachNow.Add(-40 * time.Second)
	young := &Reach{From: started, Basis: ReachStarted, Started: &started, Scrape: 30 * time.Second, at: reachNow}
	byKey := map[string]ChartAnswer{}
	for _, a := range Charts(context.Background(), ranger, allScoper(t), charts, w, young) {
		byKey[a.Key] = a
		if a.Reach != young {
			t.Errorf("%s carries no reach", a.Key)
		}
	}
	if c := byKey["cpu"]; c.State != ChartWaiting || c.WaitSeconds != 210 || !strings.HasPrefix(c.Message, "Prometheus started 40 s ago") {
		t.Errorf("vCPU: %+v", c)
	}
	if m := byKey["memory"]; m.State != ChartReady || len(m.Series) != 1 {
		t.Errorf("memory: %+v", m)
	}
	// A store an hour old: nothing matched is nothing matched.
	hour := reachNow.Add(-time.Hour)
	old := &Reach{From: hour, Basis: ReachStarted, Started: &hour, Scrape: 30 * time.Second, at: reachNow}
	for _, a := range Charts(context.Background(), ranger, allScoper(t), charts, w, old) {
		if a.Key == "cpu" && (a.State != ChartEmpty || a.Message != "No series matched container_cpu_usage_seconds_total" || a.WaitSeconds != 0) {
			t.Errorf("vCPU of an hour-old store: %+v", a)
		}
	}
	// A window that ends before the store's data begins.
	early := WindowOf(reachNow.Add(-7*time.Hour), time.Hour, 30*time.Second)
	charts, _ = Catalogue(Target{Kind: ChartPod, Namespace: "web", Name: "shop-0"}, early)
	for _, a := range Charts(context.Background(), rangerFunc(func(string) (Result, error) { return Result{}, nil }), allScoper(t), charts, early, old) {
		if a.State != ChartEmpty || !strings.HasSuffix(a.Message, "this window ends before the store's data begins (Prometheus started at 2026-12-04T13:10:00Z and holds nothing older, so its data begins at 2026-12-04T13:10:00Z)") {
			t.Errorf("%s before the reach: %+v", a.Key, a)
		}
	}
	// No reach: as before.
	for _, a := range Charts(context.Background(), ranger, allScoper(t), charts, w, nil) {
		if a.Reach != nil || a.State == ChartWaiting {
			t.Errorf("%s with no reach: %+v", a.Key, a)
		}
	}
}
