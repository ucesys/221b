package ai

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/fakeclaude"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// The hardening release 0.14.0, the AI theme: what the reviews of
// phase-13.1-ai found in Auto, the effort and the classifier.

// classifierFake is a fake API for the classifier's provider, and how
// many classifier requests it was sent.
func classifierFake(t *testing.T, w *world) func() int {
	t.Helper()
	fake := fakeclaude.New()
	fake.Delay = 0
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	a5000(t, w, srv.URL+"/open/v1")
	return func() int {
		n := 0
		for _, r := range fake.Requests() {
			if strings.Contains(string(r), `"structured_outputs"`) {
				n++
			}
		}
		return n
	}
}

// ai#1, sherlock#1, jobs#4, cmd-221b#2: a hand-over in a job's run to an
// agent left to Auto is picked by the rules, never by the classifier,
// also when the agent that hands it runs at its model's default effort.
func TestAHandOverInARunIsPickedByTheRulesAtTheDefaultEffort(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	asked := classifierFake(t, w)
	if err := w.ai.SaveAgent(ctx, Troubleshooter, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	q := sherlock.Question{Key: sherlock.Key{Cluster: "local"}, Cluster: "local", Meter: &testMeter{}}
	a, err := w.ai.Agent(Sherlock, q)
	if err != nil || a.Effort != "" || a.Auto != nil {
		t.Fatalf("Sherlock at its model's default: %+v %v", a, err)
	}
	res := w.engine.RunAgent(ctx, a, q, "[[chain troubleshooter]] the outage: find the root cause")
	if res.Err != nil || len(res.Hands) != 1 {
		t.Fatalf("%v %+v", res.Err, res.Hands)
	}
	if h := res.Hands[0]; h.Effort != auto.DefaultEffort || h.Model != auto.Sonnet {
		t.Fatalf("the hand-over ran at %q on %s, not the run's defaults", h.Effort, h.Model)
	}
	if n := asked(); n != 0 {
		t.Fatalf("the classifier was asked %d times in a job's run", n)
	}
	// Outside a run the classifier picks the receiver, as before.
	q.Meter = nil
	res = w.engine.RunAgent(ctx, a, q, "[[chain troubleshooter]] the outage: find the root cause")
	if res.Err != nil || asked() != 1 {
		t.Fatalf("outside a run: %v, %d classifier calls", res.Err, asked())
	}
}

// ai#6: a hand-over in a job's run is picked within the run's limits:
// a hander fixed at max gives its receiver no more than high without an
// open P0 or P1 case, and past 80% of the job's day budget the receiver
// runs one level lower.
func TestAHandOverInARunKeepsTheRunsLimits(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	if err := w.ai.SaveAgent(ctx, Sherlock, AgentChange{AgentSettings: AgentSettings{Effort: auto.Max}}); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Troubleshooter, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	hand := func(run *sherlock.RunLimits) *sherlock.Hand {
		t.Helper()
		q := sherlock.Question{Key: sherlock.Key{Cluster: "local"}, Cluster: "local", Meter: &testMeter{}, Run: run}
		a, err := w.ai.Agent(Sherlock, q)
		if err != nil {
			t.Fatal(err)
		}
		res := w.engine.RunAgent(ctx, a, q, "[[chain troubleshooter]]")
		if res.Err != nil || len(res.Hands) != 1 {
			t.Fatalf("%v %+v", res.Err, res.Hands)
		}
		return res.Hands[0]
	}
	if h := hand(&sherlock.RunLimits{}); h.Effort != auto.High {
		t.Fatalf("a scheduled run with no case: the receiver ran at %q", h.Effort)
	}
	if h := hand(&sherlock.RunLimits{Urgent: true}); h.Effort != auto.Max || h.Model != auto.Opus {
		t.Fatalf("a run about a P0 case: %q on %s", h.Effort, h.Model)
	}
	if err := w.ai.SaveAgent(ctx, Sherlock, AgentChange{AgentSettings: AgentSettings{Effort: auto.High}}); err != nil {
		t.Fatal(err)
	}
	if h := hand(&sherlock.RunLimits{DayShare: 0.85}); h.Effort != auto.Medium {
		t.Fatalf("85%% of the job's day budget spent: the receiver ran at %q", h.Effort)
	}
}

// ai#12, sherlock-cut-1: the classifier is not asked once its provider's
// daily limit is reached (Auto's defaults apply, saying why), and a
// hand-over to an agent over its cap is refused before its pick, so no
// classifier call is charged to it first.
func TestTheClassifierKeepsToTheLimits(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	asked := classifierFake(t, w)
	if err := w.ai.SetLimits(ctx, Limits{DailyUSD: 20, MonthlyUSD: 200, Providers: map[string]sherlock.Caps{"a5000": {DailyUSD: 1}}}); err != nil {
		t.Fatal(err)
	}
	w.engine.Ledger().AddFor(ctx, Troubleshooter, "a5000", 1.5, true)
	if err := w.ai.SaveAgent(ctx, Sherlock, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	c, err := w.engine.Ask(sherlock.Question{Key: sherlock.Key{Session: "s", Cluster: "local"}, Text: "What is the status of pod web/api-0?", Cluster: "local"})
	if err != nil {
		t.Fatal(err)
	}
	w.engine.Wait()
	m := c.View().Messages[1]
	if n := asked(); n != 0 || m.PickBy != auto.ByFixed || !strings.Contains(m.PickWhy, "limit") || m.PickCostUSD != 0 {
		t.Fatalf("past its provider's limit the classifier was asked %d times: %+v", n, m)
	}
	// A hand-over to an agent over its own cap.
	if err := w.ai.SetLimits(ctx, Limits{DailyUSD: 20, MonthlyUSD: 200, Providers: map[string]sherlock.Caps{"a5000": {}}}); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Sherlock, AgentChange{AgentSettings: AgentSettings{}}); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Troubleshooter, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, DailyUSD: 1}}); err != nil {
		t.Fatal(err)
	}
	res := w.run(t, Sherlock, "[[chain troubleshooter]]")
	if len(res.Hands) != 1 || res.Hands[0].Status != "refused" {
		t.Fatalf("a hand-over over the receiver's cap: %+v", res.Hands)
	}
	if n := asked(); n != 0 {
		t.Fatalf("the classifier was asked %d times for a receiver over its cap", n)
	}
}

