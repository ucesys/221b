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
	"github.com/ucesys/221b/server/internal/sherlock"
)

// embedWorld is an AI service with an OpenAI-compatible provider "emb"
// on a fake /embeddings endpoint, which keeps the texts it was sent.
type embedWorld struct {
	ai     *ai.Service
	mu     sync.Mutex
	inputs []string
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
	w.ai = ai.New(ai.Options{Backend: &kv.Memory{}, Keys: sherlock.NewKeys(nil, "", nil), Logger: logger})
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
