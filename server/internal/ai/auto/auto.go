// Package auto picks an agent's effort and model when an administrator
// leaves them to the console (phase-13.1-ai, part A, AI-43 to AI-48).
//
// The owner's decisions (November 22, 2026): a job's run is picked
// by rules alone, from what started it; a conversation (Sherlock, an agent
// a person talks to) by a classifier that reads the message and answers
// low, medium or high. The effort is picked for every message, the model
// when the conversation or the run starts, moved up once at most and never
// down. Every pick says why. Since A9 (November 23) Auto picks a tier,
// light, standard or strong, and takes the tier's model among those the
// agent's provider offers (a Ladder), on any kind of provider: Claude
// Haiku, Sonnet and Opus 5.5 are what an Anthropic provider whose models
// no SuperAdmin chose yet offers.
//
// The package is pure: no request leaves it. The classifier's request is
// sherlock.Client.ChooseOne, and package ai puts the two together.
package auto

import (
	"fmt"
	"slices"
	"strings"
)

// The effort levels, lowest first, as the Messages API names them.
const (
	Low    = "low"
	Medium = "medium"
	High   = "high"
	XHigh  = "xhigh"
	Max    = "max"
)

// Levels are the effort levels, lowest first.
var Levels = []string{Low, Medium, High, XHigh, Max}

// Auto is the value of an agent's effort or model left to the console.
const Auto = "auto"

// Rank is an effort's place among Levels, from 0; -1 for none.
func Rank(e string) int { return slices.Index(Levels, e) }

// ValidEffort says whether e is an effort an agent may be set to: ""
// (the model's own default), a level, or Auto.
func ValidEffort(e string) bool { return e == "" || e == Auto || Rank(e) >= 0 }

// The tiers a provider's offered models are given for Auto, cheapest
// first (A9, the owner, November 23): Auto picks a tier, then the tier's
// model on the agent's provider. A model with no tier is one Auto does not
// pick.
const (
	Light    = "light"
	Standard = "standard"
	Strong   = "strong"
)

// Tiers are the tiers, cheapest first.
var Tiers = []string{Light, Standard, Strong}

// TierRank is a tier's place among Tiers, from 0; -1 for none.
func TierRank(t string) int { return slices.Index(Tiers, t) }

// ValidTier says whether t is a tier a model may be given: "" (Auto does
// not pick it) or one of Tiers.
func ValidTier(t string) bool { return t == "" || TierRank(t) >= 0 }

// Offered is a model a provider offers its agents, with its tier for Auto
// ("" is none) and its context window in tokens, from the endpoint's list
// or set by hand (0 is not known; ai#7).
type Offered struct {
	Model         string `json:"model"`
	Tier          string `json:"tier,omitempty"`
	ContextWindow int    `json:"contextWindow,omitempty"`
}

// Ladder is what Auto picks among on one provider: its offered models, in
// the order the provider offers them, by their tiers. The preferred model
// of a tier is the first offered with it.
type Ladder []Offered

// Rank is the tier's place of a model on the ladder, from 0; -1 for a
// model it does not have, or has with no tier.
func (l Ladder) Rank(model string) int {
	for _, o := range l {
		if o.Model == model {
			return TierRank(o.Tier)
		}
	}
	return -1
}

// Has says the ladder offers a model, with a tier or none.
func (l Ladder) Has(model string) bool {
	return model != "" && slices.ContainsFunc(l, func(o Offered) bool { return o.Model == model })
}

// Empty says it has no model with a tier: Auto cannot pick the model.
func (l Ladder) Empty() bool {
	return !slices.ContainsFunc(l, func(o Offered) bool { return TierRank(o.Tier) >= 0 })
}

