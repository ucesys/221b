package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/options"
	"github.com/ucesys/221b/server/internal/schedule"
)

// The audit log's actions of the jobs (JB-03, JB-20).
const (
	// ActionJob is a job changed, added or removed, with its old and new
	// values.
	ActionJob = "job.update"
	// ActionRun is a run: started by whom or what, the agent, the person
	// who set the trigger, what it found and proposed, and its cost.
	ActionRun = "job.run"
	// ActionCancel is a run a person cancelled (FX-12).
	ActionCancel = "job.cancel"
	// ActionSettings is a change to who may edit jobs and what agents on
	// their own read with.
	ActionSettings = "job.settings"
)

// AgentRequest is an agent's call on its own (JB-08): on one cluster, with
// a task, as the reader identity the settings choose, never as a person.
type AgentRequest struct {
	Agent   string
	Cluster string
	Task    string
	// Job, RunID, Label and SetBy name the run for the agent call's audit
	// record: which job, and who set its trigger.
	Job   string
	RunID string
	Label string
	SetBy string
	// Reader is the jobs' settings, for the role and group to read with.
	Reader Settings
	// ForReporters says the answer reaches reporters (Kind.ForReporters):
	// the agent is given no accepted exception (KN-32).
	ForReporters bool
	// Meter is the run's: the runner counts each model call on it as the
	// call ends, the agents the agent hands work to included, and starts
	// no call once it says stop (JB-10). A runner that does not is
	// counted by the result's cost when it ends.
	Meter Meter
	// Auto is what Auto's rules read for this step of the run (AI-45): what
	// started the run and what the step is about, the model the run started
	// on ("" for its first step) and whether it moved up already.
	Auto *AutoStep
	// Provider and Model name another provider's model for this one call
	// (Complete, a second opinion; after M3); "" is the agent's own.
	Provider string
	Model    string
}

// AutoStep is a step of a run as Auto's rules see it.
type AutoStep struct {
	Input   auto.RunInput
	Model   string
	MovedUp bool
}

// Meter counts a run's model calls as they end and says when the run's
// or the day's budget is spent (JB-10).
type Meter interface {
	Spend(in, out int, usd float64)
	Stop() error
}

// AgentResult is what an agent's call came to.
type AgentResult struct {
	Text  string
	Model string
	// Provider names the provider it ran on; Effort the effort, "" for the
	// model's default; PickBy and PickWhy how they were picked when Auto
	// picked them; MovedUpFrom the model this step moved the run up from
	// (AI-48).
	Provider    string
	Effort      string
	PickBy      string
	PickWhy     string
	MovedUpFrom string
	// EffortPicked and ModelPicked say which Auto picked, the effort or
	// the model; PickBy and PickWhy are the pick's (jobs#3). ModelTier is
	// the tier of the model Auto picked, "" for none (owner-6).
	EffortPicked, ModelPicked bool
	ModelTier                 string
	Tokens                    Tokens
	CostUSD                   float64
	Tools                     []string
	Err                       error
}

// AgentRunner runs agents on their own; cmd/221b gives the console's, over
// Sherlock's engine with the reader identity's read-only tools.
type AgentRunner interface {
	Run(ctx context.Context, req AgentRequest) AgentResult
	// Usable says why an agent cannot work on a cluster now ("" when it
	// can): it is off, has no provider, does not work there.
	Usable(agent, cluster string) string
}

// ReadChecker is an AgentRunner that also says, before an audit reads a
// cluster, whether the reader identity can read it at all (JB-23): blind
// when it may list none of what an audit reads. An error is no answer,
// and the run goes on.
type ReadChecker interface {
	Blind(ctx context.Context, cluster string, reader Settings) (bool, error)
}

// AgentChecker is an AgentRunner that also says whether an agent can
// answer at all, on no cluster in particular (JB-25): nil when it can; an
// error that is ErrAgentOff when it is turned off; another, in its own
// words, when its provider cannot (gone, no key).
type AgentChecker interface {
	Available(ctx context.Context, agent string) error
}

// AgentDescriber is an AgentRunner that also says each agent's model and
// effort as set now, for the jobs' list (AIOps › Jobs › Schedule): a
// person who may see the jobs but not Administration › AI sees them too.
type AgentDescriber interface {
	SetupOf(ctx context.Context, agent string) (AgentSetup, bool)
}

