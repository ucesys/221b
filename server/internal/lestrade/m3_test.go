package lestrade

import (
	"context"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lessons"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/sim/promsim"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// --- Phase 14 M3: the lanes, on the simulated Prometheus (MX-21, MX-24) ---
//
// The watch reads the simulator's store through the metrics client as the
// console wires it, and ties its series to their objects; the statistics
// (part A's), the cases, the snapshot and the judge (part E's) are
// stand-ins to the contract, which record what they were given.

// simQuerier is the simulated store with scenarios running from their
// zeros, read as the console itself.
func simQuerier(t *testing.T, clock *simClock, scenarios map[string]time.Time) firetest.Querier {
	t.Helper()
	_, q := simStore(t, clock.now, scenarios)
	return q
}

// simStore is the simulated store with its scenarios started, and the
// querier on it.
func simStore(t *testing.T, now func() time.Time, scenarios map[string]time.Time) (*promsim.Prometheus, firetest.Querier) {
	t.Helper()
	p, err := promsim.New(promsim.Options{Now: now})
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
	return p, firetest.Bind(metrics.NewClient(tr, metrics.Limits{}, nil, nil, now), sc)
}

// fakeTests are part A's tests: each fires for the objects and checks a
// test sets, with the finding it sets, and records its inputs.
type fakeTests struct {
	mu    sync.Mutex
	fire  map[string]func(in stats.Input) *stats.Finding // by test
	seen  []stats.Input
	calls int
}

func (f *fakeTests) set(test string, fn func(in stats.Input) *stats.Finding) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fire == nil {
		f.fire = map[string]func(stats.Input) *stats.Finding{}
	}
	f.fire[test] = fn
}

func (f *fakeTests) tests() map[string]stats.TestFunc {
	out := map[string]stats.TestFunc{}
	for _, k := range append(slices.Clone(firetest.ProfileTestDetectors), stats.FindingLeak) {
		out[k] = func(in stats.Input) stats.Result {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.calls++
			f.seen = append(f.seen, in)
			if fn := f.fire[k]; fn != nil {
				if fd := fn(in); fd != nil {
					return stats.Result{State: stats.Fired, Finding: fd}
				}
			}
			return stats.Result{State: stats.Fine}
		}
	}
	return out
}

func (f *fakeTests) inputs(check string) []stats.Input {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []stats.Input
	for _, in := range f.seen {
		if in.Check == check {
			out = append(out, in)
		}
	}
	return out
}

// on fires a test for one object's name and check.
func on(name, check string, fd stats.Finding) func(stats.Input) *stats.Finding {
	return func(in stats.Input) *stats.Finding {
		if in.Object.Name != name || in.Check != check {
			return nil
		}
		f := fd
		return &f
	}
}

// fakeObservations is part E's ObservationCases: the cases open on
// objects, and what it was asked.
type fakeObservations struct {
	mu     sync.Mutex
	open   map[string]string // object's name: case
	opened []casework.ObservationInput
	joined []casework.ObservationInput
	spans  []stats.Span
	// byWhom are who opened each anomaly's case (OpenForAnomaly, after M3).
	byWhom []casework.AnomalyOpener
}

func (o *fakeObservations) OpenForAnomaly(_ context.Context, in casework.ObservationInput, by casework.AnomalyOpener) (string, int, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, obj := range in.Objects {
		if c, ok := o.open[obj.Name]; ok {
			n, _ := caseNumberOf(c)
			return c, n, true, nil
		}
	}
	o.opened = append(o.opened, in)
	o.byWhom = append(o.byWhom, by)
	if o.open == nil {
		o.open = map[string]string{}
	}
	c := fmt.Sprintf("C-%d", 60+len(o.opened))
	o.open[in.Objects[0].Name] = c
	return c, 60 + len(o.opened), false, nil
}

func (o *fakeObservations) OpenForObservation(_ context.Context, in casework.ObservationInput) (string, int, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.opened = append(o.opened, in)
	for _, obj := range in.Objects {
		if c, ok := o.open[obj.Name]; ok {
			return c, 7, true, nil
		}
	}
	if o.open == nil {
		o.open = map[string]string{}
	}
	c := fmt.Sprintf("C-%d", 60+len(o.opened))
	o.open[in.Objects[0].Name] = c
	return c, 60 + len(o.opened), false, nil
}

func (o *fakeObservations) JoinOpen(_ context.Context, in casework.ObservationInput) (string, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, obj := range in.Objects {
		if c, ok := o.open[obj.Name]; ok {
			o.joined = append(o.joined, in)
			return c, true, nil
		}
	}
	return "", false, nil
}

func (o *fakeObservations) SpansOn(context.Context, string, time.Time, time.Time) (func(...firetest.Object) []stats.Span, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	spans := slices.Clone(o.spans)
	return func(...firetest.Object) []stats.Span { return slices.Clone(spans) }, nil
}

// fakeEvidence is part E's snapshot keeper.
type fakeEvidence struct {
	mu    sync.Mutex
	taken map[string][]casework.EvidenceChartInput
}

func (e *fakeEvidence) Snapshot(_ context.Context, _ firetest.Querier, caseKey string, charts []casework.EvidenceChartInput) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.taken == nil {
		e.taken = map[string][]casework.EvidenceChartInput{}
	}
	e.taken[caseKey] = append(e.taken[caseKey], charts...)
	return nil
}

// fakeVerdicts is part E's judge.
type fakeVerdicts struct {
	mu    sync.Mutex
	noted []string
	state string
}

func (v *fakeVerdicts) Note(_ context.Context, cluster, metric, help, typ string, at time.Time) (verdicts.Verdict, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.noted = append(v.noted, metric+" "+typ+" "+help)
	return verdicts.Verdict{ID: "00000000-0000-4000-8000-00000000fe01", Metric: metric, State: firstNonEmpty(v.state, verdicts.StateWaiting), FirstSeen: at}, nil
}

func (v *fakeVerdicts) Of(_ context.Context, metric string) (verdicts.Verdict, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return verdicts.Verdict{ID: "00000000-0000-4000-8000-00000000fe01", Metric: metric, State: firstNonEmpty(v.state, verdicts.StateWaiting)}, true, nil
}

// fakeHistory is the history of alerts.
type fakeHistory struct{ alerts []alerthistory.Alert }

