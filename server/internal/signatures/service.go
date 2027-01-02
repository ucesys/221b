package signatures

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/signatures/builtin"
)

// The audit log's actions of the signatures (docs/approvals.md: each
// changes 221B's own data, and no cluster).
const (
	// ActionSave is a signature made, or a new version of one saved.
	ActionSave = "signature.save"
	// ActionState is a change of a signature's state.
	ActionState = "signature.state"
	// ActionBacktest is a backtest started.
	ActionBacktest = "signature.backtest"
	// ActionScore is a poor score a SuperAdmin looked at and kept.
	ActionScore = "signature.score"
)

// DefaultBacktestTimeout is how long a backtest may run.
const DefaultBacktestTimeout = 10 * time.Minute

// MaxReason is the longest reason a change of state keeps.
const MaxReason = 500

// Reach is a cluster's store as the console itself reaches it, for a
// backtest: the client of the cluster's source, the console's own scoper
// (every namespace, the node and volume families, the cluster's label on a
// shared store), how often the store scrapes and how far back it keeps
// data, as the source's last test found them.
type Reach struct {
	Client *metrics.Client
	Scoper metrics.Scoper
	Scrape time.Duration
	// Keeps is how far back the store keeps data: the backtest replays
	// all of it.
	Keeps time.Duration
}

// ReachFunc gives a cluster's Reach; an error says why the cluster cannot
// be asked (no metrics source, its connection not running).
type ReachFunc func(ctx context.Context, cluster string) (Reach, error)

// Options make a Service.
type Options struct {
	Store Store
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Backtest replays a version over a store's history, Bind makes the
	// Querier it asks through of a client and a scoper, and Outcomes look
	// for what a version predicts in the store that Querier asks:
	// firetest's Backtest, Bind and StoreOutcomes (part B). Reach gives a
	// cluster's store; the API sets it when it is nil (SetReach). With
	// any of them nil no backtest can be started.
	Backtest firetest.BacktestFunc
	Bind     func(c *metrics.Client, s metrics.Scoper) firetest.Querier
	Outcomes func(q firetest.Querier, scrape time.Duration) firetest.Outcomes
	Reach    ReachFunc
	// BacktestTimeout bounds a backtest; 0 is DefaultBacktestTimeout.
	BacktestTimeout time.Duration
	Logger          *slog.Logger
}

// Service is the signatures: their forms, versions, states and backtests
// (MX-17 to MX-20). Who may do what is the API's to check: every change is
// a SuperAdmin's.
type Service struct {
	o     Options
	wg    sync.WaitGroup
	mu    sync.Mutex
	reach ReachFunc
	// clusters are the clusters a built-in made at start is backtested
	// on (SetClusters); nil before. pending are the check names of the
	// built-ins this replica made whose backtests wait for clusters and a
	// reach.
	clusters func() []string
	pending  []string
}

// New is the signatures kept in o.Store.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.BacktestTimeout <= 0 {
		o.BacktestTimeout = DefaultBacktestTimeout
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{o: o, reach: o.Reach}
}

// SetReach sets how a cluster's store is reached, unless Options set it.
func (s *Service) SetReach(fn ReachFunc) {
	s.mu.Lock()
	if s.reach == nil {
		s.reach = fn
	}
	s.mu.Unlock()
	s.kick()
}

func (s *Service) reachOf() ReachFunc {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reach
}

// Store is where the signatures are kept: Lestrade's Repo and Watchlist.
func (s *Service) Store() Store { return s.o.Store }

// Now is the service's clock.
func (s *Service) Now() time.Time { return s.o.Now().UTC() }

// CanBacktest says a backtest can be started on this console.
func (s *Service) CanBacktest() bool {
	return s.o.Backtest != nil && s.o.Bind != nil && s.o.Outcomes != nil && s.reachOf() != nil
}

// BacktestTimeout is how long a backtest may run: one running longer was
// stopped with the replica that ran it.
func (s *Service) BacktestTimeout() time.Duration { return s.o.BacktestTimeout }

// FormError is a form that cannot be saved as it is, field by field.
type FormError struct{ Fields []FieldError }

