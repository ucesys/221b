package learning

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/ai/prompttest"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/issues"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The world: the simulated store, the cases, the signatures and the
// jobs, with an agent that answers what a test tells it ---

type fakeCases map[int]casework.Completed

func (f fakeCases) Completed(_ context.Context, n int) (casework.Completed, bool, error) {
	c, ok := f[n]
	return c, ok, nil
}

type fakeAgents struct {
	mu      sync.Mutex
	answers []string
	tasks   []string
}

func (f *fakeAgents) next(task string) jobs.AgentResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tasks = append(f.tasks, task)
	a := f.answers[0]
	if len(f.answers) > 1 {
		f.answers = f.answers[1:]
	}
	return jobs.AgentResult{Text: a, Model: "m", CostUSD: 0.01}
}

func (f *fakeAgents) Run(_ context.Context, req jobs.AgentRequest) jobs.AgentResult {
	return f.next(req.Task)
}
func (f *fakeAgents) Complete(_ context.Context, req jobs.AgentRequest, system string) jobs.AgentResult {
	return f.next(system + "\n\n" + req.Task)
}
func (f *fakeAgents) Usable(string, string) string { return "" }

type world struct {
	s      *Service
	store  *Memory
	cases  fakeCases
	sigs   *signatures.Service
	jobs   *jobs.Service
	agents *fakeAgents
}

