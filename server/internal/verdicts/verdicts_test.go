package verdicts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/fakeclaude"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/sherlock"
)

func stores() map[string]func(t *testing.T) Store {
	return map[string]func(t *testing.T) Store{
		"memory": func(*testing.T) Store { return NewMemory() },
		"pg":     func(t *testing.T) Store { return NewPG(dbtest.Open(t)) },
	}
}

var day1 = time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

// Both stores: a metric's first break makes its row, waiting, where and
// when it broke; another counts; the help is kept to 500 bytes; the day's
// cap is counted by asked_at in the UTC day, and one question is claimed
// once; an answer is kept; a question with no answer fails, and is due
// again after a day.
func TestTheVerdictsAreKept(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			st := open(t)
			if _, ok, err := st.Of(ctx, "minio_heal_objects_errors_total"); err != nil || ok {
				t.Fatalf("none yet: %v %v", ok, err)
			}
			long := strings.Repeat("é", 400)
			v, err := st.Note(ctx, "prod", "minio_heal_objects_errors_total", long, "counter", day1)
			if err != nil || v.State != StateWaiting || v.Breaks != 1 || v.FirstCluster != "prod" || !v.FirstSeen.Equal(day1) || len(v.Help) > MaxHelp || v.Type != "counter" || v.ID == "" {
				t.Fatalf("first break: %v %+v", err, v)
			}
			v, err = st.Note(ctx, "dev", "minio_heal_objects_errors_total", "", "", day1.Add(time.Hour))
			if err != nil || v.Breaks != 2 || v.FirstCluster != "prod" || !v.FirstSeen.Equal(day1) || v.Type != "counter" {
				t.Fatalf("second break: %v %+v", err, v)
			}
			for i := range 3 {
				if _, err := st.Note(ctx, "prod", fmt.Sprintf("m%d_errors_total", i), "", "counter", day1.Add(time.Duration(i+1)*time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			since := day1.Add(-RetryAfter)
			due, err := st.Due(ctx, since, 10)
			if err != nil || len(due) != 4 || due[0].Metric != "minio_heal_objects_errors_total" || due[1].Metric != "m0_errors_total" {
				t.Fatalf("due: %v %+v", err, due)
			}
			// Two may be asked today.
			for i, want := range []bool{true, true, false} {
				ok, err := st.Claim(ctx, due[i].Metric, day1.Add(2*time.Hour), since, 2)
				if err != nil || ok != want {
					t.Errorf("claim %d: %v %v", i, ok, err)
				}
			}
			if ok, _ := st.Claim(ctx, due[0].Metric, day1.Add(2*time.Hour), since, 5); ok {
				t.Error("claimed twice")
			}
			// Tomorrow, the third is.
			if ok, err := st.Claim(ctx, due[2].Metric, day1.Add(24*time.Hour), since, 2); err != nil || !ok {
				t.Errorf("the next day: %v %v", ok, err)
			}
			v, ok, err := st.Answer(ctx, due[0].Metric, StateCredible, "It counts failed heals.", "run-7", "", day1.Add(3*time.Hour))
			if err != nil || !ok || v.State != StateCredible || v.Reason != "It counts failed heals." || v.RunKey != "run-7" || v.AnsweredAt == nil || v.AskedAt == nil {
				t.Fatalf("answered: %v %+v", err, v)
			}
			// One that could not be started waits, and does not count.
			if err := st.Wait(ctx, due[1].Metric, StateWaiting, "The job is off."); err != nil {
				t.Fatal(err)
			}
			if v, _, _ := st.Of(ctx, due[1].Metric); v.State != StateWaiting || v.AskedAt != nil || v.Reason != "The job is off." {
				t.Errorf("waiting: %+v", v)
			}
			if ok, _ := st.Claim(ctx, due[1].Metric, day1.Add(4*time.Hour), since, 2); !ok {
				t.Error("a question that waited did not count, but is not claimed")
			}
			// No answer within the while: failed, and due again a day later.
			if n, err := st.Stale(ctx, day1.Add(5*time.Hour), day1.Add(5*time.Hour)); err != nil || n != 1 {
				t.Fatalf("stale: %d %v", n, err)
			}
			if v, _, _ := st.Of(ctx, due[1].Metric); v.State != StateFailed || v.Error == "" {
				t.Errorf("failed: %+v", v)
			}
			if d, _ := st.Due(ctx, day1.Add(time.Hour), 10); len(d) != 1 || d[0].Metric != "m2_errors_total" {
				t.Errorf("due within the day: %+v", d)
			}
			if d, _ := st.Due(ctx, day1.Add(5*time.Hour), 10); len(d) != 2 {
				t.Errorf("due a day later: %+v", d)
			}
		})
	}
}