func (h *fakeHistory) Active(_ context.Context, _ []string, at time.Time) ([]alerthistory.Alert, error) {
	var out []alerthistory.Alert
	for _, a := range h.alerts {
		if a.ActiveAt(at) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (h *fakeHistory) Between(_ context.Context, _ string, from, to time.Time) ([]alerthistory.Alert, error) {
	var out []alerthistory.Alert
	for _, a := range h.alerts {
		if a.Began.After(from) && !a.Began.After(to) {
			out = append(out, a)
		}
	}
	return out, nil
}

// m3 is a watch on one cluster over the simulator and the stand-ins.
type m3 struct {
	w        *Watch
	clock    *simClock
	store    *Memory
	profiles *profiles.Memory
	tests    *fakeTests
	cases    *fakeObservations
	evidence *fakeEvidence
	verdicts *fakeVerdicts
	history  *fakeHistory
	notifier *fakeNotifier
	planned  *fakePlanned
	lanes    []string
	leads    bool
	exc      []lessons.Exception
	asked    int
	mu       sync.Mutex
	diag     []jobs.Event
	// tri are the Anomaly triage job's events (after M3).
	tri []jobs.Event
}

func newM3(t *testing.T, at time.Time, scenarios map[string]time.Time, mod func(*Options)) *m3 {
	t.Helper()
	m := &m3{clock: &simClock{t: at}, store: NewMemory(), profiles: profiles.NewMemory(), tests: &fakeTests{}, cases: &fakeObservations{},
		evidence: &fakeEvidence{}, verdicts: &fakeVerdicts{}, history: &fakeHistory{}, notifier: &fakeNotifier{},
		planned: &fakePlanned{underway: map[string]planned.Change{}, acted: map[string]planned.Change{}}, lanes: Lanes, leads: true}
	q := simQuerier(t, m.clock, scenarios)
	o := Options{Store: m.store, Watchlist: m.store, Repo: m.store, Anomalies: m.store, Profiles: m.profiles, Evaluate: firetest.Evaluate,
		Tests: m.tests.tests(), ObservationCases: m.cases, Evidence: m.evidence, Verdicts: m.verdicts, History: m.history, Notifier: m.notifier,
		Planned: m.planned, Exceptions: func(context.Context) ([]lessons.Exception, error) { return m.exc, nil },
		Diagnose: func(ev jobs.Event) int { m.mu.Lock(); defer m.mu.Unlock(); m.diag = append(m.diag, ev); return 1 },
		Triage:   func(ev jobs.Event) int { m.mu.Lock(); defer m.mu.Unlock(); m.tri = append(m.tri, ev); return 1 },
		LanesOn: func(_ context.Context, kind, _ string) []string {
			m.mu.Lock()
			defer m.mu.Unlock()
			return slices.Clone(m.lanes)
		},
		Clusters: func() []Cluster { return []Cluster{{ID: "c1", Name: "lakehouse-prod"}} },
		Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) {
			m.mu.Lock()
			m.asked++
			m.mu.Unlock()
			return q, 30 * time.Second, nil
		},
		Leads: func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.leads }, Every: 30 * time.Second, Now: m.clock.now}
	if mod != nil {
		mod(&o)
	}
	m.w = New(o)
	return m
}

func (m *m3) diagnoses() []jobs.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.diag)
}

// triaged are the Anomaly triage job's events the watch fired.
func (m *m3) triaged() []jobs.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.tri)
}

func (m *m3) steadyAt(at time.Time) { m.clock.set(at); m.w.Steady(context.Background()) }
func (m *m3) slowAt(at time.Time)   { m.clock.set(at); m.w.Slow(context.Background()) }

func (m *m3) anomalies(kind string) []Anomaly {
	var out []Anomaly
	for _, a := range m.store.MemoryAnomalies() {
		if a.Kind == kind {
			out = append(out, a)
		}
	}
	return out
}

var leakEngine = firetest.Object{Cluster: "c1", Kind: "Deployment", Namespace: "analytics", Name: "query-engine"}

// shift is a level shift the stand-in finds.
// It was judged against a profile: one judged with too little history is
// not diagnosed (TestAnAnomalyJudgedWithoutAProfileIsNotDiagnosed).
var shift = stats.Finding{Detail: "memory working set moved from 2.1 GiB to 3.4 GiB", Basis: "median of 30 minutes against 4.0 × MAD of its profile", Value: 4.4e9, Baseline: 2.1e9,
	Profile: stats.ProfileOscillating}

// harmedShift is the shift on course to its limit within a week, a sign of
// harm that rates it medium (MX-60): an anomaly of low risk is not triaged.
var harmedShift = func() stats.Finding {
	f := shift
	f.Arrives = &stats.Span{From: t0.Add(72 * time.Hour), To: t0.Add(96 * time.Hour)}
	return f
}()

// An anomaly alone starts nothing: it is listed only behind Show
// unconfirmed, with no diagnosis, no case and no channel; nothing joins
// with no case open (MX-24, decision 17).
func TestAnAnomalyAloneStartsNothing(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(t0.Add(time.Hour))
	list := m.anomalies(AlertKindAnomaly)
	if len(list) != 1 {
		t.Fatalf("anomalies: %+v", list)
	}
	a := list[0]
	if a.Confirmed || a.Check != "workload.memory-floor" || !sameObject(a.Object, leakEngine) || a.Finding.Kind != stats.FindingLevelShift ||
		a.Sentence != "query-engine: memory working set moved from 2.1 GiB to 3.4 GiB." || a.Looks != 1 {
		t.Fatalf("the anomaly: %+v", a)
	}
	if a.Finding.Query == "" || !strings.Contains(a.Finding.Query, `pod=~"query-engine-`) {
		t.Fatalf("its query is not the object's as the catalogue writes it: %s", a.Finding.Query)
	}
	if d := m.diagnoses(); len(d) != 0 {
		t.Fatalf("diagnosed: %+v", d)
	}
	if len(m.cases.opened) != 0 || len(m.cases.joined) != 0 || len(m.notifier.messages()) != 0 || len(m.evidence.taken) != 0 {
		t.Fatalf("it started something: %d opened, %d joined, %d told, %d snapshots", len(m.cases.opened), len(m.cases.joined), len(m.notifier.messages()), len(m.evidence.taken))
	}
	ctx := context.Background()
	if shown, _ := m.store.Anomalies(ctx, AnomalyQuery{At: t0.Add(time.Hour)}); len(shown) != 0 {
		t.Fatalf("listed without Show unconfirmed: %+v", shown)
	}
	if shown, _ := m.store.Anomalies(ctx, AnomalyQuery{At: t0.Add(time.Hour), Unconfirmed: true}); len(shown) != 1 {
		t.Fatalf("not listed behind Show unconfirmed: %+v", shown)
	}
	// The workload's series were read as one: its pods pooled, each a peer.
	in := m.tests.inputs("workload.memory-floor")
	if len(in) == 0 || len(in[0].Points) == 0 || len(in[0].Peers) == 0 {
		t.Fatalf("the test's inputs: %+v", in)
	}
}