// Of is the model Auto takes for a tier: the tier's preferred model; with
// none of that tier, the next tier up with a model, else the next tier
// down; "" on an empty ladder.
func (l Ladder) Of(tier string) string {
	r := max(TierRank(tier), 0)
	first := func(rank int) string {
		for _, o := range l {
			if TierRank(o.Tier) == rank {
				return o.Model
			}
		}
		return ""
	}
	for d := r; d < len(Tiers); d++ {
		if m := first(d); m != "" {
			return m
		}
	}
	for d := r - 1; d >= 0; d-- {
		if m := first(d); m != "" {
			return m
		}
	}
	return ""
}

// The Claude models Auto picked among before a provider's models had
// tiers (the owner, November 22), cheapest first.
const (
	Haiku  = "claude-haiku-5-5"
	Sonnet = "claude-sonnet-5-5"
	Opus   = "claude-opus-5-5"
)

// Claude is the ladder of a provider of kind Anthropic whose offered
// models no SuperAdmin chose yet, as before A9: Claude Haiku 5.5 light,
// Sonnet 5.5 standard, Opus 5.5 strong.
var Claude = Ladder{{Model: Haiku, Tier: Light}, {Model: Sonnet, Tier: Standard}, {Model: Opus, Tier: Strong}}

// Label names a model for people: "Claude Opus 5.5" for claude-opus-5-5,
// "Claude Sonnet 4" for claude-sonnet-4-20250514 (its date left out,
// ai-cut-3), any other name as it is.
func Label(model string) string {
	rest, ok := strings.CutPrefix(model, "claude-")
	if !ok {
		return model
	}
	parts := strings.Split(rest, "-")
	if n := len(parts); n > 2 && len(parts[n-1]) == 8 && strings.Trim(parts[n-1], "0123456789") == "" {
		parts = parts[:n-1]
	}
	if len(parts) < 2 || len(parts) > 3 || parts[0] == "" {
		return model
	}
	for _, p := range parts[1:] {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return model
		}
	}
	return "Claude " + strings.ToUpper(parts[0][:1]) + parts[0][1:] + " " + strings.Join(parts[1:], ".")
}

// How a pick was made.
const (
	// ByRules: a job's run, from what started it.
	ByRules = "rules"
	// ByClassifier: a conversation, from the classifier's word.
	ByClassifier = "classifier"
	// ByFixed: the agent's fixed defaults, as when the classifier is off or
	// did not answer in time.
	ByFixed = "fixed"
)

// Settings are what an agent leaves to Auto and what it fixes.
type Settings struct {
	// Effort is the agent's effort: "" (the model's default), a level, or
	// Auto. Model likewise: a model, or Auto.
	Effort string
	Model  string
	// FloorEffort and FloorModel are the lowest effort and model Auto may
	// pick; "" is none (AI-47). Item 5's measurement fills them.
	FloorEffort string
	FloorModel  string
	// Ladder is what the agent's provider offers Auto, by tier (A9).
	Ladder Ladder
}

// AutoEffort and AutoModel say what is left to Auto.
func (s Settings) AutoEffort() bool { return s.Effort == Auto }
func (s Settings) AutoModel() bool  { return s.Model == Auto }

// Pick is what Auto chose, and why.
type Pick struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	By     string `json:"by,omitempty"`
	// Why is the reason, as the page puts it after "Auto picked Medium: "
	// (owner-6): for a run's step, what the run is about and what started
	// it ("a nightly audit, started with Run now"), then what the limits
	// changed ("; the day's budget is 85% spent: one level lower").
	Why string `json:"why,omitempty"`
	// About and Start are those two parts of a run's step's reason, apart
	// (owner-6); either may be "". Tier is the tier of Model on the
	// agent's ladder when Auto picked it ("" for none): the page says "the
	// standard model".
	About string `json:"about,omitempty"`
	Start string `json:"start,omitempty"`
	Tier  string `json:"tier,omitempty"`
	// AutoEffort and AutoModel say which of the two Auto picked; the
	// other is as it is set (jobs#3).
	AutoEffort bool `json:"-"`
	AutoModel  bool `json:"-"`
}

// BudgetShare is the share of the day's budget spent above which Auto
// steps the effort down one level and moves no model up (AI-46).
const BudgetShare = 0.8

