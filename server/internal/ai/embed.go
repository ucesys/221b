package ai

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/ucesys/221b/server/internal/scrub"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// Embeddings for the knowledge search (KN-55): its passages and every
// search's query, embedded by a model of an OpenAI-compatible provider of
// Administration › AI. They go to the provider as the agents' calls do:
// scrubbed first (cmd-221b#8), so a token a person pastes into Mycroft's
// search never reaches a third-party endpoint; refused when the provider
// cannot be used or a limit is reached, and counted in Spend, on the
// provider's share (cmd-221b#9).

// embeddingPrices are the listed embedding models' prices, in US dollars
// per million tokens; dearestEmbedding is the highest, at which a model
// not listed counts on a provider with no prices of its own.
var embeddingPrices = map[string]float64{
	"text-embedding-3-small": 0.02,
	"text-embedding-3-large": 0.13,
	"text-embedding-ada-002": 0.10,
}

const dearestEmbedding = 0.13

// embeddingPrice is what a million tokens of an embedding model cost, as
// the spend counts them: a listed model's price (also when a gateway
// names it "openai/…"); else the provider's input price, when it sets
// one; else the dearest listed embedding model's.
func embeddingPrice(model string, p Provider) float64 {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if v, ok := embeddingPrices[m]; ok {
		return v
	}
	if p.PriceIn > 0 {
		return p.PriceIn
	}
	return dearestEmbedding
}

// Embed embeds texts with a model of the provider id, in order. The
// provider must be OpenAI-compatible and usable, and neither the total
// limits nor its own reached; what the call cost is counted on its share
// of the spend.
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
	if why := s.usable(p); why != "" {
		return nil, errors.New(why)
	}
	if s.engine != nil {
		if err := s.engine.CapsErr(ctx, &sherlock.Agent{Provider: p.ID, ProviderName: p.Name, ProviderCaps: snap.providers.Limits[p.ID]}); err != nil {
			return nil, fmt.Errorf("the embeddings are not asked: %w", err)
		}
	}
	secrets := s.allSecrets(snap)
	sent := make([]string, len(texts))
	for i, t := range texts {
		sent[i] = scrub.Known(scrub.Text(t), secrets)
	}
	vecs, u, err := s.Client(p.ID).EmbedMeasured(ctx, model, sent)
	if s.engine != nil && u.InputTokens > 0 {
		cost := math.Round(float64(u.InputTokens)*embeddingPrice(model, p)) / 1e6
		s.engine.Ledger().AddFor(context.Background(), "", p.ID, cost, false)
		if serr := s.engine.Ledger().Save(context.Background()); serr != nil {
			s.opts.Logger.Warn("saving the spend of the knowledge search's embeddings failed", "err", serr)
		}
	}
	return vecs, err
}

// EmbeddingProviders are the providers an embedding model may be chosen
// on: the OpenAI-compatible ones, the default provider first, each with
// its endpoint as resolved. It reads the providers alone, not the whole
// overview (View): Administration › AI › Knowledge asks for them at every
// reload, every 3 s while a sync runs (cmd-221b#14).
func (s *Service) EmbeddingProviders(ctx context.Context) []Provider {
	snap := s.read(ctx)
	list := snap.providers.List
	if !snap.providers.DefaultRemoved {
		list = append([]Provider{s.defaultProvider(snap)}, list...)
	}
	var out []Provider
	for _, p := range list {
		r := p.Provider.Normalized(s.opts.DefaultURL)
		if r.Kind != sherlock.KindOpenAI {
			continue
		}
		p.Provider = r
		out = append(out, p)
	}
	return out
}