// AgentSetup is a job's agent's model and effort as set now. Model is the
// model in force, "auto" when Auto picks it among AutoFrom to AutoTo, and
// DefaultModel says it is its provider's default; Effort is "" (the
// model's default), a level, or "auto", at least FloorEffort.
type AgentSetup struct {
	Model        string `json:"model,omitempty"`
	DefaultModel bool   `json:"defaultModel,omitempty"`
	AutoFrom     string `json:"autoFrom,omitempty"`
	AutoTo       string `json:"autoTo,omitempty"`
	// AutoNoTier says the model is left to Auto on a provider with no
	// tiered model: it answers on Model, the provider's default (jobs#15).
	AutoNoTier  bool   `json:"autoNoTier,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Effort      string `json:"effort,omitempty"`
	FloorEffort string `json:"floorEffort,omitempty"`
}

// AgentsPath is where a person turns an agent on.
const AgentsPath = "Administration › AI › Agents"

// NoAccessHint is what a run that could not read a cluster tells the
// person to do (JB-23).
const NoAccessHint = "set Administration › AI › Jobs › reader role, or bind a role to 221b:agents in the cluster"

// Cluster is a cluster a job may cover.
type Cluster struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Env is the cluster's environment as its connection marks it
	// (production, staging, development, other); Auto's rules read it
	// (AI-45).
	Env string `json:"env,omitempty"`
}

// Alert is an alert on a cluster's Alerts tab, as the alert jobs see it.
type Alert struct {
	Cluster   string
	Key       string
	Kind      string
	Severity  string
	Name      string
	Namespace string
	Status    string
	Reason    string
	Message   string
	// Node is the node a pod alert's pod runs on, to name the alert by
	// its reason (CF-84).
	Node string
	// Fingerprint is what the alert is now, as its acknowledgement keeps
	// it (CF-79); JobAck says a job acknowledged it as it is: the alert
	// jobs leave it, and since CF-82, when a job acknowledges only what
	// its run concluded on, so does the cases' safety net (CF-78).
	Fingerprint string
	JobAck      bool
	// ObjectKind is the Kubernetes kind of what an alert of a kind of its
	// own is about: an early warning's Pod or Node (Phase 14 M2, MX-21),
	// whose Kind is "early-warning"; "" for an alert of the Alerts tab,
	// whose Kind says it.
	ObjectKind string
	// Began is when it began (PT-26); zero while not known: an alert of
	// the Alerts tab has no time of its own, and its run asks the history
	// of alerts (Options.AlertBegan).
	Began time.Time
}

// Object is what the alert is about: "shop/web-7f9" or "worker-3".
func (a Alert) Object() string {
	if a.Namespace != "" {
		return a.Namespace + "/" + a.Name
	}
	return a.Name
}

// Options configure the service.
type Options struct {
	// Backend keeps the jobs and runs: the runs ConfigMap; nil is memory.
	Backend kv.Backend
	// Kinds are the kinds of jobs; nil is Default.
	Kinds *Registry
	// Agents runs the agents; nil runs none (every agent job fails).
	Agents AgentRunner
	// Proposer files the proposals; nil keeps them in memory.
	Proposer Proposer
	// Clusters lists the clusters; nil is the local one alone.
	Clusters func() []Cluster
	// Alerts lists every cluster's alerts now, for the alert jobs; nil
	// watches none.
	Alerts func(ctx context.Context) []Alert
	// AlertBegan is when an alert that holds now began, as the history of
	// alerts has it; false when it does not say. Nil knows none.
	AlertBegan func(ctx context.Context, a Alert) (time.Time, bool)
	// AlertsReady says whether a cluster has listed every kind its
	// alerts are made of (kube#13): until then its alerts are noted, and
	// none fires. Nil takes every cluster as ready.
	AlertsReady func(cluster string) bool
	// CommandOK says whether Watson runs a command line a proposal holds.
	CommandOK func(line string) error
	// Acker keeps the acknowledgements of the alerts the alert runs
	// handled (CF-79); nil acknowledges none.
	Acker Acker
	// AlertWatcher is given the alerts at each look, on the leader: the
	// cases' safety net (CF-78); nil is none.
	AlertWatcher AlertWatcher
	// Router routes each run's findings into cases (package casework,
	// CF-01); nil routes none.
	Router Router
	// Rules gives the validation rules as they stand (ADR-138): the
	// catalogues the agents are told and the findings are checked
	// against; nil keeps the kinds' built-in ones.
	Rules RuleBook
	// Objects says whether a finding's object is on its cluster (CF-05);
	// nil leaves every one unverified.
	Objects ObjectCheck
	// Leads says whether this replica is the leader (ADR-70); only the
	// leader runs schedules and takes events. nil: always.
	Leads func() bool
	Audit *audit.Log
	// TimeZone is the console's, the default of a new schedule; empty is
	// UTC.
	TimeZone string
	Now      func() time.Time
	Logger   *slog.Logger
	// Every is how often the schedules and alerts are looked at; 30 s.
	Every time.Duration
	// MaxRuns bounds the runs kept (JB-14). Their bound in bytes was the
	// ConfigMap's, and went with it (DB-80).
	MaxRuns int
	// RunTimeout bounds one run; 30 minutes.
	RunTimeout time.Duration
	// AgentsWait is how long a run that asks before the console gave the
	// service its agents (SetAgents, at start-up) waits for them; a
	// minute (jobs#10).
	AgentsWait time.Duration
}

// Service keeps the jobs and runs them.
type Service struct {
	o        Options
	instance string
	// quiet keeps the jobs' reads at every look quiet while the database
	// is away (DB-15).
	quiet db.Quiet
	// sweepQuiet does the same for the sweep of the runs a replica left
	// under way, once a minute (the thirteenth cluster test's N3).
	sweepQuiet db.Quiet
	// claims claims the scheduled times where the jobs are kept in the
	// database (DB-80); nil claims them in the jobs' record.
	claims Claims
	// agentsAt are the agents (Options.Agents, or SetAgents'), read and
	// set at once (jobs#10).
	agentsAt atomic.Pointer[agentsRef]
	// agentsSet is closed once the agents are set.
	agentsSet  chan struct{}
	agentsOnce sync.Once
	// verdicts hear the AI judge's answers (verdict.go, MX-26).
	verdicts atomic.Pointer[verdictsRef]
	// triagerAt is the watch that keeps the anomalies' triages, and diag
	// the diagnoses people asked for that are under way (after M3).
	triagerAt atomic.Pointer[triagerRef]
	diag      diagnosing

	mu sync.Mutex
	// sem holds each job's run under way on this replica; queued counts
	// those waiting for it.
	sem    map[string]chan struct{}
	queued map[string]int
	// active are the runs under way here, each with how to cancel it.
	active map[string]*activeRun
	// seen are the alerts the watcher knew at its last look, with their
	// severity.
	seen map[string]string
	// armed are the clusters a look noted every alert of, so a new one
	// there fires (kube#13).
	armed map[string]bool
	swept time.Time
	// rerouted is when the runs not routed were last tried again (W-8).
	rerouted time.Time
	// alertCases are the cases the alert runs went to, as AlertCases last
	// read them, and when (CF-77).
	alertCases   map[string][]string
	alertCasesAt time.Time

	wg     sync.WaitGroup
	base   context.Context
	cancel context.CancelFunc
}

// New builds the service.
func New(o Options) *Service {
	if o.Backend == nil {
		o.Backend = &kv.Memory{}
	}
	if o.Kinds == nil {
		o.Kinds = Default
	}
	if o.Proposer == nil {
		o.Proposer = &MemoryProposer{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Every <= 0 {
		o.Every = 30 * time.Second
	}
	if o.MaxRuns <= 0 {
		o.MaxRuns = DefaultMaxRuns
	}
	if o.RunTimeout <= 0 {
		o.RunTimeout = 30 * time.Minute
	}
	if o.TimeZone == "" {
		o.TimeZone = "UTC"
	}
	if o.AgentsWait <= 0 {
		o.AgentsWait = time.Minute
	}
	tag := make([]byte, 6)
	_, _ = rand.Read(tag)
	base, cancel := context.WithCancel(context.Background())
	s := &Service{o: o, instance: hex.EncodeToString(tag), claims: claimsIn(o.Backend), sem: map[string]chan struct{}{}, queued: map[string]int{}, active: map[string]*activeRun{}, base: base, cancel: cancel,
		agentsSet: make(chan struct{})}
	if o.Agents != nil {
		s.SetAgents(o.Agents)
	}
	return s
}

// SetAgents gives the service its agents, once the console has them:
// at start-up, while a queued run may already read them (jobs#10).
func (s *Service) SetAgents(a AgentRunner) {
	s.agentsAt.Store(&agentsRef{a})
	s.agentsOnce.Do(func() { close(s.agentsSet) })
}

// agentsFor are the agents for a run's call: those set, or, before they
// are, those set within Options.AgentsWait; nil when none came.
func (s *Service) agentsFor(ctx context.Context) AgentRunner {
	if a := s.agents(); a != nil {
		return a
	}
	t := time.NewTimer(s.o.AgentsWait)
	defer t.Stop()
	select {
	case <-s.agentsSet:
	case <-ctx.Done():
	case <-t.C:
	}
	return s.agents()
}

// agentsRef holds the agents for agentsAt.
type agentsRef struct{ AgentRunner }

// agents are the service's agents, nil before SetAgents.
func (s *Service) agents() AgentRunner {
	if r := s.agentsAt.Load(); r != nil {
		return r.AgentRunner
	}
	return nil
}

// SetObjects gives the service the check of the findings' objects.
func (s *Service) SetObjects(f ObjectCheck) { s.o.Objects = f }

// SetProposer gives the service the cards' store.
func (s *Service) SetProposer(p Proposer) {
	if p != nil {
		s.o.Proposer = p
	}
}

// Kinds is the registry the service reads.
func (s *Service) Kinds() *Registry { return s.o.Kinds }

// Backend is the storage, for a backup.
func (s *Service) Backend() kv.Backend { return s.o.Backend }

// Wait waits for the runs under way.
func (s *Service) Wait() { s.wg.Wait() }

// Stop stops the runs under way and waits for them.
func (s *Service) Stop() {
	s.cancel()
	s.wg.Wait()
}

func (s *Service) leads() bool { return s.o.Leads == nil || s.o.Leads() }

func (s *Service) record(e audit.Event) {
	if s.o.Audit != nil {
		s.o.Audit.Record(e)
	}
}

// ---------- the jobs ----------

// defaultJob is a kind's own job before anyone changes it: off, unless
// the kind says on.
func (s *Service) defaultJob(k Kind) Job {
	j := Job{ID: k.ID, Kind: k.ID, On: k.On, When: k.Default, Budget: k.Budget, SkipOverlap: true, CatchUp: true}
	if sp := k.Default.Schedule; sp != nil {
		cp := *sp
		if cp.TimeZone == "" {
			cp.TimeZone = s.o.TimeZone
		}
		j.When.Schedule = &cp
	}
	return j
}

// jobsOf are the jobs: each kind's own, as changed or not, then the ones
// added, whose kind is still registered.
func (s *Service) jobsOf(rec jobsRecord) []Job {
	var out []Job
	kinds := s.o.Kinds.Kinds()
	for _, k := range kinds {
		j, ok := rec.Jobs[k.ID]
		if !ok {
			j = s.defaultJob(k)
		}
		j.ID, j.Kind, j.Added = k.ID, k.ID, false
		out = append(out, j)
	}
	var added []Job
	for id, j := range rec.Jobs {
		if _, ok := s.o.Kinds.Kind(j.Kind); ok && j.Added && id == j.ID {
			added = append(added, j)
		}
	}
	slices.SortFunc(added, func(a, b Job) int { return strings.Compare(a.ID, b.ID) })
	order := func(j Job) int {
		for i, k := range kinds {
			if k.ID == j.Kind {
				return i
			}
		}
		return len(kinds)
	}
	for _, j := range added {
		at := len(out)
		for i := range out {
			if order(out[i]) > order(j) {
				at = i
				break
			}
		}
		out = slices.Insert(out, at, j)
	}
	return out
}

// job finds one job, with its kind.
func (s *Service) job(rec jobsRecord, id string) (Job, Kind, bool) {
	for _, j := range s.jobsOf(rec) {
		if j.ID == id {
			k, _ := s.o.Kinds.Kind(j.Kind)
			return j, k, true
		}
	}
	return Job{}, Kind{}, false
}

// clusters are the clusters there are.
func (s *Service) clusters() []Cluster {
	if s.o.Clusters == nil {
		return []Cluster{{ID: "local", Name: "local"}}
	}
	return s.o.Clusters()
}

// clusterName is a cluster's name, its id when unknown.
func (s *Service) clusterName(id string) string {
	for _, c := range s.clusters() {
		if c.ID == id && c.Name != "" {
			return c.Name
		}
	}
	return id
}

// covered are the clusters a run of the job covers: the event's, or the
// job's, every one when it names none.
func (s *Service) covered(j Job, ev *Event) []string {
	if ev != nil && ev.Cluster != "" {
		return []string{ev.Cluster}
	}
	if len(j.Clusters) > 0 {
		return append([]string(nil), j.Clusters...)
	}
	var out []string
	for _, c := range s.clusters() {
		out = append(out, c.ID)
	}
	return out
}

// day is the day spend is counted on: UTC, as the agents' ledger does.
func day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// spentToday is what a job spent today.
func spentToday(rec jobsRecord, id string, now time.Time) daySpend {
	d := rec.Spend[id]
	if d.Day != day(now) {
		return daySpend{Day: day(now)}
	}
	return d
}

// SpentToday is what every job spent today, and how many jobs spent
// anything: what the home page says of them (MX-59).
func (s *Service) SpentToday(ctx context.Context) (usd float64, jobs int, err error) {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return 0, 0, err
	}
	today := day(s.o.Now())
	for _, d := range rec.Spend {
		if d.Day == today && d.USD > 0 {
			usd += d.USD
			jobs++
		}
	}
	return round(usd), jobs, nil
}

// round keeps cents' fractions out of the records.
func round(usd float64) float64 { return math.Round(usd*10000) / 10000 }

// ---------- what the list shows ----------

// RunBrief is a run as a list row shows it.
type RunBrief struct {
	ID       string    `json:"id"`
	Job      string    `json:"job"`
	Label    string    `json:"label"`
	Agent    string    `json:"agent,omitempty"`
	Trigger  Trigger   `json:"trigger"`
	Subject  string    `json:"subject,omitempty"`
	Repeats  int       `json:"repeats,omitempty"`
	Ref      string    `json:"ref,omitempty"`
	Clusters []string  `json:"clusters,omitempty"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitzero"`
	Status   string    `json:"status"`
	Note     string    `json:"note,omitempty"`
	Findings int       `json:"findings"`
	// Open counts the cases its findings opened or reopened; Routed what
	// they all did (CF-01).
	Open   int    `json:"open"`
	Routed Routed `json:"routed"`
	// Proposals counts the proposed changes it filed; NotFiled those it
	// made that were not (a change that resolves no case, CF-27, or one
	// the proposer refused), which the run's page lists with why.
	Proposals int     `json:"proposals"`
	NotFiled  int     `json:"notFiled,omitempty"`
	CostUSD   float64 `json:"costUSD"`
	Model     string  `json:"model,omitempty"`
	// Provider, Effort and PickBy are the run's (AI-48), for the row's
	// "Auditor · Claude Opus 5.5 · high".
	Provider string `json:"provider,omitempty"`
	Effort   string `json:"effort,omitempty"`
	PickBy   string `json:"pickBy,omitempty"`
	// PickWhy is why Auto picked its effort, MovedUp where its model was
	// moved up: the Runs table's Model and Effort columns say them.
	PickWhy string   `json:"pickWhy,omitempty"`
	MovedUp *MovedUp `json:"movedUp,omitempty"`
	// ModelPickWhy is why Auto picked its model (jobs#3), and
	// ModelPickTier the tier of the model it picked, "" for none or a run
	// from before step 0059 (owner-6).
	ModelPickWhy  string `json:"modelPickWhy,omitempty"`
	ModelPickTier string `json:"modelPickTier,omitempty"`
	// NotRouted says why its findings were not routed into cases (W-8).
	NotRouted string `json:"notRouted,omitempty"`
	// Health is the worst of what it found, or failed, and Severities its
	// findings by severity (JR-01).
	Health     string `json:"health,omitempty"`
	Severities Counts `json:"severities"`
	// What the run could not be used for (I-3): a run done with a cluster
	// that failed reads "Done, with errors" (W-2).
	FailedClusters []string `json:"failedClusters,omitempty"`
	LeftOut        *LeftOut `json:"leftOut,omitempty"`
	NotRechecked   int      `json:"notRechecked,omitempty"`
}

