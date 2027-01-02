package sherlock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/scrub"
)

// Toolbox is the read-only tools for one person in one cluster.
type Toolbox interface {
	Defs() []ToolDef
	// Label says what a call does, for the steps shown under the answer:
	// "Read pod web/api-0".
	Label(name string, input json.RawMessage) string
	Run(ctx context.Context, name string, input json.RawMessage) ToolResult
}

// ToolResult is what a tool returns to the model.
type ToolResult struct {
	Text string
	// Refs are the objects the result shows, which the answer may cite.
	Refs  []Ref
	Error bool
	// Chart is the chart of a metric query over a window, which the answer
	// draws under its text (Phase 14): never its samples.
	Chart *ChartRef
}

// Step is one tool call, as shown under an answer.
type Step struct {
	Label  string `json:"label"`
	Tool   string `json:"tool"`
	Status string `json:"status"` // running, done, failed
}

// Msg is one message of a conversation as the browser shows it.
type Msg struct {
	ID   int    `json:"id"`
	Role string `json:"role"` // user or sherlock
	Text string `json:"text"`
	// Note is what the model wrote before reading the cluster once more:
	// shown while the next round runs, never part of the answer, gone
	// when the answer is done (asked October 30, 2026).
	Note   string `json:"note,omitempty"`
	Steps  []Step `json:"steps,omitempty"`
	Refs   []Ref  `json:"refs,omitempty"`
	Status string `json:"status,omitempty"` // thinking, answering, done, stopped, failed
	Error  string `json:"error,omitempty"`
	// Asker names who asked, in a conversation shared by the people who
	// work a case (CF-47).
	Asker string    `json:"asker,omitempty"`
	At    time.Time `json:"at"`
	// FirstAt is when the first step or word arrived; DoneAt when the
	// answer ended.
	FirstAt *time.Time `json:"firstAt,omitempty"`
	DoneAt  *time.Time `json:"doneAt,omitempty"`
	Model   string     `json:"model,omitempty"`
	Usage   *Usage     `json:"usage,omitempty"`
	CostUSD float64    `json:"costUSD,omitempty"`
	// View is what the answer changed in the asking window's view (P6U-10).
	View []ViewChange `json:"view,omitempty"`
	// Show is what the window left undone, for the answer's Show in 221B
	// button (SR-15).
	Show []ViewShow `json:"show,omitempty"`
	// Agent is who answered, when not Sherlock as the settings have it
	// (Phase 12); Hands are the parts it handed to other agents.
	Agent string  `json:"agent,omitempty"`
	Hands []*Hand `json:"hands,omitempty"`
	// Charts are the charts of its metric queries, the first MaxCharts,
	// drawn under it as each reader may see them; ChartsLeft counts the
	// queries after those, which are not drawn (Phase 14).
	Charts     []ChartRef `json:"charts,omitempty"`
	ChartsLeft int        `json:"chartsLeft,omitempty"`
	// --- Effort and Auto (phase-13.1-ai, AI-48) ---
	// Effort is the effort the answer ran at, "" for its model's default.
	// Under Auto, PickBy says how it and the model were picked (classifier
	// or fixed), PickWhy why, PickCostUSD what the classifier's call cost,
	// and MovedUpFrom the model this message moved the conversation up
	// from, when it did.
	Effort      string  `json:"effort,omitempty"`
	PickBy      string  `json:"pickBy,omitempty"`
	PickWhy     string  `json:"pickWhy,omitempty"`
	PickCostUSD float64 `json:"pickCostUSD,omitempty"`
	MovedUpFrom string  `json:"movedUpFrom,omitempty"`
}

// Key names a conversation: one per session and cluster.
type Key struct {
	Session string
	Cluster string
}

// Conversation is a person's conversation with Sherlock about a cluster.
// It lives on the server for the session, so every window of the session
// shows it (P5-08) and a reload keeps it.
type Conversation struct {
	ID string

	mu       sync.Mutex
	msgs     []*Msg
	history  []Message
	starts   []int // where each question starts in history
	known    Known
	busy     bool
	cancel   context.CancelFunc
	seq      int
	lastUsed time.Time
	subs     map[chan struct{}]struct{}
	rev      int
	// The UI actions sent to the browser, and those waiting for a result.
	uiOut  []UIRequest
	uiSeq  int
	uiWait map[string]uiWaiter
	// traces are the tool calls of the latest answers, by message, for
	// saving one as a test case (Phase 12).
	traces map[int]Trace
	// signed is the instructions and the tools the thinking kept was
	// signed over (samePrefixLocked).
	signed [sha256.Size]byte
	// kept says a Keeper keeps it (a case's, CF-47); forgotten that it was
	// dropped (the case closed), so nothing more is saved of it.
	kept      bool
	forgotten bool
}

// Trace is an answer's question and tool calls, as sent to the model.
type Trace struct {
	Agent    string     `json:"agent"`
	Cluster  string     `json:"cluster"`
	Question string     `json:"question"`
	Answer   string     `json:"answer"`
	Tools    []Recorded `json:"tools"`
	At       time.Time  `json:"at"`
}

// maxTraces bounds the traces a conversation keeps.
const maxTraces = 20

// View is a conversation as the browser receives it.
type View struct {
	ID       string `json:"id"`
	Messages []*Msg `json:"messages"`
	Busy     bool   `json:"busy"`
	Rev      int    `json:"rev"`
}

// View returns the conversation as it is now.
func (c *Conversation) View() View {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.viewLocked()
}

func (c *Conversation) viewLocked() View {
	out := make([]*Msg, len(c.msgs))
	for i, m := range c.msgs {
		cp := *m
		cp.Steps = append([]Step(nil), m.Steps...)
		cp.Refs = append([]Ref(nil), m.Refs...)
		cp.View = append([]ViewChange(nil), m.View...)
		cp.Show = append([]ViewShow(nil), m.Show...)
		cp.Hands = copyHands(m.Hands)
		cp.Charts = viewCharts(m.Charts)
		out[i] = &cp
	}
	return View{ID: c.ID, Messages: out, Busy: c.busy, Rev: c.rev}
}

