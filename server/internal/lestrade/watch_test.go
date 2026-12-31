package lestrade

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lessons"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- Fakes of the other parts, to the contract ---

// drop is a counter of an object that rises at a moment: the firing test
// finds it for the window after (an increase over the window).
type drop struct {
	obj   firetest.Object
	at    time.Time
	value float64
}

// fakeStore is a simulated store: its drops, the clock, and whether a
// signature's metric has series.
type fakeStore struct {
	mu      sync.Mutex
	drops   []drop
	noData  bool
	failing error
	asked   int
}

func (s *fakeStore) add(d ...drop) { s.mu.Lock(); s.drops = append(s.drops, d...); s.mu.Unlock() }

// evaluate is a firetest.EvaluateFunc over the fake store: the drops whose
// moment is within the window before at (the larger of four scrape
// intervals and two minutes, decision 11).
func (s *fakeStore) evaluate(_ context.Context, _ firetest.Querier, spec firetest.Spec, at time.Time, scrape time.Duration) (firetest.Verdict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	if s.failing != nil {
		return firetest.Verdict{}, s.failing
	}
	if s.noData {
		return firetest.Verdict{State: firetest.VerdictNoData, NoData: firetest.NoSeries, Reason: "not evaluated on this cluster: no series of " + spec.Metric}, nil
	}
	window := max(4*scrape, 2*time.Minute)
	v := firetest.Verdict{State: firetest.VerdictFine}
	for _, d := range s.drops {
		if !d.at.After(at) && at.Sub(d.at) <= window {
			v.State = firetest.VerdictFired
			v.Hits = append(v.Hits, firetest.Hit{Object: d.obj, Labels: map[string]string{"__name__": spec.Metric, "namespace": d.obj.Namespace, "pod": d.obj.Name}, Value: d.value, At: at})
		}
	}
	return v, nil
}

// fakeOutcomes are outcomes seen on objects, at moments.
type fakeOutcomes struct {
	mu   sync.Mutex
	seen map[string]firetest.Seen
}

func (o *fakeOutcomes) set(obj firetest.Object, kind string, at time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.seen == nil {
		o.seen = map[string]firetest.Seen{}
	}
	o.seen[objectText(obj)] = firetest.Seen{Kind: kind, At: at, Detail: kind}
}

func (o *fakeOutcomes) Seen(_ context.Context, _ string, obj firetest.Object, specs []firetest.OutcomeSpec, from, to time.Time) (firetest.Seen, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	s, ok := o.seen[objectText(obj)]
	if !ok || s.At.Before(from) || s.At.After(to) {
		return firetest.Seen{}, false, nil
	}
	for _, sp := range specs {
		if sp.Kind == s.Kind {
			return s, true, nil
		}
	}
	return firetest.Seen{}, false, nil
}

// fakePlanned are changes under way and things done, on objects.
type fakePlanned struct {
	mu       sync.Mutex
	underway map[string]planned.Change
	acted    map[string]planned.Change
}

func (p *fakePlanned) UnderWay(_ context.Context, obj firetest.Object, _ time.Time) (planned.Change, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.underway[objectText(obj)]
	return c, ok
}

func (p *fakePlanned) ActedOn(_ context.Context, obj firetest.Object, from, to time.Time) ([]planned.Change, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, ok := p.acted[objectText(obj)]
	if !ok || c.Began.Before(from) || c.Began.After(to) {
		return nil, nil
	}
	return []planned.Change{c}, nil
}

// fakeNotifier is part E's channels: it tells one channel, and records
// each message.
type fakeNotifier struct {
	mu   sync.Mutex
	sent []cards.EarlyWarningMessage
	to   [][]string
}

func (n *fakeNotifier) EarlyWarning(_ context.Context, msg cards.EarlyWarningMessage, channels []string) []cards.Delivery {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent, n.to = append(n.sent, msg), append(n.to, channels)
	return []cards.Delivery{{ChannelID: "ch-1", At: msg.Began.Add(9 * time.Second)}}
}

func (n *fakeNotifier) messages() []cards.EarlyWarningMessage {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]cards.EarlyWarningMessage(nil), n.sent...)
}