// Limits are what Auto never crosses (AI-46).
type Limits struct {
	// Urgent says an open P0 or P1 case is what the work is about: only
	// then may Auto pick xhigh or max.
	Urgent bool
	// DayShare is the share of the day's budget spent: the run's job's
	// for a run, the most spent of the agent's own, its provider's and the
	// total for a conversation. 0 when none is set.
	DayShare float64
}

// RunInput is what started a job's run and what one step of it is about,
// for the rules.
type RunInput struct {
	// Trigger is the run's: schedule, event or manual (jobs.Trigger*).
	Trigger string `json:"trigger"`
	// Event is the event's kind: alert, report, source or case.
	Event string `json:"event,omitempty"`
	// CasePriority is the case the run is about, 0 for P0 to 4 for P4;
	// -1 for none.
	CasePriority int `json:"casePriority"`
	// Production says the step's cluster is marked production.
	Production bool `json:"production,omitempty"`
	// Kind is the job's kind (nightly-audit, alert-diagnosis, …).
	Kind string `json:"kind,omitempty"`
	// Button is what a person pressed to start a run by hand: ButtonRun or
	// ButtonRebuild; "" for a start by hand from elsewhere (a knowledge
	// source added, KN-28).
	Button string `json:"button,omitempty"`
	// DayShare is the share of the job's day budget spent.
	DayShare float64 `json:"dayShare,omitempty"`
}

// The job kinds the rules know by name (package jobs' ids).
const (
	kindDigest = "daily-digest"
	kindAudit  = "nightly-audit"
)

// The buttons that start a run by hand (RunInput.Button).
const (
	ButtonRun     = "Run now"
	ButtonRebuild = "Rebuild now"
)

// Rules is the pick for one step of a job's run, from what started it and
// what the step is about (AI-45), with the limits and the floor applied.
// A setting that is fixed stays as it is set.
func Rules(s Settings, in RunInput) Pick {
	effort, tier, about, start := rule(in)
	p := Pick{Effort: effort, Model: s.Ladder.Of(tier), By: ByRules, Why: Reason(about, start), About: about, Start: start}
	p = finish(s, p, Limits{Urgent: in.Urgent(), DayShare: in.DayShare})
	if p.AutoModel {
		p.Tier = s.Ladder.Tier(p.Model)
	}
	return p
}

// Reason is a run's step's reason from its two parts: what the run is
// about and what started it, "a nightly audit, started with Run now"
// (owner-6), either alone when the other is "".
func Reason(about, start string) string {
	if about != "" && start != "" {
		return about + ", " + start
	}
	return about + start
}

// Tier is the tier a model has on the ladder; "" for a model it does
// not have, or has with no tier.
func (l Ladder) Tier(model string) string {
	if r := l.Rank(model); r >= 0 {
		return Tiers[r]
	}
	return ""
}

// Urgent says an open P0 or P1 case is what the run is about (AI-46).
func (in RunInput) Urgent() bool { return in.CasePriority == 0 || in.CasePriority == 1 }

