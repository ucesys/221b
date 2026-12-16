package ai

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// Wiggins (after M3, the owner, December 16, 2026) is an agent like the
// others, on as built in, with no tools. In a new installation it answers
// on the light tier of its provider where the provider's models have
// tiers, at low effort; once saved, its settings are what was saved, and
// on a provider whose models have no tier it answers on the provider's
// default. No agent hands it work, and it hands none.
func TestWigginsStartsOnTheLightTierAlone(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	q := sherlock.Question{Key: sherlock.Key{Cluster: "local"}}
	info, ok := InfoOf(Wiggins)
	if !ok || !info.On || len(info.Tools) != 0 || info.Name != "Wiggins" {
		t.Fatalf("the catalog's Wiggins: %+v", info)
	}
	a, err := w.ai.Agent(Wiggins, q)
	if err != nil {
		t.Fatal(err)
	}
	if a.Model != auto.Haiku || a.Effort != auto.Low || len(a.Tools) != 0 || len(a.Roster) != 0 {
		t.Fatalf("Wiggins in a new installation: model %s, effort %s, tools %v, roster %v", a.Model, a.Effort, a.Tools, a.Roster)
	}
	if strings.Contains(a.Instructions, "hand_over") && strings.Contains(a.Instructions, "The agents you can hand work to") {
		t.Errorf("Wiggins is told whom to hand work to:\n%s", a.Instructions)
	}
	if st, ok := w.ai.SetupOf(ctx, Wiggins); !ok || st.Model != auto.Haiku || st.DefaultModel || st.Effort != auto.Low {
		t.Errorf("its setup as the jobs show it: %+v", st)
	}
	// Nobody hands it work.
	for _, other := range Catalog {
		if other.ID == Wiggins {
			continue
		}
		b, err := w.ai.Agent(other.ID, q)
		if err != nil {
			continue
		}
		if slices.ContainsFunc(b.Roster, func(r sherlock.RosterEntry) bool { return r.ID == Wiggins }) || strings.Contains(b.Instructions, "(wiggins)") {
			t.Errorf("%s may hand work to Wiggins", other.ID)
		}
	}
	// Saved, its settings are what was saved: here Sonnet, the model's
	// own effort.
	if err := w.ai.SaveAgent(ctx, Wiggins, AgentChange{AgentSettings: AgentSettings{Model: auto.Sonnet}}); err != nil {
		t.Fatal(err)
	}
	if a, err := w.ai.Agent(Wiggins, q); err != nil || a.Model != auto.Sonnet || a.Effort != "" {
		t.Fatalf("saved: %v %s %q", err, a.Model, a.Effort)
	}
}

// On a provider none of whose models has a tier, Wiggins starts on the
// provider's default model, at low effort.
func TestWigginsOnAProviderWithNoTiers(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gw := Provider{ID: "gateway", Name: "Gateway", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI, Endpoint: "https://gateway.example/v1"}, Model: "local-27b"}
	if err := w.ai.SaveProvider(ctx, gw, true); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.MakeDefault(ctx, "gateway"); err != nil {
		t.Fatal(err)
	}
	snap := w.ai.read(ctx)
	if set := w.ai.settingsOf(snap, Wiggins); set.Model != "" || set.Effort != auto.Low {
		t.Fatalf("on a provider with no tiers: %+v", set)
	}
}

// The second opinion of the Anomaly triage job names another provider's
// model for one question: Wiggins with its own instructions on it.
func TestWigginsOnAnotherProvidersModel(t *testing.T) {
	w := setup(t, nil)
	ctx := context.Background()
	gw := Provider{ID: "gateway", Name: "Gateway", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI, Endpoint: "https://gateway.example/v1", Auth: sherlock.AuthNone}, Model: "local-27b"}
	if err := w.ai.SaveProvider(ctx, gw, true); err != nil {
		t.Fatal(err)
	}
	q := sherlock.Question{Key: sherlock.Key{Cluster: "local"}}
	own, err := w.ai.Agent(Wiggins, q)
	if err != nil {
		t.Fatal(err)
	}
	a, err := w.ai.AgentOn(Wiggins, q, "gateway", "local-27b")
	if err != nil {
		t.Fatal(err)
	}
	if a.Provider != "gateway" || a.Model != "local-27b" || a.Instructions != own.Instructions || a.ID != Wiggins {
		t.Fatalf("on the gateway: provider %s model %s, same instructions %v", a.Provider, a.Model, a.Instructions == own.Instructions)
	}
	if _, err := w.ai.AgentOn(Wiggins, q, "gone", "x"); err == nil {
		t.Error("a provider that is gone was taken")
	}
	choices := w.ai.ModelChoices(ctx)
	found := false
	for _, c := range choices {
		if c.Provider == "gateway" && slices.Contains(c.Models, "local-27b") {
			found = true
		}
	}
	if !found {
		t.Errorf("the choices: %+v", choices)
	}
}