// With a second sign it is confirmed: an open alert on one of the
// workload's pods, or another metric's anomaly on it; confirmed with no
// case, it starts the Anomaly triage job, once, and no longer the Alert
// diagnosis job (decisions 18, 19; after M3, the owner, December 16,
// 2026).
func TestASecondSignConfirmsAnAnomaly(t *testing.T) {
	t.Run("an open pod alert", func(t *testing.T) {
		m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
		m.history.alerts = []alerthistory.Alert{{ID: "a1", Cluster: "c1", Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z",
			Severity: "failed", Reason: "OOMKilled", Began: t0.Add(50 * time.Minute), Seen: t0.Add(time.Hour)}}
		m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
		m.steadyAt(t0.Add(time.Hour))
		a := m.anomalies(AlertKindAnomaly)
		if len(a) != 1 || !a[0].Confirmed || a[0].ConfirmedBy != ConfirmedAlert || a[0].DiagnosisStarted != nil {
			t.Fatalf("the anomaly: %+v", a)
		}
		if d := m.diagnoses(); len(d) != 0 {
			t.Fatalf("an anomaly started the Alert diagnosis job: %+v", d)
		}
		d := m.triaged()
		if len(d) != 1 || d[0].Ref != AnomalyKey(AlertKindAnomaly, "c1", a[0].ID) || d[0].Kind != jobs.EventAnomaly || d[0].JobKind != jobs.KindAnomalyTriage {
			t.Fatalf("triages: %+v", d)
		}
		req, ok := d[0].Data.(jobs.TriageRequest)
		tr, found, _ := m.store.Triage(context.Background(), req.Triage)
		if !ok || req.Anomaly != a[0].ID || !found || tr.State != TriageAsked || tr.Mode != jobs.ModePilot {
			t.Fatalf("the triage: %+v %+v", d[0].Data, tr)
		}
		m.steadyAt(t0.Add(time.Hour + 5*time.Minute))
		if len(m.triaged()) != 1 || len(m.diagnoses()) != 0 || len(m.notifier.messages()) != 0 || len(m.cases.opened) != 0 {
			t.Fatal("started again, diagnosed, told a channel or opened a case")
		}
	})
	t.Run("another metric's anomaly", func(t *testing.T) {
		m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
		m.tests.set(stats.FindingLevelShift, func(in stats.Input) *stats.Finding {
			if in.Object.Name == "query-engine" && (in.Check == "workload.memory-floor" || in.Check == "workload.cpu") {
				f := harmedShift
				return &f
			}
			return nil
		})
		m.steadyAt(t0.Add(time.Hour))
		// The vCPU's series are not in the scenario: a second metric is the
		// threads' instead, which the scenario lacks too; so the store's
		// answer gives the memory alone, and the second sign is a second
		// look's other metric.
		if a := m.anomalies(AlertKindAnomaly); len(a) != 1 || a[0].Confirmed {
			t.Fatalf("one metric alone: %+v", a)
		}
		other := Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.restarts", Severity: "warning", Object: leakEngine,
			Finding: stats.Finding{Kind: stats.FindingRateAboveHistory, Metric: "kube_pod_container_status_restarts_total"}, Began: t0.Add(55 * time.Minute)}
		if _, _, err := m.store.RaiseAnomaly(context.Background(), other); err != nil {
			t.Fatal(err)
		}
		m.steadyAt(t0.Add(time.Hour + 5*time.Minute))
		var mem *Anomaly
		for _, a := range m.anomalies(AlertKindAnomaly) {
			if a.Check == "workload.memory-floor" {
				mem = &a
			}
		}
		if mem == nil || !mem.Confirmed || mem.ConfirmedBy != ConfirmedSecondMetric || len(m.triaged()) != 1 || len(m.diagnoses()) != 0 {
			t.Fatalf("the memory's anomaly: %+v; triages %d, diagnoses %d", mem, len(m.triaged()), len(m.diagnoses()))
		}
	})
	t.Run("it lasted", func(t *testing.T) {
		m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
		m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", harmedShift))
		for i, want := range []bool{false, false, true} {
			m.steadyAt(t0.Add(time.Hour + time.Duration(i)*5*time.Minute))
			a := m.anomalies(AlertKindAnomaly)
			if len(a) != 1 || a[0].Confirmed != want || a[0].Looks != i+1 {
				t.Fatalf("look %d: %+v", i+1, a)
			}
		}
		if a := m.anomalies(AlertKindAnomaly)[0]; a.ConfirmedBy != ConfirmedLasted || len(m.triaged()) != 1 || len(m.diagnoses()) != 0 {
			t.Fatalf("lasted: %+v", a)
		}
	})
}

// Whoever names the past cases an anomaly resembles hears of it once, when
// it is confirmed, and not before (MX-30).
func TestAConfirmedAnomalyIsComparedOnce(t *testing.T) {
	var heard []Anomaly
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) { o.Compare = func(a Anomaly) { heard = append(heard, a) } })
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", harmedShift))
	for i, want := range []int{0, 0, 1, 1} {
		m.steadyAt(t0.Add(time.Hour + time.Duration(i)*5*time.Minute))
		if len(heard) != want {
			t.Fatalf("look %d: heard %d times, want %d", i+1, len(heard), want)
		}
	}
	if a := heard[0]; !a.Confirmed || a.ID == "" || a.Object.Name != "query-engine" {
		t.Fatalf("what it heard: %+v", a)
	}
}

// With an open case on its object it joins that case at once, its
// snapshot taken there, and starts nothing more, confirmed or not
// (decision 19).
func TestAnAnomalyOnAnObjectWithAnOpenCaseJoinsIt(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m.cases.open = map[string]string{"query-engine": "C-12"}
	m.history.alerts = []alerthistory.Alert{{ID: "a1", Cluster: "c1", Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z",
		Severity: "failed", Began: t0.Add(50 * time.Minute), Seen: t0.Add(time.Hour)}}
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(t0.Add(time.Hour))
	a := m.anomalies(AlertKindAnomaly)
	if len(a) != 1 || a[0].Case != "C-12" || !a[0].CaseJoined || !a[0].Confirmed {
		t.Fatalf("the anomaly: %+v", a)
	}
	if len(m.cases.joined) != 1 || m.cases.joined[0].Key != AnomalyKey(AlertKindAnomaly, "c1", a[0].ID) || len(m.cases.opened) != 0 {
		t.Fatalf("joined %+v, opened %+v", m.cases.joined, m.cases.opened)
	}
	if d := m.diagnoses(); len(d) != 0 {
		t.Fatalf("diagnosed: %+v", d)
	}
	charts := m.evidence.taken["C-12"]
	if len(charts) != 1 || charts[0].Reason != casework.EvidenceAnomaly || charts[0].AlertHistoryID != a[0].ID || charts[0].Chart.Lines[0].Query != a[0].Finding.Query ||
		!charts[0].From.Equal(a[0].Finding.Onset.Add(-2*time.Hour)) || len(charts[0].Chart.Lines) != 2 {
		t.Fatalf("the snapshot: %+v", charts)
	}
	m.steadyAt(t0.Add(time.Hour + 5*time.Minute))
	if len(m.cases.joined) != 1 || len(m.diagnoses()) != 0 {
		t.Fatal("joined again, or started a diagnosis")
	}
}

// trendIn is a trend the stand-in finds, arriving at its limit in d.
func trendIn(d time.Duration, now time.Time) stats.Finding {
	limit := 8.0 * (1 << 30)
	perHour := 0.6 * (1 << 30)
	value := limit - perHour*d.Hours()
	return stats.Finding{Detail: "memory floor rising 0.6 GiB an hour", Basis: "6 of 6 periods rising; trend test passed, p 0.003",
		Value: value, Slope: &stats.Slope{PerHour: perHour, Low: perHour * 0.8, High: perHour * 1.2},
		Limit: &stats.Limit{Value: limit, Text: "the 8 GiB limit"}, Arrives: &stats.Span{From: now.Add(time.Duration(float64(d) / 1.2)), To: now.Add(time.Duration(float64(d) / 0.8))}}
}

