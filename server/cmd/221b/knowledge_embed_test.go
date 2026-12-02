package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/ai"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/settings"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// embedSettings are the AI settings of embedWorld, in memory.
type embedSettings struct {
	mu sync.Mutex
	sh settings.Sherlock
}

func (f *embedSettings) Current() settings.State {
	f.mu.Lock()
	defer f.mu.Unlock()
	sh := f.sh
	return settings.State{Settings: settings.Settings{Sherlock: &sh}}
}

func (f *embedSettings) EditSherlock(_ context.Context, edit func(*settings.Sherlock) error) (settings.State, error) {
	sh := f.Current().SherlockOrDefault()
	if err := edit(&sh); err != nil {
		return settings.State{}, err
	}
	f.mu.Lock()
	f.sh = sh
	f.mu.Unlock()
	return f.Current(), nil
}

// embedWorld is an AI service with an OpenAI-compatible provider "emb"
// on a fake /embeddings endpoint, which keeps the texts it was sent.
type embedWorld struct {
	ai     *ai.Service
	engine *sherlock.Service
	mu     sync.Mutex
	inputs []string
}

func (w *embedWorld) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.inputs)
}

func (w *embedWorld) sent() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.inputs, "\n")
}

const embedKey = "sk-embed-test-0123456789abcdef"

func newEmbedWorld(t *testing.T) *embedWorld {
	t.Helper()
	w := &embedWorld{}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var in struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.mu.Lock()
		w.inputs = append(w.inputs, in.Input...)
		w.mu.Unlock()
		type datum struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		out := struct {
			Data  []datum        `json:"data"`
			Usage map[string]int `json:"usage"`
		}{Usage: map[string]int{"prompt_tokens": 1000 * len(in.Input), "total_tokens": 1000 * len(in.Input)}}
		for i := range in.Input {
			out.Data = append(out.Data, datum{Index: i, Embedding: []float32{1, 0}})
		}
		_ = json.NewEncoder(rw).Encode(out)
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	set := &embedSettings{sh: settings.Sherlock{Model: "claude-opus-5-5", DailyUSD: 20, MonthlyUSD: 200}}
	w.ai = ai.New(ai.Options{Backend: &kv.Memory{}, Settings: set, Keys: sherlock.NewKeys(nil, "", nil), Logger: logger})
	w.engine = sherlock.New(sherlock.Options{Logger: logger, Settings: func() sherlock.Settings {
		sh := set.Current().SherlockOrDefault()
		return sherlock.Settings{Model: sh.Model, Caps: sherlock.Caps{DailyUSD: sh.DailyUSD, MonthlyUSD: sh.MonthlyUSD}}
	}})
	w.ai.SetEngine(w.engine)
	if err := w.ai.SaveProvider(ctx, ai.Provider{ID: "emb", Name: "Embedder", Provider: sherlock.Provider{Kind: sherlock.KindOpenAI, Endpoint: srv.URL + "/v1"}, Model: "chat-1"}, true); err != nil {
		t.Fatal(err)
	}
	if err := w.ai.SetCredential(ctx, "emb", embedKey, "test"); err != nil {
		t.Fatal(err)
	}
	return w
}

// cmd-221b#8: what Mycroft's search sends the embedding provider is
// scrubbed, as every other text sent to a provider is: a bearer token a
// person pasted into the search, and the provider's own key, never leave.
func TestEmbeddingsAreScrubbed(t *testing.T) {
	w := newEmbedWorld(t)
	e := knowledgeEmbedder{w.ai}
	vecs, err := e.Embed(context.Background(), "emb", "text-embedding-3-small", []string{"curl -H 'Authorization: Bearer ghp_fakefakefakefake0123456789'\nfails with 401", "the key " + embedKey + " was rotated"})
	if err != nil || len(vecs) != 2 {
		t.Fatalf("embeddings: %v %v", vecs, err)
	}
	got := w.sent()
	if strings.Contains(got, "ghp_fakefakefakefake0123456789") || strings.Contains(got, embedKey) {
		t.Fatalf("an unscrubbed text reached the embedding provider:\n%s", got)
	}
	if !strings.Contains(got, "fails with 401") || !strings.Contains(got, "was rotated") {
		t.Fatalf("the texts were not sent:\n%s", got)
	}
}

