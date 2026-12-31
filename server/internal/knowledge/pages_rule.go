package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
)

// Mycroft writes pages for what matters (phase-13.1-ai, part B, KN-59):
// not for every item read, so that its cost and the Inbox's approvals do
// not grow with a large source. Every item read is excerpted and indexed
// for the search; Mycroft is given, to write or update pages from, an
// item of a source of high trust (by default the organisation's own:
// Confluence spaces, git repositories of runbooks, uploaded documents and
// notes, the console's records, the fixes; web sites and buckets are
// normal; a SuperAdmin raises or lowers any source, KN-57), a
// correction (KN-23), and, on request, any item whose excerpts the wiki
// holds (WritePage). Vendor documentation and other bulk sources stay
// excerpts, which ask_knowledge gives marked unreviewed.

// writesPages says whether Mycroft is given an item read to write pages
// from; doc is its document's manifest entry, whose own trust an uploaded
// document's is (KN-61), and st its own. An item pages draw on already
// is given whatever its trust, so those pages follow it (knowledge#8):
// web sites and buckets are of normal trust since 0.14.0, and pages 0.13
// wrote from them would otherwise keep their old text, never marked
// stale, ranked above the item's fresh excerpt.
func writesPages(ri readItem, doc, st *ItemState) bool {
	if ri.source.levelOf(doc) == TrustHigh || ri.item.Corrects != "" {
		return true
	}
	return st != nil && len(st.Pages) > 0 || doc != nil && len(doc.Pages) > 0
}

// drafted applies to a manifest (cur) what a draft changed in its copy
// (m, before is the copy before it): the pages it added to an item, and
// the hosts and groups of hosts it learned of one, to the items cur still
// holds.
func drafted(before, m, cur *Manifest) {
	for key, st := range m.Items {
		c := cur.Items[key]
		if c == nil {
			continue
		}
		was := before.Items[key]
		if was == nil {
			was = &ItemState{}
		}
		for _, p := range st.Pages {
			if !slices.Contains(was.Pages, p) && !slices.Contains(c.Pages, p) {
				c.Pages = append(c.Pages, p)
			}
		}
		if !reflect.DeepEqual(st.Hosts, was.Hosts) || !reflect.DeepEqual(st.Fleets, was.Fleets) {
			c.Hosts, c.Fleets = st.Hosts, st.Fleets
		}
	}
}

// pageRequestBy starts what a page request's result says it is by: a
// page asked of Mycroft reads no source, and is no source's last sync
// (knowledge-cut-8). The syncs kept say it in their started_by.
const pageRequestBy = "a page asked by "

// pageRequestTimeout bounds a page request, which goes on when the
// request that asked for it ends.
const pageRequestTimeout = 30 * time.Minute

// ActionPageRequest is a person's request that Mycroft write pages from
// an item (KN-59).
const ActionPageRequest = "knowledge.page.request"

// The states of a page request (web-api-out-3).
const (
	PageWriting = "writing"
	PageDone    = "done"
	PageFailed  = "failed"
)

// PageRequestResult is a page asked of Mycroft from an item: writing
// while Mycroft drafts, then done, with the run of page changes that
// waits for review if any, or failed, saying why (web-api-out-3).
type PageRequestResult struct {
	Source   string    `json:"source"`
	ID       string    `json:"id"`
	Title    string    `json:"title,omitempty"`
	State    string    `json:"state"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`
	Run      string    `json:"run,omitempty"`
	Pages    int       `json:"pages"`
	Text     string    `json:"text"`
}

// maxPageRequests bounds the page requests the leader remembers.
const maxPageRequests = 100

// pageRequests are the page requests asked since the console started,
// by the item asked (its source as listed, and its id): the one Mycroft
// is writing, and how each other one ended.
type pageRequests struct {
	mu  sync.Mutex
	by  map[string]*PageRequestResult
	now string
}

// of is the item's page request, if any.
func (p *pageRequests) of(source, id string) (PageRequestResult, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r, ok := p.by[itemKey(source, id)]
	if !ok {
		return PageRequestResult{}, false
	}
	return *r, true
}