// A trend arriving in 6 hours is raised at its second slow look in a row,
// with a case (P2) and its snapshot; one arriving in 3 days is not. Within the hour it becomes an
// error: the case is asked again as an error (P1), the channels are told
// once, and the diagnosis starts (MX-24, decision 20).
func TestATrendIsRaisedWithinADayAndBecomesAnErrorWithinTheHour(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0, "constant-break": t0.Add(24 * time.Hour)}, nil)
	now := t0.Add(time.Hour)
	arrive := map[string]time.Duration{"query-engine": 6 * time.Hour, "minio": 72 * time.Hour}
	m.tests.set(stats.FindingTrendToLimit, func(in stats.Input) *stats.Finding {
		d, ok := arrive[in.Object.Name]
		if !ok {
			return nil
		}
		f := trendIn(d, in.Now)
		return &f
	})
	// Its first look records it and raises nothing (decision 20, amended:
	// two slow looks in a row).
	m.slowAt(now)
	if list := m.anomalies(AlertKindTrend); len(list) != 1 || list[0].Confirmed || list[0].Looks != 1 || list[0].Case != "" {
		t.Fatalf("after one look: %+v", list)
	}
	if shown, _ := m.store.Anomalies(context.Background(), AnomalyQuery{At: now, Unconfirmed: true}); len(shown) != 0 {
		t.Fatalf("a trend of one look is listed: %+v", shown)
	}
	if len(m.cases.opened) != 0 || len(m.evidence.taken) != 0 {
		t.Fatal("a trend of one look opened a case or took a snapshot")
	}
	now = now.Add(30 * time.Minute)
	m.slowAt(now)
	list := m.anomalies(AlertKindTrend)
	if len(list) != 1 {
		t.Fatalf("trends: %+v", list)
	}
	tr := list[0]
	if !sameObject(tr.Object, leakEngine) || tr.Severity != "warning" || !tr.Confirmed || tr.Looks != 2 || tr.Case != "C-61" || tr.CaseJoined ||
		tr.Sentence != "query-engine: memory floor rising 0.6 GiB an hour." {
		t.Fatalf("the trend: %+v", tr)
	}
	if len(m.cases.opened) != 1 || m.cases.opened[0].Severity != "warning" || m.cases.opened[0].Kind != AlertKindTrend ||
		m.cases.opened[0].Key != AnomalyKey(AlertKindTrend, "c1", tr.ID) {
		t.Fatalf("its case: %+v", m.cases.opened)
	}
	if charts := m.evidence.taken["C-61"]; len(charts) != 1 || charts[0].Reason != casework.EvidenceTrend {
		t.Fatalf("its snapshot: %+v", charts)
	}
	if len(m.notifier.messages()) != 0 || len(m.diagnoses()) != 0 {
		t.Fatal("a warning-level trend told a channel or started a diagnosis")
	}
	// Within the hour: an error, the case P1, the channels told once, the
	// diagnosis started.
	arrive["query-engine"] = 40 * time.Minute
	m.slowAt(now.Add(30 * time.Minute))
	tr = m.anomalies(AlertKindTrend)[0]
	if tr.Severity != "error" || tr.DiagnosisStarted == nil || len(tr.Told) != 1 {
		t.Fatalf("within the hour: %+v", tr)
	}
	if last := m.cases.opened[len(m.cases.opened)-1]; len(m.cases.opened) != 2 || last.Severity != "error" {
		t.Fatalf("the case as an error: %+v", m.cases.opened)
	}
	msgs := m.notifier.messages()
	if len(msgs) != 1 || msgs[0].Severity != "error" || msgs[0].Path != "#/observability/anomalies/anomaly/"+tr.ID || msgs[0].Number != "A-1" || msgs[0].Check != "workload.memory-floor" {
		t.Fatalf("told: %+v", msgs)
	}
	if len(m.notifier.to[0]) != 0 {
		t.Fatalf("told named channels, not those switched on for early warnings: %v", m.notifier.to)
	}
	d := m.diagnoses()
	if len(d) != 1 || d[0].Severity != jobs.SeverityError || d[0].Key != AnomalyKey(AlertKindTrend, "c1", tr.ID) {
		t.Fatalf("diagnoses: %+v", d)
	}
	m.slowAt(now.Add(time.Hour))
	if len(m.notifier.messages()) != 1 || len(m.diagnoses()) != 1 {
		t.Fatal("told or diagnosed twice")
	}
	// It arrives: ended so.
	arrive["query-engine"] = 0
	m.slowAt(now.Add(90 * time.Minute))
	if tr := m.anomalies(AlertKindTrend)[0]; tr.Ended == nil || tr.EndedReason != AnomalyArrived {
		t.Fatalf("arrived: %+v", tr)
	}
}

// An anomaly ends returned after two steady looks back within its
// profile, a trend after two slow looks that no longer find it
// (decision 20).
func TestAnAnomalyAndATrendEndWhenNoLongerFound(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.tests.set(stats.FindingTrendToLimit, func(in stats.Input) *stats.Finding {
		if in.Object.Name != "query-engine" {
			return nil
		}
		f := trendIn(6*time.Hour, in.Now)
		return &f
	})
	at := t0.Add(time.Hour)
	m.steadyAt(at)
	m.slowAt(at)
	m.tests.set(stats.FindingLevelShift, nil)
	m.tests.set(stats.FindingTrendToLimit, nil)
	m.steadyAt(at.Add(5 * time.Minute))
	if a := m.anomalies(AlertKindAnomaly)[0]; a.Ended != nil {
		t.Fatalf("ended after one look: %+v", a)
	}
	m.steadyAt(at.Add(10 * time.Minute))
	if a := m.anomalies(AlertKindAnomaly)[0]; a.Ended == nil || a.EndedReason != AnomalyReturned {
		t.Fatalf("not returned after two looks: %+v", a)
	}
	m.slowAt(at.Add(30 * time.Minute))
	if tr := m.anomalies(AlertKindTrend)[0]; tr.Ended != nil {
		t.Fatalf("a trend ended after one look: %+v", tr)
	}
	m.slowAt(at.Add(time.Hour))
	if tr := m.anomalies(AlertKindTrend)[0]; tr.Ended == nil || tr.EndedReason != AnomalyReturned {
		t.Fatalf("a trend not returned after two looks: %+v", tr)
	}
}