// Subscribe returns a channel told about every change; Unsubscribe stops it.
func (c *Conversation) Subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	c.mu.Lock()
	c.subs[ch] = struct{}{}
	c.mu.Unlock()
	return ch
}

func (c *Conversation) Unsubscribe(ch chan struct{}) {
	c.mu.Lock()
	delete(c.subs, ch)
	c.mu.Unlock()
}

// changedLocked tells the subscribers.
func (c *Conversation) changedLocked() {
	c.rev++
	for ch := range c.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Settings are what an administrator chose, read for every question.
type Settings struct {
	Model string
	Caps  Caps
	// PriceIn and PriceOut, when set, price the model in US dollars per
	// million tokens; otherwise the listed price, or the highest. With
	// only one set, the other counts at the highest listed price.
	PriceIn, PriceOut float64
}

// Price is the model with the price its spend is counted at.
func (s Settings) Price() Model {
	m, _ := ModelOf(s.Model)
	if s.PriceIn > 0 || s.PriceOut > 0 {
		dear := dearest()
		// What reading from the cache costs at a price of the
		// administrator's is not known: a tenth, as on most models.
		m.In, m.Out, m.LongAbove, m.CacheShare = s.PriceIn, s.PriceOut, 0, 0
		if m.In <= 0 {
			m.In = dear.In
		}
		if m.Out <= 0 {
			m.Out = dear.Out
		}
	}
	return m
}

// Options configure the service.
type Options struct {
	Client   *Client
	Ledger   *Ledger
	Settings func() Settings
	// Secrets are values never to send, such as the API key itself.
	Secrets func() []string
	// CommandOK says whether Watson would run a command line; nil checks
	// none. An answer's shell blocks are kept to what it runs (FixBlocks).
	CommandOK func(line string) error
	// Commands is the sentence that says what Watson runs, for the
	// built-in instructions (watson.Commands, S-1).
	Commands string
	Audit    *audit.Log
	Now      func() time.Time
	Logger   *slog.Logger
	// MaxRounds bounds the tool rounds of one answer; 0 is
	// DefaultMaxRounds.
	MaxRounds int
	// MaxTokens bounds one reply, its thinking included.
	MaxTokens int
	// Idle is how long an unused conversation is kept.
	Idle time.Duration
	// MaxResult bounds one tool result, in characters.
	MaxResult int
	// MaxHistory bounds what is sent of the conversation, in characters.
	MaxHistory int
	// MaxQuestions bounds the questions, with their answers, a
	// conversation shows; older ones are dropped.
	MaxQuestions int
	// UITimeout is how long a UI action waits for the browser.
	UITimeout time.Duration
	// Agent resolves an agent for a question (Phase 12): its model and
	// provider, instructions, tools, budget and the agents it can hand
	// work to. nil answers as Sherlock with Settings and Client.
	Agent func(id string, q Question) (Agent, error)
	// OnAnswer is told of every answer that ended, for the pilot's log.
	OnAnswer func(Answered)
	// Knowledge answers ask_knowledge from Mycroft's wiki and the
	// sources' excerpts (Phase 12, ADR-96); nil answers NoKnowledge.
	// exceptions says the question's asker may be given the accepted
	// exceptions (Question.Exceptions, KN-32).
	Knowledge func(ctx context.Context, query string, limit int, exceptions bool) ([]KnowledgeHit, error)
	// Live answers lookup_live_sources from the live knowledge sources
	// (0.12.1, KN-40); nil answers NoLive.
	Live func(ctx context.Context, query string) (LiveLookup, error)
	// Keeper keeps the conversations that outlive a session: a case's
	// (Phase 12, wave 6f, CF-47); nil keeps none.
	Keeper Keeper
}

// Answered is an answer that ended, as OnAnswer is told of it.
type Answered struct {
	Agent   string
	Version string
	Who     audit.Who
	Cluster string
	Msg     Msg
	Trace   Trace
}

// Service keeps the conversations and answers questions.
type Service struct {
	opts  Options
	mu    sync.Mutex
	convs map[Key]*Conversation
	// running counts answers in progress, for /metrics.
	running int
	wg      sync.WaitGroup
	// noUsage names the providers and models seen to report no usage.
	noUsage map[string]bool
	// recent are the latest answers' traces, newest last, for a replay.
	recent []Trace
}

// maxRecent bounds the traces kept for replays.
const maxRecent = 60

// New returns the service.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.MaxRounds <= 0 {
		o.MaxRounds = DefaultMaxRounds
	}
	if o.MaxTokens <= 0 {
		o.MaxTokens = DefaultMaxTokens
	}
	if o.Idle <= 0 {
		o.Idle = 12 * time.Hour
	}
	if o.MaxResult <= 0 {
		o.MaxResult = 24_000
	}
	if o.MaxHistory <= 0 {
		o.MaxHistory = 360_000
	}
	if o.MaxQuestions <= 0 {
		o.MaxQuestions = 100
	}
	if o.UITimeout <= 0 {
		o.UITimeout = UITimeout
	}
	if o.Settings == nil {
		o.Settings = func() Settings { return Settings{Model: DefaultModel} }
	}
	if o.Ledger == nil {
		o.Ledger = NewLedger(nil, o.Now, o.Logger)
	}
	return &Service{opts: o, convs: map[Key]*Conversation{}, noUsage: map[string]bool{}}
}

// noteNoUsage warns, once for each provider and model, of answers whose
// spend can only be estimated.
func (s *Service) noteNoUsage(client *Client, model string) {
	who := client.provider().Name() + " with " + model
	s.mu.Lock()
	seen := s.noUsage[who]
	s.noUsage[who] = true
	s.mu.Unlock()
	if !seen {
		s.opts.Logger.Warn("the model's API reports no token use; Sherlock's spend is estimated, at about 4 characters a token", "provider", who)
	}
}

// NoUsage names the providers and models that have reported no usage since
// the console started, whose spend is an estimate.
func (s *Service) NoUsage() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.noUsage))
	for who := range s.noUsage {
		out = append(out, who)
	}
	sort.Strings(out)
	return out
}

// Ledger is the spend.
func (s *Service) Ledger() *Ledger { return s.opts.Ledger }

