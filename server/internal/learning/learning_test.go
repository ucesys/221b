package learning

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// t0 is a scenario's zero, on the grid the lanes ask on.
var t0 = time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)

// simQuerier is the simulated store with its scenarios started at their
// zeros, read at a moment.
func simQuerier(t *testing.T, now time.Time, scenarios map[string]time.Time) firetest.Querier {
	t.Helper()
	return firetest.Bind(simStore(t, now, scenarios))
}

func simStore(t *testing.T, now time.Time, scenarios map[string]time.Time) (*metrics.Client, metrics.Scoper) {
	t.Helper()
	clock := func() time.Time { return now }
	p, err := promsim.New(promsim.Options{Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	for s, zero := range scenarios {
		if err := p.Start(s, zero); err != nil {
			t.Fatal(err)
		}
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
	return metrics.NewClient(tr, metrics.Limits{}, nil, nil, clock), sc
}

var executor = firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"}

// killedAt is when the leak's first executor was killed, against the
// scenario's zero: when the case's problem began.
const killedAt = -95 * time.Minute

func TestTheLeaksFingerprintIsItsMemoryLongBeforeItsRestarts(t *testing.T) {
	q := simQuerier(t, t0, map[string]time.Time{"leak-day": t0})
	f, err := Measure(context.Background(), q, nil, executor, t0.Add(killedAt), t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Shifts) < 2 || f.Shifts[0].Check != "workload.memory-floor" || f.Shifts[0].Direction != Up {
		t.Fatalf("the shifts are %+v, want the memory's rise first", f.Shifts)
	}
	if lead := f.ProblemBegan.Sub(f.Shifts[0].Began); lead < 5*time.Hour || lead > 8*time.Hour {
		t.Errorf("the memory began to rise %s before the problem, want about 7 hours", lead)
	}
	last := f.Shifts[len(f.Shifts)-1]
	if last.Check != "workload.restarts" || last.Direction != Up || last.Began.Before(f.ProblemBegan) {
		t.Errorf("the last shift is %+v, want the restarts once the problem began", last)
	}
	// A pod's is its workload's.
	pod := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: "engine-executor-2"}
	p, err := Measure(context.Background(), q, nil, pod, t0.Add(killedAt), t0)
	if err != nil || p.Object != executor || len(p.Shifts) != len(f.Shifts) {
		t.Errorf("of a pod it is %+v (%v), want its workload's", p, err)
	}
}

// MX-30: a second run of the same scenario, still climbing, resembles the
// first one's case.
func TestASecondLeakResemblesTheFirstsCase(t *testing.T) {
	first, err := Measure(context.Background(), simQuerier(t, t0, map[string]time.Time{"leak-day": t0}), nil, executor, t0.Add(killedAt), t0)
	if err != nil {
		t.Fatal(err)
	}
	first.Number = 41
	second := t0.Add(9 * 24 * time.Hour)
	at := second.Add(-4 * time.Hour) // hours before anything is killed
	now, err := Measure(context.Background(), simQuerier(t, at, map[string]time.Time{"leak-day": second}), nil, executor, at, at)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range first.Shifts {
		t.Logf("first: %+v", s)
	}
	for _, s := range now.Shifts {
		t.Logf("now: %+v", s)
	}
	got := MostAlike(now, []Fingerprint{first}, at)
	if len(got) != 1 || got[0].Number != 41 || got[0].Score < AlikeFrom || got[0].Shared[0] != "workload.memory-floor" {
		t.Fatalf("it resembles %+v, want C-41 by its memory", got)
	}
	// The same single metric of another workload says little.
	other := now
	other.Object.Name = "query-engine"
	if got := MostAlike(other, []Fingerprint{first}, at); len(got) != 0 {
		t.Errorf("another workload whose memory rose resembles %+v, want none", got)
	}
	// Nothing moved in a day with no leak.
	calm, err := Measure(context.Background(), simQuerier(t, t0, nil), nil, executor, t0, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(calm.Shifts) != 0 {
		t.Errorf("a calm day has the shifts %+v", calm.Shifts)
	}
}
