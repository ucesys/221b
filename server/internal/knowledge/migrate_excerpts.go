package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Long documents read before 0.14.0 (knowledge#13). Up to 0.13 an
// excerpt kept the first 24 chunks of its item (about 29 KB); since,
// every chunk, and a long document is read by its sections (KN-52, KN-53).
// An item read before is skipped while it is unchanged, so the rest of
// such a document would never be searched. Once, on the leader, after the
// wiki's first read, every item whose excerpt holds exactly 24 chunks is
// marked to be read again (Rechunk, its version let go): its next read
// excerpts and indexes it whole, by section, without giving it to Mycroft
// again when its text is what it was. An uploaded document cannot be read
// again, its text let go: the log names those to upload again.
// Settings.Migrated records it.

// migrationFullExcerpts is the migration's name in Settings.Migrated.
const migrationFullExcerpts = "full-excerpts"

// oldExcerptChunks is how many chunks an excerpt kept up to 0.13.
const oldExcerptChunks = 24

// MigrateCutExcerpts marks the items whose excerpts 0.13 cut to be read
// again, once, and says how many, and the uploaded documents that must be
// uploaded again. It waits (errNotReadYet) for the wiki's first read, and
// for a sync under way (ErrBusy).
func (s *Service) MigrateCutExcerpts(ctx context.Context) (int, []string, error) {
	if err := s.leads(); err != nil {
		return 0, nil, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return 0, nil, err
	}
	if slices.Contains(set.Migrated, migrationFullExcerpts) {
		return 0, nil, nil
	}
	store, _, storeErr := s.currentStore(ctx)
	if storeErr != nil && !errors.Is(storeErr, ErrNoStore) {
		return 0, nil, storeErr
	}
	s.mu.RLock()
	read := s.fromStore
	s.mu.RUnlock()
	if !read && storeErr == nil {
		return 0, nil, errNotReadYet
	}
	n := 0
	var uploads []string
	if storeErr == nil {
		// A sync writes the manifest it read at its start: none may run.
		if !s.syncMu.TryLock() {
			return 0, nil, ErrBusy
		}
		defer s.syncMu.Unlock()
		s.manifestMu.Lock()
		defer s.manifestMu.Unlock()
		s.mu.RLock()
		m, files := s.manifest.clone(), s.files
		s.mu.RUnlock()
		for p, f := range files {
			if !strings.HasPrefix(p, ExcerptsDir) {
				continue
			}
			var e Excerpt
			if json.Unmarshal(f.Body, &e) != nil || len(e.Chunks) != oldExcerptChunks {
				continue
			}
			st := m.Items[e.Key]
			if st == nil || st.Gone || st.Of != "" || st.Sections > 0 {
				continue
			}
			if x, ok := set.source(st.Source); ok && x.Kind == SourceUpload {
				uploads = append(uploads, x.Name+" › "+st.Title)
				continue
			}
			st.Version, st.Rechunk = "", true
			n++
		}
		if n > 0 {
			if err := store.Write(ctx, []Change{{Path: ManifestPath, Body: m.encode()}}, fmt.Sprintf("Mycroft reads again %d items an earlier release cut at 24 chunks", n)); err != nil {
				return 0, nil, err
			}
			if err := s.Refresh(ctx); err != nil {
				s.o.Logger.Warn("reading the wiki after marking the cut excerpts failed", "err", err)
			}
		}
	}
	if _, err := s.editSettings(ctx, func(set *Settings) error {
		if !slices.Contains(set.Migrated, migrationFullExcerpts) {
			set.Migrated = append(set.Migrated, migrationFullExcerpts)
		}
		return nil
	}); err != nil {
		return 0, nil, err
	}
	slices.Sort(uploads)
	return n, uploads, nil
}

// migrateCutExcerpts runs the migration until it is done, as SetJobs's
// loop calls it.
func (s *Service) migrateCutExcerpts(ctx context.Context) {
	if s.excerptsMigrated.Load() || !s.o.Leads() {
		return
	}
	n, uploads, err := s.MigrateCutExcerpts(ctx)
	switch {
	case errors.Is(err, errNotReadYet), errors.Is(err, ErrBusy):
		return
	case err != nil:
		s.o.Logger.Warn("the items an earlier release cut at 24 chunks could not be marked to be read again yet; trying again", "err", err)
		return
	}
	if n > 0 {
		s.o.Logger.Info("the items an earlier release cut at 24 chunks are read again in whole at their source's next read (knowledge#13)", "items", n)
	}
	if len(uploads) > 0 {
		s.o.Logger.Warn("uploaded documents an earlier release kept only the first 24 chunks of: upload them again to have all of them searched", "documents", len(uploads), "names", clip(strings.Join(uploads, "; "), 2000))
	}
	s.excerptsMigrated.Store(true)
}