func brief(r Run) RunBrief {
	b := RunBrief{ID: r.ID, Job: r.Job, Label: r.Label, Agent: r.Agent, Trigger: r.Trigger, Subject: r.Subject, Repeats: r.Repeats, Ref: r.Ref, Clusters: r.Clusters,
		Started: r.Started, Ended: r.Ended, Status: r.Status, Note: r.Note, Findings: len(r.Findings), Open: r.Open(), Routed: r.Routed, NotRouted: r.NotRouted, CostUSD: r.CostUSD, Model: r.Model,
		FailedClusters: r.FailedClusters, LeftOut: r.LeftOut, NotRechecked: r.NotRechecked, Provider: r.Provider, Effort: r.Effort, PickBy: r.PickBy, PickWhy: r.PickWhy, MovedUp: r.MovedUp, ModelPickWhy: r.ModelPickWhy, ModelPickTier: r.ModelPickTier}
	// Who pressed Run now is shown by their label; the sign-in subject
	// is only matched (owner-5).
	b.Trigger.BySubject = ""
	for _, p := range r.Proposals {
		if p.ID == "" {
			b.NotFiled++
		} else {
			b.Proposals++
		}
	}
	b.Health, b.Severities = r.Health()
	return b
}

// View is a job as AIOps › Jobs lists it.
type View struct {
	Job
	Label     string   `json:"label"`
	Agent     string   `json:"agent,omitempty"`
	AgentName string   `json:"agentName,omitempty"`
	Does      string   `json:"does,omitempty"`
	Events    []string `json:"events,omitempty"`
	// BuiltinTask is the kind's own instructions, which Task (the job's)
	// replaces when set; Reads and Proposes say what its agent reads and
	// what a run may make (JR-05). An empty BuiltinTask is a kind whose
	// instructions cannot be changed.
	BuiltinTask string `json:"builtinTask,omitempty"`
	Reads       string `json:"reads,omitempty"`
	Proposes    string `json:"proposes,omitempty"`
	// Schedulable says a schedule may start it; Manual that Run now may.
	Schedulable bool `json:"schedulable"`
	Manual      bool `json:"manual"`
	// Rebuild says Rebuild now is offered beside Run now (KN-29).
	Rebuild bool `json:"rebuild,omitempty"`
	// SuperAdmin says turning it on, its schedule, its clusters and Run
	// now are a SuperAdmin's (Kind.SuperAdmin); NoAI that no agent does
	// it, so it spends no budget and makes no findings.
	SuperAdmin bool `json:"superAdmin,omitempty"`
	NoAI       bool `json:"noAI,omitempty"`
	// Badge is said beside its name: "no AI" for Lestrade (Kind.Badge).
	Badge string `json:"badge,omitempty"`
	// KindLanes are the lanes its kind offers, which its dialog shows as
	// boxes (Kind.Lanes; Job.Lanes are those ticked, none for every one).
	KindLanes []string `json:"kindLanes,omitempty"`
	// KindModes says its kind has modes, Pilot and Live (Kind.Modes), and
	// Mode is the job's, filled in; KindSecond that it may ask a second
	// opinion in a pilot, and SecondChoices the providers and models it
	// may name (after M3).
	KindModes     bool          `json:"kindModes,omitempty"`
	KindSecond    bool          `json:"kindSecond,omitempty"`
	SecondChoices []ModelChoice `json:"secondChoices,omitempty"`
	// Triage is what the Anomaly triage job's page says of its triages:
	// its caps, its verdicts and how often people overruled them.
	Triage *TriageSummary `json:"triage,omitempty"`
	// WhenText is what starts it, in plain words (JB-05).
	WhenText string    `json:"whenText"`
	Next     time.Time `json:"next,omitzero"`
	// NextText is the next run in words when it has no time: "On the next
	// alert", "Paused".
	NextText string    `json:"nextText,omitempty"`
	Last     *RunBrief `json:"last,omitempty"`
	Running  bool      `json:"running"`
	// SpentToday is the day's spend, StoppedToday why the day's budget
	// stopped it.
	SpentToday   float64 `json:"spentToday"`
	StoppedToday string  `json:"stoppedToday,omitempty"`
	// Setup is its agent's model and effort as set now; nil for a job
	// without an agent.
	Setup *AgentSetup `json:"setup,omitempty"`
	// AgentOff says its agent is turned off ("the Summarizer is off"), on
	// or paused (JB-25): Run now is refused, and its scheduled and event
	// runs fail, until the agent is turned on.
	AgentOff string `json:"agentOff,omitempty"`
	// Unusable says why its agent cannot work now otherwise: its provider
	// cannot answer, or it does not work on the job's cluster.
	Unusable string `json:"unusable,omitempty"`
	// AgentNote, for a kind whose runs work without their agent
	// (Kind.WithoutAgent), says its agent cannot answer now and what its
	// runs do meanwhile; AgentOff and Unusable are empty then (jobs#2).
	AgentNote string `json:"agentNote,omitempty"`
	// External is a job run elsewhere (the backups to S3), with where the
	// rest of it is set; SetsSchedule says its schedule is set here, by a
	// SuperAdmin (owner-2).
	External     *ExternalState `json:"external,omitempty"`
	Where        string         `json:"where,omitempty"`
	Link         string         `json:"link,omitempty"`
	SetsSchedule bool           `json:"setsSchedule,omitempty"`
}

