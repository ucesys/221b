package verdicts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/options"
)

// ActionAsk is the audit log's record of a question put to the judge: the
// console asking, as an Alert diagnosis run, about a metric's name. It
// changes no cluster.
const ActionAsk = "metric-verdict.ask"

// The cap of decision 23 of the M3 contract.
const (
	DefaultPerDay = 20
	MaxPerDay     = 200
)

// Ask again: a question asked and never answered fails after AnswerWithin
// (its run went with its replica, or never ran), and a failed one is
// asked again once RetryAfter has passed, within the day's cap.
const (
	AnswerWithin = 2 * time.Hour
	RetryAfter   = 24 * time.Hour
)

// OptionGroup is the cap's option, in All options.
var OptionGroup = &options.Group{ID: "metric-verdicts", Name: "The AI judge of metrics", Sets: []options.Set{{
	ID: OptionPerDay,
	Options: []options.Option{{
		ID: OptionPerDay, Name: "Questions to the AI judge a day", Kind: options.Int, Default: DefaultPerDay,
		Bounded: true, Min: 0, Max: MaxPerDay, Unit: "questions",
		Description: "When a constant metric of a watched namespace breaks for the first time and no signature covers it, the Troubleshooter is asked, once for each metric name, whether a change in it is a credible sign of trouble; a credible answer confirms the anomaly. Each question is an Alert diagnosis run, counted in that job's day budget. This many are asked in a UTC day; a metric beyond it waits, and is asked first the next day. 0 asks none.",
	}},
}}}

// Question is what the judge is asked of a metric: the Alert diagnosis
// run's question (jobs.Service.AskVerdict).
type Question = jobs.VerdictQuestion

// Options make a Service.
type Options struct {
	Store Store
	// PerDay reads the option OptionPerDay; nil is DefaultPerDay. An
	// option that cannot be read asks nothing that look.
	PerDay func(ctx context.Context) (int, error)
	// NoAI says the console has no AI provider: nil when it has one.
	NoAI func(ctx context.Context) bool
	// Ask starts the question as an Alert diagnosis run and says whether
	// it did, and why not (jobs.Service.AskVerdict); nil asks nothing.
	Ask func(ctx context.Context, q Question) (bool, string)
	// Confirm hears a credible answer: it confirms the anomalies that wait
	// for the metric's verdict (confirmed_by verdict; Lestrade's, at the
	// join). Nil confirms nothing here.
	Confirm func(ctx context.Context, v Verdict)
	// Leads says this replica asks: the one that reads the clusters.
	Leads func() bool
	Now   func() time.Time
	Audit *audit.Log
	// Logger logs what went wrong.
	Logger *slog.Logger
}

// Service is the AI judge's verdicts on metric names (MX-26; decisions 22
// and 23 of the M3 contract): Lestrade notes a break (Note), the question
// is asked once for each name within the day's cap, as an Alert diagnosis
// run, and its answer comes back (Answered). It is lestrade.Verdicts and
// the jobs' VerdictSink.
type Service struct {
	o  Options
	mu sync.Mutex
}

// New is the verdicts kept in o.Store.
func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Leads == nil {
		o.Leads = func() bool { return true }
	}
	return &Service{o: o}
}

// The interfaces it is.
var _ jobs.VerdictSink = (*Service)(nil)

func (s *Service) now() time.Time { return s.o.Now().UTC() }

// perDay is the day's cap as the option says it; false when it cannot be
// read.
func (s *Service) perDay(ctx context.Context) (int, bool) {
	if s.o.PerDay == nil {
		return DefaultPerDay, true
	}
	n, err := s.o.PerDay(ctx)
	if err != nil {
		s.o.Logger.Warn("the cap of the AI judge's questions cannot be read: none is asked now", "err", err)
		return 0, false
	}
	return min(max(n, 0), MaxPerDay), true
}

// Note records a break of a metric no signature covers, and asks the
// question within the day's cap (decisions 22 and 23): a metric asked
// before is not asked again, whatever its series or its breaks. It returns
// the verdict as it stands after.
func (s *Service) Note(ctx context.Context, cluster, metric, help, typ string, at time.Time) (Verdict, error) {
	metric = strings.TrimSpace(metric)
	if metric == "" {
		return Verdict{}, errors.New("a verdict is of a metric's name, and none was given")
	}
	if at.IsZero() {
		at = s.now()
	}
	v, err := s.o.Store.Note(ctx, cluster, metric, help, typ, at)
	if err != nil {
		return Verdict{}, err
	}
	if due(v, at.Add(-RetryAfter)) {
		s.AskDue(ctx)
		if after, ok, err := s.o.Store.Of(ctx, metric); err == nil && ok {
			v = after
		}
	}
	return v, nil
}