// keep records r, letting the oldest finished request go past the
// bound.
func (p *pageRequests) keep(r PageRequestResult) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.by == nil {
		p.by = map[string]*PageRequestResult{}
	}
	key := itemKey(r.Source, r.ID)
	if _, ok := p.by[key]; !ok && len(p.by) >= maxPageRequests {
		oldest := ""
		for k, x := range p.by {
			if x.State != PageWriting && (oldest == "" || x.Finished.Before(p.by[oldest].Finished)) {
				oldest = k
			}
		}
		delete(p.by, oldest)
	}
	p.by[key] = &r
	if r.State == PageWriting {
		p.now = key
	} else if p.now == key {
		p.now = ""
	}
}

// WritePage has Mycroft write or update the wiki's pages from one item of
// a source, from its excerpts (a long document's sections, KN-52),
// whatever its source's trust: an Admin's or a SuperAdmin's. Its page
// changes wait for review in AIOps › Inbox as a run, as a sync's do.
// Mycroft drafts in the background, on a context of its own bounded by
// pageRequestTimeout, so no proxy's timeout ends it (web-api-out-3):
// WritePage answers at once, writing, and PageRequest says how it ends.
// Asked again while it writes, it answers the request under way.
func (s *Service) WritePage(ctx context.Context, c Caller, source, id string) (PageRequestResult, error) {
	if !c.MayAdd() {
		return PageRequestResult{}, wrapf(ErrDenied, "only an Admin or a SuperAdmin asks Mycroft for a page")
	}
	if err := s.leads(); err != nil {
		return PageRequestResult{}, err
	}
	if s.o.Model == nil {
		return PageRequestResult{}, invalid("Mycroft has no model here: no page is written")
	}
	set, err := s.Settings(ctx)
	if err != nil {
		return PageRequestResult{}, err
	}
	x, ok := set.source(source)
	if !ok {
		return PageRequestResult{}, wrapf(ErrNotFound, "no source %q", source)
	}
	// The item as the wiki's copy holds it; Mycroft's draft reads the
	// store again.
	s.mu.RLock()
	st, _, keys := pageItem(set, s.manifest, source, id)
	excerpts := slices.ContainsFunc(keys, func(k string) bool { _, ok := s.files[excerptPath(k)]; return ok })
	s.mu.RUnlock()
	if st == nil {
		return PageRequestResult{}, wrapf(ErrNotFound, "no item %q in %s", id, x.Name)
	}
	if !excerpts {
		return PageRequestResult{}, invalid("the wiki keeps no excerpt of “%s” to write a page from: read its source first", st.Title)
	}
	s.pages.mu.Lock()
	if r, ok := s.pages.by[itemKey(source, id)]; ok && r.State == PageWriting {
		// A second press: no second draft.
		s.pages.mu.Unlock()
		return *r, nil
	}
	busy := ""
	if r, ok := s.pages.by[s.pages.now]; ok && r.State == PageWriting {
		busy = r.Title
	}
	s.pages.mu.Unlock()
	if !s.syncMu.TryLock() {
		if busy != "" {
			return PageRequestResult{}, wrapf(ErrBusy, "Mycroft is writing a page from “%s”: ask again when it is done", busy)
		}
		return PageRequestResult{}, ErrBusy
	}
	// Kept before anything can fail, so that a failure shows in the Inbox
	// (owner-38).
	ask := pageAsk{Key: db.NewID(), Source: source, Item: id, Title: s.askTitle(ctx, st.Title), By: c.ID, ByName: c.label(), At: s.o.Now().UTC()}
	if err := s.asks.start(ctx, ask); err != nil {
		s.syncMu.Unlock()
		return PageRequestResult{}, fmt.Errorf("the request could not be kept: %w", err)
	}
	s.syncing.Store(true)
	r := PageRequestResult{Source: source, ID: id, Title: clip(st.Title, 200), State: PageWriting, Started: ask.At,
		Text: "Mycroft is writing pages from it. They will wait for review in AIOps › Inbox, as wiki changes; this says when they do."}
	s.pages.keep(r)
	// Mycroft's answers, the run and the manifest outlive the request: a
	// browser closed or a proxy's read timeout would lose the run after
	// its tokens were spent (knowledge#11).
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageRequestTimeout)
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		defer cancel()
		out, why := s.writePage(bctx, c, set, x, r)
		s.keepAskEnd(ask.Key, askEnd{why: why, at: out.Finished})
		s.pages.keep(out)
		s.syncing.Store(false)
		s.syncMu.Unlock()
	}()
	return r, nil
}

