package lestrade

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// --- The scenarios replayed on the simulated Prometheus's clock ---
//
// Part B's firing test and outcomes are not in this part's tree: these
// tests stand in for them with the design's own query (the invariant
// break's two arms, "How a series is watched") and a restart read from
// kube-state-metrics, both asked of the simulated store through the
// metrics client as the console itself. The join replaces them with
// firetest.Evaluate and B's Outcomes.

// simClock is the simulated clock.
type simClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *simClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *simClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// bound is a metrics client bound to a scoper: firetest.Querier, as part
// B's Bind gives it.
type bound struct {
	c *metrics.Client
	s metrics.Scoper
}

func (b bound) Query(ctx context.Context, q string, at time.Time) (metrics.Result, error) {
	return b.c.Query(ctx, b.s, q, at)
}

func (b bound) QueryRange(ctx context.Context, q string, r metrics.Range) (metrics.Result, error) {
	return b.c.QueryRange(ctx, b.s, q, r)
}

func promDur(d time.Duration) string { return fmt.Sprintf("%ds", int(d/time.Second)) }

// designEvaluate is the invariant break as the design writes it: a counter
// that went up within the window, or a series that was not there a window
// ago and now is, above zero; each hit's object from kube_pod_info.
func designEvaluate(ctx context.Context, q firetest.Querier, spec firetest.Spec, at time.Time, scrape time.Duration) (firetest.Verdict, error) {
	w := promDur(max(4*scrape, 2*time.Minute))
	m := spec.Metric
	count, err := q.Query(ctx, "count("+m+")", at)
	if err != nil {
		return firetest.Verdict{}, err
	}
	if len(count.Series) == 0 {
		return firetest.Verdict{State: firetest.VerdictNoData, NoData: firetest.NoSeries, Reason: "not evaluated on this cluster: no series of " + m}, nil
	}
	res, err := q.Query(ctx, fmt.Sprintf("(increase(%s[%s]) > 0) or (%s > 0 unless %s offset %s)", m, w, m, m, w), at)
	if err != nil {
		return firetest.Verdict{}, err
	}
	if len(res.Series) == 0 {
		return firetest.Verdict{State: firetest.VerdictFine}, nil
	}
	info, err := q.Query(ctx, "kube_pod_info", at)
	if err != nil {
		return firetest.Verdict{}, err
	}
	pods := map[string]map[string]string{}
	for _, s := range info.Series {
		pods[s.Labels["namespace"]+"/"+s.Labels["pod"]] = s.Labels
	}
	v := firetest.Verdict{State: firetest.VerdictFired}
	for _, s := range res.Series {
		ns, pod := s.Labels["namespace"], s.Labels["pod"]
		o := firetest.Object{Kind: "Pod", Namespace: ns, Name: pod}
		if p, ok := pods[ns+"/"+pod]; ok {
			o.Node, o.WorkloadKind, o.WorkloadName = p["node"], p["created_by_kind"], p["created_by_name"]
		}
		val := 0.0
		if len(s.Points) > 0 {
			val = s.Points[len(s.Points)-1].V
		}
		v.Hits = append(v.Hits, firetest.Hit{Object: o, Labels: s.Labels, Value: val, At: at})
	}
	return v, nil
}

// restarts sees a restart in kube-state-metrics' count of them.
type restarts struct{ q firetest.Querier }

func (r restarts) Seen(ctx context.Context, _ string, obj firetest.Object, specs []firetest.OutcomeSpec, from, to time.Time) (firetest.Seen, bool, error) {
	if to.Sub(from) < time.Minute {
		return firetest.Seen{}, false, nil
	}
	res, err := r.q.Query(ctx, fmt.Sprintf(`increase(kube_pod_container_status_restarts_total{namespace=%q, pod=%q}[%s]) > 0`, obj.Namespace, obj.Name, promDur(to.Sub(from))), to)
	if err != nil || len(res.Series) == 0 {
		return firetest.Seen{}, false, err
	}
	return firetest.Seen{Kind: firetest.OutcomeRestarted, At: to, Detail: "restarted"}, true, nil
}

