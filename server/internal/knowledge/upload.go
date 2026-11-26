package knowledge

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/scrub"
)

// Uploaded documents are read when uploaded or replaced (by their file
// hash): their text is held in memory until Mycroft has read it, and
// only the excerpts, the manifest and the pages it writes are kept.

var docName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._()-]{0,159}$`)

// Upload reads a document into a source of uploaded documents and starts
// a sync of that source, in the background.
func (s *Service) Upload(ctx context.Context, c Caller, source, name string, body []byte) (string, error) {
	return s.UploadWith(ctx, c, source, name, body, nil)
}

// UploadWith is Upload with the document's trust level (KN-61): nil
// chooses none (a new document's is its source's, one uploaded again
// keeps its own), "" its source's, or high, normal or low.
func (s *Service) UploadWith(ctx context.Context, c Caller, source, name string, body []byte, trust *string) (string, error) {
	if !c.SuperAdmin {
		return "", wrapf(ErrDenied, "only a SuperAdmin uploads Mycroft's documents")
	}
	if err := s.leads(); err != nil {
		return "", err
	}
	level, setTrust, err := chosenTrust(c, trust)
	if err != nil {
		return "", err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return "", err
	}
	if x, ok := set.source(source); !ok || x.Kind != SourceUpload {
		return "", wrapf(ErrNotFound, "no source of uploaded documents %q", source)
	}
	name = path.Base(strings.TrimSpace(name))
	if !docName.MatchString(name) {
		return "", invalid("a document's name is letters, digits, spaces, dots, dashes and brackets, up to 160")
	}
	if _, _, err := s.currentStore(ctx); err != nil {
		return "", err
	}
	text, err := Extract(name, body)
	if err != nil {
		return "", err
	}
	text = scrub.Known(scrub.Text(text), s.secretValues(ctx))
	h := hashOf(body)
	s.audit(audit.Event{Action: ActionSource, Who: c.who(), Target: source, Outcome: audit.OutcomeOK, Detail: fmt.Sprintf("document %s uploaded to %s (%d bytes)%s", name, source, len(body), trustWords(level, setTrust)), From: c.From})
	// One document of a name (MY-12): one of the other source of uploaded
	// documents is replaced by this one.
	for _, o := range set.Sources {
		if o.Kind == SourceUpload && o.ID != source && s.holds(o.ID, name) {
			level, setTrust = s.keptTrust(o.ID, name, level, setTrust)
			if err := s.removeDocument(ctx, c, o.ID, name); err != nil {
				s.o.Logger.Warn("a document replaced by one of the same name stays in its source", "source", o.ID, "err", err)
			}
		}
	}
	s.readSoon(ctx, c, []pendingDoc{{source: source, name: name, text: text, hash: h, at: s.o.Now().UTC(), by: c.label(), kind: AddDocument, trust: level, setTrust: setTrust}}, "upload of "+name)
	return h[:16], nil
}

// readSoon holds documents read but not yet given to Mycroft, and starts
// a run of their source's Wiki sync job (KN-28), or without the jobs a
// sync of the source in the background, after any sync running; the text
// is let go once a sync has given it to Mycroft (SyncWith). A paused job
// reads them at its next run.
func (s *Service) readSoon(ctx context.Context, c Caller, docs []pendingDoc, what string) {
	if len(docs) == 0 {
		return
	}
	source := docs[0].source
	s.pendingMu.Lock()
	for _, d := range docs {
		// Uploaded again without a trust chosen, it keeps the one chosen
		// before it was read (KN-61).
		if was, ok := s.pending[d.source+"/"+d.name]; ok && !d.setTrust && was.setTrust {
			d.trust, d.setTrust = was.trust, true
		}
		s.pending[d.source+"/"+d.name] = d
	}
	s.pendingMu.Unlock()
	label := strings.ToUpper(what[:1]) + what[1:] + " by " + c.label()
	if s.jobs.Load() != nil {
		if !s.changedNow(source, label, &c) {
			s.o.Logger.Info("the source's Wiki sync job is paused or does not start on a change; it reads what was added at its next run", "source", source)
		}
		return
	}
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		ctx := context.WithoutCancel(ctx)
		for {
			_, err := s.SyncWith(ctx, SyncRequest{Source: source, By: what + " by " + c.label(), Who: c.who()})
			if err != ErrBusy {
				break
			}
			// Another sync runs: this one follows it.
			s.syncMu.Lock()
			s.syncMu.Unlock()
		}
	}()
}

// Documents lists a source's uploaded documents, as the manifest holds
// them, and those waiting to be read.
func (s *Service) Documents(source string) []ItemState {
	s.mu.RLock()
	m := s.manifest
	s.mu.RUnlock()
	var out []ItemState
	seen := map[string]bool{}
	for _, st := range m.documents(source) {
		if !st.Gone && !st.record() {
			out = append(out, *st)
			seen[st.ID] = true
		}
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for _, p := range s.pending {
		if p.source == source && !seen[p.name] {
			out = append(out, ItemState{Source: source, ID: p.name, Title: p.label(), URL: p.url, Version: p.hash[:16], Modified: p.at, Corrects: p.corrects, By: p.by, Type: p.kind})
		}
	}
	return out
}

// RemoveDocument forgets an uploaded document: it leaves the manifest and
// the index; the pages that drew on it stay, and grow stale.
func (s *Service) RemoveDocument(ctx context.Context, c Caller, source, name string) error {
	if !c.SuperAdmin {
		return wrapf(ErrDenied, "only a SuperAdmin removes Mycroft's documents")
	}
	return s.removeDocument(ctx, c, source, name)
}

func (s *Service) removeDocument(ctx context.Context, c Caller, source, name string) error {
	if err := s.leads(); err != nil {
		return err
	}
	// One still waiting to be read is let go first.
	s.pendingMu.Lock()
	_, waiting := s.pending[source+"/"+name]
	delete(s.pending, source+"/"+name)
	s.pendingMu.Unlock()
	store, _, err := s.currentStore(ctx)
	if err != nil {
		return err
	}
	s.manifestMu.Lock()
	defer s.manifestMu.Unlock()
	s.mu.RLock()
	m := s.manifest.clone()
	s.mu.RUnlock()
	key := itemKey(source, name)
	st := m.Items[key]
	if st == nil && waiting {
		s.audit(audit.Event{Action: ActionSource, Who: c.who(), Target: source, Outcome: audit.OutcomeOK, Detail: "document " + name + " removed from " + source + " before it was read", From: c.From})
		return nil
	}
	if st == nil {
		return wrapf(ErrNotFound, "no document %q", name)
	}
	// Uploaded again, it is read again in whole: its excerpt is emptied
	// now.
	// Its own trust goes with it (KN-61): uploaded again, it takes the
	// one chosen then.
	st.Gone, st.Hash, st.Version, st.Trust = true, "", "", ""
	empty := []byte(`{"key":"` + key + `","chunks":[]}`)
	writes := []Change{{Path: excerptPath(key), Body: empty}}
	// And its sections, a long document's (KN-52).
	for _, sec := range sectionsOf(m, source, name) {
		if !sec.Gone {
			sec.Gone, sec.Hash, sec.Version = true, "", ""
			k := itemKey(source, sec.ID)
			writes = append(writes, Change{Path: excerptPath(k), Body: []byte(`{"key":"` + k + `","chunks":[]}`)})
		}
	}
	// And those of its sections kept at a path not their key's
	// (knowledge#5).
	s.mu.RLock()
	strays := strayExcerpts(s.files, source, name)
	s.mu.RUnlock()
	for _, p := range strays {
		writes = append(writes, Change{Path: p, Body: emptyExcerpt("")})
	}
	writes = append(writes, Change{Path: ManifestPath, Body: m.encode()})
	if err := store.Write(ctx, writes, "Mycroft forgets the document "+name); err != nil {
		return err
	}
	s.audit(audit.Event{Action: ActionSource, Who: c.who(), Target: source, Outcome: audit.OutcomeOK, Detail: "document " + name + " removed from " + source, From: c.From})
	return s.Refresh(ctx)
}

// holds says a source of uploaded documents holds a document by name,
// read or waiting.
func (s *Service) holds(source, name string) bool {
	s.pendingMu.Lock()
	_, waiting := s.pending[source+"/"+name]
	s.pendingMu.Unlock()
	if waiting {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.manifest.Items[itemKey(source, name)]
	return st != nil && !st.Gone
}
