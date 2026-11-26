package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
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

// PageRequestResult is what asking Mycroft to write pages from an item
// did: the run of page changes that waits for review, if any.
type PageRequestResult struct {
	Run   string `json:"run,omitempty"`
	Pages int    `json:"pages"`
	Text  string `json:"text"`
}

// WritePage has Mycroft write or update the wiki's pages from one item of
// a source, from its excerpts (a long document's sections, KN-52),
// whatever its source's trust: an Admin's or a SuperAdmin's. Its page
// changes wait for review in AIOps › Inbox as a run, as a sync's do.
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
	// Mycroft's answers, the run and the manifest outlive the request: a
	// browser closed or a proxy's read timeout would lose the run after
	// its tokens were spent (knowledge#11).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageRequestTimeout)
	defer cancel()
	set, err := s.Settings(ctx)
	if err != nil {
		return PageRequestResult{}, err
	}
	x, ok := set.source(source)
	if !ok {
		return PageRequestResult{}, wrapf(ErrNotFound, "no source %q", source)
	}
	if !s.syncMu.TryLock() {
		return PageRequestResult{}, ErrBusy
	}
	defer s.syncMu.Unlock()
	s.syncing.Store(true)
	defer s.syncing.Store(false)
	store, _, err := s.currentStore(ctx)
	if err != nil {
		return PageRequestResult{}, err
	}
	files, err := store.Pull(ctx)
	if err != nil {
		return PageRequestResult{}, fmt.Errorf("reading the wiki: %w", err)
	}
	s.setFiles(ctx, files, true)
	s.mu.RLock()
	m := s.manifest.clone()
	s.mu.RUnlock()
	// A web page added in Mycroft before 0.12.1 is listed under its web
	// site but kept under Added in Mycroft until the site's first read
	// (KN-46, web-api-out-1).
	held, hx := heldUnder(set, m, source, id), x
	if held != source {
		hx, _ = set.source(held)
	}
	key := itemKey(held, id)
	st := m.Items[key]
	if st == nil || st.Gone || st.Of != "" {
		return PageRequestResult{}, wrapf(ErrNotFound, "no item %q in %s", id, x.Name)
	}
	// The item's excerpts, or its sections'.
	keys := []string{key}
	for _, sec := range sectionsOf(m, held, id) {
		if !sec.Gone {
			keys = append(keys, itemKey(held, sec.ID))
		}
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
		return PageRequestResult{}, invalid("the wiki keeps no excerpt of “%s” to write a page from: read its source first", st.Title)
	}
	now := s.o.Now().UTC()
	req := SyncRequest{Source: source, By: fmt.Sprintf(pageRequestBy+"%s from “%s”", c.label(), clip(st.Title, 120)), Who: c.who()}
	res := SyncResult{Started: now, By: req.By, Source: source, SourceName: x.Name, Read: len(items)}
	before := m.clone()
	run, _, err := s.draft(ctx, store, files, m, items, req, s.secretValues(ctx), &res)
	if err != nil {
		res.Errors = append(res.Errors, err.Error())
	}
	if run != nil {
		res.Run, res.Pages = run.ID, len(run.Pages)
		if err := s.saveRun(ctx, *run); err != nil {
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
	cur.Updated = now
	if err := store.Write(ctx, []Change{{Path: ManifestPath, Body: cur.encode()}}, req.By); err != nil {
		res.Errors = append(res.Errors, "the manifest could not be written: "+err.Error())
	} else if err := s.Refresh(ctx); err != nil {
		s.o.Logger.Warn("reading the wiki after a page request failed", "err", err)
	}
	s.manifestMu.Unlock()
	res.Finished = s.o.Now().UTC()
	res.Text = syncReport(res)
	s.saveStatus(ctx, res, nil)
	outcome := audit.OutcomeOK
	if len(res.Errors) > 0 {
		outcome = audit.OutcomeFailed
	}
	s.audit(audit.Event{Action: ActionPageRequest, Who: c.who(), Target: key, Outcome: outcome, From: c.From,
		Detail: fmt.Sprintf("Mycroft asked to write pages from “%s” of %s: %d page changes for review; %d errors", clip(st.Title, 200), x.Name, res.Pages, len(res.Errors))})
	out := PageRequestResult{Run: res.Run, Pages: res.Pages}
	switch {
	case len(res.Errors) > 0 && res.Pages == 0:
		out.Text = "Mycroft wrote no page: " + strings.Join(res.Errors, "; ")
	case res.Pages == 0:
		out.Text = "Mycroft found nothing to add to the wiki from it."
	default:
		out.Text = fmt.Sprintf("%d page %s wait for review in AIOps › Inbox (run %s).", res.Pages, plural(res.Pages, "change", "changes"), res.Run)
	}
	return out, nil
}