// replay runs a scenario with its zero at t0 and a watch over it, looking
// every 30 s at moments 20 s past the scrapes, from a minute before the
// zero to a moment after it.
func replay(t *testing.T, scenario string, until time.Duration) (*Memory, *fakeNotifier) {
	t.Helper()
	clock := &simClock{t: t0.Add(-time.Minute)}
	p, err := promsim.New(promsim.Options{Now: clock.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(scenario, t0); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	tr, err := metrics.NewDirectTransport(metrics.Source{Kind: metrics.KindDirect, Address: srv.URL}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, promscope.Store{})
	if err != nil {
		t.Fatal(err)
	}
	q := bound{c: metrics.NewClient(tr, metrics.Limits{}, nil, nil, clock.now), s: sc}
	m := NewMemory()
	m.Watch(fabSig, fabVers)
	n := &fakeNotifier{}
	w := New(Options{Store: m, Watchlist: m, Repo: m, Evaluate: designEvaluate, Outcomes: restarts{q}, Notifier: n,
		Clusters: func() []Cluster { return []Cluster{{ID: "c1", Name: "lakehouse-prod"}} },
		Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return q, 30 * time.Second, nil
		},
		Every: 30 * time.Second, Now: clock.now})
	for at := t0.Add(-40 * time.Second); !at.After(t0.Add(until)); at = at.Add(30 * time.Second) {
		clock.set(at)
		w.Look(context.Background())
	}
	return m, n
}

// fabric-drop: executor-3's drop is raised within one scrape interval and
// one look; its restart thirteen minutes later (kube-state-metrics' count
// goes to 1 at the scenario's 266th sample) is the outcome, which ends
// the warning at the next look and is counted as followed (MX-22,
// MX-20).
func TestFabricDropOnTheSimulatedClock(t *testing.T) {
	m, n := replay(t, "fabric-drop", 14*time.Minute)
	f := m.Firings()
	if len(f) != 1 {
		t.Fatalf("firings: %+v", f)
	}
	h := f[0]
	if h.Object.Name != "executor-3" || h.Object.Node != "w-02" || h.Object.WorkloadName != "executor" {
		t.Fatalf("the object: %+v", h.Object)
	}
	if d := h.Began.Sub(t0); d < 0 || d > time.Minute {
		t.Fatalf("raised %s after the drop: more than one scrape interval and one look", d)
	}
	if h.Result != signatures.ResultFollowed || h.EndedReason != EndedOutcome || h.Ended == nil || h.Ended.Sub(t0) < 13*time.Minute || h.Ended.Sub(t0) > 13*time.Minute+30*time.Second {
		t.Fatalf("its end and result: %+v", h)
	}
	if c := m.Version(fabVers.ID).Counts; c.Followed != 1 {
		t.Fatalf("counts: %+v", c)
	}
	if msgs := n.messages(); len(msgs) != 1 || !strings.HasPrefix(msgs[0].Sentence, "executor-3: fabric_connection_drops_total rose by ") {
		t.Fatalf("messages: %+v", msgs)
	}
}

// switch-failure: fourteen of forty executors drop at once, eleven of them
// on w-07 and w-08: one warning that lists them, one message (MX-23).
func TestSwitchFailureOnTheSimulatedClock(t *testing.T) {
	m, n := replay(t, "switch-failure", 3*time.Minute)
	f := m.Firings()
	if len(f) != 14 {
		t.Fatalf("firings: %d", len(f))
	}
	list, err := m.Warnings(context.Background(), Query{At: t0.Add(3 * time.Minute)})
	if err != nil || len(list) != 1 || len(list[0].Firings) != 14 {
		t.Fatalf("warnings: %+v %v", list, err)
	}
	if s := Sentence(list[0].Firings, fabVers); s != "fabric_connection_drops_total rose on 14 objects, 11 of them on nodes w-07 and w-08" {
		t.Fatalf("its sentence: %s", s)
	}
	if msgs := n.messages(); len(msgs) != 1 || len(msgs[0].Objects) != 14 {
		t.Fatalf("messages: %d", len(msgs))
	}
}