// describeWhen says what starts a job in plain words.
func describeWhen(w When) string {
	var parts []string
	if w.Schedule != nil {
		if sc, err := schedule.Parse(*w.Schedule); err == nil {
			parts = append(parts, sc.Describe())
		} else {
			parts = append(parts, "A schedule that is not valid: "+err.Error())
		}
	}
	switch w.Event {
	case EventAlert:
		e := "When an alert fires, warning and above"
		if w.Severity == SeverityError {
			e = "When an alert fires, errors only"
		}
		parts = append(parts, e)
	case EventReport:
		parts = append(parts, "When a report arrives")
	case EventSource:
		parts = append(parts, "When its source changes")
	case EventCase:
		parts = append(parts, "When a case is opened")
	case EventAnomaly:
		parts = append(parts, "When an anomaly is confirmed with no open case")
	case EventCompleted:
		parts = append(parts, "When a case is completed")
	}
	if len(parts) == 0 {
		return "Only when run by hand"
	}
	if len(parts) == 2 {
		return parts[0] + ", and " + strings.ToLower(parts[1][:1]) + parts[1][1:]
	}
	return parts[0]
}

var nextEvent = map[string]string{EventAlert: "On the next alert", EventReport: "On the next report", EventSource: "On the next change", EventCase: "On the next case", EventAnomaly: "On the next confirmed anomaly",
	EventCompleted: "On the next completed case"}

