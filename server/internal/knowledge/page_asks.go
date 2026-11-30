package knowledge

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/scrub"
)

// A failed page request shows in AIOps › Inbox (owner-38), whoever closed
// the item's drawer before it failed: which item, why, who asked and
// when, with a link to the item, to ask again. It goes away when it is
// dismissed, when its item is asked again, and when a page is written
// from the item, by a request or by a sync.
//
// A request is kept as Mycroft begins, before anything can fail, one an
// item, and deleted when it ends well. So one whose console stopped under
// way, or could not keep how it ended, is still there once its time is
// over, and is failed then.
//
// Why it failed is one of the sentences below, chosen by what failed. An
// error's own text may quote the document, Mycroft's answer or an
// address with a credential in it: it stays in the audit log and the
// item's drawer, as before.

// Why a page request failed.
const (
	whyWiki     = "The wiki could not be read."
	whyGone     = "The wiki no longer holds this item."
	whyExcerpt  = "The wiki keeps no excerpt of this item: read its source first."
	whyModel    = "Mycroft’s model did not answer. Check Mycroft’s provider, its credential and its spending limits in Administration › AI."
	whyTime     = "Mycroft did not finish within 30 minutes."
	whyTooLarge = "Mycroft’s answer was too long, or could not be read."
	whyReview   = "The pages Mycroft wrote could not be kept for review."
	whyManifest = "The wiki could not be written."
	whyPath     = "Mycroft’s answer held no page that the wiki can keep."
	whyStopped  = "The console stopped before Mycroft finished, or could not keep how it ended. Look in the Inbox for its wiki changes before you ask again."
)

// pageAskGrace is how long after a request's time is over it is taken for
// failed: what it keeps at its end takes a moment.
const pageAskGrace = 2 * time.Minute

// ActionPageDismiss is a failed page request dismissed (owner-38).
const ActionPageDismiss = "knowledge.page.dismiss"

// pageAsk is a page request as it is kept.
type pageAsk struct {
	Key          string
	Source, Item string
	Title        string
	By, ByName   string
	At           time.Time
	// Failed is when it failed, Why why; zero while Mycroft writes.
	Failed time.Time
	Why    string
}

// FailedPage is a failed page request, as the Inbox lists it.
type FailedPage struct {
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	SourceName string    `json:"sourceName"`
	Item       string    `json:"item"`
	Title      string    `json:"title"`
	By         string    `json:"by"`
	At         time.Time `json:"at"`
	Failed     time.Time `json:"failed"`
	Why        string    `json:"why"`
	Mine       bool      `json:"mine"`
}

// askBook keeps the page requests: in the database, or in memory without
// one (a test).
type askBook interface {
	// start keeps a request in place of its item's.
	start(ctx context.Context, a pageAsk) error
	fail(ctx context.Context, key, why string, at time.Time) error
	// drop deletes requests, and says how many were there.
	drop(ctx context.Context, keys []string) (int, error)
	// list is every request, the one asked last first.
	list(ctx context.Context) ([]pageAsk, error)
}

// askEnd is how a request ended: failed, or well with no why.
type askEnd struct {
	why string
	at  time.Time
}

// askEnds are the ends not kept yet, by the request's key: they are tried
// again when the failed requests are listed.
type askEnds struct {
	mu sync.Mutex
	by map[string]askEnd
}

func (e *askEnds) put(key string, end askEnd) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.by == nil {
		e.by = map[string]askEnd{}
	}
	e.by[key] = end
}

func (e *askEnds) get(key string) (askEnd, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	end, ok := e.by[key]
	return end, ok
}

func (e *askEnds) done(key string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.by, key)
}

// keepAskEnd keeps how a request ended; one that cannot be kept now is
// kept later.
func (s *Service) keepAskEnd(key string, end askEnd) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if end.why == "" {
		_, err = s.asks.drop(ctx, []string{key})
	} else {
		err = s.asks.fail(ctx, key, end.why, end.at)
	}
	if err != nil {
		s.askEnds.put(key, end)
		s.o.Logger.Warn("how a page request ended could not be kept; it is tried again when the failed requests are listed", "err", err)
		return false
	}
	s.askEnds.done(key)
	return true
}