// fakeCases opens a case per warning.
type fakeCases struct {
	mu sync.Mutex
	in []casework.EarlyWarningInput
}

func (c *fakeCases) OpenForEarlyWarning(_ context.Context, in casework.EarlyWarningInput) (string, int, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.in = append(c.in, in)
	n := len(c.in) + 50
	return fmt.Sprintf("C-%d", n), n, false, nil
}

// world is a watch on one cluster over the fakes, on a clock the test
// moves.
type world struct {
	w        *Watch
	store    *Memory
	prom     *fakeStore
	outcomes *fakeOutcomes
	planned  *fakePlanned
	notifier *fakeNotifier
	cases    *fakeCases
	diag     []jobs.Event
	audit    *bytes.Buffer
	now      time.Time
	leads    bool
	on       bool
	exc      []lessons.Exception
	excErr   error
	queried  int
	source   bool
	mu       sync.Mutex
}

func newWorld(t *testing.T, sigs ...signatures.Watched) *world {
	t.Helper()
	wd := &world{store: NewMemory(), prom: &fakeStore{}, outcomes: &fakeOutcomes{}, planned: &fakePlanned{underway: map[string]planned.Change{}, acted: map[string]planned.Change{}},
		notifier: &fakeNotifier{}, cases: &fakeCases{}, audit: &bytes.Buffer{}, now: t0.Add(-time.Minute), leads: true, on: true, source: true}
	if len(sigs) == 0 {
		sigs = []signatures.Watched{{Signature: fabSig, Version: fabVers}}
	}
	for _, s := range sigs {
		wd.store.Watch(s.Signature, s.Version)
	}
	wd.w = New(Options{Store: wd.store, Watchlist: wd.store, Repo: wd.store, Evaluate: wd.prom.evaluate, Outcomes: wd.outcomes, Planned: wd.planned,
		Notifier: wd.notifier, Cases: wd.cases,
		Exceptions: func(context.Context) ([]lessons.Exception, error) { return wd.exc, wd.excErr },
		Diagnose: func(ev jobs.Event) int {
			wd.mu.Lock()
			defer wd.mu.Unlock()
			wd.diag = append(wd.diag, ev)
			return 1
		},
		KindOn:   func(_ context.Context, kind, cluster string) bool { return kind == KindID && wd.on },
		Clusters: func() []Cluster { return []Cluster{{ID: "c1", Name: "lakehouse-prod"}} },
		Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) {
			wd.mu.Lock()
			defer wd.mu.Unlock()
			wd.queried++
			if !wd.source {
				return nil, 0, ErrNoSource
			}
			return nil, 30 * time.Second, nil
		},
		Leads: func() bool { return wd.leads }, Every: 30 * time.Second, Now: func() time.Time { return wd.now },
		Audit: audit.New(audit.Options{Out: wd.audit})})
	return wd
}

// lookAt moves the clock to a moment and looks.
func (wd *world) lookAt(at time.Time) {
	wd.now = at
	wd.w.Look(context.Background())
}

// looks looks every 30 s from a moment to another.
func (wd *world) looks(from, to time.Time) {
	for at := from; !at.After(to); at = at.Add(30 * time.Second) {
		wd.lookAt(at)
	}
}