// view builds a job's row.
func (s *Service) view(ctx context.Context, rec jobsRecord, runs []Run, j Job, k Kind) View {
	v := View{Job: j, Label: k.Label, Agent: k.Agent, AgentName: k.AgentName, Does: k.Does, Events: k.Events, Schedulable: k.Schedulable, Manual: k.Schedulable || k.Run != nil && (slices.Contains(k.Events, EventAlert) || slices.Contains(k.Events, EventCompleted)),
		BuiltinTask: k.Task, Reads: k.Reads, Proposes: k.Proposes, Rebuild: k.Rebuild && k.Run != nil,
		SuperAdmin: k.SuperAdmin, NoAI: k.Agent == "" && k.NoFindings && k.External == nil, Badge: k.Badge, KindLanes: k.Lanes,
		KindModes: k.Modes, KindSecond: k.SecondOpinion}
	if j.Name != "" {
		v.Label = j.Name
	}
	v.Mode = j.ModeOf(k)
	if k.SecondOpinion {
		if mc, ok := s.agents().(ModelChooser); ok {
			v.SecondChoices = mc.ModelChoices(ctx)
		}
	}
	if k.ID == KindAnomalyTriage {
		v.Triage = s.triageSummary(ctx)
	}
	// The lowest priority is always said, the default filled in (CF-33).
	lowest := j.Lowest()
	v.MinPriority = &lowest
	v.WhenText = describeWhen(j.When)
	now := s.o.Now()
	if k.External != nil {
		v.Where, v.Link, v.Manual, v.SetsSchedule = k.External.Where, k.External.Link, true, k.External.SetSchedule != nil
		if st, err := k.External.State(ctx); err == nil {
			v.External = &st
			v.On = st.On
			v.SetBy, v.SetAt = st.SetBy, st.SetAt
			if st.When != "" {
				v.WhenText = st.When
			}
			v.When = When{Schedule: st.Spec}
			v.Next, v.Running = st.Next, st.Running
		} else {
			v.Unusable = err.Error()
		}
		if !v.On {
			v.NextText = "Paused"
		}
		return v
	}
	for _, r := range runs {
		if r.Job == j.ID {
			b := brief(r)
			v.Last = &b
			break
		}
	}
	s.mu.Lock()
	v.Running = len(s.sem[j.ID]) > 0
	s.mu.Unlock()
	if !v.Running && v.Last != nil && v.Last.Status == StatusRunning {
		v.Running = true
	}
	d := spentToday(rec, j.ID, now)
	v.SpentToday, v.StoppedToday = round(d.USD), d.Stopped
	switch {
	case !j.On:
		v.NextText = "Paused"
	default:
		if j.When.Schedule != nil {
			if sc, err := schedule.Parse(*j.When.Schedule); err == nil {
				v.Next = sc.Next(now)
			}
		}
		if v.Next.IsZero() {
			v.NextText = nextEvent[j.When.Event]
		}
	}
	if k.Agent != "" {
		if agents := s.agents(); agents == nil {
			v.Unusable = "The agents are not running on this console."
		} else {
			if ad, ok := agents.(AgentDescriber); ok {
				if st, ok := ad.SetupOf(ctx, k.Agent); ok {
					v.Setup = &st
				}
			}
			if ac, ok := agents.(AgentChecker); ok {
				if err := ac.Available(ctx, k.Agent); errors.Is(err, ErrAgentOff) {
					v.AgentOff = err.Error()
				} else if err != nil && k.WithoutAgent != "" {
					v.AgentNote = strings.TrimRight(strings.TrimSpace(err.Error()), ".") + ". " + k.WithoutAgent
				}
			}
			if cl := s.covered(j, nil); v.AgentOff == "" && v.AgentNote == "" && len(cl) > 0 {
				v.Unusable = agents.Usable(k.Agent, cl[0])
			}
			// A kind whose runs work without their agent is not shown as
			// failing (jobs#2).
			if k.WithoutAgent != "" && v.AgentOff != "" {
				v.AgentNote = strings.TrimRight(v.AgentOff, ".") + ". " + k.WithoutAgent
				v.AgentOff = ""
			}
		}
	}
	return v
}

