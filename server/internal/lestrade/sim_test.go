package lestrade

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// --- The scenarios replayed on the simulated Prometheus's clock ---
//
// The watch runs here as the console wires it (cmd/221b/lestrade.go): part
// B's firing test (firetest.Evaluate) and the outcomes one store shows
// (firetest.StoreOutcomes), asked of the simulated store through the
// metrics client bound as the console itself (firetest.Bind). Only the
// case opener and the diagnosis are the tests' own.

// simClock is the simulated clock.
type simClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *simClock) now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *simClock) set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// replay runs a scenario with its zero at t0 and a watch over it, looking
// every 30 s at moments 20 s past the scrapes, from a minute before the
// zero to a moment after it.
func replay(t *testing.T, scenario string, until time.Duration) (*Memory, *fakeNotifier, *fakeCases, *[]jobs.Event) {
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
	q := firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, clock.now), sc)
	outcomes := firetest.StoreOutcomes(q, 30*time.Second)
	outcomes.Now = clock.now
	m := NewMemory()
	m.Watch(fabSig, fabVers)
	n := &fakeNotifier{}
	cases := &fakeCases{}
	var diag []jobs.Event
	w := New(Options{Store: m, Watchlist: m, Repo: m, Evaluate: firetest.Evaluate, Outcomes: outcomes, Notifier: n,
		Cases: cases, Diagnose: func(ev jobs.Event) int { diag = append(diag, ev); return 1 },
		Clusters: func() []Cluster { return []Cluster{{ID: "c1", Name: "lakehouse-prod"}} },
		Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return q, 30 * time.Second, nil
		},
		Every: 30 * time.Second, Now: clock.now})
	for at := t0.Add(-40 * time.Second); !at.After(t0.Add(until)); at = at.Add(30 * time.Second) {
		clock.set(at)
		w.Look(context.Background())
	}
	return m, n, cases, &diag
}

// fabric-drop: executor-3's drop is raised within one scrape interval and
// one look; its restart thirteen minutes later (kube-state-metrics' count
// goes to 1 at the scenario's 266th sample) is the outcome, which ends
// the warning at the next look and is counted as followed (MX-22,
// MX-20).
func TestFabricDropOnTheSimulatedClock(t *testing.T) {
	m, n, _, _ := replay(t, "fabric-drop", 14*time.Minute)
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
// on w-07 and w-08: one warning that lists them, one case, one message
// and one diagnosis (MX-23).
func TestSwitchFailureOnTheSimulatedClock(t *testing.T) {
	m, n, cases, diag := replay(t, "switch-failure", 3*time.Minute)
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
	if len(cases.in) != 1 || len(cases.in[0].Objects) != 14 {
		t.Fatalf("cases: %+v", cases.in)
	}
	if len(*diag) != 1 || (*diag)[0].Key != cases.in[0].Key {
		t.Fatalf("diagnoses: %+v", *diag)
	}
}