// PageRequest is how the page asked of Mycroft from an item goes: an
// Admin's or a SuperAdmin's (web-api-out-3). The leader remembers the
// requests asked since it started.
func (s *Service) PageRequest(c Caller, source, id string) (PageRequestResult, error) {
	if !c.MayAdd() {
		return PageRequestResult{}, wrapf(ErrDenied, "only an Admin or a SuperAdmin asks Mycroft for a page")
	}
	if err := s.leads(); err != nil {
		return PageRequestResult{}, err
	}
	r, ok := s.pages.of(source, id)
	if !ok {
		return PageRequestResult{}, wrapf(ErrNotFound, "no page was asked of Mycroft from it since the console started")
	}
	return r, nil
}

// pageItem is an item listed under source, as the manifest m holds it,
// with the source that holds it and the keys of its excerpts (its own,
// or its sections' too); nil when m holds none. A web page added in Mycroft before 0.12.1 is
// listed under its web site but kept under Added in Mycroft until the
// site's first read (KN-46, web-api-out-1).
func pageItem(set Settings, m *Manifest, source, id string) (st *ItemState, held string, keys []string) {
	held = heldUnder(set, m, source, id)
	key := itemKey(held, id)
	st = m.Items[key]
	if st == nil || st.Gone || st.Of != "" {
		return nil, held, nil
	}
	keys = []string{key}
	for _, sec := range sectionsOf(m, held, id) {
		if !sec.Gone {
			keys = append(keys, itemKey(held, sec.ID))
		}
	}
	return st, held, keys
}