// cmd-221b#9: embeddings are counted in Spend, on their provider's
// share, and stopped by its limits and by the total ones, as the agents'
// calls are; a provider that cannot be used is not called.
func TestEmbeddingsAreCountedAndKeepToTheLimits(t *testing.T) {
	w := newEmbedWorld(t)
	ctx := context.Background()
	e := knowledgeEmbedder{w.ai}
	// Two texts of 1,000 tokens each at text-embedding-3-small's $0.02
	// a million.
	if _, err := e.Embed(ctx, "emb", "text-embedding-3-small", []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	sp := w.engine.Ledger().Now(ctx)
	if got := sp.Providers["emb"].DayUSD; got < 0.0000399 || got > 0.0000401 || sp.DayUSD != got {
		t.Fatalf("the embeddings' spend: %+v", sp)
	}
	// The provider's daily limit reached: no request, and why.
	if err := w.ai.SetLimits(ctx, ai.Limits{DailyUSD: 20, MonthlyUSD: 200, Providers: map[string]sherlock.Caps{"emb": {DailyUSD: 1}}}); err != nil {
		t.Fatal(err)
	}
	w.engine.Ledger().AddFor(ctx, "", "emb", 1.5, false)
	before := w.count()
	if _, err := e.Embed(ctx, "emb", "text-embedding-3-small", []string{"c"}); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("past the provider's limit: %v", err)
	}
	if w.count() != before {
		t.Fatal("the provider was asked past its limit")
	}
	// A provider without its credential is not called.
	p, _ := w.ai.ProviderOf(ctx, "emb")
	p.ID, p.Name = "nokey", "No key"
	if err := w.ai.SaveProvider(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Embed(ctx, "nokey", "text-embedding-3-small", []string{"d"}); err == nil || !strings.Contains(err.Error(), "credential") {
		t.Fatalf("a provider without its credential: %v", err)
	}
	if w.count() != before {
		t.Fatal("a provider without its credential was asked")
	}
}

// countingKV counts its reads.
type countingKV struct {
	kv.Memory
	mu    sync.Mutex
	loads int
}

func (c *countingKV) LoadKey(ctx context.Context, key string) ([]byte, string, error) {
	c.mu.Lock()
	c.loads++
	c.mu.Unlock()
	return c.Memory.LoadKey(ctx, key)
}

func (c *countingKV) reads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loads
}

// cmd-221b#14: listing the providers an embedding model may be chosen on
// (every GET /api/v1/knowledge, every 3 s while a sync runs) reads the
// providers alone: not the whole AI overview, whose agents' resolutions,
// footprints and spend it threw away. Each listed provider is
// OpenAI-compatible, with its endpoint as resolved.
func TestTheEmbeddingProvidersAreListedFromTheProvidersAlone(t *testing.T) {
	w := newEmbedWorld(t)
	ctx := context.Background()
	spend := &countingKV{}
	engine := sherlock.New(sherlock.Options{Ledger: sherlock.NewLedger(spend, nil, nil)})
	w.ai.SetEngine(engine)
	engine.Ledger().Reload()
	got := knowledgeEmbedder{w.ai}.Providers(ctx)
	if n := spend.reads(); n != 0 {
		t.Fatalf("listing the embedding providers read the spend %d times", n)
	}
	if len(got) != 1 || got[0].ID != "emb" || got[0].Name != "Embedder" || !strings.HasSuffix(got[0].Endpoint, "/v1") {
		t.Fatalf("the embedding providers: %+v", got)
	}
}