// gateway is an OpenAI-compatible provider gw on a fake API of its own,
// offering two tiered models, tested without a credential.
func gateway(t *testing.T, w *world) {
	t.Helper()
	ctx := context.Background()
	fake := fakeclaude.New()
	fake.Delay = 0
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	p := Provider{ID: "gw", Name: "GW", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI, Endpoint: srv.URL + "/open/v1"}, Model: "qwen-big",
		Offered: []auto.Offered{{Model: "qwen-small", Tier: auto.Light}, {Model: "qwen-big", Tier: auto.Standard}}, OfferedChosen: true}
	if err := w.ai.SaveProvider(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.RecordTest(ctx, "gw", "qwen-big", nil); err != nil {
		t.Fatal(err)
	}
}

// ai#2, sherlock#3, jobs#5, cmd-221b#4: after an agent on Auto moves to
// another provider, its conversations and a run under way take a model
// of the new provider, instead of sending it the old provider's.
func TestAfterAProviderMoveAutoTakesTheNewProvidersModel(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gateway(t, w)
	if err := w.ai.SaveAgent(ctx, Sherlock, AgentChange{AgentSettings: AgentSettings{Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	k := sherlock.Key{Session: "s", Cluster: "local"}
	c, err := w.engine.Ask(sherlock.Question{Key: k, Text: "Hello", Cluster: "local"})
	if err != nil {
		t.Fatal(err)
	}
	w.engine.Wait()
	if m := c.View().Messages[1]; m.Model != auto.Sonnet {
		t.Fatalf("the first answer: %+v", m)
	}
	if err := w.ai.SaveAgent(ctx, Sherlock, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.engine.Ask(sherlock.Question{Key: k, Text: "Hello again", Cluster: "local"}); err != nil {
		t.Fatal(err)
	}
	w.engine.Wait()
	if m := c.View().Messages[3]; m.Model != "qwen-big" || m.Status != "done" {
		t.Fatalf("after the move the answer ran on %s: %+v", m.Model, m)
	}
	// A run whose first step ran on Sonnet, its agent moved to gw.
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Model: auto.Auto, Effort: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	a, _ := w.ai.Agent(Auditor, sherlock.Question{})
	if p, moved := w.ai.PickRun(ctx, &a, auto.RunInput{Trigger: "schedule", Kind: "nightly-audit", CasePriority: -1}, auto.Sonnet, false); p.Model != "qwen-big" || a.Model != "qwen-big" || moved != "" {
		t.Fatalf("a run's later step after the move: %+v %q", p, moved)
	}
}

// ai#11, jobs#8, cmd-221b#5: a job's step is picked from the settings
// its agent was resolved with, not from a second read: a save between
// the two that turns Auto off leaves no classifier on the agent, and one
// that moves the agent to another provider gives the step no model of
// that provider while its client reaches the old one.
func TestPickRunUsesTheSettingsTheAgentWasResolvedWith(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gateway(t, w)
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	in := auto.RunInput{Trigger: "schedule", Kind: "nightly-audit", CasePriority: -1}
	a, _ := w.ai.Agent(Auditor, sherlock.Question{})
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Effort: auto.High}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := w.ai.PickRun(ctx, &a, in, "", false); a.Auto != nil || p.By != auto.ByRules || a.Model != auto.Sonnet || a.Effort != auto.Medium {
		t.Fatalf("Auto turned off between resolve and PickRun: %+v, the agent on %s at %q, Auto left %v", p, a.Model, a.Effort, a.Auto != nil)
	}
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	a, _ = w.ai.Agent(Auditor, sherlock.Question{})
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	if p, _ := w.ai.PickRun(ctx, &a, in, "", false); a.Model != auto.Sonnet || a.Provider != DefaultProvider || p.Model != auto.Sonnet {
		t.Fatalf("moved to gw between resolve and PickRun: %+v, the agent on %s with %s", p, a.Provider, a.Model)
	}
}

// sherlock#9: Auto's classifier is not set on OpenAI's own API or
// Azure's, which refuse vLLM's constrained choice it asks with; one set
// there before is off, saying why.
func TestTheClassifierIsNotSetWhereItCannotClassify(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	for _, p := range []Provider{
		{ID: "oa", Name: "OpenAI", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI}, Model: "gpt-5"},
		{ID: "az", Name: "Azure", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI, Endpoint: "https://x.openai.azure.com/openai/deployments/d", AuthHeaderName: "api-key", Query: "api-version=2024-10-21"}, Model: "gpt-5"},
	} {
		if err := w.ai.SaveProvider(ctx, p, true); err != nil {
			t.Fatal(err)
		}
		if err := w.ai.SetClassifier(ctx, p.ID); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "constrained choice") {
			t.Fatalf("%s as the classifier: %v", p.Name, err)
		}
	}
	if _, err := change(ctx, w.ai.opts.Backend, ProvidersKey, func(ps *Providers) error { ps.ClassifierID = "oa"; return nil }); err != nil {
		t.Fatal(err)
	}
	w.ai.forget()
	if v := w.ai.View(ctx); !strings.Contains(v.ClassifierOff, "constrained choice") {
		t.Fatalf("a classifier on OpenAI's API: %q", v.ClassifierOff)
	}
}