// writePage is a page request's draft, with the sync's turn held: it
// says how it ended and, when it failed, why as the Inbox says it
// (owner-38); "" when it did not.
func (s *Service) writePage(ctx context.Context, c Caller, set Settings, x Source, r PageRequestResult) (PageRequestResult, string) {
	failed := func(inbox, why string) (PageRequestResult, string) {
		r.State, r.Finished, r.Text = PageFailed, s.o.Now().UTC(), "Mycroft wrote no page: "+why
		s.audit(audit.Event{Action: ActionPageRequest, Who: c.who(), Target: itemKey(r.Source, r.ID), Outcome: audit.OutcomeFailed, From: c.From,
			Detail: fmt.Sprintf("Mycroft asked to write pages from “%s” of %s: %s", clip(r.Title, 200), x.Name, why)})
		if ctx.Err() != nil {
			inbox = whyTime
		}
		return r, inbox
	}
	store, _, err := s.currentStore(ctx)
	if err != nil {
		return failed(whyWiki, err.Error())
	}
	files, err := store.Pull(ctx)
	if err != nil {
		return failed(whyWiki, "reading the wiki: "+err.Error())
	}
	s.setFiles(ctx, files, true)
	s.mu.RLock()
	m := s.manifest.clone()
	s.mu.RUnlock()
	st, held, keys := pageItem(set, m, r.Source, r.ID)
	if st == nil {
		return failed(whyGone, fmt.Sprintf("the wiki no longer holds “%s” of %s", r.Title, x.Name))
	}
	// The source that holds it (web-api-out-1).
	hx := x
	if held != x.ID {
		hx, _ = set.source(held)
	}
	var items []readItem
	for _, k := range keys {
		f, ok := files[excerptPath(k)]
		if !ok {
			continue
		}
		var e Excerpt
		if json.Unmarshal(f.Body, &e) != nil || len(e.Chunks) == 0 {
			continue
		}
		is := m.Items[k]
		// A correction's, or its document's, page goes with it
		// (knowledge-cut-6).
		corrects := is.Corrects
		if corrects == "" {
			corrects = st.Corrects
		}
		items = append(items, readItem{source: hx, item: Item{ID: is.ID, Title: is.Title, Version: is.Version, Modified: is.Modified, URL: is.URL, By: is.By, Type: is.Type, Corrects: corrects}, key: k, text: strings.Join(e.Chunks, "\n\n")})
	}
	if len(items) == 0 {
		return failed(whyExcerpt, fmt.Sprintf("the wiki keeps no excerpt of “%s” to write a page from: read its source first", st.Title))
	}
	key := keys[0]
	now := s.o.Now().UTC()
	req := SyncRequest{Source: r.Source, By: fmt.Sprintf(pageRequestBy+"%s from “%s”", c.label(), clip(st.Title, 120)), Who: c.who()}
	res := SyncResult{Started: now, By: req.By, Source: r.Source, SourceName: x.Name, Read: len(items)}
	before := m.clone()
	run, _, err := s.draft(ctx, store, files, m, items, req, s.secretValues(ctx), &res)
	if err != nil {
		res.Errors = append(res.Errors, err.Error())
	}
	draftErr, timedOut := err, ctx.Err() != nil
	listed, manifest := true, true
	if run != nil {
		res.Run, res.Pages = run.ID, len(run.Pages)
		if err := s.saveRun(ctx, *run); err != nil {
			listed = false
			res.Errors = append(res.Errors, "the drafts could not be listed for review: "+err.Error())
		}
	}
	// The manifest learns the pages the item drew on and the hosts its
	// excerpts list, and nothing else: it is the manifest as it is now,
	// with what a SuperAdmin removed, excluded or set the trust of while
	// Mycroft drafted (knowledge#1), and the retirements (KN-24).
	s.manifestMu.Lock()
	s.mu.RLock()
	cur := s.manifest.clone()
	s.mu.RUnlock()
	drafted(before, m, cur)
	gone := map[string]bool{}
	for _, ri := range items {
		if st := cur.Items[ri.key]; st == nil || st.Gone {
			gone[ri.key] = true
		}
	}
	cur.Updated = now
	if err := store.Write(ctx, []Change{{Path: ManifestPath, Body: cur.encode()}}, req.By); err != nil {
		manifest = false
		res.Errors = append(res.Errors, "the manifest could not be written: "+err.Error())
	} else if err := s.Refresh(ctx); err != nil {
		s.o.Logger.Warn("reading the wiki after a page request failed", "err", err)
	}
	s.manifestMu.Unlock()
	s.holdDrafts(ctx, run, gone, &res)
	res.Finished = s.o.Now().UTC()
	res.Text = syncReport(res)
	s.saveStatus(ctx, res, nil)
	outcome := audit.OutcomeOK
	if len(res.Errors) > 0 {
		outcome = audit.OutcomeFailed
	}
	s.audit(audit.Event{Action: ActionPageRequest, Who: c.who(), Target: key, Outcome: outcome, From: c.From,
		Detail: fmt.Sprintf("Mycroft asked to write pages from “%s” of %s: %d page changes for review; %d errors", clip(st.Title, 200), x.Name, res.Pages, len(res.Errors))})
	r.Run, r.Pages, r.Finished, r.State = res.Run, res.Pages, res.Finished, PageDone
	switch {
	case !listed:
		r.State, r.Text = PageFailed, "The page changes Mycroft wrote could not be kept for review: "+strings.Join(res.Errors, "; ")
	case len(res.Errors) > 0 && res.Pages == 0:
		r.State, r.Text = PageFailed, "Mycroft wrote no page: "+strings.Join(res.Errors, "; ")
	case res.Pages == 0 && res.held > 0:
		r.Text = "It was excluded or removed while Mycroft wrote, so what was written from it is held and not for review."
	case res.Pages == 0:
		r.Text = "Mycroft found nothing to add to the wiki from it."
	default:
		r.Text = fmt.Sprintf("%d page %s wait for review in AIOps › Inbox (run %s).", res.Pages, plural(res.Pages, "change", "changes"), res.Run)
		if len(res.Errors) > 0 {
			r.Text += " Also: " + strings.Join(res.Errors, "; ")
		}
	}
	if r.State == PageFailed {
		return r, whyFailed(timedOut, listed, draftErr, res, manifest)
	}
	return r, ""
}
