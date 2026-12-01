package automation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kv"
)

// factsExec is the nodes of a test of the job: it keeps who asked each,
// as whom, and answers from down.
type factsExec struct {
	mu            sync.Mutex
	asked         []string
	keyIDs        map[string]bool
	asRoot        bool
	down          map[string]string
	running, peak int
	slow          time.Duration
}

func (f *factsExec) Exec(_ context.Context, cluster, node, keyID, _ string, asNobody bool, stdin io.Reader, out io.Writer) (int, error) {
	script, _ := io.ReadAll(stdin)
	f.mu.Lock()
	f.asked = append(f.asked, cluster+"/"+node)
	if f.keyIDs == nil {
		f.keyIDs = map[string]bool{}
	}
	f.keyIDs[keyID] = true
	f.asRoot = f.asRoot || !asNobody || string(script) != FactsScript
	f.running++
	f.peak = max(f.peak, f.running)
	why := f.down[node]
	f.mu.Unlock()
	time.Sleep(f.slow)
	f.mu.Lock()
	f.running--
	f.mu.Unlock()
	if why != "" {
		return -1, errors.New(why)
	}
	_, _ = io.WriteString(out, "os.family=debian\n")
	return 0, nil
}

// factsWorld is the job Node facts with its store and its replicas.
type factsWorld struct {
	exec    *factsExec
	store   *Store
	job     FactsJob
	audit   *bytes.Buffer
	now     time.Time
	mu      sync.Mutex
	off     string
	targets map[string][]FactsTarget
	fails   map[string]error
	records kv.Backend
}

func newFactsWorld(t *testing.T) *factsWorld {
	t.Helper()
	w := &factsWorld{exec: &factsExec{down: map[string]string{}}, audit: &bytes.Buffer{}, now: time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC), records: &kv.Memory{},
		targets: map[string][]FactsTarget{}, fails: map[string]error{}}
	e, st := stubEngine(w.exec, nil, nil)
	e.opts.FactsParallel = func() int { return 3 }
	w.store = st
	w.job = FactsJob{Engine: e, Off: func() string { return w.off }, Audit: audit.New(audit.Options{Out: w.audit}),
		Targets: func(_ context.Context, cluster string) ([]FactsTarget, error) {
			return w.targets[cluster], w.fails[cluster]
		}}
	return w
}

// replica is a console's jobs over the same records.
func (w *factsWorld) replica(t *testing.T) *jobs.Service {
	t.Helper()
	kinds := jobs.NewRegistry()
	kinds.Register(w.job.Kind())
	s := jobs.New(jobs.Options{Backend: w.records, Kinds: kinds, Audit: w.job.Audit, Logger: slog.New(slog.DiscardHandler),
		Now: func() time.Time {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.now
		},
		Clusters: func() []jobs.Cluster { return []jobs.Cluster{{ID: "local", Name: "home"}, {ID: "edge", Name: "edge"}} }})
	t.Cleanup(s.Stop)
	return s
}

func (w *factsWorld) set(now time.Time) {
	w.mu.Lock()
	w.now = now
	w.mu.Unlock()
}

var (
	factsAdmin  = jobs.Person{Subject: "ada", Email: "ada@example.com", SuperAdmin: true}
	factsEditor = jobs.Person{Subject: "vic", Email: "vic@example.com"}
)