// --- MX-26 with the stand-in model ---

// fakeRunner runs Wiggins on the stand-in model: each question as one
// call, as the console's own runner sends it (Complete), with no tools.
// Its tool loop (Run) is never asked (after M3).
type fakeRunner struct {
	client *sherlock.Client
	mu     sync.Mutex
	tasks  []string
	agents []string
	loops  int
}

func (r *fakeRunner) Run(ctx context.Context, req jobs.AgentRequest) jobs.AgentResult {
	r.mu.Lock()
	r.loops++
	r.mu.Unlock()
	return jobs.AgentResult{Err: errors.New("the judge was asked in a tool loop")}
}

func (r *fakeRunner) Complete(ctx context.Context, req jobs.AgentRequest, system string) jobs.AgentResult {
	r.mu.Lock()
	r.tasks = append(r.tasks, req.Task)
	r.agents = append(r.agents, req.Agent)
	r.mu.Unlock()
	resp, err := r.client.Stream(ctx, sherlock.Request{Model: "claude-haiku-5-5", MaxTokens: 1024, Stream: true, System: []sherlock.Block{{Type: "text", Text: system}},
		Messages: []sherlock.Message{{Role: "user", Content: []sherlock.Block{{Type: "text", Text: req.Task}}}}}, nil)
	if err != nil {
		return jobs.AgentResult{Err: err}
	}
	var b strings.Builder
	for _, c := range resp.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return jobs.AgentResult{Text: b.String(), Model: "claude-haiku-5-5", CostUSD: 0.01}
}

func (r *fakeRunner) Usable(string, string) string { return "" }

// judgeWorld is the judge wired as the console wires it: the jobs'
// service with the Anomaly triage job, its runs on the stand-in model,
// the verdicts in a store, and the anomalies a credible verdict confirms.
type judgeWorld struct {
	fake      *fakeclaude.Fake
	runner    *fakeRunner
	jobs      *jobs.Service
	svc       *Service
	st        Store
	mu        sync.Mutex
	now       time.Time
	perDay    int
	noAI      bool
	confirmed []string
	audit     *bytes.Buffer
}

func (w *judgeWorld) clock() time.Time { w.mu.Lock(); defer w.mu.Unlock(); return w.now }
func (w *judgeWorld) set(t time.Time)  { w.mu.Lock(); w.now = t; w.mu.Unlock() }

