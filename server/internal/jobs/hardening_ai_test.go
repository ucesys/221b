package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/schedule"
)

// The hardening release 0.14.0, the AI theme: what the reviews of
// phase-13.1-ai found in the jobs' side of Auto.

// steps registers a job of kind "steps" that asks its agent once on each
// cluster given, and runs it now.
func steps(t *testing.T, w *world, clusters ...string) {
	t.Helper()
	w.kinds.Register(Kind{ID: "steps", Label: "Steps", Agent: "auditor", AgentName: "Auditor", Schedulable: true,
		Default: When{Schedule: &schedule.Spec{Kind: schedule.Daily, At: "02:00"}},
		Run: func(ctx context.Context, env *RunEnv) (Outcome, error) {
			for _, c := range clusters {
				if _, err := env.Ask(ctx, c, "check"); err != nil {
					return Outcome{}, err
				}
			}
			return Outcome{Report: "done"}, nil
		}})
	on(t, w.s, "steps", Change{})
	if _, err := w.s.RunNow(context.Background(), "steps", Person{Email: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
}

// jobs#5: a step on another provider than the run's earlier steps (its
// agent was moved during the run) starts the run's model afresh, so the
// next step is not pinned to the old provider's model.
func TestAProviderMoveDuringARunStartsItsModelAfresh(t *testing.T) {
	w := setup(t)
	var inputs []AutoStep
	w.agents.picked = func(req AgentRequest) AgentResult {
		inputs = append(inputs, *req.Auto)
		if len(inputs) == 1 {
			return AgentResult{Model: auto.Sonnet, Provider: "Anthropic", Effort: auto.Medium, PickBy: auto.ByRules, PickWhy: "Run now"}
		}
		return AgentResult{Model: "qwen-big", Provider: "GW", Effort: auto.Medium, PickBy: auto.ByRules, PickWhy: "Run now"}
	}
	steps(t, w, "local", "local", "local")
	if len(inputs) != 3 || inputs[1].Model != auto.Sonnet || inputs[2].Model != "qwen-big" {
		t.Fatalf("the run's model at each step: %+v", inputs)
	}
}

// cmd-221b#11, jobs-cut-1: a step that made no call (its agent's cap was
// reached) records no move up, even when its runner says it moved.
func TestAStepThatMadeNoCallRecordsNoMoveUp(t *testing.T) {
	w := setup(t)
	n := 0
	w.agents.picked = func(req AgentRequest) AgentResult {
		n++
		if n == 1 {
			return AgentResult{Model: auto.Haiku, Provider: "Anthropic", Effort: auto.Low, PickBy: auto.ByRules, PickWhy: "Run now"}
		}
		return AgentResult{Model: auto.Sonnet, MovedUpFrom: auto.Haiku, Err: errors.New("the Auditor's daily cap is reached")}
	}
	steps(t, w, "local", "local")
	list := runs(t, w.s)
	r, err := w.s.GetRun(context.Background(), list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.MovedUp != nil {
		t.Fatalf("a step that made no call moved the run up: %+v", r.MovedUp)
	}
}

// jobs#9: a run whose identity cannot read one of its clusters keeps the
// clusters it covered, the one it could not read too, whole.
func TestARunWithABlindClusterKeepsItsClusters(t *testing.T) {
	w := setup(t)
	w.s.RegisterBuiltins()
	w.s.SetRouter(&recheckRouter{})
	agents := &blindAgents{clusterAgents: clusterAgents{text: map[string]string{"prod": "Read it.\n\n```json\n{\"findings\": [], \"proposals\": []}\n```"}}, blind: map[string]bool{"local": true}}
	w.s.SetAgents(agents)
	on(t, w.s, KindAudit, Change{})
	ctx := context.Background()
	b, err := w.s.RunNow(ctx, KindAudit, Person{Email: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	r, _ := w.s.GetRun(ctx, b.ID)
	if fmt.Sprint(r.Clusters) != "[local prod]" {
		t.Fatalf("the run's clusters: %q", r.Clusters)
	}
}

// jobs#10: the agents are given to the service at start-up while a
// queued run may already ask them: setting them and reading them do not
// race (go test -race).
func TestSettingTheAgentsWhileARunAsksDoesNotRace(t *testing.T) {
	w := setup(t)
	env := &RunEnv{s: w.s, Kind: Kind{ID: KindAudit, Label: "Nightly audit", Agent: agentAuditor}, Job: Job{ID: KindAudit}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			w.s.SetAgents(w.agents)
		}
	}()
	for range 50 {
		_, _ = env.Ask(context.Background(), "local", "check")
	}
	<-done
}

// jobs#10: a run that asks before the console has given the service its
// agents (a case analysis queued at start-up) waits for them, and fails
// only when they do not come.
func TestARunWaitsForTheAgentsAtStartUp(t *testing.T) {
	w := setup(t)
	s := New(Options{Backend: w.s.o.Backend, Kinds: w.kinds, Now: w.clock.Now, AgentsWait: 5 * time.Second})
	env := &RunEnv{s: s, Kind: Kind{ID: KindAudit, Label: "Nightly audit", Agent: agentAuditor}, Job: Job{ID: KindAudit}}
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.SetAgents(w.agents)
	}()
	if _, err := env.Ask(context.Background(), "local", "check"); err != nil {
		t.Fatalf("asked before the agents were set: %v", err)
	}
	none := New(Options{Backend: w.s.o.Backend, Kinds: w.kinds, Now: w.clock.Now, AgentsWait: 10 * time.Millisecond})
	if _, err := (&RunEnv{s: none, Kind: env.Kind, Job: env.Job}).Ask(context.Background(), "local", "check"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("with no agents: %v", err)
	}
}

// jobs#11: what a person starts outside Run now (a case's "Analyze
// again") can ask first whether the job's agent can answer, as Run now
// does (JB-25): AgentReady refuses with why while it is off.
func TestAgentReadySaysWhenAJobsAgentIsOff(t *testing.T) {
	w := setup(t)
	agents := &checkingAgents{fakeAgents: w.agents, off: map[string]string{"auditor": "the Auditor is off"}}
	w.s.SetAgents(agents)
	ctx := context.Background()
	if err := w.s.AgentReady(ctx, "test"); !errors.Is(err, ErrNoAgent) || !strings.Contains(err.Error(), "off") {
		t.Fatalf("the Auditor off: %v", err)
	}
	delete(agents.off, "auditor")
	if err := w.s.AgentReady(ctx, "test"); err != nil {
		t.Fatalf("the Auditor on: %v", err)
	}
	if err := w.s.AgentReady(ctx, "no-such-job"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no job: %v", err)
	}
}

// jobs#6: the daily digest, one step about every cluster it covers, is
// picked for a production cluster when any of them is one, whichever
// comes first.
func TestTheDigestIsPickedForEveryClusterItCovers(t *testing.T) {
	w := setup(t)
	w.s.RegisterBuiltins()
	var inputs []AutoStep
	w.agents.picked = func(req AgentRequest) AgentResult {
		inputs = append(inputs, *req.Auto)
		return AgentResult{Text: "All well.\n\n```json\n{\"findings\": []}\n```", Model: auto.Sonnet}
	}
	on(t, w.s, KindDigest, Change{Clusters: &[]string{"local", "prod"}})
	if _, err := w.s.RunNow(context.Background(), KindDigest, Person{Email: "bob"}); err != nil {
		t.Fatal(err)
	}
	w.s.Wait()
	if len(inputs) == 0 || !inputs[0].Input.Production || inputs[0].Input.Kind != KindDigest {
		t.Fatalf("what the rules read: %+v", inputs)
	}
}

// jobs#3: a run keeps how its effort was picked only when Auto picked the
// effort, and why its model was picked apart (modelPickWhy): a fixed
// effort beside an Auto model is not shown as Auto's pick, and a model
// Auto picked beside the model's default effort keeps its reason.
func TestARunKeepsTheEffortsPickApartFromTheModels(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		res              AgentResult
		pickBy, modelWhy string
	}{
		{AgentResult{Model: auto.Sonnet, Effort: auto.High, PickBy: auto.ByRules, PickWhy: "a schedule, an audit", ModelPicked: true}, "", "a schedule, an audit"},
		{AgentResult{Model: auto.Sonnet, PickBy: auto.ByRules, PickWhy: "a schedule, an audit", ModelPicked: true}, "", "a schedule, an audit"},
		{AgentResult{Model: "claude-opus-5-5", Effort: auto.Medium, PickBy: auto.ByRules, PickWhy: "a schedule, an audit", EffortPicked: true}, auto.ByRules, ""},
	} {
		w := setup(t)
		w.agents.picked = func(AgentRequest) AgentResult { return c.res }
		steps(t, w, "local")
		r, err := w.s.GetRun(ctx, runs(t, w.s)[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		if r.PickBy != c.pickBy || r.ModelPickWhy != c.modelWhy || r.Effort != c.res.Effort {
			t.Fatalf("%+v: the run kept pickBy %q, pickWhy %q, modelPickWhy %q", c.res, r.PickBy, r.PickWhy, r.ModelPickWhy)
		}
	}
}

// owner-6: a run keeps the tier of the model Auto picked, for "Auto picked
// the standard model: …", and the rules read which button started it.
func TestARunKeepsItsPickedModelsTierOwner6(t *testing.T) {
	ctx := context.Background()
	w := setup(t)
	var inputs []auto.RunInput
	w.agents.picked = func(req AgentRequest) AgentResult {
		inputs = append(inputs, req.Auto.Input)
		return AgentResult{Model: auto.Sonnet, Effort: auto.Medium, PickBy: auto.ByRules, PickWhy: "a nightly audit, started with Run now", EffortPicked: true, ModelPicked: true, ModelTier: auto.Standard}
	}
	steps(t, w, "local")
	b := runs(t, w.s)[0]
	r, err := w.s.GetRun(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.ModelPickTier != auto.Standard || b.ModelPickTier != auto.Standard || r.ModelPickWhy != "a nightly audit, started with Run now" || r.PickWhy != r.ModelPickWhy {
		t.Fatalf("the run kept tier %q (brief %q), modelPickWhy %q, pickWhy %q", r.ModelPickTier, b.ModelPickTier, r.ModelPickWhy, r.PickWhy)
	}
	if len(inputs) != 1 || inputs[0].Button != auto.ButtonRun {
		t.Fatalf("what the rules read: %+v", inputs)
	}
	for _, c := range []struct {
		t    Trigger
		want string
	}{
		{Trigger{Kind: TriggerManual, What: "Run now by ann"}, auto.ButtonRun},
		{Trigger{Kind: TriggerManual, What: "Rebuild now by ann", Rebuild: true}, auto.ButtonRebuild},
		{Trigger{Kind: TriggerManual, What: "Source added by ann"}, ""},
		{Trigger{Kind: TriggerSchedule, What: "Every day at 02:00, UTC"}, ""},
	} {
		if got := buttonOf(c.t); got != c.want {
			t.Errorf("%+v: %q, want %q", c.t, got, c.want)
		}
	}
}