// AgentReady says whether a job's agent can answer now, for a run a
// person starts outside Run now (a case's "Analyze again", jobs#11):
// nil, or why not in the words of agentReady (ErrNoAgent), or
// ErrNotFound for no such job.
func (s *Service) AgentReady(ctx context.Context, id string) error {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return err
	}
	j, k, ok := s.job(rec, id)
	if !ok {
		return fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
	}
	return s.agentReady(ctx, j, k)
}

// agentReady refuses a run asked by hand of a job whose agent cannot
// answer now (JB-25): turned off, or with a provider that cannot. Nothing
// is recorded; the error says why and what to do. Scheduled and event
// runs are not asked: they run and fail with the note, as nobody is at
// the screen to read a refusal.
func (s *Service) agentReady(ctx context.Context, j Job, k Kind) error {
	// A kind whose runs work without their agent runs (jobs#1, jobs#2).
	if k.WithoutAgent != "" {
		return nil
	}
	return s.agentAnswers(ctx, j, k)
}

// agentAnswers is agentReady whatever the kind: Rebuild now, which is all
// its agent's work, asks it.
func (s *Service) agentAnswers(ctx context.Context, j Job, k Kind) error {
	ac, ok := s.agents().(AgentChecker)
	if k.Agent == "" {
		return nil
	}
	if !ok {
		return nil
	}
	err := ac.Available(ctx, k.Agent)
	if err == nil {
		return nil
	}
	name := firstNonEmpty(k.AgentName, k.Agent)
	if errors.Is(err, ErrAgentOff) {
		return saidError{msg: fmt.Sprintf("The %s runs on the %s, which is off: turn it on in %s.", labelOf(j, k), name, AgentsPath), is: ErrNoAgent}
	}
	why := strings.TrimRight(strings.TrimSpace(err.Error()), ".")
	return saidError{msg: fmt.Sprintf("The %s runs on the %s, which cannot answer now: %s.", labelOf(j, k), name, why), is: ErrNoAgent}
}