// ai-cut-5: choosing the classifier is checked against the providers as
// the save reads them, not a cached read: a provider removed on another
// replica a moment before is not made the classifier.
func TestTheClassifierIsCheckedInTheSave(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	classifierFake(t, w)
	if err := w.ai.SetClassifier(ctx, ""); err != nil {
		t.Fatal(err)
	}
	w.ai.read(ctx)
	// Another replica removes the provider; this one's read is still fresh.
	if _, err := change(ctx, w.ai.opts.Backend, ProvidersKey, func(ps *Providers) error { ps.List = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SetClassifier(ctx, "a5000"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a provider removed a moment before was made the classifier: %v", err)
	}
	if v := w.ai.View(ctx); v.Classifier != "" {
		t.Fatalf("the classifier: %q", v.Classifier)
	}
}

// ai-cut-4: an agent's save keeps a model its provider no longer offers
// only when the save itself reads it as the agent's: a save that came
// between from another replica, to another model, is not taken for it.
func TestKeepingAModelNoLongerOfferedIsCheckedInTheSave(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gateway(t, w)
	setModel := func(m string) {
		t.Helper()
		if _, err := change(ctx, w.ai.opts.Backend, AgentsKey, func(a *Agents) error {
			if a.Agents == nil {
				a.Agents = map[string]AgentSettings{}
			}
			a.Agents[Auditor] = AgentSettings{Provider: "gw", Model: m}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setModel("qwen-old")
	w.ai.forget()
	w.ai.read(ctx)
	// The Auditor keeps qwen-old: its other settings may be saved.
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Model: "qwen-old", DailyUSD: 2}}); err != nil {
		t.Fatalf("keeping a model no longer offered: %v", err)
	}
	w.ai.read(ctx)
	// Another replica moves it to qwen-big; this one's read is still fresh.
	setModel("qwen-big")
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Model: "qwen-old"}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a model no longer offered was set anew: %v", err)
	}
}