// Conversation returns the conversation for a key, making it if needed:
// a kept one (CF-47) is read from its keeper.
func (s *Service) Conversation(k Key) *Conversation {
	s.mu.Lock()
	if c := s.convs[k]; c != nil {
		c.mu.Lock()
		c.lastUsed = s.opts.Now()
		c.mu.Unlock()
		s.mu.Unlock()
		return c
	}
	s.mu.Unlock()
	c := &Conversation{ID: newID(), known: Known{}, subs: map[chan struct{}]struct{}{}, uiWait: map[string]uiWaiter{}, traces: map[int]Trace{}}
	if kp := s.keeperOf(k); kp != nil {
		c.kept = true
		s.loadKept(c, kp, k)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if have := s.convs[k]; have != nil {
		c = have
	} else {
		s.convs[k] = c
	}
	c.mu.Lock()
	c.lastUsed = s.opts.Now()
	c.mu.Unlock()
	return c
}

// Running says how many answers are in progress.
func (s *Service) Running() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Count says how many conversations are kept.
func (s *Service) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.convs)
}

// Sweep forgets conversations unused for longer than the idle time, and
// those of sessions that ended (alive says whether a session is).
func (s *Service) Sweep(alive func(session string) bool) {
	now := s.opts.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, c := range s.convs {
		c.mu.Lock()
		// A kept conversation is no session's: it goes when idle only, and
		// is read again from its keeper when next used.
		gone := !c.busy && (now.Sub(c.lastUsed) > s.opts.Idle || (alive != nil && k.Session != "" && !c.kept && !alive(k.Session)))
		c.mu.Unlock()
		if gone {
			delete(s.convs, k)
		}
	}
}

// ErrBusy is returned while an answer is still coming.
var ErrBusy = errors.New("Sherlock is still answering the last question; wait for it or stop it")

// Question is one question to answer.
type Question struct {
	Key     Key
	Text    string
	Cluster string // the cluster's name, for the prompt
	Version string
	// Platform describes the cluster for the prompt: its distribution,
	// the operating systems of its nodes and its add-ons, with the
	// guidance for each (platform.Profile.Prompt). Empty, the prompt
	// names only the cluster and its version.
	Platform string
	// Notes are what the administrators wrote about their infrastructure
	// (R2-05), after the cluster's description.
	Notes string
	// Instructions replace the built-in block when set (R2-05 review).
	Instructions string
	Tools        Toolbox
	Who          audit.Who
	From         string
	// Window is the console window whose view the UI actions change: the
	// one that asked, or the main window Sherlock's own window follows
	// (P6U-08). Empty when there is none.
	Window string
	// WindowSession is the session that window belongs to, in a
	// conversation several people share (a case's or a proposed change's):
	// only that session receives the view actions and may post their
	// results, so they change only the asker's own window (SR-19). Empty
	// in a person's own conversation, whose key is their session.
	WindowSession string
	// View is that window's view state when asked (P6U-03).
	View string
	// Zone is the time zone the person reads times in, by its name
	// ("Europe/Paris"), as their browser picks it (MX-77): the prompt's
	// time says it, so the answer gives times there. Empty, or a name
	// the console does not know, says none.
	Zone string
	// ViewChanges offers the UI actions that change the view (P6U-14).
	ViewChanges bool
	// Commands is the sentence of the built-in instructions that says what
	// Watson runs (watson.Commands, S-1), since this package cannot import
	// watson; empty, the service's Options.Commands.
	Commands string
	// Agent is the agent asked (Phase 12); "" is Sherlock.
	Agent string
	// SuperAdmin says the person asking is a SuperAdmin: Sherlock's setup
	// skill is theirs, while Getting started has a step open (GS-07).
	SuperAdmin bool
	// Context is what a kept conversation starts from, sent before its
	// first question each time (a case, quoted as data: CF-47).
	Context string
	// Exceptions says ask_knowledge may give the accepted exceptions the
	// question matches (KN-32): the asker sees the cases, who read the
	// exceptions in Library › Exceptions, or a job whose answers stay
	// with them. Never for a reporter's question (the report triage);
	// false gives none.
	Exceptions bool
	// Meter, when set, counts every model call of a run on its own, the
	// agents it hands work to included, and stops the run before a call
	// once it says so (a job's budget, JB-10).
	Meter Meter
	// Run, in a job's run, is what Auto's rules weighed for the step: a
	// task handed over in it is picked within them (AI-46).
	Run *RunLimits

	// agent is the agent resolved, for its prompt.
	agent *Agent
}

// Meter counts what a run on its own spends and says when it must stop:
// a job's run gives one, so that its budget holds within the agent's
// rounds and its hand-overs, not only between the run's calls (JB-10).
type Meter interface {
	// Spend counts one model call that ended: its input tokens (cache
	// included), its output tokens and its cost.
	Spend(in, out int, usd float64)
	// Stop says why no other model call may start; nil while one may.
	Stop() error
}

// DefaultMaxTokens bounds one reply, its thinking included, and
// LongMaxTokens one at high effort and above (longThought).
const (
	DefaultMaxTokens = 16000
	LongMaxTokens    = 64000
)

// MaxQuestion bounds a question, in characters.
const MaxQuestion = 4000