// An exception on the workload for the check keeps an anomaly from being
// raised there; a change under way on it holds the tests' judgement
// (decisions 21, MX-25).
func TestExceptionsAndChangesHoldTheAnomalies(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.exc = []lessons.Exception{{ID: "EX-4", Cluster: "c1", Resource: "analytics/Deployment/query-engine", Check: "workload.memory-floor", Reason: "a cache that grows"}}
	m.steadyAt(t0.Add(time.Hour))
	if a := m.anomalies(AlertKindAnomaly); len(a) != 0 {
		t.Fatalf("raised under its exception: %+v", a)
	}
	m.exc = nil
	m.planned.underway[objectText(leakEngine)] = planned.Change{Kind: planned.KindRollout, Words: "the rollout of query-engine", On: leakEngine, Began: t0}
	m.steadyAt(t0.Add(time.Hour + 5*time.Minute))
	if a := m.anomalies(AlertKindAnomaly); len(a) != 0 {
		t.Fatalf("raised during a change: %+v", a)
	}
}

// After a change, the tests read only the data since it, and the finding
// names it (decision 21).
func TestAfterAChangeTheTestsReadOnlyTheDataSinceIt(t *testing.T) {
	change := profiles.ObjectSpan{Object: leakEngine, Span: stats.Span{From: t0.Add(-time.Minute), To: t0.Add(time.Minute), Reason: stats.SpanChange, Ref: "the rollout"}}
	m := newM3(t, t0.Add(3*time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.Changes = func(context.Context, firetest.Querier, string, time.Time, time.Time) ([]profiles.ObjectSpan, error) {
			return []profiles.ObjectSpan{change}, nil
		}
	})
	m.tests.set(stats.FindingLeak, on("query-engine", "workload.memory-floor", stats.Finding{Detail: "memory floor rising", Profile: stats.ProfileOscillating}))
	m.steadyAt(t0.Add(3 * time.Hour))
	in := m.tests.inputs("workload.memory-floor")
	if len(in) == 0 {
		t.Fatal("no test ran")
	}
	since := change.Span.To.Add(planned.Settle)
	for _, p := range in[0].Points {
		if p.T.Before(since) {
			t.Fatalf("a point from before the change's end: %s", p.T)
		}
	}
	if in[0].ChangeWords != "the rollout at 14:01 UTC" || len(in[0].Changes) != 1 {
		t.Fatalf("the change: %q %+v", in[0].ChangeWords, in[0].Changes)
	}
	if a := m.anomalies(AlertKindAnomaly); len(a) != 1 || a[0].Finding.CoincidesWith != "the rollout at 14:01 UTC" {
		t.Fatalf("the anomaly names no change: %+v", a)
	}
}

// With no AI provider, leak-after-rollout on the fake clock raises its
// trend through the slow lane, with part A's statistics: the nightly pass
// gives the workload its cycle (its pods pooled across the rollout), the
// slow lane reads its floors one a cycle since the rollout and its limit,
// the 8 GiB of its pods, and trend-to-limit finds the floor rising about
// 0.6 GiB an hour since the rollout;
// at its second slow look in a row the trend is raised (MX-21, MX-24).
func TestTheLeakRaisesItsTrendThroughTheSlowLane(t *testing.T) {
	m := newM3(t, t0.Add(3*time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		// The rollout at the zero, as part D's past changes read it from
		// kube-state-metrics (the scenario's generation 4 to 5).
		o.Changes = func(context.Context, firetest.Querier, string, time.Time, time.Time) ([]profiles.ObjectSpan, error) {
			return []profiles.ObjectSpan{{Object: leakEngine, Span: stats.Span{From: t0.Add(-30 * time.Second), To: t0, Reason: stats.SpanChange, Ref: "the rollout"}}}, nil
		}
	})
	ctx := context.Background()
	m.w.RunPass(ctx, Cluster{ID: "c1"})
	p, ok, err := m.profiles.Profile(ctx, "c1", "workload.memory-floor", "container_memory_working_set_bytes", leakEngine)
	if err != nil || !ok {
		t.Fatalf("the workload's profile: %v %v", ok, err)
	}
	if p.Kind != stats.ProfileTooLittleHistory || p.Cycle < 15*time.Minute || p.Cycle > 25*time.Minute || p.Limit == nil || p.Limit.Value != 8*(1<<30) {
		t.Fatalf("the workload's profile: kind %s, cycle %s, limit %+v", p.Kind, p.Cycle, p.Limit)
	}
	m.slowAt(t0.Add(3 * time.Hour))
	m.slowAt(t0.Add(3*time.Hour + 30*time.Minute))
	list := m.anomalies(AlertKindTrend)
	if len(list) != 1 || !list[0].Confirmed || !sameObject(list[0].Object, leakEngine) || list[0].Finding.Limit == nil || list[0].Finding.Limit.Value != 8*(1<<30) {
		t.Fatalf("trends: %+v", list)
	}
	tr := list[0]
	if s := tr.Finding.Slope.PerHour / (1 << 30); s < 0.5 || s > 0.7 {
		t.Fatalf("the slope: %.2f GiB an hour", s)
	}
	if tr.Severity != "warning" || tr.Finding.Arrives == nil || tr.Finding.Basis == "" {
		t.Fatalf("the trend: %+v; basis %q", tr, tr.Finding.Basis)
	}
	t.Logf("%s (%s)", tr.Sentence, tr.Finding.Basis)
	if len(m.diagnoses()) != 0 {
		t.Fatal("a warning-level trend started a diagnosis")
	}
}

// A cluster has more containers than one answer of the store may hold:
// asked over every namespace at once, the answer is cut before the leak's
// workload (1,200 other containers sort first). The lane then asks a
// namespace at a time, as the nightly pass does, and the leak is still
// raised at its second slow look. Seen in the browser run of the M3 join,
// where leak-day's executors were beyond the cut and never evaluated.
func TestTheLeakBeyondACutAnswerIsStillRaised(t *testing.T) {
	var asked int
	m := newM3(t, t0.Add(3*time.Hour), nil, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
		o.Changes = func(context.Context, firetest.Querier, string, time.Time, time.Time) ([]profiles.ObjectSpan, error) {
			return []profiles.ObjectSpan{{Object: leakEngine, Span: stats.Span{From: t0.Add(-30 * time.Second), To: t0, Reason: stats.SpanChange, Ref: "the rollout"}}}, nil
		}
		p, q := simStore(t, o.Now, map[string]time.Time{"leak-after-rollout": t0})
		crowd := make([]promsim.Generated, 1200)
		for i := range crowd {
			crowd[i] = promsim.Generated{Labels: map[string]string{"__name__": "container_memory_working_set_bytes", "namespace": "accounts",
				"pod": fmt.Sprintf("api-%04d", i), "container": "api", "job": "kubelet"}, From: t0.Add(-30 * time.Hour), Step: 30 * time.Second,
				Value: func(time.Time) (float64, bool) { return 1 << 28, true }}
		}
		p.AddGenerated("crowd", crowd, nil)
		o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			asked++
			return q, 30 * time.Second, nil
		}
	})
	ctx := context.Background()
	m.w.RunPass(ctx, Cluster{ID: "c1"})
	m.slowAt(t0.Add(3 * time.Hour))
	m.slowAt(t0.Add(3*time.Hour + 30*time.Minute))
	list := m.anomalies(AlertKindTrend)
	if len(list) != 1 || !sameObject(list[0].Object, leakEngine) {
		t.Fatalf("trends beyond the cut: %+v", list)
	}
	if asked == 0 {
		t.Fatal("the store was never asked")
	}
}