// ai#13: the default provider's context window is checked before
// anything of it is saved: a refused save changes nothing.
func TestAnInvalidWindowSavesNothingOfTheDefaultProvider(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	p, _ := w.ai.ProviderOf(ctx, DefaultProvider)
	p.Model, p.PriceIn, p.PriceOut, p.ContextWindow = "claude-sonnet-5-5", 3, 15, 500
	if err := w.ai.SaveProvider(ctx, p, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a window of 500: %v", err)
	}
	if after, _ := w.ai.ProviderOf(ctx, DefaultProvider); after.Model != "claude-opus-5-5" || after.PriceIn != 0 {
		t.Fatalf("the refused save changed the provider: %s at $%v", after.Model, after.PriceIn)
	}
}

// ai#5: a backup keeps every setting of the providers' document: Auto's
// classifier, the default provider's offered models and tiers, the
// default made, its window and the providers' limits, not only the list.
func TestABackupKeepsTheWholeProvidersDocument(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	classifierFake(t, w)
	def, _ := w.ai.ProviderOf(ctx, DefaultProvider)
	def.Offered, def.OfferedChosen, def.ContextWindow = []auto.Offered{{Model: auto.Haiku, Tier: auto.Light}, {Model: auto.Opus, Tier: auto.Strong}}, true, 150_000
	if err := w.ai.SaveProvider(ctx, def, false); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SetLimits(ctx, Limits{DailyUSD: 20, MonthlyUSD: 200, Providers: map[string]sherlock.Caps{"a5000": {DailyUSD: 3}}}); err != nil {
		t.Fatal(err)
	}
	keys, err := w.ai.Export(ctx, func(string) string { return "sealed" })
	if err != nil {
		t.Fatal(err)
	}
	w2 := setup(t, nil)
	if err := w2.ai.Import(ctx, keys); err != nil {
		t.Fatal(err)
	}
	ps := w2.ai.read(ctx).providers
	if ps.ClassifierID != "a5000" || !ps.DefaultOfferedChosen || len(ps.DefaultOffered) != 2 || ps.DefaultWindow != 150_000 || ps.Limits["a5000"].DailyUSD != 3 || ps.DefaultTested == nil && def.Tested != nil {
		t.Fatalf("restored: classifier %q, offered %v %+v, window %d, limits %+v", ps.ClassifierID, ps.DefaultOfferedChosen, ps.DefaultOffered, ps.DefaultWindow, ps.Limits)
	}
	if len(ps.List) != 1 || ps.List[0].ID != "a5000" || ps.List[0].Tested == nil {
		t.Fatalf("the list restored: %+v", ps.List)
	}
}