// Ask starts answering a question; the answer arrives in the conversation.
func (s *Service) Ask(q Question) (*Conversation, error) {
	text := strings.TrimSpace(q.Text)
	if text == "" {
		return nil, errors.New("ask a question")
	}
	if len(text) > MaxQuestion {
		return nil, fmt.Errorf("a question is kept to %d characters", MaxQuestion)
	}
	q.Text = text
	a, err := s.agentFor(q.Agent, q)
	if err != nil {
		return nil, err
	}
	if err := s.capsErr(context.Background(), &a); err != nil {
		s.record(q, "", nil, Usage{}, 0, audit.OutcomeDenied, err.Error())
		return nil, err
	}
	c := s.Conversation(q.Key)
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return c, ErrBusy
	}
	now := s.opts.Now()
	// A kept conversation's history is rebuilt from what everyone sees
	// (CF-47): the questions and answers, the context first.
	if c.kept {
		c.history, c.starts = keptHistory(c.msgs, q.Context)
	}
	c.seq++
	question := &Msg{ID: c.seq, Role: "user", Text: text, At: now}
	if c.kept {
		question.Asker = firstNonEmpty(q.Who.Name, q.Who.Email, q.Who.Subject, "someone")
	}
	c.msgs = append(c.msgs, question)
	c.seq++
	ans := &Msg{ID: c.seq, Role: "sherlock", Status: "thinking", At: now, Model: a.Model, Effort: s.clientOf(&a).EffortSent(a.Model, a.Effort)}
	if a.ID != SherlockID {
		ans.Agent = a.ID
	}
	c.msgs = append(c.msgs, ans)
	// A conversation kept open for days shows its last questions only, as
	// the history sent to the model holds the last ones only: each change
	// sends the whole conversation to every panel that shows it.
	limit := 2 * s.opts.MaxQuestions
	if c.kept {
		limit = KeptMessages
	}
	if n := len(c.msgs) - limit; n > 0 {
		c.msgs = append([]*Msg(nil), c.msgs[n:]...)
	}
	c.starts = append(c.starts, len(c.history))
	content := []Block{{Type: "text", Text: text}}
	if c.kept && len(c.history) == 0 && q.Context != "" {
		content = append([]Block{{Type: "text", Text: q.Context}}, content...)
	}
	if v := s.viewBlock(q.View); v != "" {
		content = append(content, Block{Type: "text", Text: v})
	}
	c.history = append(c.history, Message{Role: "user", Content: content})
	ctx, cancel := context.WithCancel(context.Background())
	c.busy, c.cancel = true, cancel
	c.changedLocked()
	kept := c.kept
	c.mu.Unlock()
	if kept {
		s.keep(c, q.Key)
	}

	s.mu.Lock()
	s.running++
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		s.answer(ctx, c, ans, q, a)
		if kept {
			s.keep(c, q.Key)
		}
		s.mu.Lock()
		s.running--
		s.mu.Unlock()
	}()
	return c, nil
}

// Complete asks the model one thing, with no conversation and no tools:
// writing or weighing a script. The text is scrubbed first, it counts
// against the spending caps, and it is audited as a question is.
func (s *Service) Complete(ctx context.Context, who audit.Who, cluster, label, system, text string) (string, error) {
	return s.CompleteAs(ctx, "", who, cluster, label, system, text)
}

// CompleteAs is Complete answered by an agent (Phase 12): its model and
// provider, with its instructions before system, against its budget too.
// "" is Sherlock.
func (s *Service) CompleteAs(ctx context.Context, agent string, who audit.Who, cluster, label, system, text string) (string, error) {
	c, err := s.CompleteMeasured(ctx, agent, who, cluster, label, system, text)
	return c.Text, err
}

// Completion is an answer of CompleteMeasured, with what it took (KN-27):
// the model, the tokens and cost, the most the model was let write, and
// whether the answer was cut there (the provider stopped it at its
// output limit).
type Completion struct {
	Text      string
	Model     string
	In, Out   int
	CostUSD   float64
	MaxTokens int
	Cut       bool
	// Provider is the provider it ran on, by name; Effort the effort it
	// answered at ("" the model's default), and PickBy and PickWhy how
	// Auto picked it, "" when it was set (jobs#12).
	Provider, Effort, PickBy, PickWhy string
}

// CompleteMeasured is CompleteAs saying what the answer took, and whether
// it was cut at the output limit, for a caller that keeps its own count
// (a Wiki sync job's run, KN-27). The spend is counted and audited as
// CompleteAs does; a failed call says what it spent too.
func (s *Service) CompleteMeasured(ctx context.Context, agent string, who audit.Who, cluster, label, system, text string) (Completion, error) {
	q := Question{Text: label, Cluster: cluster, Who: who, Key: Key{Cluster: cluster}, Agent: agent}
	a, err := s.agentFor(agent, q)
	if err != nil {
		return Completion{}, err
	}
	return s.CompleteAgent(ctx, a, q, system, text)
}

// CompleteAgent is CompleteMeasured with the agent resolved already: a
// job's step whose Auto the run's rules picked (PickRun, which leaves the
// agent with no chooser), or an agent on another provider's model for one
// question (a second opinion, after M3). q names the call for its audit
// record: who asked, on what cluster, and its label as q.Text.
func (s *Service) CompleteAgent(ctx context.Context, a Agent, q Question, system, text string) (Completion, error) {
	if err := s.capsErr(ctx, &a); err != nil {
		s.record(q, "", nil, Usage{}, 0, audit.OutcomeDenied, err.Error())
		return Completion{}, err
	}
	// Auto picks no word for one request: the defaults (AI-44).
	if a.Auto != nil {
		ch := a.Auto.Choose(ctx, ChooseInput{Single: true})
		applyChoice(&a, ch)
	}
	blocks := []Block{{Type: "text", Text: system}}
	if s.opts.Agent != nil && strings.TrimSpace(a.Instructions) != "" {
		blocks = []Block{{Type: "text", Text: a.Instructions}, {Type: "text", Text: system}}
	}
	req := Request{Model: a.Model, MaxTokens: s.maxTokens(&a), System: blocks,
		Messages: []Message{{Role: "user", Content: []Block{{Type: "text", Text: scrub.Known(scrub.Text(text), a.Secrets)}}}}, OutputConfig: topEffort(&a), Agent: a.ID}
	resp, err := s.clientOf(&a).Stream(ctx, req, func(Delta) {})
	cost := a.Price.Cost(resp.Usage)
	s.opts.Ledger.AddFor(context.Background(), a.ID, a.Provider, cost, true)
	if serr := s.opts.Ledger.Save(context.Background()); serr != nil {
		s.opts.Logger.Warn("saving the Sherlock spend failed", "err", serr)
	}
	agentNote := ""
	if a.ID != SherlockID {
		agentNote = "agent " + a.ID
	}
	out := Completion{Model: a.Model, In: resp.Usage.Prompt(), Out: resp.Usage.OutputTokens, CostUSD: cost, MaxTokens: req.MaxTokens, Cut: resp.StopReason == "max_tokens",
		Provider: a.ProviderName, Effort: a.Effort, PickBy: a.PickBy, PickWhy: a.PickWhy}
	if err != nil {
		s.record(q, a.Model, nil, resp.Usage, cost, audit.OutcomeFailed, strings.TrimPrefix(agentNote+"; "+err.Error(), "; "))
		return out, errors.New(explain(err))
	}
	s.record(q, a.Model, nil, resp.Usage, cost, audit.OutcomeOK, agentNote)
	var b strings.Builder
	for _, block := range resp.Content {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	out.Text = b.String()
	return out, nil
}

// Stop stops the answer in progress, if any.
func (s *Service) Stop(k Key) bool {
	s.mu.Lock()
	c := s.convs[k]
	s.mu.Unlock()
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.busy || c.cancel == nil {
		return false
	}
	c.cancel()
	return true
}

// Reset starts the conversation over, stopping any answer in progress.
func (s *Service) Reset(k Key) {
	s.mu.Lock()
	c := s.convs[k]
	s.mu.Unlock()
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	c.msgs, c.history, c.starts, c.known = nil, nil, nil, Known{}
	c.changedLocked()
	c.mu.Unlock()
}

// Wait waits for the answers in progress, for tests.
func (s *Service) Wait() { s.wg.Wait() }

// Drain waits for the answers in progress until ctx ends, for shutdown.
// What is still running then is stopped, and has settle more to save its
// spend and write its audit record (P5-05), which every answer does as it
// ends.
func (s *Service) Drain(ctx context.Context, settle time.Duration) {
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	s.mu.Lock()
	convs := make([]*Conversation, 0, len(s.convs))
	for _, c := range s.convs {
		convs = append(convs, c)
	}
	s.mu.Unlock()
	for _, c := range convs {
		c.mu.Lock()
		if c.cancel != nil {
			c.cancel()
		}
		c.mu.Unlock()
	}
	t := time.NewTimer(settle)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		s.opts.Logger.Warn("answers were still ending when the console stopped")
	}
}