// newWorld is a console at a moment over the simulated store.
func newWorld(t *testing.T, now time.Time, scenarios map[string]time.Time) *world {
	t.Helper()
	client, scoper := simStore(t, now, scenarios)
	q := firetest.Bind(client, scoper)
	w := &world{store: NewMemory(), cases: fakeCases{}, agents: &fakeAgents{}}
	clock := func() time.Time { return now }
	w.sigs = signatures.New(signatures.Options{Store: signatures.NewMemory(), Now: clock, Bind: firetest.Bind,
		Backtest: firetest.BacktestOptions{ProfileTest: lestrade.ReplayProfileTests(stats.Tests, stats.Classify), Step: lestrade.SteadyEvery}.Backtest,
		Outcomes: func(q firetest.Querier, scrape time.Duration) firetest.Outcomes {
			return firetest.StoreOutcomes(q, scrape)
		},
		Reach: func(context.Context, string) (signatures.Reach, error) {
			return signatures.Reach{Client: client, Scoper: scoper, Scrape: 30 * time.Second, Keeps: 24 * time.Hour}, nil
		}})
	kinds := jobs.NewRegistry()
	w.jobs = jobs.New(jobs.Options{Kinds: kinds, Agents: w.agents, Now: clock, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clusters: func() []jobs.Cluster { return []jobs.Cluster{{ID: "c1", Name: "lakehouse-prod"}} }})
	t.Cleanup(w.jobs.Stop)
	w.s = New(Options{Store: w.store, Cases: w.cases, Signatures: w.sigs, Fire: w.jobs.Fire, Now: clock,
		Querier: func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return q, 30 * time.Second, nil
		}})
	kinds.Register(w.s.Kind())
	kinds.Register(w.s.CapacityKind())
	yes := true
	for _, k := range []string{jobs.KindSignature, jobs.KindCapacity} {
		if _, err := w.jobs.Update(context.Background(), k, jobs.Change{On: &yes}, jobs.Person{Email: "ada@example.com", SuperAdmin: true}); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

// leakCase is the seeded case, completed with its RCA.
func leakCase() casework.Completed {
	began := t0.Add(killedAt)
	return casework.Completed{Number: 41, Key: "C-41", Title: "engine-executor is killed for memory", Cluster: "c1",
		Object:  &casework.Object{Kind: "StatefulSet", Namespace: "analytics", Name: "engine-executor"},
		Outcome: issues.OutcomeFix, Created: t0.Add(-80 * time.Minute), Closed: t0,
		RCA: &casework.RCA{Case: "C-41", Cause: "Release 41 keeps every finished query's result in memory.", Fix: "Rolled back to revision 40.", Prevention: "Bound the result cache.",
			Began: &began, Category: "software-defect"}}
}

const goodAnswer = "The floor climbs from the release on.\n\n```json\n" + `{"suggest": true, "why": "", "mechanism": "Memory that is never given back raises the lowest point of each cycle. Once the floor nears the limit, the next peak passes it and the kernel kills the container.",
 "metric": "container_memory_working_set_bytes", "test": "rising-floor", "id": "engine.memory-not-released", "title": "The engine's memory floor keeps rising", "predicts": "an executor is killed for memory", "outcome": "oom-killed",
 "within": "8h", "severity": "warning", "checks": ["The release rolled out before the floor began to rise", "Whether every executor climbs: the load, not a leak"]}` + "\n```\n"

// MX-29: completing the seeded case with its RCA suggests a signature,
// with its backtest; a person's promotion starts its pilot.
func TestACompletedCaseSuggestsASignatureWithItsBacktest(t *testing.T) {
	// Three hours on, so that what the first warning said would follow
	// within 8 hours has had its time.
	w := newWorld(t, t0.Add(3*time.Hour), map[string]time.Time{"leak-day": t0})
	w.agents.answers = []string{goodAnswer}
	c := leakCase()
	w.cases[41] = c
	ctx := context.Background()
	w.s.Completed(ctx, c)
	w.jobs.Wait()
	w.sigs.Wait()
	list, err := w.sigs.Store().List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("%d signatures (%v), want the one suggested", len(list), err)
	}
	e := list[0]
	v := e.Newest()
	if !e.Waiting() || e.Signature.State != signatures.StateTest || e.Signature.OriginCase != "C-41" || !strings.Contains(e.Signature.Suggestion, "never given back") || e.Signature.SuggestionRun == "" {
		t.Errorf("the signature is %+v, want it backtested and waiting for a SuperAdmin", e.Signature)
	}
	if v.AppliesKind != "StatefulSet" || v.AppliesNamespace != "analytics" || v.Metric != "container_memory_working_set_bytes" || v.DuringChange != signatures.DuringRecord || len(v.Channels) != 0 || v.Within != 8*time.Hour {
		t.Errorf("its text is\n%s", v.Form)
	}
	if len(e.Backtests) != 1 || !e.Backtests[0].Finished() || e.Backtests[0].Fired != 1 || e.Backtests[0].Followed != 1 || e.Backtests[0].MedianLead < 3*time.Hour {
		t.Fatalf("its backtests are %+v, want one that warned of the leak hours before the kill", e.Backtests)
	}
	// Only one call, and a second completion asks nothing more.
	if len(w.agents.tasks) != 1 {
		t.Errorf("%d calls, want one", len(w.agents.tasks))
	}
	if _, err := w.jobs.RunNow(ctx, jobs.KindSignature, jobs.Person{Email: "ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	w.jobs.Wait()
	if len(w.agents.tasks) != 1 {
		t.Errorf("a case with its signature was asked about again")
	}
	if e, _, err = w.sigs.SetState(ctx, e.Signature.ID, signatures.StatePilot, "", "ada@example.com"); err != nil || e.Waiting() {
		t.Errorf("promoted: %+v (%v)", e.Signature, err)
	}
	if on, err := w.sigs.Store().List(ctx); err != nil || on[0].Signature.State != signatures.StatePilot || on[0].Signature.LiveVersionID == "" {
		t.Errorf("its pilot did not start: %+v (%v)", on, err)
	}
}

// What the agent answers is checked: a suggestion with no mechanism, or
// with a metric that did not move, is not made; asked once more, no more.
func TestASuggestionThatDoesNotCheckIsNotMade(t *testing.T) {
	none := "```json\n{\"suggest\": false, \"why\": \"The memory rose with the load.\"}\n```"
	for what, c := range map[string]struct {
		answers []string
		calls   int
		made    int
	}{
		"suggests none":          {[]string{none}, 1, 0},
		"no mechanism":           {[]string{strings.Replace(goodAnswer, "Memory that is never given back raises", "\", \"x\": \"", 1)}, 2, 0},
		"another metric":         {[]string{strings.ReplaceAll(goodAnswer, "container_memory_working_set_bytes", "go_goroutines")}, 2, 0},
		"no such test":           {[]string{strings.Replace(goodAnswer, "rising-floor", "magic", 1)}, 2, 0},
		"right when asked again": {[]string{"no block", goodAnswer}, 2, 1},
	} {
		w := newWorld(t, t0, map[string]time.Time{"leak-day": t0})
		w.agents.answers = c.answers
		w.cases[41] = leakCase()
		w.s.Completed(context.Background(), w.cases[41])
		w.jobs.Wait()
		w.sigs.Wait()
		list, _ := w.sigs.Store().List(context.Background())
		if len(list) != c.made || len(w.agents.tasks) != c.calls {
			t.Errorf("%s: %d signatures after %d calls, want %d after %d", what, len(list), len(w.agents.tasks), c.made, c.calls)
		}
	}
}

// Nothing is asked of a case whose failure shows nothing beforehand, or
// whose RCA does not say when it began; its fingerprint is kept all the
// same.
func TestWhatIsNotAskedAbout(t *testing.T) {
	for what, change := range map[string]func(*casework.Completed){
		"a deployment gone wrong": func(c *casework.Completed) { c.RCA.Category = "deployment" },
		"no category":             func(c *casework.Completed) { c.RCA.Category = "" },
		"no beginning":            func(c *casework.Completed) { c.RCA.Began = nil },
		"no RCA":                  func(c *casework.Completed) { c.RCA = nil },
	} {
		w := newWorld(t, t0, map[string]time.Time{"leak-day": t0})
		w.agents.answers = []string{goodAnswer}
		c := leakCase()
		change(&c)
		w.cases[41] = c
		w.s.Completed(context.Background(), c)
		w.jobs.Wait()
		if len(w.agents.tasks) != 0 {
			t.Errorf("%s: the agent was asked", what)
		}
		if f, _ := w.store.Fingerprints(context.Background(), "StatefulSet"); len(f) != 1 {
			t.Errorf("%s: %d fingerprints, want its own", what, len(f))
		}
	}
	// An object the catalogue has no metric of leaves none.
	w := newWorld(t, t0, nil)
	c := leakCase()
	c.Object = &casework.Object{Kind: "Ingress", Namespace: "shop", Name: "web"}
	w.s.Completed(context.Background(), c)
	if f, _ := w.store.Fingerprints(context.Background(), "StatefulSet", "Ingress"); len(f) != 0 {
		t.Errorf("an Ingress has the fingerprints %+v", f)
	}
}

// MX-30: the second run's anomaly names the first run's case, and no more
// once that case is open again.
func TestANewAnomalyNamesThePastCaseItResembles(t *testing.T) {
	ctx := context.Background()
	first := newWorld(t, t0, map[string]time.Time{"leak-day": t0})
	first.agents.answers = []string{goodAnswer}
	first.s.Completed(ctx, leakCase())
	first.jobs.Wait()
	prints, _ := first.store.Fingerprints(ctx, "StatefulSet")

	second := t0.Add(9 * 24 * time.Hour)
	w := newWorld(t, second.Add(-4*time.Hour), map[string]time.Time{"leak-day": second})
	w.cases[41] = leakCase()
	if err := w.store.PutFingerprint(ctx, prints[0]); err != nil {
		t.Fatal(err)
	}
	a := lestrade.Anomaly{ID: "a-1", Cluster: "c1", Object: firetest.Object{Kind: "Pod", Namespace: "analytics", Name: "engine-executor-2", WorkloadKind: "StatefulSet", WorkloadName: "engine-executor"}}
	rctx, stop := context.WithCancel(ctx)
	go w.s.Run(rctx)
	w.s.Anomaly(a)
	var got []PastCase
	for end := time.Now().Add(20 * time.Second); len(got) == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		got, _ = w.s.SimilarTo(ctx, "a-1")
	}
	stop()
	if len(got) != 1 || got[0].Case.Key != "C-41" || !slices.Equal(got[0].Shared, []string{"workload.memory-floor"}) {
		t.Fatalf("it resembles %+v, want C-41", got)
	}
	delete(w.cases, 41)
	if got, _ := w.s.SimilarTo(ctx, "a-1"); len(got) != 0 {
		t.Errorf("a case opened again is still named: %+v", got)
	}
	// The anomaly's own case is no past case.
	b := a
	b.ID, b.Case = "a-2", "C-41"
	if err := w.s.Compare(ctx, b); err != nil {
		t.Fatal(err)
	}
	if l, _ := w.store.SimilarOf(ctx, "a-2"); len(l) != 0 {
		t.Errorf("it resembles its own case: %+v", l)
	}
}

// MX-31: the job's run reports the disk and the workload, whether the
// Auditor answers or not.
func TestTheCapacityReviewsRun(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t, t0, map[string]time.Time{"capacity-week": t0})
	w.agents.answers = []string{"Grow data-ledger-0 before Friday.\n\n```json\n" + `{"findings": [{"severity": "warning", "check": "capacity.reaches-limit", "title": "data-ledger-0 is full in 3 days", "detail": "It grows 7 GiB a day.", "resource": "storage/PersistentVolumeClaim/data-ledger-0"}], "proposals": []}` + "\n```\n"}
	run := func() jobs.Run {
		t.Helper()
		b, err := w.jobs.RunNow(ctx, jobs.KindCapacity, jobs.Person{Email: "ada@example.com"})
		if err != nil {
			t.Fatal(err)
		}
		w.jobs.Wait()
		r, err := w.jobs.GetRun(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := run()
	for _, want := range []string{"PersistentVolumeClaim data-ledger-0 in storage", "in about 3 days", "Deployment report-builder in shop", "Grow data-ledger-0 before Friday."} {
		if !strings.Contains(r.Report, want) {
			t.Errorf("the report does not say %q:\n%s", want, r.Report)
		}
	}
	if r.Status != jobs.StatusOK || len(r.Findings) != 1 || r.Findings[0].Check != jobs.CheckCapacityTrend || r.Findings[0].Cluster != "c1" {
		t.Errorf("the run is %s with %+v (%s)", r.Status, r.Findings, r.Note)
	}
	kept, err := w.s.Capacity(ctx, []string{"c1"})
	if err != nil || len(kept) != 4 || kept[0].Object.Name != "data-ledger-0" || kept[0].RunKey != r.ID || kept[0].Pace() != "Space used, 7.0 GiB a day closer" {
		t.Errorf("kept %+v (%v)", kept, err)
	}
}

// What the two jobs ask, kept in the golden directory (P-3).
func TestGoldenPrompts(t *testing.T) {
	w := newWorld(t, t0, map[string]time.Time{"leak-day": t0})
	w.agents.answers = []string{goodAnswer}
	w.cases[41] = leakCase()
	w.s.Completed(context.Background(), w.cases[41])
	w.jobs.Wait()
	w.sigs.Wait()
	prompttest.Check(t, "job.signature-suggestion", w.agents.tasks[0])
	// The case that ships asks the same (PT-17).
	prompttest.Case(t, "base-troubleshooter-signature-1", w.agents.tasks[0])

	w = newWorld(t, t0, map[string]time.Time{"capacity-week": t0})
	w.agents.answers = []string{"Fine.\n\n```json\n{\"findings\": []}\n```"}
	if _, err := w.jobs.RunNow(context.Background(), jobs.KindCapacity, jobs.Person{Email: "ada@example.com"}); err != nil {
		t.Fatal(err)
	}
	w.jobs.Wait()
	prompttest.Check(t, "job.capacity-review", w.agents.tasks[0])
	prompttest.Case(t, "base-auditor-capacity-1", w.agents.tasks[0])
}

// The shipped case where nothing should be suggested asks as the job does:
// the metric rose with work that was done once.
func TestTheShippedCaseWithNoSignatureAsksAsTheJobDoes(t *testing.T) {
	began := time.Date(2027, 1, 12, 14, 0, 0, 0, time.UTC)
	c := casework.Completed{Number: 52, Key: "C-52", Title: "orders-api was killed for memory during the import", Cluster: "c1",
		Object: &casework.Object{Kind: "Deployment", Namespace: "shop", Name: "orders-api"}, Outcome: issues.OutcomeFix, Closed: began.Add(3 * time.Hour),
		RCA: &casework.RCA{Case: "C-52", Cause: "The one-time import of the old shop's orders built its closing report in memory in one step, which took more than the limit.",
			Fix: "The import had finished; its code was removed from the service.", Prevention: "None needed: the old shop is gone and nothing is left to import.", Began: &began, Category: "software-defect"}}
	f := Fingerprint{Number: 52, Cluster: "c1", Object: firetest.Object{Kind: "Deployment", Namespace: "shop", Name: "orders-api"}, ProblemBegan: began,
		Shifts: []Shift{{Check: "workload.cpu", Metric: "container_cpu_usage_seconds_total", Direction: Up, Began: began.Add(-2 * time.Hour), Before: 0.2, After: 1.4},
			{Check: "workload.memory-floor", Metric: "container_memory_working_set_bytes", Direction: Up, Began: began.Add(-time.Minute), Before: 400 << 20, After: 1 << 30}}}
	if why := whyNotSuggested(c, f); why != "" {
		t.Fatalf("the job would not ask: %s", why)
	}
	prompttest.Case(t, "base-troubleshooter-signature-2", suggestTask(SignatureTask, "lakehouse-prod", c, f, nil))
}

func TestSpansAndAmounts(t *testing.T) {
	for d, want := range map[time.Duration]string{45 * time.Minute: "45m", 7*time.Hour + 5*time.Minute: "7h", 80 * time.Hour: "3d", 0: "1m"} {
		if got := span(d); got != want {
			t.Errorf("%s is %s, want %s", d, got, want)
		}
	}
	for _, c := range []struct {
		v    float64
		unit string
		want string
	}{{3 << 30, "bytes", "3.0 GiB"}, {0.25, "ratio", "25%"}, {1.5, "vcpu", "1.50 vCPU"}, {12, "count", "12"}} {
		if got := amount(c.v, c.unit); got != c.want {
			t.Errorf("%v %s is %s, want %s", c.v, c.unit, got, c.want)
		}
	}
	for _, it := range profiles.Catalogue() {
		if leastMove(it) <= 0 {
			t.Errorf("%s has no least move", it.Key)
		}
	}
}

// waitingFix is a router with a fix of the review's that waits to be
// checked again.
type waitingFix struct{ in []jobs.RouteInput }

func (w *waitingFix) Route(_ context.Context, in jobs.RouteInput) jobs.RouteResult {
	w.in = append(w.in, in)
	return jobs.RouteResult{}
}

func (w *waitingFix) KeysInUse(_ context.Context, cluster string) ([]jobs.KeyInUse, error) {
	return []jobs.KeyInUse{{Key: jobs.Key{Cluster: cluster, Object: "storage/PersistentVolumeClaim/data-ledger-0", Check: jobs.CheckCapacityTrend}, What: "fix applied, re-check: C-7", Title: "data-ledger-0 is full in 3 days", Job: jobs.KindCapacity, Recheck: true}}, nil
}

// A review that finds nothing is what may verify a fix: the Auditor is
// asked about those that wait, and with none of them, not at all.
func TestAQuietReviewStillChecksTheFixesThatWait(t *testing.T) {
	ctx := context.Background()
	for _, waits := range []bool{false, true} {
		w := newWorld(t, t0, nil)
		w.s.o.Querier = func(context.Context, string) (firetest.Querier, time.Duration, error) {
			return madeUp(t, madePod("web", 0, -8, 0, 1, 0.7)), 30 * time.Second, nil
		}
		router := &waitingFix{}
		if waits {
			w.jobs.SetRouter(router)
		}
		w.agents.answers = []string{"It grows no more.\n\n```json\n" + `{"findings": [], "proposals": [], "rechecked": [{"check": "` + jobs.CheckCapacityTrend + `", "resource": "storage/PersistentVolumeClaim/data-ledger-0", "still": false, "evidence": "it was grown, and is 40% full"}]}` + "\n```\n"}
		b, err := w.jobs.RunNow(ctx, jobs.KindCapacity, jobs.Person{Email: "ada@example.com"})
		if err != nil {
			t.Fatal(err)
		}
		w.jobs.Wait()
		if r, err := w.jobs.GetRun(ctx, b.ID); err != nil || r.Status != jobs.StatusOK || len(r.Findings) != 0 {
			t.Errorf("the run: %s %+v %s (%v)", r.Status, r.Findings, r.Note, err)
		}
		if !waits {
			if len(w.agents.tasks) != 0 {
				t.Error("with nothing found and nothing waiting, the Auditor was asked")
			}
			continue
		}
		if len(w.agents.tasks) != 1 || !strings.Contains(w.agents.tasks[0], "C-7") {
			t.Fatalf("%d calls: %q", len(w.agents.tasks), w.agents.tasks)
		}
		if len(router.in) == 0 || len(router.in[0].Rechecked) != 1 {
			t.Errorf("routed: %+v", router.in)
		}
	}
}

// What a signature's test cannot judge is asked of nobody and refused when
// answered: a claim has no profile, a counter is watched by its rate, and
// a trend to a limit is raised without a signature.
func TestASuggestionIsOfWhatATestCanSee(t *testing.T) {
	c := leakCase()
	shift := func(check, metric string) Shift {
		return Shift{Check: check, Metric: metric, Direction: "up", Began: c.RCA.Began.Add(-4 * time.Hour)}
	}
	claim := Fingerprint{Object: firetest.Object{Kind: "PersistentVolumeClaim", Namespace: "storage", Name: "data-ledger-0"}, ProblemBegan: *c.RCA.Began,
		Shifts: []Shift{shift("volume.space", "kubelet_volume_stats_used_bytes")}}
	if why := whyNotSuggested(c, claim); why == "" {
		t.Error("a claim's case is asked about")
	}
	f := Fingerprint{Object: executor, ProblemBegan: *c.RCA.Began, Shifts: []Shift{shift("workload.cpu", "container_cpu_usage_seconds_total"), shift("workload.memory-floor", "container_memory_working_set_bytes")}}
	if why := whyNotSuggested(c, f); why != "" {
		t.Errorf("a workload's: %s", why)
	}
	for _, x := range []struct {
		metric, test string
		made         bool
	}{
		{"container_memory_working_set_bytes", "rising-floor", true},
		{"container_memory_working_set_bytes", "trend-to-limit", false},
		{"container_memory_working_set_bytes", "rate-above-history", false},
		{"container_cpu_usage_seconds_total", "level-shift", false},
		{"container_cpu_usage_seconds_total", "rate-above-history", true},
	} {
		answer := strings.ReplaceAll(strings.Replace(goodAnswer, "rising-floor", x.test, 1), "container_memory_working_set_bytes", x.metric)
		if _, form, why := readSuggestion(answer, c, f); (form != "" && why == "") != x.made {
			t.Errorf("%s on %s: made %v (%s)", x.test, x.metric, form != "", why)
		}
	}
}

// With an application's metrics hidden from AI, the Auditor is told what
// fills up and no figure of it; what the kubelet measures is told whole.
func TestTheAuditorIsToldNoHiddenFigure(t *testing.T) {
	open := CapacityFinding{Kind: CapacityTrend, Object: executor, Check: "workload.open-files", Now: 812, Against: 1024, Detail: "Open files grows about 77 a day, from 812 now"}
	floor := CapacityFinding{Kind: CapacityTrend, Object: executor, Check: "workload.memory-floor", Detail: "Memory floor grows about 1.0 GiB a day"}
	if it, ok := itemOf(open.Check); !ok || it.AppMetric == "" {
		t.Fatalf("%s is no metric an application may export", open.Check)
	}
	if got := hiddenLine(open); strings.ContainsAny(strings.ReplaceAll(got, executor.Name, ""), "0123456789") || !strings.Contains(got, executor.Name) {
		t.Errorf("it says %q", got)
	}
	if got := hiddenLine(floor); got != lineOf(floor) {
		t.Errorf("the kubelet's own is hidden: %q", got)
	}
}