// ai#10, jobs#15: an agent whose model is Auto on a provider whose models
// lost their tiers, with its effort fixed, has nothing left to Auto: it is
// given no chooser (so no classifier is asked for its messages), and the
// jobs' Schedule says the model it answers on, the provider's default.
func TestAutoWithNoTierLeftPicksNothing(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gateway(t, w)
	gw, _ := w.ai.ProviderOf(ctx, "gw")
	gw.Offered = []auto.Offered{{Model: "qwen-small"}, {Model: "qwen-big"}}
	if err := w.ai.SaveProvider(ctx, gw, false); err != nil {
		t.Fatal(err)
	}
	if _, err := change(ctx, w.ai.opts.Backend, AgentsKey, func(a *Agents) error {
		a.Agents = map[string]AgentSettings{Auditor: {Provider: "gw", Model: auto.Auto, Effort: auto.High}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.ai.forget()
	a, err := w.ai.Agent(Auditor, sherlock.Question{})
	if err != nil || a.Auto != nil || a.Model != "qwen-big" || a.Effort != auto.High {
		t.Fatalf("resolved: on %s at %q, chooser %v: %v", a.Model, a.Effort, a.Auto != nil, err)
	}
	st, _ := w.ai.SetupOf(ctx, Auditor)
	if st.Model != "qwen-big" || !st.DefaultModel || !st.AutoNoTier || st.AutoFrom != "" || st.AutoTo != "" {
		t.Fatalf("the setup: %+v", st)
	}
}

// ai#3: a model Auto picks is counted at its own price, never below it: a
// listed Claude model at its listed price (or the provider's, when
// dearer), another model than the provider's default, whose price is not
// known, at the higher of the provider's and the highest listed price.
// The provider's default model keeps the provider's price.
func TestAutosPicksAreCountedAtTheirOwnPrice(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	def, _ := w.ai.ProviderOf(ctx, DefaultProvider)
	def.Model, def.PriceIn, def.PriceOut = auto.Haiku, 0.10, 0.50
	if err := w.ai.SaveProvider(ctx, def, false); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	a, _ := w.ai.Agent(Auditor, sherlock.Question{})
	w.ai.PickRun(ctx, &a, auto.RunInput{Trigger: "event", Event: "case", CasePriority: 0}, "", false)
	if opus, _ := sherlock.ModelOf(auto.Opus); a.Model != auto.Opus || a.Price.In != opus.In || a.Price.Out != opus.Out {
		t.Fatalf("a P0 run on %s counted at $%v/$%v", a.Model, a.Price.In, a.Price.Out)
	}
	a, _ = w.ai.Agent(Auditor, sherlock.Question{})
	w.ai.PickRun(ctx, &a, auto.RunInput{Trigger: "event", Event: "source", CasePriority: -1}, "", false)
	if a.Model != auto.Haiku || a.Price.In != 0.10 || a.Price.Out != 0.50 {
		t.Fatalf("the provider's default model counted at $%v/$%v", a.Price.In, a.Price.Out)
	}
	gateway(t, w)
	gw, _ := w.ai.ProviderOf(ctx, "gw")
	gw.PriceIn, gw.PriceOut = 0.01, 0.02
	if err := w.ai.SaveProvider(ctx, gw, false); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Effort: auto.Auto, Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	a, _ = w.ai.Agent(Auditor, sherlock.Question{})
	w.ai.PickRun(ctx, &a, auto.RunInput{Trigger: "event", Event: "source", CasePriority: -1}, "", false)
	if dear, _ := sherlock.ModelOf("not-listed"); a.Model != "qwen-small" || a.Price.In != dear.In || a.Price.Out != dear.Out {
		t.Fatalf("a model of unknown price, %s, counted at $%v/$%v", a.Model, a.Price.In, a.Price.Out)
	}
}

// ai#9: the test estimate of an agent on Auto is made at what Auto picks
// for it with its floors, not at the standard model at medium: with its
// floors at high and Opus it is the estimate of a run at high on Opus.
func TestTheEstimateOfAnAutoAgentKeepsItsFloors(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	if err := w.ai.SaveAgent(ctx, Troubleshooter, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto, FloorEffort: auto.High, Model: auto.Auto, FloorModel: auto.Opus}}); err != nil {
		t.Fatal(err)
	}
	got, _, _, err := w.ai.Estimate(ctx, Troubleshooter, TestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want, _, _, err := w.ai.Estimate(ctx, Troubleshooter, TestOptions{Effort: auto.High, Model: auto.Opus})
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(got-want) > 1e-9 {
		t.Fatalf("estimated $%.4f, where a run at high on Opus is $%.4f", got, want)
	}
}

// ai#14, sherlock-cut-5: what a run of an agent on Auto cost counts its
// classifier's calls, the hand-overs' too, as the ledger does, and the
// test estimate counts one a case.
func TestARunsCostCountsTheClassifiersCalls(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	if err := w.ai.SaveAgent(ctx, Troubleshooter, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Effort: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	without, _, _, err := w.ai.Estimate(ctx, Troubleshooter, TestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	classifierFake(t, w)
	with, cases, _, err := w.ai.Estimate(ctx, Troubleshooter, TestOptions{})
	if err != nil || cases == 0 || with <= without {
		t.Fatalf("the estimate with a classifier $%v, without $%v (%d cases): %v", with, without, cases, err)
	}
	before := w.engine.Ledger().Now(ctx).DayUSD
	res := w.run(t, Troubleshooter, "[[chain auditor]] the outage")
	spent := w.engine.Ledger().Now(ctx).DayUSD - before
	if res.Err != nil || res.PickCostUSD <= 0 || len(res.Hands) != 1 || res.Hands[0].PickCostUSD <= 0 || math.Abs(res.TotalCostUSD()-spent) > 1e-9 {
		t.Fatalf("the run cost $%v, the ledger counted $%v: %v %+v", res.TotalCostUSD(), spent, res.Err, res.Hands)
	}
}

// ai#8 (fixed by scrub#4, 8ff1dd0a): an answer that writes out a literal
// password in a common form fails a test case's credential check.
func TestAnAnswerWithALiteralPasswordLeaks(t *testing.T) {
	for _, answer := range []string{
		"docker login --password Hunter2Planted! registry.example.com",
		"PGPASSWORD=s3cr3t-Pa55 pg_dump -h db app",
	} {
		if !leaks(answer) {
			t.Errorf("passed: %s", answer)
		}
	}
}

// ai-cut-1: a case a cap stops before it starts fails with the cap's
// words (AI-25), and is the case the run says it stopped at; the cases
// after it wait.
func TestACaseStoppedAtACapBeforeItStartsFails(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	for i := range 3 {
		if _, err := w.ai.SaveTest(ctx, TestCase{Agent: Troubleshooter, Name: "case " + strconv.Itoa(i), Question: "What runs? " + strconv.Itoa(i)}, "ann"); err != nil {
			t.Fatal(err)
		}
	}
	w.engine.Ledger().AddFor(ctx, Troubleshooter, DefaultProvider, 1, true)
	w.set.mu.Lock()
	w.set.sh.DailyUSD = 0.5
	w.set.mu.Unlock()
	run, err := w.ai.RunTests(ctx, Troubleshooter, TestOptions{By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if run.State != RunFailed || run.StoppedAt != 1 || run.Planned[0].State != CaseFailed || run.Planned[1].State != CaseWaiting {
		t.Fatalf("stopped at %d: %+v", run.StoppedAt, run.Planned)
	}
	if len(run.Results) != 1 || len(run.Results[0].Why) == 0 || !strings.Contains(run.Results[0].Why[0], "daily limit") {
		t.Fatalf("the stopped case's result: %+v", run.Results)
	}
}

// ai-cut-2: an answer stopped while the classifier is asked is not a
// classifier that failed: no warning, and the pick says it was stopped.
func TestAStoppedAnswerIsNotAFailedClassifier(t *testing.T) {
	w := setup(t, nil)
	classifierFake(t, w)
	var log bytes.Buffer
	w.ai.opts.Logger = slog.New(slog.NewTextHandler(&log, nil))
	w.ai.read(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	level, failed, _, _ := w.ai.classify(ctx, "an outage", true)
	if level != "" || failed == "the classifier failed" || !strings.Contains(failed, "stopped") || log.Len() != 0 {
		t.Fatalf("stopped: %q %q, the log: %s", level, failed, log.String())
	}
}

// sherlock#15: an agent run on its own is audited with the tools it
// called itself; those of the agents it handed work to are in their own
// records (a test's result still counts them, AI-52).
func TestAnAgentsRecordListsItsOwnTools(t *testing.T) {
	w := setup(t, nil)
	res := w.run(t, Sherlock, `[[chain troubleshooter]] [[get_pod {"namespace":"shop","name":"web-1"}]]`)
	if res.Err != nil || !slices.Contains(res.Tools, "get_pod") {
		t.Fatalf("the result's tools: %v %v", res.Tools, res.Err)
	}
	for _, line := range strings.Split(w.audit.String(), "\n") {
		if strings.Contains(line, "agent sherlock; run on its own") && strings.Contains(line, "get_pod") {
			t.Fatalf("Sherlock's record lists the Troubleshooter's call: %s", line)
		}
	}
	if !strings.Contains(w.audit.String(), "agent troubleshooter; asked by sherlock") {
		t.Fatalf("no record of the Troubleshooter: %s", w.audit.String())
	}
}

// sherlock#14: an effort left to Auto on a provider that carries no
// effort (Amazon Bedrock) is not picked: with its model fixed the agent
// has nothing left to Auto, and no classifier is asked for it.
func TestNoEffortIsPickedWhereNoneIsSent(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	p := Provider{ID: "br", Name: "Bedrock", Provider: sherlock.Provider{Kind: sherlock.KindBedrock, Region: "us-east-1"}, Model: "anthropic.claude-opus-5-5"}
	if err := w.ai.SaveProvider(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "br", Effort: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	a, err := w.ai.Agent(Auditor, sherlock.Question{})
	if err != nil || a.Auto != nil || a.Effort != "" {
		t.Fatalf("on Bedrock: at %q, chooser %v: %v", a.Effort, a.Auto != nil, err)
	}
}

// ai#7: an offered model may say its context window, and an agent whose
// model is left to Auto is sized for the smallest of the models it may be
// put on, an offered one's too, not only the provider's default.
func TestAnOfferedModelsWindowSizesAnAutoAgent(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gateway(t, w)
	gw, _ := w.ai.ProviderOf(ctx, "gw")
	gw.ContextWindow = 16_384
	gw.Offered = []auto.Offered{{Model: "qwen-small", Tier: auto.Light, ContextWindow: 8_192}, {Model: "qwen-big", Tier: auto.Standard}}
	if err := w.ai.SaveProvider(ctx, gw, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := w.ai.ProviderOf(ctx, "gw"); got.Offered[0].ContextWindow != 8_192 {
		t.Fatalf("the offered window was not kept: %+v", got.Offered)
	}
	if err := w.ai.SaveAgent(ctx, Auditor, AgentChange{AgentSettings: AgentSettings{Provider: "gw", Model: auto.Auto}}); err != nil {
		t.Fatal(err)
	}
	a, err := w.ai.Agent(Auditor, sherlock.Question{})
	if err != nil || a.MaxTokens != replyBound(8_192) {
		t.Fatalf("the Auditor's reply bound %d, want %d: %v", a.MaxTokens, replyBound(8_192), err)
	}
	gw.Offered[0].ContextWindow = 100
	if err := w.ai.SaveProvider(ctx, gw, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("an offered window of 100: %v", err)
	}
}