// FailedPages are the failed page requests, the latest first: an Admin's
// or a SuperAdmin's, who may ask again.
func (s *Service) FailedPages(ctx context.Context, c Caller) ([]FailedPage, error) {
	if !c.MayAdd() {
		return nil, wrapf(ErrDenied, "only an Admin or a SuperAdmin asks Mycroft for a page")
	}
	list, err := s.asks.list(ctx)
	if err != nil {
		return nil, err
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return nil, err
	}
	now := s.o.Now()
	out := []FailedPage{}
	for _, a := range list {
		if end, ok := s.askEnds.get(a.Key); ok {
			s.keepAskEnd(a.Key, end)
			if end.why == "" {
				continue
			}
			a.Failed, a.Why = end.at, end.why
		}
		if a.Failed.IsZero() {
			over := a.At.Add(pageRequestTimeout + pageAskGrace)
			if now.Before(over) {
				continue
			}
			a.Failed, a.Why = over, whyStopped
		}
		name := a.Source
		if x, ok := set.source(a.Source); ok {
			name = x.Name
		}
		out = append(out, FailedPage{ID: a.Key, Source: a.Source, SourceName: name, Item: a.Item, Title: a.Title, By: firstOf(a.ByName, a.By), At: a.At, Failed: a.Failed, Why: a.Why, Mine: a.By == c.ID})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Failed.After(out[j].Failed) })
	return out, nil
}

// DismissFailedPage takes a failed page request off the Inbox, for
// everyone: an Admin's or a SuperAdmin's, audited. One asked again since
// is another request, and is not dismissed.
func (s *Service) DismissFailedPage(ctx context.Context, c Caller, id string) error {
	list, err := s.FailedPages(ctx, c)
	if err != nil {
		return err
	}
	if err := s.leads(); err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(f FailedPage) bool { return f.ID == id })
	if i < 0 {
		return wrapf(ErrNotFound, "no failed page request %q: it was dismissed, or its item was asked again", clip(id, 60))
	}
	n, err := s.asks.drop(ctx, []string{id})
	if err != nil {
		return err
	}
	if n == 0 {
		return wrapf(ErrNotFound, "no failed page request %q: it was dismissed, or its item was asked again", clip(id, 60))
	}
	s.askEnds.done(id)
	f := list[i]
	s.audit(audit.Event{Action: ActionPageDismiss, Who: c.who(), Target: itemKey(f.Source, f.Item), Outcome: audit.OutcomeOK, From: c.From,
		Detail: fmt.Sprintf("the failed request for a page from “%s” of %s, asked by %s, was dismissed: %s", f.Title, f.SourceName, f.By, f.Why)})
	return nil
}

// pagesWritten takes the requests of the items a sync wrote pages from off
// the Inbox: those it gave Mycroft (given) that a page kept for review
// names as its source. A page names its older sources too, which this
// sync may not have read.
func (s *Service) pagesWritten(ctx context.Context, set Settings, m *Manifest, run *Run, given []readItem) {
	list, err := s.asks.list(ctx)
	if err != nil {
		s.o.Logger.Warn("the failed page requests could not be read after a sync; one whose page was written stays until it is dismissed", "err", err)
		return
	}
	if len(list) == 0 {
		return
	}
	from := map[string]bool{}
	for _, ri := range given {
		for _, p := range run.Pages {
			if slices.ContainsFunc(p.Sources, func(r SourceRef) bool { return r.Key == ri.key }) {
				from[ri.key] = true
				// A section's document is the item that was asked.
				if st := m.Items[ri.key]; st != nil && st.Of != "" {
					from[itemKey(st.Source, st.Of)] = true
				}
			}
		}
	}
	var written []string
	for _, a := range list {
		if from[itemKey(heldUnder(set, m, a.Source, a.Item), a.Item)] {
			written = append(written, a.Key)
		}
	}
	if len(written) == 0 {
		return
	}
	if _, err := s.asks.drop(ctx, written); err != nil {
		for _, key := range written {
			s.askEnds.put(key, askEnd{})
		}
		s.o.Logger.Warn("the failed page requests a sync wrote pages for could not be taken off the Inbox; they are when the requests are next listed", "err", err)
	}
}