// rule is the table of the rules: the effort, the tier, and the reason in
// two parts, what the run is about and what started it (owner-6). A run an
// event started is about the event, which says what started it too.
func rule(in RunInput) (effort, tier, about, start string) {
	switch {
	case in.CasePriority == 0:
		return XHigh, Strong, "a P0 case", ""
	case in.CasePriority == 1:
		return High, Strong, "a P1 case", ""
	case in.Event == "alert" && in.Production:
		return High, Standard, "an alert on a production cluster", ""
	case in.Event == "alert":
		return Medium, Standard, "an alert", ""
	case in.Event == "case" && in.CasePriority > 1:
		return Medium, Standard, fmt.Sprintf("a P%d case", in.CasePriority), ""
	case in.Event == "case" || in.Event == "report":
		return Medium, Standard, "a problem report", ""
	case in.Event == "source":
		return Low, Light, "a knowledge source changed", ""
	// An anomaly's triage, or the AI judge's question (after M3): one
	// question with no tools, on the light tier.
	case in.Event == "anomaly":
		return Low, Light, "an anomaly to triage", ""
	}
	start = "on its schedule"
	if in.Trigger == "manual" {
		start = "started by hand"
		if in.Button != "" {
			start = "started with " + in.Button
		}
	}
	switch {
	case in.Kind == kindDigest && in.Production:
		return Low, Standard, "a daily digest of a production cluster", start
	case in.Kind == kindDigest:
		return Low, Light, "a daily digest", start
	case in.Kind == kindAudit && in.Production:
		return Medium, Standard, "a nightly audit of a production cluster", start
	case in.Kind == kindAudit:
		return Medium, Standard, "a nightly audit", start
	case in.Production:
		return Medium, Standard, "a run on a production cluster", start
	}
	return Low, Standard, "", start
}

// TierOf is the tier an effort level starts a conversation on: low
// light, medium standard, high and above strong.
func TierOf(level string) string {
	switch level {
	case Low:
		return Light
	case High, XHigh, Max:
		return Strong
	}
	return Standard
}

// Defaults are the effort and tier Auto falls back to when the classifier
// is off or did not answer: medium on the standard model (AI-45).
const (
	DefaultEffort = Medium
	DefaultTier   = Standard
)

// Turn is a message of a conversation, for Conversation.
type Turn struct {
	// Level is the classifier's word; "" when it gave none (off, too
	// slow, or an answer it may not give), and Failed says why.
	Level  string
	Failed string
	// Model is the model the conversation started on with Auto; "" on its
	// first message. MovedUp says it was moved up already. A model the
	// agent's ladder does not offer (its provider changed) is taken as
	// none: the message is picked as a first one.
	Model   string
	MovedUp bool
}

// Conversation is the pick for one message of a conversation (AI-45): the
// effort from the classifier's level; the model from the first message's
// level's tier, moved up once to the strong tier's model (or, with none,
// the strongest above it) when a later message is high, never down. moved says this message moved it. The limits and the floor
// apply; a setting that is fixed stays as it is set.
func Conversation(s Settings, t Turn, l Limits) (p Pick, moved bool) {
	if !s.Ladder.Has(t.Model) {
		t.Model, t.MovedUp = "", false
	}
	p = Pick{By: ByClassifier, Effort: t.Level, Why: "the classifier said " + t.Level}
	if t.Level == "" || Rank(t.Level) < 0 || Rank(t.Level) > Rank(High) {
		p = Pick{By: ByFixed, Effort: DefaultEffort, Why: firstOf(t.Failed, "no classifier") + ": the defaults"}
	}
	switch {
	case t.Model == "":
		tier := TierOf(p.Effort)
		if p.By == ByFixed {
			tier = DefaultTier
		}
		p.Model = s.Ladder.Of(tier)
	case p.By == ByClassifier && t.Level == High && !t.MovedUp && l.DayShare < BudgetShare && s.AutoModel() && MoveUp(s.Ladder, t.Model, s.Ladder.Of(Strong), false, l.DayShare):
		p.Model, moved = s.Ladder.Of(Strong), true
		p.Why += "; moved up from " + Label(t.Model)
	default:
		p.Model = t.Model
	}
	// A conversation is never urgent enough for xhigh or max: the
	// classifier answers up to high.
	l.Urgent = false
	return finish(s, p, l), moved
}