// List lists the jobs.
func (s *Service) List(ctx context.Context) ([]View, error) {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return nil, err
	}
	runs, err := s.loadRuns(ctx)
	if err != nil {
		return nil, err
	}
	var out []View
	for _, j := range s.jobsOf(rec) {
		k, _ := s.o.Kinds.Kind(j.Kind)
		out = append(out, s.view(ctx, rec, runs.Runs, j, k))
	}
	return out, nil
}

// Get is one job.
func (s *Service) Get(ctx context.Context, id string) (View, error) {
	rec, err := s.loadJobs(ctx)
	if err != nil {
		return View{}, err
	}
	j, k, ok := s.job(rec, id)
	if !ok {
		return View{}, fmt.Errorf("%w: there is no job %q", ErrNotFound, id)
	}
	runs, err := s.loadRuns(ctx)
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, rec, runs.Runs, j, k), nil
}

// Settings are the jobs' settings.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	rec, err := s.loadJobs(ctx)
	return rec.Settings, err
}

// SaveSettings changes who may edit jobs and what agents on their own
// read with, and says what changed.
func (s *Service) SaveSettings(ctx context.Context, in Settings, by Person) (Settings, error) {
	for _, e := range in.Editors {
		if e == "superViewer" || e == "viewer" {
			return Settings{}, fmt.Errorf("%w: a Viewer or a SuperViewer only reads, so may not edit jobs", ErrInvalid)
		}
	}
	return s.editSettings(ctx, by, func(Settings) (Settings, error) { return in, nil })
}

