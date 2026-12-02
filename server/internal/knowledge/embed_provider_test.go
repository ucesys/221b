package knowledge

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// counted is the fake embedding model on two providers, with how many
// passages each was asked; a query is asked of it too. away are the
// providers that embed no passage.
type counted struct {
	twoProviders
	cmu   sync.Mutex
	asked map[string]int
	away  map[string]bool
}

func (c *counted) Embed(ctx context.Context, provider, model string, texts []string) ([][]float32, error) {
	// A passage has its document's title before it.
	if strings.HasPrefix(texts[0], "Backups\n\n") {
		c.cmu.Lock()
		c.asked[provider] += len(texts)
		away := c.away[provider]
		c.cmu.Unlock()
		if away {
			return nil, errors.New("the endpoint does not answer")
		}
	}
	return c.twoProviders.Embed(ctx, provider, model, texts)
}

func (c *counted) passages(provider string) int {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	return c.asked[provider]
}

func (c *counted) setAway(provider string, away bool) {
	c.cmu.Lock()
	defer c.cmu.Unlock()
	c.away[provider] = away
}

func countedLeader(t *testing.T) (*db.DB, *Service, *counted) {
	t.Helper()
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	emb := &counted{asked: map[string]int{}, away: map[string]bool{}}
	leader.o.Embedder = emb
	if err := store.Write(ctx, []Change{
		excerptFile("documents:backups.md", "Backups", "Copies are kept on the NAS for thirty days."),
		{Path: ManifestPath, Body: newManifest().encode()},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if !leader.pg.features(ctx).vector {
		t.Skip("no pgvector here")
	}
	return d, leader, emb
}

func choose(t *testing.T, s *Service, e EmbeddingSettings) {
	t.Helper()
	if err := s.SetEmbeddings(ctx, admin, e); err != nil {
		t.Fatal(err)
	}
	s.Wait()
}

// check-7: the embeddings of one provider never answer for another's
// model of the same name: not with None chosen in between, not when the
// new provider cannot embed the passages yet, not when they were left
// from a choice before the last, and not when a restored backup changes
// the choice.
func TestAProvidersEmbeddingsNeverAnswerForAnother(t *testing.T) {
	a, b := EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}, EmbeddingSettings{Provider: "cloud", Model: "qwen3-embedding"}
	for _, c := range []struct {
		name   string
		change func(t *testing.T, s *Service)
	}{
		{"none in between", func(t *testing.T, s *Service) {
			choose(t, s, EmbeddingSettings{})
			choose(t, s, b)
		}},
		{"another model in between", func(t *testing.T, s *Service) {
			choose(t, s, EmbeddingSettings{Provider: "cloud", Model: "other"})
			choose(t, s, b)
		}},
		{"a restored backup", func(t *testing.T, s *Service) {
			if _, err := s.editSettings(ctx, func(set *Settings) error { set.Embeddings = b; return nil }); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, leader, emb := countedLeader(t)
			choose(t, leader, a)
			const q = "how do I recover lost data"
			semantic := func() int {
				t.Helper()
				hits, err := leader.searchModes(ctx, q, "", 6, []string{ModeSemantic})
				if err != nil {
					t.Fatal(err)
				}
				return len(hits)
			}
			if semantic() != 1 || emb.passages("a5000") != 1 {
				t.Fatalf("before: %d hits, %d passages asked of a5000", semantic(), emb.passages("a5000"))
			}
			emb.setAway("cloud", true)
			c.change(t, leader)
			if n := semantic(); n != 0 {
				t.Fatalf("%d passages of a5000's embeddings answered for cloud", n)
			}
			if n, _ := leader.pg.embedded(ctx, b); n != 0 {
				t.Fatalf("%d passages count as embedded by cloud", n)
			}
			// Embedded by the new provider once it answers.
			emb.setAway("cloud", false)
			if err := leader.embedAll(ctx); err != nil {
				t.Fatal(err)
			}
			if n, _ := leader.pg.embedded(ctx, b); n != 1 || semantic() != 1 {
				t.Fatalf("%d passages embedded by cloud, %d hits", n, semantic())
			}
		})
	}
}

// check-7: choosing the same provider and model again after None embeds
// nothing again.
func TestTheSameProviderAfterNoneKeepsItsEmbeddings(t *testing.T) {
	_, leader, emb := countedLeader(t)
	a := EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}
	choose(t, leader, a)
	choose(t, leader, EmbeddingSettings{})
	choose(t, leader, a)
	if n := emb.passages("a5000"); n != 1 {
		t.Fatalf("%d passages were asked of the provider, 1 the first time", n)
	}
	if n, _ := leader.pg.embedded(ctx, a); n != 1 {
		t.Fatalf("%d passages embedded", n)
	}
}