func (e *FormError) Error() string {
	var parts []string
	for _, f := range e.Fields {
		if f.Line > 0 {
			parts = append(parts, fmt.Sprintf("line %d: %s", f.Line, f.Message))
		} else {
			parts = append(parts, f.Message)
		}
	}
	return "the form cannot be saved: " + strings.Join(parts, "; ")
}

// StateError is a change of state that is refused: NeedsReason says only
// a reason is missing.
type StateError struct {
	Message     string
	NeedsReason bool
}

func (e *StateError) Error() string { return e.Message }

// ErrNoBacktest says this console cannot run a backtest.
var ErrNoBacktest = errors.New("backtests cannot be run on this console yet")

// BacktestError is a backtest that cannot be started on a cluster, and why.
type BacktestError struct{ Message string }

func (e *BacktestError) Error() string { return e.Message }

// channelError is what saving a form whose channels are not all there
// says, on the line of notify.
func channelError(form string, err error) error {
	var uc *UnknownChannelError
	if errors.As(err, &uc) {
		return &FormError{Fields: []FieldError{{Field: "notify", Line: FieldLine(form, "notify"), Message: uc.Error()}}}
	}
	var ac *AmbiguousChannelError
	if errors.As(err, &ac) {
		return &FormError{Fields: []FieldError{{Field: "notify", Line: FieldLine(form, "notify"), Message: ac.Error()}}}
	}
	return err
}

// Create makes a signature, in Draft, from its form, written by by; id is
// its key when the caller chose one (a UUID), "" for a new one.
func (s *Service) Create(ctx context.Context, id, form, by string) (Entry, error) {
	if id != "" && !validID(id) {
		return Entry{}, ErrNotFound
	}
	v, errs := Parse(form)
	if v.Origin == OriginBuiltin {
		errs = append(errs, FieldError{Field: "source", Line: FieldLine(form, "source"), Message: "only the console ships built-in signatures: give operator, pack, or the case it was mined from"})
	}
	if len(errs) > 0 {
		return Entry{}, &FormError{Fields: errs}
	}
	now := s.Now()
	v.CreatedAt, v.CreatedBy = now, by
	sig := Signature{ID: id, Check: v.Check, State: StateDraft, Origin: v.Origin, OriginCase: v.OriginCase, StateChangedAt: now, StateChangedBy: by, CreatedAt: now, CreatedBy: by}
	e, err := s.o.Store.Create(ctx, sig, v)
	return e, channelError(form, err)
}

// --- Learned from cases (Phase 14 M4, MX-29) ---

// Suggest makes a signature an agent suggested from a completed case, in
// Draft, with why its metric would predict the problem and the run that
// wrote it. A SuperAdmin finds it in AIOps › Inbox.
func (s *Service) Suggest(ctx context.Context, form, reason, run, by string) (Entry, error) {
	v, errs := Parse(form)
	if len(errs) == 0 && (v.Origin != OriginSuggested || v.OriginCase == "") {
		errs = append(errs, FieldError{Field: "source", Line: FieldLine(form, "source"), Message: "a suggested signature names the case it was mined from"})
	}
	if len(errs) > 0 {
		return Entry{}, &FormError{Fields: errs}
	}
	if strings.TrimSpace(reason) == "" {
		return Entry{}, errors.New("a suggested signature says why its metric would predict the problem")
	}
	now := s.Now()
	v.CreatedAt, v.CreatedBy = now, by
	e, err := s.o.Store.Create(ctx, Signature{Check: v.Check, State: StateDraft, Origin: v.Origin, OriginCase: v.OriginCase, StateChangedAt: now, StateChangedBy: by,
		CreatedAt: now, CreatedBy: by, Suggestion: strings.TrimSpace(reason), SuggestionRun: run}, v)
	return e, channelError(form, err)
}

// Waiting says a signature is one an agent suggested that nobody has
// decided on: a draft, or backtested.
func (e Entry) Waiting() bool {
	return e.Signature.Suggestion != "" && (e.Signature.State == StateDraft || e.Signature.State == StateTest)
}