// whyFailed chooses why a draft failed, by what failed: never from an
// error's text. timedOut says its time was over.
func whyFailed(timedOut, listed bool, draftErr error, res SyncResult, manifest bool) string {
	has := func(outcome string) bool {
		return slices.ContainsFunc(res.Batches, func(b BatchOutcome) bool { return b.Outcome == outcome })
	}
	switch {
	case timedOut:
		return whyTime
	case !listed:
		return whyReview
	case has(BatchFailed):
		return whyModel
	case draftErr != nil:
		return whyReview
	case has(BatchTooLarge):
		return whyTooLarge
	case !manifest:
		return whyManifest
	}
	return whyPath
}

// askTitle is an item's title as a request keeps it, with no credential
// in it.
func (s *Service) askTitle(ctx context.Context, title string) string {
	return clip(kept(scrub.Known(scrub.Text(title), s.secretValues(ctx))), 200)
}

// ---------- in memory ----------

type memoryAsks struct {
	mu sync.Mutex
	by []pageAsk
}

func (m *memoryAsks) start(_ context.Context, a pageAsk) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.by = slices.DeleteFunc(m.by, func(x pageAsk) bool { return x.Source == a.Source && x.Item == a.Item })
	m.by = append([]pageAsk{a}, m.by...)
	return nil
}

func (m *memoryAsks) fail(_ context.Context, key, why string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.by {
		if m.by[i].Key == key {
			m.by[i].Failed, m.by[i].Why = at, why
		}
	}
	return nil
}

func (m *memoryAsks) drop(_ context.Context, keys []string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.by)
	m.by = slices.DeleteFunc(m.by, func(x pageAsk) bool { return slices.Contains(keys, x.Key) })
	return n - len(m.by), nil
}

func (m *memoryAsks) list(context.Context) ([]pageAsk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.by), nil
}

// ---------- in the database ----------

type pgAsks struct{ d *db.DB }

func (p pgAsks) start(ctx context.Context, a pageAsk) error {
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM wiki_page_asks WHERE knowledge_source_id = $1 AND item_id = $2", a.Source, kept(a.Item)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO wiki_page_asks (wiki_page_ask_id, knowledge_source_id, item_id, title, asked_by, asked_by_name, asked_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, a.Key, a.Source, kept(a.Item), a.Title, kept(a.By), kept(a.ByName), pgAt(a.At))
		return err
	})
}

func (p pgAsks) fail(ctx context.Context, key, why string, at time.Time) error {
	return p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, "UPDATE wiki_page_asks SET failed_at = $2, reason = $3 WHERE wiki_page_ask_id::text = $1", key, pgAt(at), why)
		return err
	})
}

func (p pgAsks) drop(ctx context.Context, keys []string) (int, error) {
	n := 0
	err := p.d.Do(ctx, func(q db.Querier) error {
		tag, err := q.Exec(ctx, "DELETE FROM wiki_page_asks WHERE wiki_page_ask_id::text = ANY($1)", keys)
		n = int(tag.RowsAffected())
		return err
	})
	return n, err
}

func (p pgAsks) list(ctx context.Context) ([]pageAsk, error) {
	var out []pageAsk
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT wiki_page_ask_id::text, knowledge_source_id, item_id, title, asked_by, asked_by_name, asked_at, failed_at, reason
			FROM wiki_page_asks ORDER BY asked_at DESC, wiki_page_ask_id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (pageAsk, error) {
			var a pageAsk
			var failed *time.Time
			err := row.Scan(&a.Key, &a.Source, &a.Item, &a.Title, &a.By, &a.ByName, &a.At, &failed, &a.Why)
			a.At, a.Failed = a.At.UTC(), pgTimeOf(failed)
			return a, err
		})
		return err
	})
	return out, err
}
