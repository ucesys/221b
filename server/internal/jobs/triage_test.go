package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// chooserAgents are the agents with the providers and models a second
// opinion may name.
type chooserAgents struct {
	*fakeAgents
	choices []ModelChoice
}

func (c chooserAgents) ModelChoices(context.Context) []ModelChoice { return c.choices }

// The Anomaly triage job (after M3): Wiggins', on the event of a confirmed
// anomaly, its one job of its kind, about $0.05 a run and $1 a day, off as
// built in, and in pilot until someone sets it live. Its mode and its
// second opinion are kept, checked and audited; a kind without them takes
// neither.
func TestTheAnomalyTriageJobsModeAndSecondOpinion(t *testing.T) {
	w := setup(t)
	w.s.RegisterBuiltins()
	ctx := context.Background()
	w.s.SetAgents(chooserAgents{fakeAgents: w.agents, choices: []ModelChoice{{Provider: "in-house", ProviderName: "In-house", Models: []string{"qwen3.8-27b"}}}})
	v, err := w.s.Get(ctx, KindAnomalyTriage)
	if err != nil {
		t.Fatal(err)
	}
	if v.On || v.Agent != "wiggins" || v.AgentName != "Wiggins" || v.Label != "Anomaly triage" || v.Mode != ModePilot || !v.KindModes || !v.KindSecond ||
		v.Budget != (Budget{RunUSD: 0.05, DayUSD: 1}) || v.When.Event != EventAnomaly || v.WhenText != "When an anomaly is confirmed with no open case" || len(v.SecondChoices) != 1 {
		t.Fatalf("as built in: %+v", v)
	}
	if _, err := w.s.Add(ctx, KindAnomalyTriage, Person{Email: "a"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a second triage job was added: %v", err)
	}
	live := ModeLive
	v = on(t, w.s, KindAnomalyTriage, Change{Mode: &live})
	if v.Mode != ModeLive || w.s.ModeOf(ctx, KindAnomalyTriage) != ModeLive {
		t.Fatalf("set live: %+v", v.Mode)
	}
	if !strings.Contains(w.audit.String(), "mode pilot → live") {
		t.Fatalf("the audit record: %s", w.audit.String())
	}
	second := SecondOpinion{Provider: "in-house", Model: "qwen3.8-27b"}
	if v = on(t, w.s, KindAnomalyTriage, Change{Second: &second}); v.Second == nil || *v.Second != second {
		t.Fatalf("its second opinion: %+v", v.Second)
	}
	if !strings.Contains(w.audit.String(), "second opinion none → in-house/qwen3.8-27b") {
		t.Fatalf("the audit record: %s", w.audit.String())
	}
	for name, c := range map[string]Change{
		"a mode that is none":      {Mode: ptr("canary")},
		"a model not offered":      {Second: &SecondOpinion{Provider: "in-house", Model: "llama"}},
		"a provider that is none":  {Second: &SecondOpinion{Provider: "gone", Model: "x"}},
		"a provider with no model": {Second: &SecondOpinion{Provider: "in-house"}},
	} {
		if _, err := w.s.Update(ctx, KindAnomalyTriage, c, Person{Email: "a"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := w.s.Update(ctx, "test", Change{Mode: &live}, Person{Email: "a"}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "no mode") {
		t.Errorf("a mode on a kind without: %v", err)
	}
	if _, err := w.s.Update(ctx, "test", Change{Second: &second}, Person{Email: "a"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a second opinion on a kind without: %v", err)
	}
	// None again, and pilot again: kept as none.
	none, pilot := SecondOpinion{}, ModePilot
	if v = on(t, w.s, KindAnomalyTriage, Change{Second: &none, Mode: &pilot}); v.Second != nil || v.Mode != ModePilot || w.s.ModeOf(ctx, KindAnomalyTriage) != ModePilot {
		t.Fatalf("back to none: %+v", v.Job)
	}
	if got := w.s.ModeOf(ctx, "test"); got != "" {
		t.Fatalf("a kind without modes: %q", got)
	}
}

func ptr[T any](v T) *T { return &v }

// A person's diagnosis is refused with the reason when the Alert diagnosis
// job is off, and its words say so.
func TestDiagnoseSaysWhyItIsRefused(t *testing.T) {
	w := setup(t)
	w.s.RegisterBuiltins()
	err := w.s.Diagnose(context.Background(), Event{Kind: EventAlert, Cluster: "local", Key: "anomaly:local/x", Severity: SeverityWarning, Data: Alert{Cluster: "local", Kind: "anomaly"}})
	if !errors.Is(err, ErrOff) || !strings.Contains(DiagnoseRefusal(err), "the Alert diagnosis job is off") {
		t.Fatalf("off: %v, %s", err, DiagnoseRefusal(err))
	}
	if s := DiagnoseRefusal(ErrBudget); !strings.Contains(s, "budget for the day is spent") {
		t.Errorf("the budget's words: %s", s)
	}
}