// The score of a signature a SuperAdmin should look at.
const (
	// poorFrom is how many firings must have their result.
	poorFrom = 5
	// poorAgain is how many more must not have been followed since a
	// person kept it before it is offered again.
	poorAgain = 5
)

// ScoresPoorly says a signature in Pilot or Live is mostly not followed by
// what it predicts, and that nobody has kept it as it is since: at least
// five firings with a result, more than half of them not followed. What it
// predicted that someone prevented speaks for it.
func (e Entry) ScoresPoorly() bool {
	if e.Signature.State != StatePilot && e.Signature.State != StateLive {
		return false
	}
	c := e.Scored().Counts
	if c.Followed+c.Prevented+c.NotFollowed < poorFrom || c.NotFollowed <= c.Followed+c.Prevented {
		return false
	}
	// What was kept was the score of the version then in effect: a version
	// made since is judged anew, each having its own counts.
	kept := e.Signature.ReviewedAt
	return kept == nil || e.Scored().CreatedAt.After(*kept) || c.NotFollowed < e.Signature.ReviewedNotFollowed || c.NotFollowed-e.Signature.ReviewedNotFollowed >= poorAgain
}

// KeepScore records that a SuperAdmin looked at a signature's score and
// keeps it as it is.
func (s *Service) KeepScore(ctx context.Context, id, by string) (Entry, error) {
	e, err := s.o.Store.Get(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	return s.o.Store.ReviewScore(ctx, id, s.Now(), by, e.Scored().Counts.NotFollowed)
}

// tested puts a suggested signature that is still a draft in Test once
// its backtest has ended with its numbers: nobody has to press for what
// the console did by itself, and it fires nothing in either.
func (s *Service) tested(ctx context.Context, id string) {
	e, err := s.o.Store.Get(ctx, id)
	if err != nil || e.Signature.Suggestion == "" || e.Signature.State != StateDraft {
		return
	}
	if _, _, err := s.SetState(ctx, id, StateTest, "backtested as it was suggested", e.Signature.CreatedBy); err != nil {
		s.o.Logger.Warn("a suggested signature could not go to Test after its backtest", "signature", e.Signature.Check, "err", err)
	}
}

// Save keeps a new version of a signature from its form: a draft text,
// which the watch does not evaluate until the signature goes to pilot or
// live with it. The signature's state and the version in effect stay.
func (s *Service) Save(ctx context.Context, id, form, by string) (Entry, error) {
	e, err := s.o.Store.Get(ctx, id)
	if err != nil {
		return Entry{}, err
	}
	v, errs := Parse(form)
	if v.Check != "" && v.Check != e.Signature.Check {
		errs = append(errs, FieldError{Field: "id", Line: FieldLine(form, "id"), Message: fmt.Sprintf("this signature is %s: a new id is a new signature", e.Signature.Check)})
	}
	if len(errs) > 0 {
		return Entry{}, &FormError{Fields: errs}
	}
	v.CreatedAt, v.CreatedBy = s.Now(), by
	e, err = s.o.Store.AddVersion(ctx, id, v)
	return e, channelError(form, err)
}

// SetState changes a signature's state as a SuperAdmin asked (MX-19).
func (s *Service) SetState(ctx context.Context, id, to, reason, by string) (Entry, StateChange, error) {
	at := s.Now()
	return s.o.Store.ChangeState(ctx, id, func(e Entry) (StateChange, error) { return Decide(e, to, reason, at, by) })
}

var stateNames = map[string]string{StateDraft: "Draft", StateTest: "Test", StatePilot: "Pilot", StateLive: "Live", StateRetired: "Retired"}

// Decide is a change of a signature's state, or why it is refused (MX-19,
// decision 8):
//   - Retired from any state; from Retired, only back to Draft.
//   - Draft from any other state.
//   - Test once its newest version has a backtest with its numbers.
//   - Pilot from Draft, Test or Live.
//   - Live from Pilot. From Draft or Test, straight, only with a reason,
//     which is recorded; so too a newer version than the pilot's.
//   - Pilot or Live again only to put a newer version in effect.
//
// Going to Pilot or Live puts the newest version in effect.
func Decide(e Entry, to, reason string, at time.Time, by string) (StateChange, error) {
	from := e.Signature.State
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > MaxReason {
		return StateChange{}, &StateError{Message: fmt.Sprintf("the reason is longer than %d characters", MaxReason)}
	}
	if _, ok := stateNames[to]; !ok {
		return StateChange{}, &StateError{Message: fmt.Sprintf("%q is not a state: draft, test, pilot, live or retired", to)}
	}
	newest := e.Newest()
	if newest.ID == "" {
		return StateChange{}, &StateError{Message: "the signature has no version"}
	}
	c := StateChange{From: from, To: to, Reason: reason, At: at, By: by}
	newer := e.Signature.LiveVersionID != newest.ID
	switch {
	case from == StateRetired && to != StateDraft:
		return StateChange{}, &StateError{Message: "a retired signature goes back to Draft first"}
	case to == from && !(to == StatePilot || to == StateLive):
		return StateChange{}, &StateError{Message: "the signature is in " + stateNames[to] + " already"}
	case to == from && !newer:
		return StateChange{}, &StateError{Message: fmt.Sprintf("version %d is in %s already", newest.Number, stateNames[to])}
	}
	switch to {
	case StateTest:
		tested := false
		for _, b := range e.Backtests {
			if b.VersionID == newest.ID && b.Finished() {
				tested = true
			}
		}
		if !tested {
			return StateChange{}, &StateError{Message: fmt.Sprintf("version %d has no backtest with its numbers yet: backtest it first", newest.Number)}
		}
	case StatePilot:
		c.VersionID = newest.ID
	case StateLive:
		c.VersionID = newest.ID
		if (from != StatePilot && from != StateLive || newer) && reason == "" {
			what := "it has not been in Pilot"
			if from == StatePilot || from == StateLive {
				what = fmt.Sprintf("version %d has not been in Pilot", newest.Number)
			}
			return StateChange{}, &StateError{NeedsReason: true, Message: "going live untested needs a reason, which is recorded: " + what}
		}
	}
	return c, nil
}

// Spec is what the firing test needs of a version.
func (v Version) Spec() firetest.Spec {
	sp := firetest.Spec{Check: v.Check, Detector: v.Detector, Metric: v.Metric, Condition: v.Condition,
		AppliesKind: v.AppliesKind, AppliesNamespace: v.AppliesNamespace, AppliesSelector: v.AppliesSelector, HeldFor: v.FiresAfter}
	for _, o := range v.Outcomes {
		sp.Outcomes = append(sp.Outcomes, firetest.OutcomeSpec{Kind: o.Kind, Query: o.Query})
	}
	return sp
}

// Stale says a backtest still marked running was stopped: it began longer
// ago than a backtest may run, so the replica that ran it went.
func (s *Service) Stale(b Backtest) bool {
	return b.State == BacktestRunning && s.Now().Sub(b.StartedAt) > s.o.BacktestTimeout+time.Minute
}

// StartBacktest replays the signature's newest version over everything a
// cluster's store still holds (MX-18), in the background: it answers the
// backtest as it starts, which its page then follows.
func (s *Service) StartBacktest(ctx context.Context, id, cluster, by string) (Backtest, Version, error) {
	if !s.CanBacktest() {
		return Backtest{}, Version{}, ErrNoBacktest
	}
	e, err := s.o.Store.Get(ctx, id)
	if err != nil {
		return Backtest{}, Version{}, err
	}
	v := e.Newest()
	for _, b := range e.Backtests {
		if b.VersionID == v.ID && b.Cluster == cluster && b.State == BacktestRunning && !s.Stale(b) {
			return Backtest{}, v, &BacktestError{Message: fmt.Sprintf("a backtest of version %d on this cluster is running", v.Number)}
		}
	}
	rp, err := s.reachOf()(ctx, cluster)
	if err != nil {
		return Backtest{}, v, &BacktestError{Message: err.Error()}
	}
	if rp.Keeps <= 0 {
		return Backtest{}, v, &BacktestError{Message: "how far back the cluster's store keeps data is not known: test its metrics source in Administration › Observability first"}
	}
	if rp.Scrape <= 0 {
		return Backtest{}, v, &BacktestError{Message: "how often the cluster's store scrapes is not known: test its metrics source in Administration › Observability first"}
	}
	now := s.Now()
	b, err := s.o.Store.StartBacktest(ctx, Backtest{VersionID: v.ID, VersionNumber: v.Number, Cluster: cluster, From: now.Add(-rp.Keeps), To: now, StartedAt: now, StartedBy: by})
	if err != nil {
		return Backtest{}, v, err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runBacktest(context.WithoutCancel(ctx), b, v, rp)
	}()
	return b, v, nil
}

// runBacktest runs a backtest that has started, and records its end.
func (s *Service) runBacktest(ctx context.Context, b Backtest, v Version, rp Reach) {
	ctx, cancel := context.WithTimeout(ctx, s.o.BacktestTimeout)
	defer cancel()
	q := s.o.Bind(rp.Client, rp.Scoper)
	res, err := s.o.Backtest(ctx, q, v.Spec(), s.o.Outcomes(q, rp.Scrape), v.Within, b.From, b.To, rp.Scrape)
	end := s.Now()
	b.EndedAt = &end
	switch {
	case err != nil:
		b.State, b.Error = BacktestFailed, err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			b.Error = fmt.Sprintf("it did not end within %s", s.o.BacktestTimeout)
		}
	case res.TooLittle:
		b.State, b.Error = BacktestTooLittle, res.Reason
	default:
		b.State, b.Fired, b.DuringChange, b.Followed, b.MedianLead = BacktestDone, res.Fired, res.DuringChange, res.Followed, res.MedianLead.Round(time.Second)
	}
	// The end is recorded even when the request that started it is gone.
	wctx, wcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer wcancel()
	if err := s.o.Store.EndBacktest(wctx, b); err != nil {
		s.o.Logger.Warn("recording a backtest's end failed", "backtest", b.ID, "err", err)
		return
	}
	if b.Finished() {
		s.tested(wctx, v.SignatureID)
	}
}