// SaveOptions saves them as All options and a restore do (owner-41).
func (s *Service) SaveOptions(ctx context.Context, by options.Author, e options.Edit) error {
	_, err := s.editSettings(ctx, Person{Subject: by.Subject, Email: by.Email, Name: by.Name, From: by.From},
		func(cur Settings) (Settings, error) { return options.Patch(OptionGroup, cur, e) })
	return err
}

// checked is the settings as they are kept, or what is wrong with them: a
// page's, All options' and a restore's alike.
func (in Settings) checked() (Settings, error) {
	var editors []string
	for _, e := range in.Editors {
		switch e {
		case "admin":
			editors = []string{e}
		case "superAdmin":
		case "superViewer", "viewer":
			// Saved before 0.15.1, or in a backup of then: a role that only
			// reads edits nothing, so it is left out.
		default:
			return Settings{}, fmt.Errorf("%w: %q is not a role that may edit jobs (admin)", ErrInvalid, e)
		}
	}
	role := in.ReaderRole
	if role == "" {
		role = ReaderViewer
	}
	if role != ReaderViewer && role != ReaderSuperViewer {
		return Settings{}, fmt.Errorf("%w: agents on their own read as a Viewer or a SuperViewer, never with a role that may change anything", ErrInvalid)
	}
	group := strings.TrimSpace(in.ReaderGroup)
	if role == ReaderSuperViewer {
		group = ""
	}
	in.Editors, in.ReaderRole, in.ReaderGroup = editors, role, group
	return in, nil
}

// editSettings is the one way they are saved: what change makes of them.
func (s *Service) editSettings(ctx context.Context, by Person, change func(Settings) (Settings, error)) (Settings, error) {
	var before, saved Settings
	err := s.updateJobs(ctx, func(rec *jobsRecord) error {
		before = rec.Settings
		in, err := change(before)
		if err != nil {
			return err
		}
		if saved, err = in.checked(); err != nil {
			return err
		}
		saved.SetBy, saved.SetAt = by.Label(), s.o.Now().UTC()
		rec.Settings = saved
		return nil
	})
	if err != nil {
		return Settings{}, err
	}
	s.record(audit.Event{Action: ActionSettings, Who: audit.Who{Subject: by.Subject, Email: by.Email, Name: by.Name}, Target: "jobs", From: by.From, Outcome: audit.OutcomeOK,
		Detail: fmt.Sprintf("who may edit jobs: SuperAdmin%s → SuperAdmin%s; agents on their own read as %s%s → %s%s",
			listOr(before.Editors), listOr(saved.Editors), before.Role(), groupOf(before.ReaderGroup), saved.Role(), groupOf(saved.ReaderGroup))})
	return saved, nil
}

func listOr(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return ", " + strings.Join(l, ", ")
}

func groupOf(g string) string {
	if g == "" {
		return ""
	}
	return " (group " + g + ")"
}

// MayEdit says whether a person holding these roles may edit jobs: a
// SuperAdmin always, an Admin when the settings list that role; a role that
// only reads never, whatever was saved before 0.15.1.
func (s Settings) MayEdit(admin bool, held []string) bool {
	if admin {
		return true
	}
	return slices.Contains(held, "admin") && slices.Contains(s.Editors, "admin")
}