// answer runs the rounds of one answer: the model replies, the tools it
// asks for run, their results go back, until it is done.
func (s *Service) answer(ctx context.Context, c *Conversation, ans *Msg, q Question, a Agent) {
	// Under Auto the effort goes as a system message after each question
	// (pick), never at the top level, whose change would cost the cache.
	auto := a.Auto != nil
	if auto {
		s.pick(ctx, c, ans, q, &a)
	}
	top := topEffort(&a)
	if auto {
		top = nil
	}
	// want is the effort this answer runs at: what Auto picked, or what
	// is set ("" its model's default).
	want := a.Effort
	model := a.Price
	client := s.clientOf(&a)
	q.agent = &a
	ch := &chain{agents: []string{a.ID}}
	var trace []Recorded
	hseq := 0
	r := &run{conv: c, chain: ch, known: c.known, hands: &ans.Hands, seq: &hseq, trace: &trace}
	var (
		total     Usage
		cost      float64
		estimated bool
		tools     []string
		outcome   = audit.OutcomeOK
		detail    string
		ui        uiLog
	)
	// Only Sherlock changes the person's view; another agent asked
	// directly may only suggest a view in words.
	defs := defsFor(&a, q.Tools, 0)
	if !a.Compact {
		defs = append(defs, uiDefs(q.ViewChanges && a.ID == SherlockID)...)
	}
	// The tools carry no breakpoint of their own in a conversation: they
	// come first, so the system blocks' breakpoints cache them too, and
	// the history takes the two left (withHistoryCache, AI-50).
	if q.Commands == "" {
		q.Commands = s.opts.Commands
	}
	system := systemPrompt(q, s.opts.Now())
	// The time goes with the question, not in the system blocks: there it
	// changed the prefix every minute, and the history after it could
	// never be read from the cache at the next turn (AI-50).
	if n := len(system); n > 2 {
		now := system[n-1]
		system = system[:n-1]
		c.mu.Lock()
		if k := len(c.starts); k > 0 && c.starts[k-1] < len(c.history) && c.history[c.starts[k-1]].Role == "user" {
			at := c.starts[k-1]
			m := c.history[at]
			m.Content = append(append([]Block(nil), m.Content...), now)
			c.history[at] = m
		}
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.samePrefixLocked(system, defs)
	c.mu.Unlock()
	first := func() {
		if ans.FirstAt == nil {
			t := s.opts.Now()
			ans.FirstAt = &t
		}
	}
	// lead is the text written before view calls alone (withLead): the
	// answer's, however the answer ends (sherlock#12).
	lead := ""
	finish := func(status, errText string) {
		// The conversations lock is let go before the services is taken:
		// Sweep takes the services and then each conversations, so holding
		// both the other way round could leave the two waiting for ever.
		c.mu.Lock()
		held := true
		defer func() {
			if held {
				c.mu.Unlock()
			}
		}()
		now := s.opts.Now()
		text, cited := Cite(FixBlocks(passOn(withLead(lead, answerOr(ans.Text, ans.Note)), ans.Hands), s.opts.CommandOK), c.known)
		ans.Text, ans.Refs, ans.Note = text, cited, ""
		for i := range ans.Steps {
			if ans.Steps[i].Status == "running" {
				ans.Steps[i].Status = "failed"
			}
		}
		ans.Status, ans.Error, ans.DoneAt = status, errText, &now
		u := total
		ans.Usage, ans.CostUSD = &u, cost
		c.repairLocked(status)
		c.busy, c.cancel = false, nil
		c.lastUsed = now
		tr := Trace{Agent: a.ID, Cluster: q.Key.Cluster, Question: q.Text, Answer: ans.Text, Tools: trace, At: now}
		c.traces[ans.ID] = tr
		for id := range c.traces {
			if len(c.traces) <= maxTraces {
				break
			}
			if id < ans.ID-2*maxTraces {
				delete(c.traces, id)
			}
		}
		c.changedLocked()
		done := *ans
		c.mu.Unlock()
		held = false
		s.mu.Lock()
		if status == "done" {
			s.recent = append(s.recent, tr)
			if len(s.recent) > maxRecent {
				s.recent = append([]Trace(nil), s.recent[len(s.recent)-maxRecent:]...)
			}
		}
		s.mu.Unlock()
		if s.opts.OnAnswer != nil {
			go s.opts.OnAnswer(Answered{Agent: a.ID, Version: a.Version, Who: q.Who, Cluster: q.Key.Cluster, Msg: done, Trace: tr})
		}
	}
	// The view changes the answer made are held until it is complete
	// (SR-18): applied together, in order, once it is done; kept for the
	// Show in 221B button when it stops or fails.
	end := func(status, errText string) {
		if status == "done" {
			s.flushUI(ctx, c, ans, q, &ui)
		} else {
			c.keepHeld(ans, &ui, "stopped")
		}
		finish(status, errText)
	}
	defer func() {
		if err := s.opts.Ledger.Save(context.Background()); err != nil {
			s.opts.Logger.Warn("saving the Sherlock spend failed", "err", err)
		}
		if u := ui.String(); u != "" {
			detail = strings.TrimPrefix(detail+"; "+u, "; ")
		}
		if estimated {
			detail = strings.TrimPrefix(detail+"; tokens and cost estimated, not all reported by the model's API", "; ")
		}
		if a.ID != SherlockID || len(ch.asked) > 0 || (a.Version != "" && a.Version != "live") {
			who := "agent " + a.ID
			if len(ch.asked) > 0 {
				who += "; hand-overs [" + strings.Join(ch.asked, ", ") + "]"
			}
			if a.Version != "" && a.Version != "live" {
				who += "; instructions " + a.Version
			}
			detail = strings.TrimPrefix(detail+"; "+who, "; ")
		}
		s.record(q, a.Model, tools, total, cost, outcome, detail)
	}()

	for round := 0; ; round++ {
		err := ch.stop
		if err == nil {
			err = s.capsErr(ctx, &a)
		}
		if err != nil && (round > 0 || ch.stop != nil) {
			outcome, detail = audit.OutcomeDenied, err.Error()
			end("stopped", err.Error())
			return
		}
		if round >= s.opts.MaxRounds {
			c.mu.Lock()
			ans.Text = strings.TrimSpace(withLead(lead, answerOr(ans.Text, ans.Note)) + "\n\nI stopped after reading the cluster " + fmt.Sprint(s.opts.MaxRounds) + " times without reaching an answer. Ask a narrower question, naming the object.")
			lead = ""
			c.mu.Unlock()
			outcome, detail = audit.OutcomeFailed, "too many tool rounds"
			end("done", "")
			return
		}
		c.mu.Lock()
		s.trimLocked(c)
		if ctx.Err() == nil {
			keepEffortLocked(c, a.Model, want, auto)
		}
		turn := -1
		if k := len(c.starts); k > 0 {
			turn = c.starts[k-1]
		}
		// The last round's note is kept in the history as it is sent: the
		// reply is signed over it, and the next question replays it
		// (sherlock#10).
		c.history = lastRound(c.history, round, s.opts.MaxRounds)
		req := withHistoryCache(Request{Model: a.Model, MaxTokens: s.maxTokens(&a), System: system, Messages: append([]Message(nil), c.history...), Tools: defs, OutputConfig: top, Agent: a.ID}, turn)
		c.mu.Unlock()
		// Each round's text starts afresh: the answer is the last round's.
		var roundText strings.Builder
		resp, err := client.Stream(ctx, req, func(d Delta) {
			c.mu.Lock()
			defer c.mu.Unlock()
			first()
			if d.Text != "" {
				roundText.WriteString(d.Text)
				ans.Text, ans.Note = roundText.String(), ""
				ans.Status = "answering"
			}
			c.changedLocked()
		})
		used := model.Cost(resp.Usage)
		total = total.Add(resp.Usage)
		cost += used
		estimated = estimated || resp.Estimated
		if resp.NoUsage {
			s.noteNoUsage(client, a.Model)
		}
		if used > 0 || round == 0 {
			s.opts.Ledger.AddFor(context.Background(), a.ID, a.Provider, used, round == 0)
		}
		if err != nil {
			if ctx.Err() != nil {
				outcome, detail = audit.OutcomeStopped, "stopped by the person asking"
				end("stopped", "")
				return
			}
			outcome, detail = audit.OutcomeFailed, err.Error()
			s.opts.Logger.Warn("Sherlock could not answer", "err", err)
			end("failed", explain(err))
			return
		}
		c.mu.Lock()
		c.history = append(c.history, Message{Role: "assistant", Content: resp.Content})
		var calls []Block
		for _, b := range resp.Content {
			if b.Type == "tool_use" {
				calls = append(calls, b)
			}
		}
		if resp.StopReason != "tool_use" || len(calls) == 0 {
			ans.Text, lead = withLead(lead, ans.Text), ""
			if resp.StopReason == "max_tokens" {
				ans.Text = strings.TrimSpace(ans.Text) + "\n\n(The answer was cut off at its length limit.)"
			}
			c.mu.Unlock()
			if resp.StopReason == "refusal" {
				end("failed", errRefused.Error())
				return
			}
			end("done", "")
			return
		}
		// Text before a tool call is the model thinking aloud: it stays in
		// the history, and on screen as the note until the next round
		// speaks; never in the answer.
		// But text before view calls alone is kept as the answer's lead: a
		// model that has written its answer and then opens a view answers
		// after it with a line about the view only (F6, AI-51).
		// A read of the view (view_state, which changes nothing) is a read
		// like any other: the text before it stays a note, and it leaves
		// the lead as it is (sherlock#13).
		// Text before a round that changes the view and reads the cluster
		// too is the lead as well, in place of any before it: a model that
		// wrote its answer, then read once more as it opened the view, said
		// after it only that the view could not be opened (MX-15's run of
		// December 14, 2026).
		onlyUI, changes := true, false
		for _, b := range calls {
			onlyUI = onlyUI && IsUITool(b.Name)
			if act, ok := uiAction(b.Name); ok && act.Changes {
				changes = true
			}
		}
		switch {
		case changes && strings.TrimSpace(ans.Text) != "" && !onlyUI:
			lead = strings.TrimSpace(ans.Text)
		case changes && strings.TrimSpace(ans.Text) != "":
			lead = strings.TrimSpace(strings.TrimSpace(lead) + "\n\n" + strings.TrimSpace(ans.Text))
		case !onlyUI:
			lead = ""
		}
		ui.answered = strings.TrimSpace(lead) != ""
		if ans.Text != "" {
			ans.Note, ans.Text = ans.Text, ""
		}
		ans.Status = "thinking"
		start := len(ans.Steps)
		for _, b := range calls {
			ans.Steps = append(ans.Steps, Step{Label: s.labelOf(&a, q, b), Tool: b.Name, Status: "running"})
			tools = append(tools, b.Name)
		}
		first()
		c.changedLocked()
		c.mu.Unlock()

		results := make([]Block, 0, len(calls))
		for i, b := range calls {
			var res ToolResult
			switch {
			case IsUITool(b.Name) && a.ID == SherlockID && !a.Compact:
				res = s.runUI(ctx, c, ans, q, b, &ui)
			case IsAgentTool(b.Name):
				res = s.runAgentTool(ctx, &a, q, r, b)
			case q.Tools != nil && a.allows(b.Name) && !IsUITool(b.Name):
				res = q.Tools.Run(ctx, b.Name, b.Input)
			default:
				res = ToolResult{Text: "The tool " + b.Name + " is not one of " + a.Name + "'s tools.", Error: true}
			}
			if ctx.Err() != nil {
				outcome, detail = audit.OutcomeStopped, "stopped by the person asking"
				end("stopped", "")
				return
			}
			text := s.clip(scrub.Known(res.Text, append(s.secrets(), a.Secrets...)))
			block := Block{Type: "tool_result", ToolUseID: b.ID, Content: text, IsError: res.Error}
			results = append(results, block)
			if !IsAgentTool(b.Name) && !IsUITool(b.Name) {
				record(&trace, b, block)
			}
			c.mu.Lock()
			c.known.Add(res.Refs...)
			if !res.Error && !IsAgentTool(b.Name) && !IsUITool(b.Name) {
				keepChart(ans, res.Chart)
			}
			if res.Error {
				ans.Steps[start+i].Status = "failed"
			} else {
				ans.Steps[start+i].Status = "done"
			}
			c.changedLocked()
			c.mu.Unlock()
		}
		c.mu.Lock()
		c.history = append(c.history, Message{Role: "user", Content: results})
		c.mu.Unlock()
	}
}

// pick is Auto's pick for a conversation's message (AI-44, AI-45): the
// model the conversation started on with Auto, moved up once at most, and
// the effort for this message, sent as an empty system message after it
// when it changes, so that the prompt cache holds. It is kept on the
// answer with why and what the classifier's call cost.
func (s *Service) pick(ctx context.Context, c *Conversation, ans *Msg, q Question, a *Agent) {
	in := ChooseInput{Text: q.Text, DayShare: DayShare(s.opts.Settings().Caps, s.opts.Ledger.Now(ctx), a)}
	c.mu.Lock()
	for _, m := range c.msgs {
		if m == ans || m.Role != "sherlock" || m.PickBy == "" || m.Model == "" || (m.Agent != "" && m.Agent != a.ID) || (m.Agent == "" && a.ID != SherlockID) {
			continue
		}
		in.Model = m.Model
		in.MovedUp = in.MovedUp || m.MovedUpFrom != ""
	}
	c.mu.Unlock()
	ch := a.Auto.Choose(ctx, in)
	if ch.CostUSD > 0 {
		s.opts.Ledger.AddFor(context.Background(), a.ID, ch.Provider, ch.CostUSD, false)
	}
	applyChoice(a, ch)
	c.mu.Lock()
	defer c.mu.Unlock()
	ans.Model, ans.Effort, ans.PickBy, ans.PickWhy, ans.PickCostUSD, ans.MovedUpFrom = a.Model, s.clientOf(a).EffortSent(a.Model, a.Effort), ch.By, ch.Why, ch.CostUSD, ch.MovedUpFrom
	// Stopped, or started over (Reset cancels the answer under the lock),
	// while the classifier was asked: the history is no longer this
	// answer's (sherlock#8).
	if ctx.Err() != nil {
		c.changedLocked()
		return
	}
	if a.Effort != "" && a.Effort != EffortInForce(Request{Messages: c.history}) {
		c.history = append(c.history, EffortMessage(a.Effort))
	}
	c.changedLocked()
}

func (s *Service) secrets() []string {
	if s.opts.Secrets == nil {
		return nil
	}
	return s.opts.Secrets()
}

func (s *Service) clip(t string) string {
	if len(t) <= s.opts.MaxResult {
		return t
	}
	cut := s.opts.MaxResult
	for cut > 0 && (t[cut]&0xC0) == 0x80 {
		cut--
	}
	return t[:cut] + fmt.Sprintf("\n…(cut: %d more characters; ask with a narrower filter)", len(t)-cut)
}

// keepEffortLocked makes the effort in force in the history the one an
// answer runs at, want ("" its model's default), with an effort message
// after the history when they differ: a trim may have cut the only one
// Auto sent (sherlock#2), and an agent taken off Auto, to a fixed effort
// or its model's default, has the last level Auto picked in force there
// (ai#4, sherlock#4), which a fixed effort at the top level does not
// undo. A history with none in force needs none: the top-level effort,
// or none, is what runs, but under Auto, which sends none at the top.
func keepEffortLocked(c *Conversation, model, want string, auto bool) {
	inForce := EffortInForce(Request{Messages: c.history})
	if inForce == "" && (!auto || want == "") {
		return
	}
	level := want
	if level == "" {
		level = DefaultEffortOf(model)
	}
	if inForce != level {
		c.history = append(c.history, EffortMessage(level))
	}
}

// trimLocked drops the oldest questions and their answers while the
// conversation is too long to send.
func (s *Service) trimLocked(c *Conversation) {
	size := func() int {
		n := 0
		for _, m := range c.history {
			for _, b := range m.Content {
				n += len(b.Text) + len(b.Content) + len(b.Input) + len(b.Thinking) + len(b.Signature) + len(b.Data)
			}
		}
		return n
	}
	cut := false
	for len(c.starts) > 1 && size() > s.opts.MaxHistory {
		at := c.starts[1]
		c.history = append([]Message(nil), c.history[at:]...)
		next := make([]int, 0, len(c.starts)-1)
		for _, st := range c.starts[1:] {
			next = append(next, st-at)
		}
		c.starts = next
		cut = true
	}
	// The thinking kept was signed over the turns cut: replayed after
	// them, the API refuses its signature, for good (sherlock#11). Its
	// text and tool calls stay.
	if cut {
		c.dropThinkingLocked()
	}
}

// samePrefixLocked drops the thinking kept when the instructions or the
// tools are not those it was signed over: the person moved into AIOps, an
// agent was switched off, a node joined. The API refuses a thinking block
// sent back behind another prefix, and every later question with it.
func (c *Conversation) samePrefixLocked(system []Block, defs []ToolDef) {
	b, _ := json.Marshal([]any{system, defs})
	now := sha256.Sum256(b)
	if c.signed != now && c.signed != ([sha256.Size]byte{}) {
		c.dropThinkingLocked()
	}
	c.signed = now
}

// dropThinkingLocked takes the thinking out of the history, leaving its
// text and tool calls.
func (c *Conversation) dropThinkingLocked() {
	for i, m := range c.history {
		if !slices.ContainsFunc(m.Content, isThinking) {
			continue
		}
		kept := slices.DeleteFunc(slices.Clone(m.Content), isThinking)
		if len(kept) == 0 {
			kept = []Block{{Type: "text", Text: "…"}}
		}
		c.history[i].Content = kept
	}
}

// isThinking says a block is a model's thinking, plain or redacted.
func isThinking(b Block) bool { return b.Type == "thinking" || b.Type == "redacted_thinking" }

// repairLocked leaves the history as the API expects it after an answer
// that stopped part way: every tool call answered, and the last turn the
// assistant's. A history with no question, as after a start over, is
// left as it is (sherlock#8).
func (c *Conversation) repairLocked(status string) {
	if len(c.history) == 0 || len(c.starts) == 0 {
		return
	}
	last := c.history[len(c.history)-1]
	if last.Role == "assistant" {
		var open []Block
		for _, b := range last.Content {
			if b.Type == "tool_use" {
				open = append(open, Block{Type: "tool_result", ToolUseID: b.ID, Content: "Not run: the answer was " + status + ".", IsError: true})
			}
		}
		if len(open) == 0 {
			return
		}
		c.history = append(c.history, Message{Role: "user", Content: open})
	}
	note := "(This answer was " + status + " before it was complete.)"
	c.history = append(c.history, Message{Role: "assistant", Content: []Block{{Type: "text", Text: note}}})
}

// explain turns an API failure into words for the person asking.
func explain(err error) string {
	var ae *APIError
	if errors.As(err, &ae) {
		who := ae.Provider
		if who == "" {
			who = "the Claude API"
		}
		Who := strings.ToUpper(who[:1]) + who[1:]
		switch {
		case ae.Status == 401 || ae.Type == "authentication_error" || ae.Type == "UNAUTHENTICATED":
			return Who + " refused the credential. An administrator can set a new one in Settings."
		case ae.Status == 403 || ae.Type == "permission_error" || ae.Type == "PERMISSION_DENIED" || ae.Type == "AccessDeniedException":
			return Who + " does not let this credential use the model. An administrator can pick another, or grant access, in Settings."
		case ae.Status == 404 || ae.Type == "not_found_error" || ae.Type == "NOT_FOUND":
			return Who + " does not know the model in Settings. An administrator can pick another."
		case ae.Status == 429 || ae.Type == "rate_limit_error" || ae.Type == "RESOURCE_EXHAUSTED" || strings.Contains(ae.Type, "Throttling"):
			return Who + " is limiting how fast this credential may ask. Try again in a minute."
		case ae.Status == 529 || ae.Type == "overloaded_error":
			return Who + " is overloaded. Try again in a minute."
		case ae.Status == 400 && strings.Contains(strings.ToLower(ae.Message), "credit"):
			return Who + " has no credit left on this account. " + ae.Message
		}
		return ae.Error()
	}
	return "Sherlock could not reach the model's API: " + err.Error()
}

// record writes the question's audit record: what was asked, the tools
// it used and the tokens it cost (P5-05).
func (s *Service) record(q Question, model string, tools []string, u Usage, cost float64, outcome, detail string) {
	if s.opts.Audit == nil {
		return
	}
	counts := map[string]int{}
	for _, t := range tools {
		counts[t]++
	}
	names := make([]string, 0, len(counts))
	for t := range counts {
		names = append(names, t)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, t := range names {
		if counts[t] > 1 {
			parts = append(parts, fmt.Sprintf("%s×%d", t, counts[t]))
		} else {
			parts = append(parts, t)
		}
	}
	question := scrub.Text(q.Text)
	if len(question) > 300 {
		question = question[:300] + "…"
	}
	d := fmt.Sprintf("question %q; model %s; tools [%s]; tokens in %d (cache write %d, cache read %d), out %d; cost $%.4f", question, model, strings.Join(parts, ", "), u.InputTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens, u.OutputTokens, cost)
	if detail != "" {
		d += "; " + detail
	}
	s.opts.Audit.Record(audit.Event{Action: audit.ActionSherlockAsk, Who: q.Who, Cluster: q.Key.Cluster, Target: "sherlock", Detail: d, Outcome: outcome, From: q.From})
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// answerOr is the text of an answer: with no later text, the note that
// stands on the page is the answer.
func answerOr(text, note string) string {
	if strings.TrimSpace(text) == "" {
		return note
	}
	return text
}

// withLead is the answer of a conversation whose model wrote text before
// it called the view tools alone (F6, AI-51): that text, then the last
// round's, when the last round's is shorter, as a line about the view
// after the answer is; the last round's alone when it is as long, as a
// full answer after a line such as "Opening the nodes." is.
func withLead(lead, text string) string {
	t := strings.TrimSpace(text)
	switch {
	case lead == "":
		return text
	case t == "":
		return lead
	case len(t) < len(lead):
		return lead + "\n\n" + t
	}
	return text
}
