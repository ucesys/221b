package jobs

import (
	"context"
	"errors"
	"sync"
	"time"
)

// --- The Anomaly triage job (after M3, the owner, December 16, 2026) ---
//
// Wiggins, a light agent with no tools, says of each confirmed anomaly with
// no open case whether it is worth a case: case, watch or dismiss. Each
// triage is a run of this job, started by the watch (lestrade) with an
// EventAnomaly whose Data is a TriageRequest; the run asks Wiggins once,
// in one call (RunEnv.Complete), never in a tool loop. The watch keeps the
// triages and does what a verdict says; this package runs the job, keeps
// its budget and its mode (Pilot or Live), and asks the AI judge's
// questions on metrics, which are one question with no tools too
// (verdict.go).

// TriageRequest is the Data of an anomaly's EventAnomaly: the anomaly and
// its triage, by their ids.
type TriageRequest struct {
	Cluster string
	// Anomaly is its alert_history_id, Triage its anomaly_triage_id.
	Anomaly string
	Triage  string
}

// Triager is the watch's side of the job: it does a run on an anomaly,
// and says what the job's page shows of the triages (lestrade.Watch).
type Triager interface {
	Triage(ctx context.Context, env *RunEnv) (Outcome, error)
	Summary(ctx context.Context, since time.Time) (TriageSummary, error)
}

// TriageSummary is what the job's page says of the triages: the count cap
// and today's count, why anomalies are only listed now, and over the last
// days the verdicts by kind, how often people overruled one, and how often
// a second opinion agreed.
type TriageSummary struct {
	// PerDay is the option Triages a day; Today how many were asked today
	// (UTC); Capped says why an anomaly is only listed now ("" while
	// neither cap is reached).
	PerDay int    `json:"perDay"`
	Today  int    `json:"today"`
	Capped string `json:"capped,omitempty"`
	// Days is how many days the rest counts over.
	Days int `json:"days"`
	// Verdicts counts the verdicts by kind (case, watch, dismiss).
	Verdicts map[string]int `json:"verdicts"`
	// Failed are those Wiggins could not answer, Waiting those waiting for
	// their provider, NotAsked those a cap kept from being asked.
	Failed   int `json:"failed"`
	Waiting  int `json:"waiting"`
	NotAsked int `json:"notAsked"`
	// Outcomes are the verdicts a person acted on since, Overruled those
	// of them the person went against.
	Outcomes  int `json:"outcomes"`
	Overruled int `json:"overruled"`
	// Compared are the triages a second opinion answered too, Agreed those
	// whose two verdicts were the same.
	Compared int `json:"compared"`
	Agreed   int `json:"agreed"`
}

// TriageDays is how many days the job's page counts its triages over.
const TriageDays = 7

type triagerRef struct{ Triager }

// SetTriager gives the job the watch that keeps the triages.
func (s *Service) SetTriager(t Triager) {
	if t == nil {
		s.triagerAt.Store(nil)
		return
	}
	s.triagerAt.Store(&triagerRef{t})
}

func (s *Service) triager() Triager {
	if r := s.triagerAt.Load(); r != nil {
		return r.Triager
	}
	return nil
}

// runTriage is a run of the Anomaly triage job: the AI judge's question on
// a metric (verdict.go), or an anomaly's triage, which the watch does.
func (s *Service) runTriage(ctx context.Context, env *RunEnv) (Outcome, error) {
	if out, ok, err := s.runVerdict(ctx, env); ok {
		return out, err
	}
	t := s.triager()
	if t == nil {
		return Outcome{}, errors.New("the watch is not running on this console: no anomaly can be triaged")
	}
	return t.Triage(ctx, env)
}

// triageSummary is the job's page's summary, or nil with no watch.
func (s *Service) triageSummary(ctx context.Context) *TriageSummary {
	t := s.triager()
	if t == nil {
		return nil
	}
	sum, err := t.Summary(ctx, s.o.Now().UTC().Add(-TriageDays*24*time.Hour))
	if err != nil {
		s.o.Logger.Warn("the triages cannot be counted", "err", err)
		return nil
	}
	return &sum
}

// --- One call, with no tools ---

// Completer is an AgentRunner that also asks an agent one thing in one
// call with no tools (the console's, through Sherlock's engine): what
// RunEnv.Complete runs. system is the instructions of the call, after the
// agent's own.
type Completer interface {
	Complete(ctx context.Context, req AgentRequest, system string) AgentResult
}

// ModelChooser is an AgentRunner that also says which providers and models
// a job's second opinion may name.
type ModelChooser interface {
	ModelChoices(ctx context.Context) []ModelChoice
}

// ModelChoice is a provider and the models it offers its agents.
type ModelChoice struct {
	Provider     string   `json:"provider"`
	ProviderName string   `json:"providerName"`
	Models       []string `json:"models"`
}

// Complete asks the job's agent one thing in one call, with no tools, on a
// cluster: system is what the call is told after the agent's own
// instructions, task the question. It is counted on the run and its day
// as Ask is, and refused once the run's or the day's budget is spent.
func (e *RunEnv) Complete(ctx context.Context, cluster, system, task string) (AgentResult, error) {
	return e.complete(ctx, cluster, system, task, nil)
}