func fitSlope(ps []metrics.Point) float64 {
	n := float64(len(ps))
	var sx, sy, sxx, sxy float64
	for _, p := range ps {
		x := p.T.Sub(ps[0].T).Hours()
		sx, sy, sxx, sxy = sx+x, sy+p.V, sxx+x*x, sxy+x*p.V
	}
	return (n*sxy - sx*sy) / (n*sxx - sx*sx)
}

// A standby replica runs no lane, the nightly pass included; a lane not
// ticked in the job runs nothing (MX-21).
func TestAStandbyAndALaneSwitchedOffRunNothing(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.Classify = func([]metrics.Point, time.Duration, bool, []stats.Span, time.Time) stats.Profile {
			return stats.Profile{Kind: stats.ProfileNoisy}
		}
	})
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.leads = false
	ctx := context.Background()
	m.w.Look(ctx)
	m.w.Steady(ctx)
	m.w.Slow(ctx)
	m.w.Nightly(ctx)
	if m.asked != 0 || m.tests.calls != 0 {
		t.Fatalf("a standby asked the store %d times and ran %d tests", m.asked, m.tests.calls)
	}
	if n, last, _ := m.profiles.Watched(ctx, "c1"); n != 0 || last != nil {
		t.Fatalf("a standby ran the pass: %d %+v", n, last)
	}
	m.leads = true
	m.lanes = []string{LaneFast}
	m.w.Steady(ctx)
	m.w.Slow(ctx)
	m.w.Nightly(ctx)
	if m.tests.calls != 0 || len(m.anomalies(AlertKindAnomaly)) != 0 {
		t.Fatal("a lane switched off ran its tests")
	}
	if _, last, _ := m.profiles.Watched(ctx, "c1"); last != nil {
		t.Fatalf("the nightly lane switched off ran the pass: %+v", last)
	}
	// Ticked again, each runs.
	m.lanes = []string{LaneSteady, LaneNightly}
	m.w.Steady(ctx)
	if len(m.anomalies(AlertKindAnomaly)) != 1 {
		t.Fatal("the steady lane ticked ran nothing")
	}
	m.w.Nightly(ctx)
	if n, last, _ := m.profiles.Watched(ctx, "c1"); n == 0 || last == nil || last.State != profiles.PassDone {
		t.Fatalf("the nightly lane ticked ran no pass: %d %+v", n, last)
	}
	// Run again at once, it is not due.
	m.w.Nightly(ctx)
	if list, _ := m.profiles.Passes(ctx, "c1", 10); len(list) != 1 {
		t.Fatalf("passes: %d", len(list))
	}
}

// The nightly pass is due after the night's 03:30 when none ran since,
// and at once when the profiles are older than 26 hours (decision 13).
func TestTheNightlyPassIsDue(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no time zones here")
	}
	w := New(Options{Location: berlin})
	night := time.Date(2026, 12, 14, 3, 30, 0, 0, berlin)
	for _, c := range []struct {
		last, now time.Time
		due       bool
	}{
		{time.Time{}, night.Add(-5 * time.Hour), true},
		{night.Add(-25 * time.Hour), night.Add(-time.Minute), false},
		{night.Add(-25 * time.Hour), night, true},
		{night.Add(time.Minute), night.Add(10 * time.Hour), false},
		{night.Add(-29 * time.Hour), night.Add(-2 * time.Hour), true},
	} {
		if got := w.passDue(c.last, c.now); got != c.due {
			t.Errorf("last %s, now %s: due %v, want %v", c.last, c.now, got, c.due)
		}
	}
}

// The fast lane leaves a signature that fires after a time, and a
// profile-test one, to the steady lane, which evaluates the first with
// its HeldFor and the second through the statistics' test of its name,
// firing as any signature (decisions 32, 33).
func TestTheSteadyLaneEvaluatesItsSignatures(t *testing.T) {
	held := signatures.Watched{Signature: signatures.Signature{ID: "sig-held", Check: "workload.cpu-throttling-high", State: signatures.StateLive},
		Version: signatures.Version{ID: "ver-held", Detector: firetest.DetectorQuery, Condition: `rate(container_cpu_cfs_throttled_periods_total[5m]) > 0.25`,
			FiresAfter: 10 * time.Minute, Severity: "warning", Hold: 30 * time.Minute}}
	floor := signatures.Watched{Signature: signatures.Signature{ID: "sig-floor", Check: "engine.memory-leak", State: signatures.StateLive},
		Version: signatures.Version{ID: "ver-floor", Detector: firetest.DetectorRisingFloor, Metric: "container_memory_working_set_bytes",
			AppliesKind: "Deployment", Severity: "warning", Hold: 30 * time.Minute}}
	var specs []firetest.Spec
	var mu sync.Mutex
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.Evaluate = func(_ context.Context, _ firetest.Querier, spec firetest.Spec, at time.Time, _ time.Duration) (firetest.Verdict, error) {
			mu.Lock()
			specs = append(specs, spec)
			mu.Unlock()
			return firetest.Verdict{State: firetest.VerdictFine}, nil
		}
	})
	m.store.Watch(held.Signature, held.Version)
	m.store.Watch(floor.Signature, floor.Version)
	m.tests.set(stats.FindingRisingFloor, on("query-engine", "engine.memory-leak", stats.Finding{Detail: "floor rising", Value: 4e9}))
	m.clock.set(t0.Add(time.Hour))
	m.w.Look(context.Background())
	if len(specs) != 0 || m.tests.calls != 0 {
		t.Fatalf("the fast lane evaluated a steady signature: %+v, %d tests", specs, m.tests.calls)
	}
	m.steadyAt(t0.Add(time.Hour))
	if len(specs) != 1 || specs[0].Check != "workload.cpu-throttling-high" || specs[0].HeldFor != 10*time.Minute {
		t.Fatalf("the steady lane's specs: %+v", specs)
	}
	f := m.store.Firings()
	if len(f) != 1 || f[0].Check != "engine.memory-leak" || f[0].Object.Name != "query-engine" || f[0].Object.Kind != "Deployment" || !f[0].Raised {
		t.Fatalf("the profile test's firing: %+v", f)
	}
	if LaneOf(floor.Version) != LaneSteady || LaneOf(held.Version) != LaneSteady || LaneOf(fabVers) != LaneFast ||
		LaneOf(signatures.Version{Detector: firetest.DetectorTrendToLimit}) != LaneSlow {
		t.Fatal("the lanes of the signatures")
	}
}