// Wait waits for the backtests this service started to end.
func (s *Service) Wait() { s.wg.Wait() }

// BuiltinTargetForm is the form of the built-in signature
// target.not-scraped (MX-13): a target that was being scraped and no
// longer is blinds every test on it.
const BuiltinTargetForm = `id: target.not-scraped
title: A target is no longer scraped
applies_to: any
detector: target-not-scraped
fires: at once
during_change: record
hold: 30m
predicts: every test on the target is blind until it is scraped again
outcome: gone
within: 30m
lead_time: at once
severity: warning
checks:
  - The target's pod or node: is it running, and does its exporter answer?
  - The store's targets: the last error of the target's scrape
source: builtin
`

// Builtin is the built-in signature target.not-scraped, live, with its
// first version.
func Builtin(at time.Time) (Signature, Version, error) {
	v, errs := Parse(BuiltinTargetForm)
	if len(errs) > 0 {
		return Signature{}, Version{}, &FormError{Fields: errs}
	}
	v.CreatedAt, v.CreatedBy = at, ""
	sig := Signature{Check: v.Check, State: StateLive, Origin: OriginBuiltin, StateChangedAt: at, StateReason: "built in", CreatedAt: at}
	return sig, v, nil
}

// PilotReason is the reason a built-in made in Pilot gives for its state.
const PilotReason = "built in: in Pilot, to score itself before anyone is told"