// CompleteOn is Complete on another provider's model (a second opinion):
// its spend is counted on the run, and the run's model stays its agent's.
func (e *RunEnv) CompleteOn(ctx context.Context, cluster, system, task string, on SecondOpinion) (AgentResult, error) {
	return e.complete(ctx, cluster, system, task, &on)
}

func (e *RunEnv) complete(ctx context.Context, cluster, system, task string, on *SecondOpinion) (AgentResult, error) {
	e.mu.Lock()
	err := e.budgetErr()
	e.mu.Unlock()
	if err != nil {
		return AgentResult{}, err
	}
	agents := e.s.agentsFor(ctx)
	if agents == nil {
		return AgentResult{}, errors.New("the agents are not running on this console")
	}
	c, ok := agents.(Completer)
	if !ok {
		return AgentResult{}, errors.New("the agents on this console cannot answer in one call")
	}
	if e.Kind.Agent == "" {
		return AgentResult{}, errors.New("this job has no agent")
	}
	e.mu.Lock()
	step := e.autoStep(cluster)
	e.mu.Unlock()
	req := AgentRequest{Agent: e.Kind.Agent, Cluster: cluster, Task: task, Job: e.Job.ID, RunID: e.RunID, Label: e.Kind.Label, SetBy: e.Job.SetBy, Reader: e.settings, Auto: step}
	if on != nil {
		req.Provider, req.Model, req.Auto = on.Provider, on.Model, nil
	}
	res := c.Complete(ctx, req, system)
	e.mu.Lock()
	if on == nil {
		e.noteStep(res)
		if res.Model != "" {
			e.model = res.Model
		}
	}
	e.cost += res.CostUSD
	e.tokens.In += res.Tokens.In
	e.tokens.Out += res.Tokens.Out
	e.mu.Unlock()
	return res, res.Err
}

// --- A diagnosis a person asks for (after M3) ---

// diagnosing are the subjects a person asked Diagnose of whose run has not
// ended on this replica.
type diagnosing struct {
	mu   sync.Mutex
	keys map[string]bool
}

// ErrDiagnosing is a diagnosis asked of what one is under way on already.
var ErrDiagnosing = errors.New("a diagnosis of it is under way")

// Diagnose starts one Alert diagnosis run on an event a person asked for
// by a click (Diagnose on an anomaly, after M3), whatever the job's least
// severity, within its budget, in the background. It is refused with
// ErrOff when no Alert diagnosis job that covers the cluster is on, with
// ErrBudget when its day's budget is spent, and with ErrDiagnosing while a
// run on the same subject is under way.
func (s *Service) Diagnose(ctx context.Context, ev Event) error {
	ev.Asked, ev.JobKind = true, KindAlert
	if err := s.Ready(ctx, KindAlert, ev); err != nil {
		return err
	}
	if ev.Key != "" {
		if runs, err := s.loadRuns(ctx); err == nil {
			for _, r := range runs.Runs {
				if r.Subject == ev.Key && r.Status == StatusRunning && r.Kind == KindAlert {
					return ErrDiagnosing
				}
			}
		}
		s.diag.mu.Lock()
		if s.diag.keys[ev.Key] {
			s.diag.mu.Unlock()
			return ErrDiagnosing
		}
		if s.diag.keys == nil {
			s.diag.keys = map[string]bool{}
		}
		s.diag.keys[ev.Key] = true
		s.diag.mu.Unlock()
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.diag.mu.Lock()
			delete(s.diag.keys, ev.Key)
			s.diag.mu.Unlock()
		}()
		if _, _, err := s.RunEvent(s.base, KindAlert, ev); err != nil && !errors.Is(err, ErrBudget) {
			s.o.Logger.Warn("a diagnosis a person asked for did not run", "key", ev.Key, "err", err)
		}
	}()
	return nil
}

// DiagnoseRefusal says in words why Diagnose was refused.
func DiagnoseRefusal(err error) string {
	switch {
	case errors.Is(err, ErrOff):
		return "the Alert diagnosis job is off, or does not cover this cluster: a SuperAdmin turns it on in AIOps › Jobs"
	case errors.Is(err, ErrBudget):
		return "the Alert diagnosis job's budget for the day is spent; it starts again tomorrow (UTC)"
	case errors.Is(err, ErrDiagnosing):
		return "a diagnosis of this anomaly is under way: its run shows on the row"
	}
	return err.Error()
}

// ModeOf is the mode of a kind's own job now, for a kind with modes:
// pilot until someone sets it live; "" for a kind without, or when the
// jobs cannot be read.
func (s *Service) ModeOf(ctx context.Context, kind string) string {
	k, ok := s.o.Kinds.Kind(kind)
	if !ok || !k.Modes {
		return ""
	}
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return ""
	}
	j, ok := rec.Jobs[kind]
	if !ok {
		j = s.defaultJob(k)
	}
	return j.ModeOf(k)
}
