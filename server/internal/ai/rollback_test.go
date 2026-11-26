package ai

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ucesys/221b/server/internal/ai/auto"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// What a console of 0.13.0 does on this release's rows after a rollback
// breaks no agent and loses no choice (db#1, db#4). The statements are
// v0.13.0's (ai/pg_config.go): its upsert of an agent, which knows nothing
// of Auto, and its delete of every provider row it does not keep, which
// takes the row 'default' unless the default provider has a name, a
// window, a test or limits.
func TestARollbackTo0130KeepsTheAISettings(t *testing.T) {
	d := dbtest.Open(t)
	ctx := context.Background()
	agents := NewAgentsPG(d)
	save := func(doc interface {
		LoadKey(context.Context, string) ([]byte, string, error)
		SaveKey(context.Context, string, []byte, string) (string, error)
	}, key string, v any) {
		t.Helper()
		_, version, err := doc.LoadKey(ctx, key)
		if err != nil && !errors.Is(err, kv.ErrNotFound) {
			t.Fatal(err)
		}
		b, _ := json.Marshal(v)
		if _, err := doc.SaveKey(ctx, key, b, version); err != nil {
			t.Fatal(err)
		}
	}
	save(agents, AgentsKey, Agents{Agents: map[string]AgentSettings{"troubleshooter": {Model: auto.Auto, Effort: auto.Auto}}})
	// What 0.13.0 sends the provider is the agent's model column: never
	// the word auto, which the provider answers with a 404.
	var model string
	if err := d.Pool().QueryRow(ctx, "SELECT model FROM agents WHERE agent_id = 'troubleshooter'").Scan(&model); err != nil || model == auto.Auto {
		t.Fatalf("a console of 0.13.0 would ask the provider for model %q: %v", model, err)
	}
	modelOf := func() string {
		t.Helper()
		var a Agents
		if _, err := load(ctx, NewAgentsPG(d), AgentsKey, &a); err != nil {
			t.Fatal(err)
		}
		return a.Agents["troubleshooter"].Model
	}
	if m := modelOf(); m != auto.Auto {
		t.Fatalf("this release reads the agent's model as %q", m)
	}
	// 0.13.0 saves the agent with its model as it read it (empty), a
	// budget changed: still Auto here. Then it sets a model: that model.
	upsert0130 := `INSERT INTO agents (agent_id, is_enabled, ai_provider_id, model, daily_usd, monthly_usd, cluster_ids, tools, context_window, compact_mode, baseline_tested)
		VALUES ($1, NULL, NULL, $2, $3, 0, '{}', '{}', 0, '', '')
		ON CONFLICT (agent_id) DO UPDATE SET is_enabled = excluded.is_enabled, ai_provider_id = excluded.ai_provider_id, model = excluded.model,
			daily_usd = excluded.daily_usd, monthly_usd = excluded.monthly_usd, cluster_ids = excluded.cluster_ids, tools = excluded.tools,
			context_window = excluded.context_window, compact_mode = excluded.compact_mode, baseline_tested = excluded.baseline_tested`
	if _, err := d.Pool().Exec(ctx, upsert0130, "troubleshooter", model, 5); err != nil {
		t.Fatal(err)
	}
	if m := modelOf(); m != auto.Auto {
		t.Fatalf("after 0.13.0 changed only a budget, the model reads %q", m)
	}
	if _, err := d.Pool().Exec(ctx, upsert0130, "troubleshooter", "claude-sonnet-5-5", 5); err != nil {
		t.Fatal(err)
	}
	if m := modelOf(); m != "claude-sonnet-5-5" {
		t.Fatalf("after 0.13.0 set a model, the model reads %q", m)
	}

	// The default provider's models, chosen here, then a save of another
	// provider on 0.13.0, which deletes the row 'default'.
	providers := NewProvidersPG(d)
	ps := Providers{List: []Provider{{ID: "local", Name: "Local", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI, Endpoint: "http://ollama.ai.svc:11434/v1"}, Model: "llama"}},
		DefaultOffered: []auto.Offered{{Model: "claude-sonnet-5-5", Tier: auto.Standard}, {Model: "claude-opus-5-5", Tier: auto.Strong}}, DefaultOfferedChosen: true}
	save(providers, ProvidersKey, ps)
	if _, err := d.Pool().Exec(ctx, "DELETE FROM ai_providers WHERE NOT (ai_provider_id = ANY($1))", []string{"local"}); err != nil {
		t.Fatal(err)
	}
	var back Providers
	if _, err := load(ctx, NewProvidersPG(d), ProvidersKey, &back); err != nil {
		t.Fatal(err)
	}
	if !back.DefaultOfferedChosen || len(back.DefaultOffered) != 2 || back.DefaultOffered[1].Tier != auto.Strong {
		t.Fatalf("after 0.13.0 deleted the row 'default': chosen %v, offered %+v", back.DefaultOfferedChosen, back.DefaultOffered)
	}
	// Choosing none here again leaves no model of it behind.
	back.DefaultOffered, back.DefaultOfferedChosen = nil, false
	save(providers, ProvidersKey, back)
	var n int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM ai_provider_models WHERE ai_provider_id = 'default'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d models of the default provider are left: %v", n, err)
	}
	// A provider removed here takes its models with it.
	save(providers, ProvidersKey, Providers{})
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM ai_provider_models").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d models of removed providers are left: %v", n, err)
	}
}