// finish applies the limits Auto never crosses, then the floor, to what
// is left to Auto; a setting that is fixed stays as it is set, and the
// pick's reason names no change to it (ai#15).
func finish(s Settings, p Pick, l Limits) Pick {
	if s.AutoEffort() {
		if r := Rank(p.Effort); r > Rank(High) && !l.Urgent {
			p.Effort = High
			p.Why += "; no xhigh or max without an open P0 or P1 case"
		}
		if l.DayShare >= BudgetShare && Rank(p.Effort) > 0 {
			p.Effort = Levels[Rank(p.Effort)-1]
			p.Why += fmt.Sprintf("; the day's budget is %d%% spent: one level lower", int(l.DayShare*100))
		}
		if f := Rank(s.FloorEffort); f >= 0 && Rank(p.Effort) < f {
			p.Effort = s.FloorEffort
			p.Why += "; raised to the agent's floor"
		}
	} else {
		p.Effort = s.Effort
	}
	if !s.AutoModel() {
		p.Model = s.Model
	} else if f := s.Ladder.Rank(s.FloorModel); f >= 0 && s.Ladder.Rank(p.Model) >= 0 && s.Ladder.Rank(p.Model) < f {
		p.Model = s.FloorModel
		p.Why += "; raised to the agent's floor model"
	}
	p.AutoEffort, p.AutoModel = s.AutoEffort(), s.AutoModel()
	return p
}

// Inherited is the pick for a task handed to an agent in a job's run: the
// effort the run's rules gave the agent that handed it, on the tier that
// effort starts a conversation on, never the classifier (the owner: a
// job's run is picked by rules alone), within the run's limits l: the
// effort of the agent that handed it may be one an administrator fixed,
// so it says nothing of the case the run is about (ai#6).
func Inherited(s Settings, effort string, l Limits) Pick {
	p := Pick{Effort: effort, Model: s.Ladder.Of(TierOf(effort)), By: ByRules, Why: "handed work in a job's run at " + effort}
	if Rank(effort) < 0 {
		p = Pick{Effort: DefaultEffort, Model: s.Ladder.Of(DefaultTier), By: ByRules, Why: "handed work in a job's run: the defaults"}
	}
	return finish(s, p, l)
}

// Single is the pick for one request outside a conversation and a run
// (writing a script, weighing a change, a Wiki sync's call to Mycroft):
// no classifier reads a request that long, so the defaults, with the
// floor.
func Single(s Settings) Pick {
	return finish(s, Pick{Effort: DefaultEffort, Model: s.Ladder.Of(DefaultTier), By: ByFixed, Why: "one request outside a conversation: the defaults"}, Limits{})
}

// MoveUp says whether a run's later step moves its model up: the step
// wants a model of a higher tier on the ladder than the run started on
// (one still offered with a tier), the run has not moved up, and the
// day's budget is below BudgetShare.
func MoveUp(l Ladder, current, wanted string, movedUp bool, dayShare float64) bool {
	return !movedUp && dayShare < BudgetShare && l.Rank(current) >= 0 && l.Rank(wanted) > l.Rank(current)
}

// Said reads a classifier's answer: one of low, medium or high, or "".
func Said(answer string) string {
	a := strings.ToLower(strings.TrimSpace(answer))
	a = strings.Trim(a, ".\"' \n")
	switch a {
	case Low, Medium, High:
		return a
	}
	return ""
}

// Choices are the classifier's words.
var Choices = []string{Low, Medium, High}

// ClassifierPrompt is the classifier's instructions, as measured on the
// A5000 on November 22 (~/p13-qwen/bench.py: 52 of 54 first messages as
// labelled, never lower). first says the message opens the conversation;
// a later one is asked about the same way.
func ClassifierPrompt(first bool) string {
	which := "first message in a conversation"
	if !first {
		which = "latest message in a conversation"
	}
	return "You choose how much effort a Kubernetes operations assistant should spend on a person's " + which + `. Answer with exactly one word: low, medium or high.
low: a lookup, a definition, a how-to, one object's status, small talk. One or two quick reads answer it.
medium: diagnosing one workload or one component, a bounded comparison or review, explaining an alert or a report. Several reads and some reasoning.
high: an outage or incident, a root cause across several components or nodes, anything on production that is down or degraded, security compromise or cluster-wide access review, data loss, or planning a risky change (upgrade, migration, rollout). Deep investigation and careful reasoning.`
}

func firstOf(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