// Builtins are the built-in signatures, each with its first version:
// target.not-scraped, Live as M2 made it (it predicts nothing, and only
// says a test is blind), then the forms of package builtin by their check
// names, in Pilot (decision 31 of the M3 contract): they score themselves
// before anyone is told, and one SuperAdmin makes each live.
func Builtins(at time.Time) ([]Signature, []Version, error) {
	sig, v, err := Builtin(at)
	if err != nil {
		return nil, nil, err
	}
	sigs, versions := []Signature{sig}, []Version{v}
	files, err := builtin.Forms.ReadDir(".")
	if err != nil {
		return nil, nil, err
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".sig") {
			continue
		}
		b, err := builtin.Forms.ReadFile(f.Name())
		if err != nil {
			return nil, nil, err
		}
		v, errs := Parse(string(b))
		if len(errs) > 0 {
			return nil, nil, fmt.Errorf("the built-in signature %s: %w", f.Name(), &FormError{Fields: errs})
		}
		if v.Check+".sig" != f.Name() || v.Origin != OriginBuiltin {
			return nil, nil, fmt.Errorf("the built-in signature %s is named %s, from %s: a built-in's file is named after its check, and its source is builtin", f.Name(), v.Check, v.Origin)
		}
		v.CreatedAt, v.CreatedBy = at, ""
		sigs = append(sigs, Signature{Check: v.Check, State: StatePilot, Origin: OriginBuiltin, StateChangedAt: at, StateReason: PilotReason, CreatedAt: at})
		versions = append(versions, v)
	}
	return sigs, versions, nil
}