// A watched namespace's constant series that breaks, with no signature
// on its metric, is an anomaly, unconfirmed, and the judge is told of it;
// a credible verdict confirms it (decisions 15, 18, 22).
func TestAConstantBreakIsToldToTheJudge(t *testing.T) {
	seed := func(m *m3) {
		v := 0.0
		minio := firetest.Object{Cluster: "c1", Kind: "StatefulSet", Namespace: "storage", Name: "minio"}
		if err := m.profiles.Upsert(context.Background(), []stats.Profile{{Object: minio, WatchedFor: stats.WatchedNamespace, Metric: "minio_heal_objects_errors_total",
			Query: `minio_heal_objects_errors_total{namespace="storage",pod=~"minio-[0-9]+"}`, Kind: stats.ProfileConstant, Constant: &v,
			HistoryStart: t0.Add(-48 * time.Hour), HistoryEnd: t0.Add(-time.Hour), ProfiledAt: t0.Add(-time.Hour)}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("waiting", func(t *testing.T) {
		m := newM3(t, t0.Add(time.Minute), map[string]time.Time{"constant-break": t0}, nil)
		seed(m)
		m.clock.set(t0.Add(time.Minute))
		m.w.Look(context.Background())
		a := m.anomalies(AlertKindAnomaly)
		if len(a) != 1 || a[0].Check != profiles.CheckConstantBreak || a[0].Confirmed || a[0].Object.Name != "minio" || a[0].Finding.Kind != stats.FindingConstantBreak ||
			a[0].VerdictID == "" || a[0].Finding.Detail != "minio_heal_objects_errors_total went from 0 to 1" {
			t.Fatalf("the break: %+v", a)
		}
		if len(m.verdicts.noted) != 1 || !strings.HasPrefix(m.verdicts.noted[0], "minio_heal_objects_errors_total") {
			t.Fatalf("the judge was told: %v", m.verdicts.noted)
		}
		if len(m.diagnoses()) != 0 {
			t.Fatal("an unconfirmed break started a diagnosis")
		}
		m.clock.set(t0.Add(90 * time.Second))
		m.w.Look(context.Background())
		if len(m.verdicts.noted) != 1 || len(m.anomalies(AlertKindAnomaly)) != 1 {
			t.Fatal("a second look of the same break told the judge again, or raised another")
		}
		// The verdict comes credible: confirmed by it; with nothing harmed it
		// is of low risk, and not triaged (MX-60).
		m.verdicts.state = verdicts.StateCredible
		m.clock.set(t0.Add(5 * time.Minute))
		m.w.Look(context.Background())
		if a := m.anomalies(AlertKindAnomaly)[0]; !a.Confirmed || a.ConfirmedBy != ConfirmedVerdict || a.Risk.Level != RiskLow || len(m.triaged()) != 0 || len(m.diagnoses()) != 0 {
			t.Fatalf("after a credible verdict: %+v", a)
		}
	})
	t.Run("the judge's answer comes later", func(t *testing.T) {
		m := newM3(t, t0.Add(time.Minute), map[string]time.Time{"constant-break": t0}, nil)
		seed(m)
		m.clock.set(t0.Add(time.Minute))
		m.w.Look(context.Background())
		if a := m.anomalies(AlertKindAnomaly); len(a) != 1 || a[0].Confirmed {
			t.Fatalf("waiting: %+v", a)
		}
		// Part E's judge hears a credible answer and calls the hook
		// (verdicts.Options.Confirm): the break of that metric is confirmed
		// by it, not triaged with nothing harmed (MX-60); another metric's
		// verdict confirms nothing.
		m.w.ConfirmVerdict(context.Background(), verdicts.Verdict{ID: "00000000-0000-4000-8000-00000000fe03", Metric: "another_total", State: verdicts.StateCredible})
		if a := m.anomalies(AlertKindAnomaly)[0]; a.Confirmed {
			t.Fatal("confirmed by another metric's verdict")
		}
		m.w.ConfirmVerdict(context.Background(), verdicts.Verdict{ID: "00000000-0000-4000-8000-00000000fe01", Metric: "minio_heal_objects_errors_total", State: verdicts.StateCredible})
		if a := m.anomalies(AlertKindAnomaly)[0]; !a.Confirmed || a.ConfirmedBy != ConfirmedVerdict || a.Risk.Level != RiskLow || len(m.triaged()) != 0 || len(m.diagnoses()) != 0 {
			t.Fatalf("after the hook: %+v", a)
		}
	})
	t.Run("covered by a signature", func(t *testing.T) {
		m := newM3(t, t0.Add(time.Minute), map[string]time.Time{"constant-break": t0}, nil)
		seed(m)
		m.store.Watch(signatures.Signature{ID: "sig-minio", Check: "storage.heal-errors", State: signatures.StateLive},
			signatures.Version{Detector: firetest.DetectorInvariantBreak, Metric: "minio_heal_objects_errors_total", Severity: "warning", Hold: 30 * time.Minute})
		m.clock.set(t0.Add(time.Minute))
		m.w.Look(context.Background())
		if a := m.anomalies(AlertKindAnomaly); len(a) != 0 || len(m.verdicts.noted) != 0 {
			t.Fatalf("a break a signature covers is an anomaly: %+v %v", a, m.verdicts.noted)
		}
		if f := m.store.Firings(); len(f) != 1 || f[0].Check != "storage.heal-errors" {
			t.Fatalf("the signature's firing: %+v", f)
		}
	})
}

// After OpenForEarlyWarning, an early warning's case keeps its snapshot:
// the signature's metric on its objects, from 20 minutes before (MX-28,
// decision 25).
func TestAnEarlyWarningsCaseKeepsItsSnapshot(t *testing.T) {
	wd := newWorld(t)
	ev := &fakeEvidence{}
	wd.w.o.Evidence = ev
	wd.prom.add(drop{obj: pod("executor-3", "w-07"), at: t0.Add(-10 * time.Second), value: 3})
	wd.looks(t0.Add(-30*time.Second), t0)
	charts := ev.taken["C-51"]
	if len(charts) != 1 || charts[0].Reason != casework.EvidenceEarlyWarning || charts[0].Chart.Lines[0].Query != `fabric_connection_drops_total{namespace="analytics", pod="executor-3"}` {
		t.Fatalf("the snapshot: %+v", charts)
	}
	if head := wd.store.Firings()[0]; charts[0].AlertHistoryID != head.ID || !charts[0].From.Equal(head.Began.Add(-20*time.Minute)) {
		t.Fatalf("its firing and window: %+v", charts[0])
	}
}

// Lestrade's kind offers its four lanes, and says what each runs.
func TestTheKindOffersTheLanes(t *testing.T) {
	k := New(Options{}).Kind()
	if !slices.Equal(k.Lanes, []string{LaneFast, LaneSteady, LaneSlow, LaneNightly}) {
		t.Fatalf("lanes: %v", k.Lanes)
	}
	for _, w := range []string{"fast, every 30 seconds", "steady, every 5 minutes", "slow, every 30 minutes", "nightly, the profiles", "no AI"} {
		if !strings.Contains(k.Does, w) {
			t.Errorf("Does says nothing of %q: %s", w, k.Does)
		}
	}
}

// A trend found at one slow look and not at the next is never raised: no
// case, no listing, no channel; it ends with nothing said (decision 20, as
// the lead amended it). Found again after a gap, it starts its looks anew.
func TestATrendFoundOnceIsNeverRaised(t *testing.T) {
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, nil)
	found := true
	m.tests.set(stats.FindingTrendToLimit, func(in stats.Input) *stats.Finding {
		if !found || in.Object.Name != "query-engine" {
			return nil
		}
		f := trendIn(30*time.Minute, in.Now) // an error, were it raised
		return &f
	})
	at := t0.Add(time.Hour)
	m.slowAt(at)
	found = false
	m.slowAt(at.Add(30 * time.Minute))
	m.slowAt(at.Add(time.Hour))
	list := m.anomalies(AlertKindTrend)
	if len(list) != 1 || list[0].Confirmed || list[0].Ended == nil || list[0].EndedReason != AnomalyReturned {
		t.Fatalf("the trend of one look: %+v", list)
	}
	if len(m.cases.opened) != 0 || len(m.notifier.messages()) != 0 || len(m.diagnoses()) != 0 || len(m.evidence.taken) != 0 {
		t.Fatal("a trend of one look started something")
	}
	if shown, _ := m.store.Anomalies(context.Background(), AnomalyQuery{At: at.Add(time.Hour), Ended: true, Unconfirmed: true}); len(shown) != 0 {
		t.Fatalf("listed: %+v", shown)
	}
	// Found at two looks in a row, it is raised; as an error, told and
	// diagnosed at once.
	found = true
	m.slowAt(at.Add(2 * time.Hour))
	m.slowAt(at.Add(2*time.Hour + 30*time.Minute))
	var raised *Anomaly
	for _, a := range m.anomalies(AlertKindTrend) {
		if a.Confirmed {
			raised = &a
		}
	}
	if raised == nil || raised.Severity != "error" || len(m.notifier.messages()) != 1 || len(m.diagnoses()) != 1 || len(m.cases.opened) != 1 {
		t.Fatalf("raised at two looks: %+v", raised)
	}
}

// A rising floor is confirmed by no sign before two slow looks' span: a
// pod alert at its first look does not confirm it (decision 20, amended).
func TestARisingFloorWaitsForTwoSlowLooks(t *testing.T) {
	// The catalogue's memory floor runs the leak test now (MX-63); a
	// rising floor is still a signature's metric's test, and the rule is
	// the same, so the item runs it here.
	m := newM3(t, t0.Add(time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.Catalogue = func() []profiles.Item {
			items := profiles.Catalogue()
			for i := range items {
				if items[i].Key == "workload.memory-floor" {
					items[i].Tests = append([]string{stats.FindingRisingFloor}, items[i].Tests...)
				}
			}
			return items
		}
	})
	m.history.alerts = []alerthistory.Alert{{ID: "a1", Cluster: "c1", Kind: "pod", ObjectKind: "Pod", Namespace: "analytics", Name: "query-engine-7c8b5-m9q4z",
		Severity: "failed", Began: t0.Add(50 * time.Minute), Seen: t0.Add(3 * time.Hour)}}
	m.tests.set(stats.FindingRisingFloor, on("query-engine", "workload.memory-floor", stats.Finding{Detail: "memory floor rising", Profile: stats.ProfileOscillating,
		Value: 4.4e9, Baseline: 2.1e9}))
	at := t0.Add(time.Hour)
	for i := 0; i < 6; i++ {
		m.steadyAt(at.Add(time.Duration(i) * 5 * time.Minute))
		if a := m.anomalies(AlertKindAnomaly); len(a) != 1 || a[0].Confirmed {
			t.Fatalf("look %d: %+v", i+1, a)
		}
	}
	m.steadyAt(at.Add(30 * time.Minute))
	if a := m.anomalies(AlertKindAnomaly); len(a) != 1 || !a[0].Confirmed || len(m.triaged()) != 1 || len(m.diagnoses()) != 0 {
		t.Fatalf("after two slow looks' span: %+v", a)
	}
}

// A trend's sentence is the statistics' detail where they give one, else
// the arrival as a range from now.
func TestATrendsWords(t *testing.T) {
	now := t0
	f := trendIn(6*time.Hour, now)
	f.Object = leakEngine
	if s := trendSentence(f, "Memory floor", 6*time.Hour, now); s != "query-engine: memory floor rising 0.6 GiB an hour." {
		t.Fatalf("with a detail: %s", s)
	}
	f.Detail = ""
	if s := trendSentence(f, "Memory floor", 6*time.Hour, now); s != "query-engine: memory floor on course to the 8 GiB limit; reaches it in 5 to 8 hours." {
		t.Fatalf("without: %s", s)
	}
	f.Arrives = &stats.Span{From: now.Add(5 * time.Minute), To: now.Add(55 * time.Minute)}
	if w := arrivalWords(f, 20*time.Minute, now); w != "within the hour" {
		t.Fatalf("within the hour: %s", w)
	}
	f.Arrives = &stats.Span{From: now.Add(70 * time.Minute), To: now.Add(100 * time.Minute)}
	if w := arrivalWords(f, 80*time.Minute, now); w != "in 70 to 100 minutes" {
		t.Fatalf("minutes: %s", w)
	}
	// One whose slope's range reaches 0 never arrives; one past its limit has.
	f.Slope.Low = -1
	if _, ok, _ := arrival(f); ok {
		t.Fatal("an unbounded trend arrives")
	}
	f.Value = f.Limit.Value
	if _, _, arrived := arrival(f); !arrived {
		t.Fatal("a trend at its limit has not arrived")
	}
}

// The backtest's hook replays a profile test at every step over the
// window, on each object the metric has, with the history replayed as its
// profile: the store is asked once a window, not once a step (decision 33).
func TestTheReplayOfAProfileTest(t *testing.T) {
	clock := &simClock{t: t0.Add(4 * time.Hour)}
	q := simQuerier(t, clock, map[string]time.Time{"leak-after-rollout": t0})
	ft := &fakeTests{}
	ft.set(stats.FindingRisingFloor, func(in stats.Input) *stats.Finding {
		if in.Profile == nil || len(in.Floors) == 0 || !in.Now.After(t0.Add(2*time.Hour)) {
			return nil
		}
		return &stats.Finding{Value: in.Floors[len(in.Floors)-1].V}
	})
	replay := ReplayProfileTests(ft.tests(), stats.Classify)
	spec := firetest.Spec{Check: "engine.memory-leak", Detector: firetest.DetectorRisingFloor, Metric: "container_memory_working_set_bytes", AppliesKind: "Deployment"}
	hits, err := replay(context.Background(), q, spec, t0, t0.Add(4*time.Hour), SteadyEvery, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// From 2 h after the zero, every 5 minutes to 4 h: 24 evaluations that fired.
	if len(hits) != 24 || !hits[0].At.Equal(t0.Add(2*time.Hour+5*time.Minute)) || hits[0].Object.Name != "query-engine" || hits[0].Object.Kind != "Deployment" {
		t.Fatalf("hits: %d %+v", len(hits), hits[:min(len(hits), 2)])
	}
	if ft.calls != 49 {
		t.Fatalf("evaluations: %d, want one a step", ft.calls)
	}
	if _, err := ReplayProfileTests(nil, nil)(context.Background(), q, spec, t0, t0.Add(time.Hour), SteadyEvery, 30*time.Second); err == nil {
		t.Fatal("a replay with no test wired")
	}
}