func newJudge(t *testing.T, st Store) *judgeWorld {
	t.Helper()
	w := &judgeWorld{fake: fakeclaude.New(), now: day1, perDay: DefaultPerDay, st: st, audit: &bytes.Buffer{}}
	w.fake.Delay = 0
	srv := httptest.NewServer(w.fake)
	t.Cleanup(srv.Close)
	w.runner = &fakeRunner{client: &sherlock.Client{BaseURL: srv.URL, Key: func() string { return "sk-ant-test-key-0123456789" }}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w.jobs = jobs.New(jobs.Options{Backend: &kv.Memory{}, Kinds: jobs.NewRegistry(), Agents: w.runner, Now: w.clock, Logger: logger,
		Clusters: func() []jobs.Cluster {
			return []jobs.Cluster{{ID: "prod", Name: "Production"}, {ID: "dev", Name: "Development"}}
		}})
	w.jobs.RegisterBuiltins()
	t.Cleanup(w.jobs.Stop)
	w.svc = New(Options{Store: st, Now: w.clock, Logger: logger, Audit: audit.New(audit.Options{Out: w.audit}),
		PerDay: func(context.Context) (int, error) { w.mu.Lock(); defer w.mu.Unlock(); return w.perDay, nil },
		NoAI:   func(context.Context) bool { w.mu.Lock(); defer w.mu.Unlock(); return w.noAI },
		Ask:    w.jobs.AskVerdict,
		Confirm: func(_ context.Context, v Verdict) {
			w.mu.Lock()
			w.confirmed = append(w.confirmed, v.Metric)
			w.mu.Unlock()
		}})
	w.jobs.SetVerdicts(w.svc)
	return w
}

// triageJob turns the Anomaly triage job on or off: the judge's questions
// are its runs (after M3), whatever the Alert diagnosis job's severity.
func (w *judgeWorld) triageJob(t *testing.T, on bool) {
	t.Helper()
	ada := jobs.Person{Name: "Ada", SuperAdmin: true}
	if err := w.jobs.SetOn(context.Background(), jobs.KindAnomalyTriage, on, ada, ""); err != nil {
		t.Fatal(err)
	}
}

// questions are the stand-in model's requests that asked the judge, by
// the metric each named.
func (w *judgeWorld) questions(t *testing.T) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, raw := range w.fake.Requests() {
		var req struct {
			Messages []struct {
				Content []struct{ Text string } `json:"content"`
			} `json:"messages"`
			Tools []any `json:"tools"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatal(err)
		}
		for _, m := range req.Messages {
			for _, c := range m.Content {
				if _, rest, ok := strings.Cut(c.Text, "<metric>\nname: "); ok {
					name, _, _ := strings.Cut(rest, "\n")
					out[name]++
					if len(req.Tools) > 0 {
						t.Errorf("the judge was given tools: %d", len(req.Tools))
					}
				}
			}
		}
	}
	return out
}

func (w *judgeWorld) verdict(t *testing.T, metric string) Verdict {
	t.Helper()
	v, ok, err := w.svc.Of(context.Background(), metric)
	if err != nil || !ok {
		t.Fatalf("%s: %v %v", metric, ok, err)
	}
	return v
}

// MX-26 (decisions 22 and 23 of the M3 contract), with the stand-in model:
//   - the question is asked once for a metric name: not again for a
//     second series, a second break or another cluster;
//   - the 21st new metric of a day waits, and is asked the next day;
//   - a credible answer confirms the anomaly; a non-credible one leaves it
//     unconfirmed, and later breaks ask nothing;
//   - with no provider the state is no-ai, and nothing is asked.
//
// Each question is an Anomaly triage run, Wiggins' in one call with no
// tools (after M3: it was an Alert diagnosis run), which proposes no finding and
// acknowledges nothing, and is audited as metric-verdict.ask.
func TestTheJudgeIsAskedOnceForEachMetricMX26(t *testing.T) {
	for name, open := range stores() {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			w := newJudge(t, open(t))
			w.triageJob(t, true)
			// The first break of a metric: asked, and credible.
			const errs = "minio_heal_objects_errors_total"
			if _, err := w.svc.Note(ctx, "prod", errs, "Number of objects whose heal failed.", "counter", w.clock()); err != nil {
				t.Fatal(err)
			}
			w.jobs.Wait()
			v := w.verdict(t, errs)
			if v.State != StateCredible || v.AskedAt == nil || v.RunKey == "" || !strings.Contains(v.Reason, "went wrong") {
				t.Fatalf("the verdict: %+v", v)
			}
			if len(w.confirmed) != 1 || w.confirmed[0] != errs {
				t.Errorf("the credible answer confirmed %v", w.confirmed)
			}
			// A second series, a second break, another cluster: not again.
			for _, cluster := range []string{"prod", "prod", "dev"} {
				if _, err := w.svc.Note(ctx, cluster, errs, "", "counter", w.clock().Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
			}
			w.jobs.Wait()
			if q := w.questions(t); q[errs] != 1 {
				t.Fatalf("asked %d times about %s: %v", q[errs], errs, q)
			}
			if v := w.verdict(t, errs); v.Breaks != 4 || v.State != StateCredible {
				t.Errorf("after the breaks: %+v", v)
			}
			// The run proposed nothing and acknowledged nothing.
			if w.runner.loops != 0 || len(w.runner.agents) == 0 || w.runner.agents[0] != "wiggins" {
				t.Fatalf("asked in a tool loop %d times, of %v", w.runner.loops, w.runner.agents)
			}
			runs, _, err := w.jobs.Runs(ctx, jobs.RunFilter{Job: jobs.KindAnomalyTriage})
			if err != nil || len(runs) != 1 || runs[0].Findings != 0 || runs[0].Proposals != 0 || runs[0].Subject != jobs.VerdictKey(errs) || runs[0].Status != jobs.StatusOK {
				t.Fatalf("the runs: %v %+v", err, runs)
			}
			if run, err := w.jobs.GetRun(ctx, runs[0].ID); err != nil || run.Fingerprint != "" || len(run.Findings) != 0 || !strings.Contains(run.Report, "credible sign of trouble") {
				t.Errorf("the run: %v %+v", err, run)
			}
			if !strings.Contains(w.audit.String(), `"action":"`+ActionAsk+`"`) || !strings.Contains(w.audit.String(), errs) {
				t.Errorf("the audit log: %s", w.audit.String())
			}

			// Not credible: left unconfirmed, and not asked again.
			const build = "app_build_info"
			if _, err := w.svc.Note(ctx, "prod", build, "A metric with a constant 1 labelled by version.", "gauge", w.clock()); err != nil {
				t.Fatal(err)
			}
			w.jobs.Wait()
			if v := w.verdict(t, build); v.State != StateNotCredible || len(w.confirmed) != 1 {
				t.Errorf("not credible: %+v, confirmed %v", v, w.confirmed)
			}
			if _, err := w.svc.Note(ctx, "prod", build, "", "gauge", w.clock()); err != nil {
				t.Fatal(err)
			}
			w.jobs.Wait()
			if q := w.questions(t); q[build] != 1 {
				t.Errorf("asked %d times about %s", q[build], build)
			}

			// The day's cap: 20 as built in, two asked already today, so
			// the 19th of 20 more metrics waits; the next day it is asked
			// first.
			var names []string
			for i := range 20 {
				n := fmt.Sprintf("engine_%02d_errors_total", i)
				names = append(names, n)
				if _, err := w.svc.Note(ctx, "prod", n, "Errors.", "counter", w.clock().Add(time.Duration(i)*time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			w.jobs.Wait()
			q := w.questions(t)
			asked := 2
			for _, n := range names[:18] {
				asked += q[n]
			}
			if asked != DefaultPerDay {
				t.Errorf("%d asked today, want %d", asked, DefaultPerDay)
			}
			for _, n := range names[18:] {
				v := w.verdict(t, n)
				if q[n] != 0 || v.State != StateWaiting || !strings.Contains(v.Reason, "tomorrow") {
					t.Errorf("the 21st or later: asked %d, %+v", q[n], v)
				}
			}
			w.set(day1.Add(24 * time.Hour))
			w.svc.AskDue(ctx)
			w.jobs.Wait()
			q = w.questions(t)
			for _, n := range names[18:] {
				if q[n] != 1 || w.verdict(t, n).State != StateCredible {
					t.Errorf("%s the next day: asked %d, %+v", n, q[n], w.verdict(t, n))
				}
			}

			// No AI provider: no-ai, nothing asked; once there is one, it is.
			w.mu.Lock()
			w.noAI = true
			w.mu.Unlock()
			const lost = "fabric_link_failures_total"
			if v, err := w.svc.Note(ctx, "prod", lost, "Links that failed.", "counter", w.clock()); err != nil || v.State != StateNoAI || !strings.Contains(v.Reason, "no AI provider") {
				t.Fatalf("with no provider: %v %+v", err, v)
			}
			w.jobs.Wait()
			if q := w.questions(t); q[lost] != 0 {
				t.Fatalf("asked with no provider: %d", q[lost])
			}
			w.mu.Lock()
			w.noAI = false
			w.mu.Unlock()
			w.svc.AskDue(ctx)
			w.jobs.Wait()
			if v := w.verdict(t, lost); v.State != StateCredible {
				t.Errorf("once there is a provider: %+v", v)
			}
		})
	}
}

// With the Anomaly triage job off, a question waits and says so; the
// stand-in model is not asked. An answer the console cannot read, even
// asked again for the block alone, fails the verdict, asked again a day
// later.
func TestTheJudgeWaitsForItsJobAndFailsOnAnUnreadableAnswer(t *testing.T) {
	ctx := context.Background()
	w := newJudge(t, NewMemory())
	const m = "queue_rejected_errors_total"
	v, err := w.svc.Note(ctx, "prod", m, "Rejected.", "counter", w.clock())
	if err != nil || v.State != StateWaiting || !strings.Contains(v.Reason, "Anomaly triage job is off") || v.AskedAt != nil {
		t.Fatalf("with the job off: %v %+v", err, v)
	}
	if len(w.fake.Requests()) != 0 {
		t.Fatal("the model was asked with the job off")
	}
	w.triageJob(t, true)
	w.svc.AskDue(ctx)
	w.jobs.Wait()
	if v := w.verdict(t, m); v.State != StateCredible {
		t.Fatalf("once on: %+v", v)
	}
	const odd = "unreadable_errors_total"
	if _, err := w.svc.Note(ctx, "prod", odd, "", "counter", w.clock()); err != nil {
		t.Fatal(err)
	}
	w.jobs.Wait()
	v = w.verdict(t, odd)
	if v.State != StateFailed || !strings.Contains(v.Error, "no block") {
		t.Fatalf("an unreadable answer: %+v", v)
	}
	if n := len(w.runner.tasks); n != 3 || !strings.HasPrefix(w.runner.tasks[2], jobs.RepairTask) {
		t.Errorf("not asked again for the block alone: %d tasks", n)
	}
	w.svc.AskDue(ctx)
	w.jobs.Wait()
	if v := w.verdict(t, odd); v.State != StateFailed {
		t.Errorf("asked again within the day: %+v", v)
	}
}