// now runs the job by hand, as a SuperAdmin, and returns its run.
func (w *factsWorld) run(t *testing.T, s *jobs.Service) jobs.Run {
	t.Helper()
	b, err := s.RunNow(context.Background(), KindFacts, factsAdmin)
	if err != nil {
		t.Fatal(err)
	}
	s.Wait()
	r, err := s.GetRun(context.Background(), b.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Node facts is a job like the others: off at first, every day at 04:00,
// with no agent, findings or budget, one of its kind. Turning it on, its
// schedule, its clusters and Run now take a SuperAdmin, and a job editor
// may pause it (owner-44).
func TestNodeFactsIsOffUntilASuperAdminTurnsItOn(t *testing.T) {
	w := newFactsWorld(t)
	w.targets["local"] = []FactsTarget{{Name: "a"}}
	s := w.replica(t)
	ctx := context.Background()
	v, err := s.Get(ctx, KindFacts)
	if err != nil {
		t.Fatal(err)
	}
	if v.On || v.NextText != "Paused" || v.WhenText != "Every day at 04:00, UTC" || v.Agent != "" || v.Budget != (jobs.Budget{}) || !v.SuperAdmin || !v.NoAI || !v.Manual || v.Covers("edge") != true {
		t.Fatalf("at first: %+v", v)
	}
	w.set(w.now.Add(4 * time.Hour))
	s.Tick(ctx)
	s.Wait()
	yes, no := true, false
	if _, err := s.Update(ctx, KindFacts, jobs.Change{On: &yes}, factsEditor); !errors.Is(err, jobs.ErrDenied) {
		t.Fatalf("a job editor turned it on: %v", err)
	}
	if _, err := s.RunNow(ctx, KindFacts, factsEditor); !errors.Is(err, jobs.ErrDenied) {
		t.Fatalf("a job editor ran it: %v", err)
	}
	if _, err := s.Add(ctx, KindFacts, factsAdmin); !errors.Is(err, jobs.ErrInvalid) {
		t.Fatalf("another one was added: %v", err)
	}
	s.Wait()
	if len(w.exec.asked) != 0 {
		t.Fatalf("nodes were asked: %v", w.exec.asked)
	}
	if _, err := s.Update(ctx, KindFacts, jobs.Change{On: &yes}, factsAdmin); err != nil {
		t.Fatal(err)
	}
	if v, err := s.Update(ctx, KindFacts, jobs.Change{On: &no}, factsEditor); err != nil || v.On {
		t.Fatalf("a job editor could not pause it: %v", err)
	}
	if _, err := s.Update(ctx, KindFacts, jobs.Change{On: &yes}, factsEditor); !errors.Is(err, jobs.ErrDenied) {
		t.Fatalf("a job editor turned it on again: %v", err)
	}
	if !strings.Contains(w.audit.String(), "state paused → on") || !strings.Contains(w.audit.String(), "Only a SuperAdmin turns Node facts on") {
		t.Fatalf("audit: %s", w.audit)
	}
}

// A run reads every paired node and host of the clusters it covers, as
// nobody, a few at a time, the ones never read too. It skips those that
// are away, and some not answering does not fail it; those keep the facts
// read before. Its report, its run and the audit log say which, and the
// SSH key ID names the job and its run (owner-44).
func TestNodeFactsReadsThePairedNodes(t *testing.T) {
	w := newFactsWorld(t)
	ctx := context.Background()
	if _, err := w.job.Engine.CollectFacts(ctx, "local", []string{"down"}, Who{Name: "Ann"}); err != nil {
		t.Fatal(err)
	}
	w.exec.asked, w.exec.keyIDs = nil, nil
	w.exec.slow = 5 * time.Millisecond
	w.exec.down["down"] = "dial tcp 10.0.0.9:22:\n  connection refused"
	w.targets["local"] = []FactsTarget{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"}, {Name: "down"}, {Name: "sleepy", Skip: "asleep (nodepower/status: asleep)"}}
	w.targets["edge"] = []FactsTarget{{Name: "box"}, {Name: "cut", Skip: "not ready"}}
	r := w.run(t, w.replica(t))
	if r.Status != jobs.StatusOK || !r.NoFindings || len(r.Findings)+len(r.Proposals) != 0 || r.CostUSD != 0 || r.Trigger.BySubject != "ada" {
		t.Fatalf("run: %+v", r)
	}
	for _, want := range []string{"6 read, 2 skipped, 1 did not answer", "### home", "**Read:** a, b, c, d, e\n", "- down: dial tcp 10.0.0.9:22: connection refused\n", "- sleepy: asleep (nodepower/status: asleep)\n",
		"### edge", "**Read:** box\n", "- cut: not ready"} {
		if !strings.Contains(r.Report, want) {
			t.Errorf("the report lacks %q:\n%s", want, r.Report)
		}
	}
	if len(r.Facts) != 3 || r.Facts[0].Text != "6 nodes and hosts" || r.Facts[2].Text != "1 node or host" {
		t.Errorf("the run's counts: %+v", r.Facts)
	}
	if len(w.exec.asked) != 7 || w.exec.asRoot || w.exec.peak > 3 || strings.Contains(strings.Join(w.exec.asked, " "), "sleepy") {
		t.Errorf("asked %v, as another user than nobody: %v, %d at once", w.exec.asked, w.exec.asRoot, w.exec.peak)
	}
	if want := "job node-facts " + r.ID + " via 221B automation facts"; len(w.exec.keyIDs) != 1 || !w.exec.keyIDs[want] {
		t.Errorf("key IDs %v, want %q", w.exec.keyIDs, want)
	}
	local, _ := w.store.Facts(ctx, "local")
	if len(local) != 6 {
		t.Fatalf("kept: %+v", local)
	}
	for _, f := range local {
		if f.Facts["os.family"] != "debian" || (f.Error != "") != (f.Node == "down") {
			t.Errorf("kept: %+v", f)
		}
	}
	for _, want := range []string{`"action":"automation.run"`, `"job node-facts"`, "for the job Node facts, " + r.ID + " (Run now by ada@example.com)", "a, b, c, d, e answered, down did not", `"cluster":"edge"`, `"action":"job.run"`} {
		if !strings.Contains(w.audit.String(), want) {
			t.Errorf("the audit log lacks %q: %s", want, w.audit)
		}
	}
}

// Two replicas that both think they lead read the nodes once for each
// time (JB-06).
func TestNodeFactsRunsOnceOnTwoReplicas(t *testing.T) {
	w := newFactsWorld(t)
	w.targets["local"] = []FactsTarget{{Name: "a"}, {Name: "b"}}
	one, two := w.replica(t), w.replica(t)
	ctx := context.Background()
	yes := true
	if _, err := one.Update(ctx, KindFacts, jobs.Change{On: &yes}, factsAdmin); err != nil {
		t.Fatal(err)
	}
	for day := range 2 {
		w.set(time.Date(2026, 11, 30+day, 4, 0, 30, 0, time.UTC))
		var wg sync.WaitGroup
		for _, s := range []*jobs.Service{one, two, one, two} {
			wg.Go(func() { s.Tick(ctx) })
		}
		wg.Wait()
		one.Wait()
		two.Wait()
		if n := len(w.exec.asked); n != 2*(day+1) {
			t.Fatalf("after %d times the two nodes were asked %d times", day+1, n)
		}
	}
}

// Each limit that keeps Automation from the nodes keeps the job from them
// too: it reads nothing, and the run says why. A run whose every node
// failed, or whose pairings cannot be read, fails as well.
func TestNodeFactsSaysWhyItReadNothing(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(w *factsWorld)
		status string
		note   string
	}{
		"SSH off":        {func(w *factsWorld) { w.off = "Automation runs over SSH, which is off (toolbox.ssh.enabled)." }, jobs.StatusFailed, "toolbox.ssh.enabled"},
		"Automation off": {func(w *factsWorld) { w.job.Engine = nil }, jobs.StatusFailed, "Automation is off on this console"},
		"all skipped": {func(w *factsWorld) {
			w.targets["local"] = []FactsTarget{{Name: "a", Skip: "10.0.0.9 is outside networkPolicy.nodeCIDRs: add 10.0.0.9/32 to it"}}
		}, jobs.StatusOK, ""},
		"none paired": {func(w *factsWorld) { w.targets["local"] = nil }, jobs.StatusOK, ""},
		"pairings": {func(w *factsWorld) {
			w.fails["local"], w.fails["edge"] = errors.New("its pairings could not be read"), errors.New("no connection")
		}, jobs.StatusFailed, "home: its pairings could not be read"},
		"one's fail":   {func(w *factsWorld) { w.fails["edge"] = errors.New("no connection") }, jobs.StatusOK, "edge: no connection"},
		"none answers": {func(w *factsWorld) { w.exec.down["a"] = "refused" }, jobs.StatusFailed, "none of the 1 nodes and hosts asked answered"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newFactsWorld(t)
			w.targets["local"] = []FactsTarget{{Name: "a"}}
			c.set(w)
			r := w.run(t, w.replica(t))
			if r.Status != c.status || !strings.Contains(r.Note, c.note) {
				t.Errorf("%s, %q", r.Status, r.Note)
			}
			asked := len(w.exec.asked)
			switch name {
			case "one's fail":
				if asked != 1 || len(r.FailedClusters) != 1 || r.FailedClusters[0] != "edge" {
					t.Errorf("asked %d, failed %v", asked, r.FailedClusters)
				}
			case "none answers":
				if asked != 1 || !strings.Contains(r.Report, "- a: refused") {
					t.Errorf("asked %d: %s", asked, r.Report)
				}
			case "all skipped":
				if asked != 0 || !strings.Contains(r.Report, "- a: 10.0.0.9 is outside networkPolicy.nodeCIDRs") {
					t.Errorf("asked %d: %s", asked, r.Report)
				}
			default:
				if asked != 0 || r.Report == "" {
					t.Errorf("asked %d: %s", asked, r.Report)
				}
			}
		})
	}
}

// A run a person cancels says nothing of the nodes it was asking: their
// facts stay as they were, with no failure beside them.
func TestACancelledNodeFactsRunKeepsWhatWasKnown(t *testing.T) {
	w := newFactsWorld(t)
	ctx := context.Background()
	if _, err := w.job.Engine.CollectFacts(ctx, "local", []string{"a"}, Who{Name: "Ann"}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	e, _ := stubEngine(nil, nil, nil)
	e.opts.Store = w.store
	e.opts.Exec = execFunc(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	w.job.Engine = e
	w.targets["local"] = []FactsTarget{{Name: "a"}}
	s := w.replica(t)
	b, err := s.RunNow(ctx, KindFacts, factsAdmin)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	// Cancelling stays a job editor's: it starts nothing.
	if _, err := s.Cancel(ctx, b.ID, factsEditor); err != nil {
		t.Fatal(err)
	}
	s.Wait()
	r, _ := s.GetRun(ctx, b.ID)
	if r.Status != jobs.StatusCancelled || strings.Contains(r.Report, "- a:") {
		t.Errorf("%s: %s", r.Status, r.Report)
	}
	if f, _ := w.store.Facts(ctx, "local"); len(f) != 1 || f[0].Error != "" || f[0].Facts["os.family"] != "debian" {
		t.Errorf("kept: %+v", f)
	}
	if !strings.Contains(w.audit.String(), `"outcome":"stopped"`) {
		t.Errorf("audit: %s", w.audit)
	}
}

// execFunc is a node that does what it is given.
type execFunc func(ctx context.Context) error

func (f execFunc) Exec(ctx context.Context, _, _, _, _ string, _ bool, _ io.Reader, _ io.Writer) (int, error) {
	return -1, f(ctx)
}