func (wd *world) warnings(t *testing.T, q Query) []Warning {
	t.Helper()
	list, err := wd.store.Warnings(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// On the simulated clock, a drop is raised within one scrape interval and
// one look of it, is told to its channels at once, opens its case and
// starts its diagnosis; it is still listed 29 minutes later, and gone at
// 30, its hold (MX-22, MX-21).
func TestAnEarlyWarningIsRaisedInTimeAndHolds(t *testing.T) {
	wd := newWorld(t)
	// The drop is scraped 20 s after the look before it.
	drop0 := t0.Add(-10 * time.Second)
	wd.prom.add(drop{obj: pod("executor-3", "w-07"), at: drop0, value: 3})
	wd.looks(t0.Add(-30*time.Second), t0.Add(3*time.Minute))
	list := wd.warnings(t, Query{At: wd.now})
	if len(list) != 1 {
		t.Fatalf("warnings: %d", len(list))
	}
	w := list[0]
	raised := w.Head().Began
	if d := raised.Sub(drop0); d < 0 || d > 30*time.Second+30*time.Second {
		t.Fatalf("raised %s after the drop, more than a scrape interval and a look", d)
	}
	if len(w.Firings) != 1 || w.Head().Value != 3 || w.Head().Case != "C-51" || w.State(wd.now) != StateWaiting {
		t.Fatalf("the warning: %+v", w.Head())
	}
	if !w.Head().HoldsUntil.Equal(raised.Add(30 * time.Minute)) {
		t.Fatalf("holds until %s", w.Head().HoldsUntil)
	}
	msgs := wd.notifier.messages()
	if len(msgs) != 1 || msgs[0].Path != "#/observability/anomalies/"+w.Head().ID || msgs[0].ClusterName != "lakehouse-prod" ||
		msgs[0].Sentence != "executor-3: fabric_connection_drops_total rose by 3 at 14:02 UTC." || len(msgs[0].Objects) != 1 ||
		msgs[0].Basis != "Followed by loss of the executor within 20 minutes in 80% of cases, as its author states; no past occurrence is scored yet." {
		t.Fatalf("the message: %+v", msgs)
	}
	if len(w.Told) != 1 || w.Told[0].ChannelID != "ch-1" {
		t.Fatalf("told: %+v", w.Told)
	}
	if len(wd.cases.in) != 1 || wd.cases.in[0].Key != "early-warning:c1/"+w.Head().ID || wd.cases.in[0].Severity != "error" || len(wd.cases.in[0].Checks) != 2 {
		t.Fatalf("the case: %+v", wd.cases.in)
	}
	if len(wd.diag) != 1 {
		t.Fatalf("diagnoses: %d", len(wd.diag))
	}
	ev := wd.diag[0]
	a, _ := ev.Data.(jobs.Alert)
	if ev.Kind != jobs.EventAlert || ev.Key != "early-warning:c1/"+w.Head().ID || ev.Severity != jobs.SeverityError || a.Kind != "early-warning" ||
		a.ObjectKind != "Pod" || a.Namespace != "analytics" || a.Name != "executor-3" || a.Key != "early-warning:"+w.Head().ID || a.Began.IsZero() || !a.Began.Equal(w.Head().Began) {
		t.Fatalf("the diagnosis' event: %+v", ev)
	}
	if !strings.Contains(wd.audit.String(), `"action":"early-warning.raise"`) || !strings.Contains(wd.audit.String(), "Lestrade (no AI)") {
		t.Fatalf("the audit log: %s", wd.audit.String())
	}
	// The window's later looks found the same drop: one firing, one of
	// each.
	if n := len(wd.store.Firings()); n != 1 {
		t.Fatalf("firings: %d", n)
	}
	wd.looks(wd.now.Add(30*time.Second), raised.Add(29*time.Minute))
	if list := wd.warnings(t, Query{At: raised.Add(29 * time.Minute)}); len(list) != 1 {
		t.Fatal("not listed 29 minutes later")
	}
	wd.lookAt(raised.Add(30 * time.Minute))
	if list := wd.warnings(t, Query{At: raised.Add(30 * time.Minute)}); len(list) != 0 {
		t.Fatal("still listed 30 minutes later")
	}
	w, _, _ = wd.store.Warning(context.Background(), w.Head().ID)
	if w.Head().Ended == nil || !w.Head().Ended.Equal(raised.Add(30*time.Minute)) || w.Head().EndedReason != EndedHold {
		t.Fatalf("its end: %+v", w.Head())
	}
	if len(wd.notifier.messages()) != 1 || len(wd.cases.in) != 1 || len(wd.diag) != 1 {
		t.Fatal("told, opened or diagnosed again")
	}
}

// The outcome ends a warning at once, and an acknowledgment does; a drop
// still in the window after either raises nothing again (MX-22).
func TestAnEarlyWarningEndsAtItsOutcomeOrAnAcknowledgment(t *testing.T) {
	wd := newWorld(t)
	p3, p4 := pod("executor-3", "w-07"), pod("executor-4", "w-08")
	wd.prom.add(drop{obj: p3, at: t0, value: 1})
	wd.lookAt(t0)
	wd.lookAt(t0.Add(30 * time.Second))
	list := wd.warnings(t, Query{At: wd.now})
	if len(list) != 1 {
		t.Fatalf("warnings: %d", len(list))
	}
	ack := list[0].Head().ID
	// Acknowledged (Observability › Anomalies ends it so).
	if ok, err := wd.store.End(context.Background(), ack, t0.Add(45*time.Second), EndedAcknowledged); err != nil || !ok {
		t.Fatal(err)
	}
	wd.looks(t0.Add(time.Minute), t0.Add(3*time.Minute))
	if list := wd.warnings(t, Query{At: wd.now}); len(list) != 0 {
		t.Fatalf("raised again after its acknowledgment: %+v", list)
	}
	// Another drop, whose executor restarts eleven minutes later.
	wd.prom.add(drop{obj: p4, at: t0.Add(10 * time.Minute), value: 2})
	wd.looks(t0.Add(10*time.Minute), t0.Add(20*time.Minute))
	list = wd.warnings(t, Query{At: wd.now})
	if len(list) != 1 || list[0].Head().Object.Name != "executor-4" {
		t.Fatalf("warnings: %+v", list)
	}
	wd.outcomes.set(p4, firetest.OutcomeRestarted, t0.Add(21*time.Minute))
	wd.lookAt(t0.Add(21*time.Minute + 10*time.Second))
	if list := wd.warnings(t, Query{At: wd.now}); len(list) != 0 {
		t.Fatal("still listed once its outcome was seen")
	}
	w, _, _ := wd.store.Warning(context.Background(), list[0].Head().ID)
	if w.State(wd.now) != StateOutcome || !w.Head().Ended.Equal(t0.Add(21*time.Minute)) || w.Head().Result != signatures.ResultFollowed {
		t.Fatalf("after its outcome: %s %+v", w.State(wd.now), w.Head())
	}
}

// A firing followed by a restart is followed; one followed by a Watson
// command and no restart is prevented; one followed by neither did not
// follow; one during a change counts for nothing and raises nothing.
// Each is counted on its version, once (MX-20).
func TestEachFiringIsGivenItsResult(t *testing.T) {
	wd := newWorld(t)
	followed, prevented, missed, during := pod("executor-1", "w-01"), pod("executor-2", "w-02"), pod("executor-3", "w-03"), pod("executor-4", "w-04")
	// Apart: different nodes, a different workload each, so four warnings.
	for i, o := range []*firetest.Object{&followed, &prevented, &missed, &during} {
		o.WorkloadName = fmt.Sprintf("engine-%d", i)
	}
	wd.planned.underway[objectText(during)] = planned.Change{Kind: planned.KindRollout, Words: "rollout of StatefulSet engine-3", On: during, Began: t0.Add(-time.Minute)}
	for _, o := range []firetest.Object{followed, prevented, missed, during} {
		wd.prom.add(drop{obj: o, at: t0, value: 1})
	}
	wd.lookAt(t0)
	if n := len(wd.store.Firings()); n != 4 {
		t.Fatalf("firings: %d", n)
	}
	if len(wd.notifier.messages()) != 3 || len(wd.cases.in) != 3 || len(wd.diag) != 3 {
		t.Fatalf("a firing during a change was raised: %d messages", len(wd.notifier.messages()))
	}
	wd.outcomes.set(followed, firetest.OutcomeRestarted, t0.Add(12*time.Minute))
	wd.planned.acted[objectText(prevented)] = planned.Change{Kind: planned.KindWatsonCommand, Ref: "card-7", Words: "a Watson command", Began: t0.Add(5 * time.Minute)}
	wd.looks(t0.Add(30*time.Second), t0.Add(21*time.Minute))
	got := map[string]Firing{}
	for _, f := range wd.store.Firings() {
		got[f.Object.Name] = f
	}
	if f := got["executor-1"]; f.Result != signatures.ResultFollowed || f.OutcomeSeenKind != firetest.OutcomeRestarted {
		t.Errorf("followed by a restart: %+v", f)
	}
	if f := got["executor-2"]; f.Result != signatures.ResultPrevented || f.ActedRef != "card-7" {
		t.Errorf("a Watson command and no restart: %+v", f)
	}
	if f := got["executor-3"]; f.Result != signatures.ResultNotFollowed {
		t.Errorf("neither: %+v", f)
	}
	if f := got["executor-4"]; f.Result != signatures.ResultDuringChange || f.Raised || !f.DuringChange || f.ChangeKind != planned.KindRollout || f.ChangeWords != "rollout of StatefulSet engine-3" {
		t.Errorf("during a change: %+v", f)
	}
	if c := wd.store.Version(fabVers.ID).Counts; c != (signatures.Counts{Followed: 1, Prevented: 1, NotFollowed: 1, DuringChange: 1}) {
		t.Fatalf("the counts: %+v", c)
	}
	// The recorded one is listed behind its filter.
	list := wd.warnings(t, Query{At: t0.Add(time.Minute), DuringChange: true})
	n := 0
	for _, w := range list {
		if w.State(t0.Add(time.Minute)) == StateRecorded {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("recorded during a change: %d", n)
	}
	// Now the counts say so.
	if b := Basis(wd.store.Version(fabVers.ID)); b != "Followed by loss of the executor within 20 minutes in 1 of 2 past occurrences. The author's stated figure is 80%." {
		t.Fatalf("the basis: %s", b)
	}
}

// One switch failing under forty executors: fourteen drops of one
// signature in one look and the next, on objects of one workload, are one
// early warning that lists them, one case, one message and one diagnosis
// (MX-23).
func TestFiringsOfOneSignatureOnOneWorkloadAreOneWarning(t *testing.T) {
	wd := newWorld(t)
	var objs []firetest.Object
	for i := range 14 {
		node := fmt.Sprintf("w-%02d", 1+i%5)
		if i < 11 {
			node = []string{"w-07", "w-08"}[i%2]
		}
		o := firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "analytics", Name: fmt.Sprintf("spark-executor-%02d", i), Node: node, WorkloadKind: "StatefulSet", WorkloadName: "spark-executor"}
		objs = append(objs, o)
		at := t0
		if i >= 10 {
			at = t0.Add(40 * time.Second) // the next look's
		}
		wd.prom.add(drop{obj: o, at: at, value: 1})
	}
	// One more, of another workload on another node, three minutes later:
	// a warning of its own.
	wd.prom.add(drop{obj: firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "batch", Name: "loader-0", Node: "w-20", WorkloadKind: "Deployment", WorkloadName: "loader"}, at: t0.Add(3 * time.Minute), value: 1})
	wd.looks(t0, t0.Add(2*time.Minute))
	list := wd.warnings(t, Query{At: wd.now})
	if len(list) != 1 || len(list[0].Firings) != 14 {
		t.Fatalf("warnings: %d, of %d firings", len(list), len(list[0].Firings))
	}
	if s := Sentence(list[0].Firings, fabVers); s != "fabric_connection_drops_total rose on 14 objects, 11 of them on nodes w-07 and w-08" {
		t.Fatalf("its sentence: %s", s)
	}
	if len(wd.notifier.messages()) != 1 || len(wd.cases.in) != 1 || len(wd.diag) != 1 {
		t.Fatalf("messages %d, cases %d, diagnoses %d", len(wd.notifier.messages()), len(wd.cases.in), len(wd.diag))
	}
	// The case and the message name the ten of the first look.
	if n := len(wd.cases.in[0].Objects); n != 10 || len(wd.notifier.messages()[0].Objects) != 10 {
		t.Fatalf("the case names %d objects", n)
	}
	wd.looks(t0.Add(150*time.Second), t0.Add(4*time.Minute))
	if list := wd.warnings(t, Query{At: wd.now}); len(list) != 2 {
		t.Fatalf("the other workload's drop: %d warnings", len(list))
	}
}

// A standby replica evaluates nothing: it reads no signature and asks no
// store (MX-21). A cluster the job does not cover is not looked at.
func TestAStandbyEvaluatesNothing(t *testing.T) {
	wd := newWorld(t)
	wd.prom.add(drop{obj: pod("executor-3", "w-07"), at: t0, value: 1})
	wd.leads = false
	wd.looks(t0, t0.Add(2*time.Minute))
	if wd.queried != 0 || wd.prom.asked != 0 || len(wd.store.Firings()) != 0 {
		t.Fatalf("a standby asked %d stores, evaluated %d times", wd.queried, wd.prom.asked)
	}
	wd.leads, wd.on = true, false
	wd.looks(t0, t0.Add(time.Minute))
	if wd.prom.asked != 0 || len(wd.store.Firings()) != 0 {
		t.Fatal("a cluster its paused job does not cover was evaluated")
	}
	wd.on = true
	wd.lookAt(t0.Add(90 * time.Second))
	if len(wd.store.Firings()) != 1 {
		t.Fatal("the leader with its job on raised nothing")
	}
}

// An exception for a signature on an object, its workload or its node
// keeps it from being raised there; one for another check does not; an
// exception that cannot be read keeps everything from being raised until
// it can (MX-25).
func TestAnExceptionKeepsAWarningFromBeingRaised(t *testing.T) {
	wd := newWorld(t)
	p3, other := pod("executor-3", "w-07"), firetest.Object{Cluster: "c1", Kind: "Pod", Namespace: "shop", Name: "web-1", Node: "w-01", WorkloadKind: "Deployment", WorkloadName: "web"}
	wd.exc = []lessons.Exception{
		{ID: "EX-1", Cluster: "c1", Check: "engine.fabric-drop", Resource: "analytics/StatefulSet/executor", Reason: "a known flaky fabric"},
		{ID: "EX-2", Cluster: "c1", Check: "pod.crashloop", Resource: "shop/Pod/web-1", Reason: "another check"},
		{ID: "EX-3", Cluster: "c1", Check: "engine.fabric-drop", Resource: "shop/Pod/web-1", Reason: "removed", RemovedAt: t0.Add(-time.Hour)},
	}
	wd.prom.add(drop{obj: p3, at: t0, value: 1}, drop{obj: other, at: t0, value: 1})
	wd.excErr = errors.New("the database is away")
	wd.lookAt(t0)
	if len(wd.store.Firings()) != 0 {
		t.Fatal("raised while the exceptions could not be read")
	}
	wd.excErr = nil
	wd.lookAt(t0.Add(30 * time.Second))
	f := wd.store.Firings()
	if len(f) != 1 || f[0].Object.Name != "web-1" {
		t.Fatalf("firings: %+v", f)
	}
	// One on the object itself, by its own name.
	wd.exc = append(wd.exc, lessons.Exception{ID: "EX-4", Cluster: "c1", Check: "Engine.Fabric-Drop", Resource: "shop/pod/web-1", Reason: "by hand"})
	wd.prom.add(drop{obj: other, at: t0.Add(10 * time.Minute), value: 1})
	wd.looks(t0.Add(10*time.Minute), t0.Add(11*time.Minute))
	if n := len(wd.store.Firings()); n != 1 {
		t.Fatalf("an exception on the object let it fire: %d", n)
	}
}

// A signature whose metric has no series says so for the cluster; a
// cluster with no source says that (MX-13's rows, kept by Lestrade).
func TestASignatureNotEvaluatedSaysWhy(t *testing.T) {
	wd := newWorld(t)
	wd.prom.noData = true
	wd.lookAt(t0)
	st, ok := wd.store.ClusterState(fabSig.ID, "c1")
	if !ok || st.State != signatures.ClusterNoSeries || !strings.Contains(st.Reason, "no series") {
		t.Fatalf("no data: %+v", st)
	}
	wd.source = false
	wd.lookAt(t0.Add(30 * time.Second))
	if st, _ := wd.store.ClusterState(fabSig.ID, "c1"); st.State != signatures.ClusterNoSource {
		t.Fatalf("no source: %+v", st)
	}
	wd.source, wd.prom.noData = true, false
	wd.lookAt(t0.Add(time.Minute))
	if st, _ := wd.store.ClusterState(fabSig.ID, "c1"); st.State != signatures.ClusterEvaluated {
		t.Fatalf("evaluated: %+v", st)
	}
	wd.prom.failing = errors.New("the store did not answer")
	wd.lookAt(t0.Add(90 * time.Second))
	if r := wd.w.Report(context.Background()); !strings.Contains(r, "engine.fabric-drop on c1") || !strings.Contains(r, "### Not evaluated") {
		t.Fatalf("the day's record: %s", r)
	}
}

// A pilot's firing is kept and scored, and raises nothing: no message, no
// case, no diagnosis, not listed (decision 5). A signature that warns
// during a change raises its warning naming the change.
func TestAPilotIsScoredSilentlyAndAWarnDuringAChangeNamesIt(t *testing.T) {
	pilot := signatures.Signature{ID: "0193a000-0000-7000-8000-0000000000p1", Check: "engine.pilot-drop", State: signatures.StatePilot}
	pv := fabVers
	pv.ID = "0193a000-0000-7000-8000-0000000000p2"
	warn := signatures.Signature{ID: "0193a000-0000-7000-8000-0000000000w1", Check: "engine.warn-drop", State: signatures.StateLive}
	wv := fabVers
	wv.ID, wv.DuringChange, wv.Severity = "0193a000-0000-7000-8000-0000000000w2", signatures.DuringWarn, "warning"
	wd := newWorld(t, signatures.Watched{Signature: pilot, Version: pv}, signatures.Watched{Signature: warn, Version: wv})
	p3 := pod("executor-3", "w-07")
	wd.planned.underway[objectText(p3)] = planned.Change{Kind: planned.KindNodeDraining, Words: "node w-07 draining", On: firetest.Object{Kind: "Node", Name: "w-07"}, OnNode: true}
	wd.prom.add(drop{obj: p3, at: t0, value: 1})
	wd.looks(t0, t0.Add(21*time.Minute))
	var pf, wf Firing
	for _, f := range wd.store.Firings() {
		if f.SignatureID == pilot.ID {
			pf = f
		} else {
			wf = f
		}
	}
	if !pf.Pilot || pf.Raised || pf.Result != signatures.ResultDuringChange && pf.Result != signatures.ResultNotFollowed {
		t.Fatalf("the pilot's firing: %+v", pf)
	}
	if !wf.Raised || !wf.DuringChange || wf.Result != signatures.ResultDuringChange {
		t.Fatalf("the warning during a change: %+v", wf)
	}
	msgs := wd.notifier.messages()
	if len(msgs) != 1 || msgs[0].Check != "engine.warn-drop" || msgs[0].Change != "node w-07 draining" || msgs[0].Severity != "warning" {
		t.Fatalf("messages: %+v", msgs)
	}
	if len(wd.cases.in) != 1 || len(wd.diag) != 1 || wd.diag[0].Severity != jobs.SeverityWarning {
		t.Fatal("the pilot opened a case or was diagnosed")
	}
	for _, w := range wd.warnings(t, Query{At: t0.Add(time.Minute), Ended: true, DuringChange: true}) {
		if w.Head().Pilot {
			t.Fatal("a pilot's firing is listed")
		}
	}
}

// A drop that goes on past the window is a new firing on the same object:
// it extends the warning's hold; one after a gap, once the warning has
// ended, raises a new warning.
func TestANewFiringOnTheSameObjectExtendsItsHold(t *testing.T) {
	wd := newWorld(t)
	p3 := pod("executor-3", "w-07")
	wd.prom.add(drop{obj: p3, at: t0, value: 1}, drop{obj: p3, at: t0.Add(100 * time.Second), value: 1}, drop{obj: p3, at: t0.Add(10 * time.Minute), value: 2})
	wd.looks(t0, t0.Add(12*time.Minute))
	list := wd.warnings(t, Query{At: wd.now})
	if len(list) != 1 || len(wd.store.Firings()) != 1 {
		t.Fatalf("warnings %d, firings %d", len(list), len(wd.store.Firings()))
	}
	if h := list[0].HoldsUntil(); !h.After(t0.Add(30 * time.Minute)) {
		t.Fatalf("the hold was not extended: %s", h)
	}
	if list := wd.warnings(t, Query{At: t0.Add(31 * time.Minute)}); len(list) != 1 {
		t.Fatal("not listed past the first hold")
	}
}