// SetClusters says which clusters a built-in made at start is backtested
// on: the console's connections. A cluster whose store cannot be asked is
// passed by.
func (s *Service) SetClusters(fn func() []string) {
	s.mu.Lock()
	s.clusters = fn
	s.mu.Unlock()
	s.kick()
}

// kick starts the backtests of the built-ins made here once clusters and
// a reach are set.
func (s *Service) kick() {
	if !s.CanBacktest() {
		return
	}
	s.mu.Lock()
	clusters, checks := s.clusters, s.pending
	if clusters == nil || len(checks) == 0 {
		s.mu.Unlock()
		return
	}
	s.pending = nil
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		s.backtestBuiltins(context.Background(), checks, clusters())
	}()
}

// EnsureBuiltin makes the built-in signatures that are not there yet, so
// that the watch's verdicts and firings have their rows; one that is
// there, changed or retired by a SuperAdmin, is left as it is, and so is
// one whose check name a person took first. Each made in Pilot gets a
// backtest started on every cluster whose store can be asked (decision
// 31), in the background, once the API says how a store is reached: the
// replica that made it starts them, the console itself as who.
func (s *Service) EnsureBuiltin(ctx context.Context) error {
	sigs, versions, err := Builtins(s.Now())
	if err != nil {
		return err
	}
	var made []string
	var errs []error
	for i, sig := range sigs {
		ok, err := s.o.Store.EnsureBuiltin(ctx, sig, versions[i])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", sig.Check, err))
			continue
		}
		if ok {
			s.o.Logger.Info("the built-in signature was made", "check", sig.Check, "state", sig.State)
			if sig.State == StatePilot {
				made = append(made, sig.Check)
			}
		}
	}
	if len(made) > 0 {
		s.mu.Lock()
		s.pending = append(s.pending, made...)
		s.mu.Unlock()
		s.kick()
	}
	return errors.Join(errs...)
}

// backtestBuiltins starts a backtest of each built-in made, by check name,
// on each of the clusters.
func (s *Service) backtestBuiltins(ctx context.Context, checks, clusters []string) {
	list, err := s.o.Store.List(ctx)
	if err != nil {
		s.o.Logger.Warn("the built-in signatures made could not be read for their backtests", "err", err)
		return
	}
	// The database away is one reason for them all, said once: a line
	// for each signature and cluster said the same thing in an outage.
	var away []string
	var awayErr error
	for _, e := range list {
		if !slices.Contains(checks, e.Signature.Check) {
			continue
		}
		for _, cluster := range clusters {
			if _, _, err := s.StartBacktest(ctx, e.Signature.ID, cluster, ""); err != nil {
				if db.IsUnavailable(err) {
					away, awayErr = append(away, e.Signature.Check+" on "+cluster), err
					continue
				}
				s.o.Logger.Info("a built-in signature was not backtested on a cluster", "check", e.Signature.Check, "cluster", cluster, "why", err)
			}
		}
	}
	if len(away) > 0 {
		s.o.Logger.Info("built-in signatures were not backtested", "count", len(away), "which", strings.Join(away, ", "), "why", awayErr)
	}
}
