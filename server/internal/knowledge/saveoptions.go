package knowledge

import (
	"context"

	"github.com/ucesys/221b/server/internal/options"
)

// SaveOptions saves where the wiki is kept, the days before a page is
// stale or the embedding model, as All options and a restore do
// (owner-41): each through its page's save, over what is there.
func (s *Service) SaveOptions(ctx context.Context, by options.Author, e options.Edit) error {
	c := Caller{ID: by.Subject, Email: by.Email, Name: by.Name, SuperAdmin: by.SuperAdmin, From: by.From}
	cur, err := s.rawSettings(ctx)
	if err != nil {
		return err
	}
	// Each set is one page's save whole, made over the versions of all its
	// options, so nothing of it changed since cur was read is lost.
	next, err := options.Patch(OptionGroup, settingsKept{Store: cur.Store, StaleDays: cur.staleDays(), Embeddings: cur.Embeddings}, e)
	if err != nil {
		return err
	}
	switch e.Set {
	case "knowledge.store":
		_, err = s.SaveStore(ctx, c, StoreInput{Store: next.Store})
	case "knowledge.stale_days":
		err = s.SetStaleDays(ctx, c, next.StaleDays)
	case "knowledge.embeddings":
		err = s.SetEmbeddings(ctx, c, next.Embeddings)
	default:
		err = options.ErrNotFound
	}
	return err
}

// EmbeddingProviders are the providers an embedding model may be on; none
// when this console has none to choose.
func (s *Service) EmbeddingProviders(ctx context.Context) []EmbeddingProvider {
	if s.o.Embedder == nil {
		return nil
	}
	return s.o.Embedder.Providers(ctx)
}