// Of is a metric's verdict; false when it never broke.
func (s *Service) Of(ctx context.Context, metric string) (Verdict, bool, error) {
	return s.o.Store.Of(ctx, metric)
}

// AskDue asks the verdicts due, the oldest first, within the day's cap:
// what Note does, and the leader's look (Run), so that a verdict that
// waited is asked first the next day. With no AI provider each is no-ai;
// with the Alert diagnosis job off or its budget spent, each waits, saying
// why. A question asked and never answered fails after AnswerWithin.
func (s *Service) AskDue(ctx context.Context) {
	if !s.o.Leads() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if n, err := s.o.Store.Stale(ctx, now.Add(-AnswerWithin), now); err != nil {
		s.o.Logger.Warn("the AI judge's questions with no answer could not be marked failed", "err", err)
	} else if n > 0 {
		s.o.Logger.Info("the AI judge's questions with no answer were marked failed", "count", n)
	}
	cap, ok := s.perDay(ctx)
	if !ok {
		return
	}
	since := now.Add(-RetryAfter)
	list, err := s.o.Store.Due(ctx, since, MaxPerDay)
	if err != nil {
		s.o.Logger.Warn("the AI judge's questions due could not be read", "err", err)
		return
	}
	noAI := s.o.NoAI != nil && s.o.NoAI(ctx)
	for _, v := range list {
		switch {
		case noAI:
			if v.State != StateNoAI {
				s.wait(ctx, v.Metric, StateNoAI, "The console has no AI provider: the question waits for one.")
			}
			continue
		case s.o.Ask == nil:
			continue
		}
		claimed, err := s.o.Store.Claim(ctx, v.Metric, now, since, cap)
		if err != nil {
			s.o.Logger.Warn("an AI judge's question could not be claimed", "metric", v.Metric, "err", err)
			return
		}
		if !claimed {
			// The day's cap is reached: it waits, and is asked first
			// tomorrow, as each after it.
			s.wait(ctx, v.Metric, StateWaiting, fmt.Sprintf("%d questions were asked today, as many as Questions to the AI judge a day allows: it is asked first tomorrow (UTC).", cap))
			continue
		}
		asked, why := s.o.Ask(ctx, Question{Cluster: v.FirstCluster, Metric: v.Metric, Type: v.Type, Help: v.Help})
		if !asked {
			s.wait(ctx, v.Metric, StateWaiting, capital(why)+".")
			continue
		}
		s.record(audit.Event{Action: ActionAsk, Who: audit.Who{Subject: "221b", Name: "Lestrade (no AI)"}, Cluster: v.FirstCluster, Target: v.Metric, Outcome: audit.OutcomeOK,
			Detail: fmt.Sprintf("asked the Troubleshooter, as an Alert diagnosis run, whether a break of %s is a credible sign of trouble (break %d, first on %s)", v.Metric, v.Breaks, v.FirstCluster)})
	}
}

func (s *Service) wait(ctx context.Context, metric, state, reason string) {
	if err := s.o.Store.Wait(ctx, metric, state, reason); err != nil {
		s.o.Logger.Warn("an AI judge's question could not be left waiting", "metric", metric, "err", err)
	}
}

func capital(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), ".")
	if s == "" {
		return "It could not be asked"
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (s *Service) record(e audit.Event) {
	if s.o.Audit != nil {
		s.o.Audit.Record(e)
	}
}

// Answered keeps what the Alert diagnosis run found (jobs.VerdictSink): a
// credible answer confirms the anomalies that wait for it (Confirm); a
// non-credible one leaves them unconfirmed, and the metric is not asked
// again; a run that failed, or whose answer could not be read, is failed,
// asked again after RetryAfter.
func (s *Service) Answered(ctx context.Context, a jobs.VerdictAnswer) {
	if a.NotAsked {
		// Not put after all: it waits again, uncounted.
		if v, ok, err := s.o.Store.Of(ctx, a.Metric); err == nil && ok && v.State == StateAsked {
			s.wait(ctx, a.Metric, StateWaiting, capital(a.Err)+".")
		}
		return
	}
	state, reason := StateNotCredible, a.Why
	switch {
	case a.Err != "":
		state, reason = StateFailed, ""
	case a.Credible:
		state = StateCredible
	}
	v, ok, err := s.o.Store.Answer(ctx, a.Metric, state, reason, a.RunKey, a.Err, s.now())
	if err != nil || !ok {
		s.o.Logger.Warn("the AI judge's answer could not be kept", "metric", a.Metric, "run", a.RunKey, "err", err)
		return
	}
	if v.State == StateCredible && s.o.Confirm != nil {
		s.o.Confirm(ctx, v)
	}
}

// Run asks the verdicts due once a while on the leader, until ctx ends, so
// that one that waited for the day's cap is asked first the next day.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 10 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.AskDue(ctx)
		}
	}
}
