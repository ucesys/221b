package ai

import (
	"context"
	"fmt"

	"github.com/ucesys/221b/server/internal/scrub"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// Embeddings for the knowledge search (KN-55): its passages and every
// search's query, embedded by a model of an OpenAI-compatible provider of
// Administration › AI. They go to the provider as the agents' text does:
// scrubbed first (cmd-221b#8), so a token a person pastes into Mycroft's
// search never reaches a third-party endpoint.

// Embed embeds texts with a model of the provider id, in order.
func (s *Service) Embed(ctx context.Context, id, model string, texts []string) ([][]float32, error) {
	snap := s.read(ctx)
	if id == "" {
		return nil, fmt.Errorf("no provider is named for the embeddings")
	}
	p, ok := s.provider(snap, id)
	if !ok {
		return nil, fmt.Errorf("there is no provider %q", id)
	}
	if p.Provider.Kind != sherlock.KindOpenAI {
		return nil, fmt.Errorf("%s is not an OpenAI-compatible provider", p.Name)
	}
	secrets := s.allSecrets(snap)
	sent := make([]string, len(texts))
	for i, t := range texts {
		sent[i] = scrub.Known(scrub.Text(t), secrets)
	}
	return s.Client(p.ID).Embed(ctx, model, sent)
}
