package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// knowledge#2, db#2: a NUL byte in a source's text (a UTF-16 file without
// its BOM is valid UTF-8 full of them) no longer stops the index: it is
// taken out of what is written, and a document the database still refuses
// is skipped and logged while every other document is written, the
// approved pages after it too.
func TestOneBadDocumentDoesNotStopTheIndex(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	// UTF-16LE without a BOM: each ASCII byte followed by 0x00.
	var utf16 strings.Builder
	for _, r := range "The backup of db-7 runs at night." {
		utf16.WriteRune(r)
		utf16.WriteByte(0)
	}
	// A title too long for a tsvector (1 MiB), which no stripping helps.
	var huge strings.Builder
	for i := range 160000 {
		fmt.Fprintf(&huge, "w%07d ", i)
	}
	page := Page{Path: "pages/runbook/backups.md", Title: "Backups", Kind: "runbook", Body: "The nightly backup of the shop's database, and how to restore it."}
	if err := store.Write(ctx, []Change{
		excerptFile("documents:a-notes.txt", "Notes\x00", utf16.String()),
		excerptFile("documents:b-huge.md", huge.String(), "The zebrafish rotation."),
		excerptFile("documents:c-network.md", "Network", "The database db-3 sits behind the firewall fw-1."),
		{Path: page.Path, Body: page.Format()},
		{Path: ManifestPath, Body: newManifest().encode()},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if res, err := leader.SyncIndex(ctx); err != nil {
		t.Fatalf("the index stops at a bad document: %+v %v", res, err)
	}
	if docs, _, err := leader.pg.Count(ctx); err != nil || docs != 3 {
		t.Fatalf("%d documents indexed, not the 3 the database takes: %v", docs, err)
	}
	if hits := leader.Search("backup db-7", "excerpt", 6); len(hits) == 0 || hits[0].Source != "documents:a-notes.txt" || strings.ContainsRune(hits[0].Text, 0) || !strings.Contains(hits[0].Text, "The backup of db-7") {
		t.Fatalf("the text with its NULs taken out: %+v", hits)
	}
	if hits := leader.Search("restore the backup", "page", 6); len(hits) != 1 || hits[0].Path != page.Path {
		t.Fatalf("the page after a bad document: %+v", hits)
	}
}

// unreadable is a store whose Pull fails while down is set: a Git store
// whose token expired.
type unreadable struct {
	Store
	down atomic.Bool
}

func (u *unreadable) Pull(ctx context.Context) (map[string]File, error) {
	if u.down.Load() {
		return nil, errors.New("authentication failed")
	}
	return u.Store.Pull(ctx)
}

// knowledge#3: a leader that has not read the wiki yet (its pod
// rescheduled with an empty disk, the store unreadable) never brings the
// shared index to its empty copy: the index the last leader built stays,
// and is brought up to the wiki once this one has read it.
func TestALeaderThatHasNotReadTheWikiKeepsTheIndex(t *testing.T) {
	d := dbtest.Open(t)
	mem := NewMemoryStore()
	page := Page{Path: "pages/runbook/backups.md", Title: "Backups", Kind: "runbook", Body: "The nightly backup of the shop's database."}
	if err := mem.Write(ctx, []Change{
		excerptFile("documents:network.md", "Network", "The database db-3 sits behind the firewall fw-1."),
		{Path: page.Path, Body: page.Format()},
		{Path: ManifestPath, Body: newManifest().encode()},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	old := pgReplica(t, d, mem, true)
	if err := old.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	old.Wait()
	if docs, _, err := old.pg.Count(ctx); err != nil || docs != 2 {
		t.Fatalf("the first leader indexed %d documents: %v", docs, err)
	}
	// The new leader starts with an empty disk and cannot read the store.
	store := &unreadable{Store: mem}
	store.down.Store(true)
	leader := pgReplica(t, d, store, true)
	leader.Start(ctx)
	leader.kickIndex()
	leader.Wait()
	if _, err := leader.SyncIndex(ctx); err == nil {
		t.Fatal("a leader that has not read the wiki brought the index to its empty copy")
	}
	if docs, _, err := leader.pg.Count(ctx); err != nil || docs != 2 {
		t.Fatalf("a leader that has not read the wiki left %d documents of 2: %v", docs, err)
	}
	if hits := leader.Search("firewall", "", 6); len(hits) != 1 {
		t.Fatalf("the search after it: %+v", hits)
	}
	// Once it reads the wiki, it keeps the index.
	store.down.Store(false)
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if res, err := leader.SyncIndex(ctx); err != nil || res.Kept != 2 {
		t.Fatalf("after its read: %+v %v", res, err)
	}
}

// knowledge#4, cmd-221b#1, db-out-2: while the index in the database
// lacks the approved pages this replica's copy holds (after the upgrade,
// before the new leader's first index pass; or while passes fail), a
// search answers them from the copy, with the excerpts the index has; a
// replica that takes the lead builds the index at once; and a pass
// writes the pages before the excerpts.
func TestASearchAnswersThePagesTheIndexLacks(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	page := Page{Path: "pages/runbook/restart-shop.md", Title: "Restart the shop", Kind: "runbook", Body: "Restart the shop's web pods one at a time, then check the queue."}
	files := []Change{
		excerptFile("documents:network.md", "Network", "The database db-3 sits behind the firewall fw-1."),
		{Path: page.Path, Body: page.Format()},
		{Path: ManifestPath, Body: newManifest().encode()},
	}
	if err := store.Write(ctx, files, "test"); err != nil {
		t.Fatal(err)
	}
	var leads atomic.Bool
	r := pgReplica(t, d, store, true)
	r.o.Leads = leads.Load
	if err := r.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	r.Wait()
	if docs, _, _ := r.pg.Count(ctx); docs != 0 {
		t.Fatalf("a follower indexed %d documents", docs)
	}
	// Nobody built the index yet: the copy's pages answer.
	if hits := r.Search("restart the shop", "", 6); len(hits) != 1 || hits[0].Kind != "page" || hits[0].Path != page.Path {
		t.Fatalf("an empty index answers nothing: %+v", hits)
	}
	if hits, err := r.Ask(ctx, "how do I restart the shop", 6); err != nil || len(hits) == 0 || hits[0].Path != page.Path {
		t.Fatalf("ask_knowledge over an empty index: %+v %v", hits, err)
	}
	if found := r.Find("restart shop", nil, 10, nil); found.Counts["page"] != 1 {
		t.Fatalf("the search for people over an empty index: %+v", found)
	}
	// Half built: the excerpts, not the pages.
	m := newManifest()
	docs := docsOf(map[string]File{page.Path: {Path: page.Path, Body: page.Format()}, excerptPath("documents:network.md"): {Path: excerptPath("documents:network.md"), Body: files[0].Body}}, m, nil)
	if len(docs) != 2 || docs[0].kind != "page" {
		t.Fatalf("a pass writes the pages first: %+v", docs)
	}
	// The sources' rows, which an excerpt is kept by.
	if _, err := r.editSettings(ctx, func(*Settings) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if res, err := r.pg.Sync(ctx, docs[1:], nil); err != nil || res.Written != 1 {
		t.Fatalf("the excerpt: %+v %v", res, err)
	}
	if res, err := r.pg.Sync(ctx, docs[1:], nil); err != nil || res.Kept != 1 {
		t.Fatalf("again: %+v %v", res, err)
	}
	r.pg.forgetPages()
	hits := r.Search("restart the shop behind the firewall", "", 6)
	kinds := map[string]bool{}
	for _, h := range hits {
		kinds[h.Kind] = true
	}
	if !kinds["page"] || !kinds["excerpt"] {
		t.Fatalf("a half-built index: %+v", hits)
	}
	// The replica takes the lead: the index is built at once.
	leads.Store(true)
	r.Leading()
	r.Wait()
	if docs, _, _ := r.pg.Count(ctx); docs != 2 {
		t.Fatalf("the new leader indexed %d documents of 2", docs)
	}
	if hits := r.Search("restart the shop", "page", 6); len(hits) != 1 {
		t.Fatalf("the built index: %+v", hits)
	}
}

// nanQueries is the fake embedding model whose query embeddings pgvector
// refuses (NaN): the semantic ranking fails at every search.
type nanQueries struct{ topics }

func (e *nanQueries) Embed(ctx context.Context, provider, model string, texts []string) ([][]float32, error) {
	out, err := e.topics.Embed(ctx, provider, model, texts)
	if err == nil && len(texts) == 1 {
		out[0][0] = float32(math.NaN())
	}
	return out, err
}

// knowledge#14, db#6: a failing semantic ranking (or a slow one, past its
// own time) leaves the search to the keyword and fuzzy rankings, with the
// excerpts they found, instead of failing it; and the embeddings of the
// chosen model have the HNSW index the semantic search orders by.
func TestAFailingRankingLeavesTheOthers(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	emb := &nanQueries{}
	leader.o.Embedder = emb
	if err := store.Write(ctx, []Change{
		excerptFile("documents:network.md", "Network", "The firewall fw-1 separates the VLAN of the shop."),
		excerptFile("documents:backups.md", "Backups", "Copies are kept on the NAS for thirty days, and an archive monthly."),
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
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if err := leader.embedAll(ctx); err != nil {
		t.Fatal(err)
	}
	var idx int
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM pg_indexes WHERE tablename = 'knowledge_embeddings' AND indexdef LIKE '%hnsw%vector(4)%qwen3-embedding%'").Scan(&idx); err != nil || idx != 1 {
		t.Fatalf("the embeddings' index: %d %v", idx, err)
	}
	// The semantic search's nearest embeddings are found by it.
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	rows, err := tx.Query(ctx, `EXPLAIN SELECT e.knowledge_passage_id FROM knowledge_embeddings e WHERE e.model = 'qwen3-embedding' AND e.dimensions = 4
		ORDER BY (e.embedding::vector(4)) <=> '{1,0,0,0}'::real[]::vector(4) LIMIT 60`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		plan.WriteString(line + "\n")
	}
	if !strings.Contains(plan.String(), "_hnsw_idx") {
		t.Fatalf("the semantic search does not use the index:\n%s", plan.String())
	}
	_ = tx.Rollback(ctx)
	hits, err := leader.Ask(ctx, "the firewall of the shop", 6)
	if err != nil || len(hits) == 0 || hits[0].Kind != "excerpt" || hits[0].Title != "Network" {
		t.Fatalf("a failing semantic ranking: %+v %v", hits, err)
	}
	// The semantic ranking alone, failing, fails.
	if _, err := leader.searchModes(ctx, "the firewall of the shop", "", 6, []string{ModeSemantic}); err == nil {
		t.Fatal("a search by a failing ranking alone did not fail")
	}
}

// knowledge-cut-11, db#6: a passage the embedding endpoint always refuses
// (too long for its model, say) no longer blocks every passage after it:
// the others are embedded, the view says how many were refused, and a
// pass reads the passages in the index's order once.
func TestAPassageTheEndpointRefusesDoesNotBlockTheOthers(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	emb := &topics{failOn: func(texts []string) bool {
		for _, x := range texts {
			if strings.Contains(x, "poison") {
				return true
			}
		}
		return false
	}}
	leader.o.Embedder = emb
	changes := []Change{excerptFile("documents:a-first.md", "First", "The poison passage the endpoint refuses.")}
	for i := range 40 {
		changes = append(changes, excerptFile(fmt.Sprintf("documents:b-%02d.md", i), fmt.Sprintf("Note %d", i), fmt.Sprintf("Backups of the shop's database, copy %d.", i)))
	}
	changes = append(changes, Change{Path: ManifestPath, Body: newManifest().encode()})
	if err := store.Write(ctx, changes, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if !leader.pg.features(ctx).vector {
		t.Skip("no pgvector here")
	}
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	_ = leader.embedAll(ctx)
	if n, _ := leader.pg.embedded(ctx, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); n != 40 {
		t.Fatalf("%d passages embedded of the 40 the endpoint takes", n)
	}
	if _, why := leader.embedded.get(); !strings.Contains(why, "1 passages could not be embedded") {
		t.Fatalf("the view says: %q", why)
	}
	// The endpoint away: the pass stops after a few passages asked alone.
	emb.failOn = func([]string) bool { return true }
	if _, err := d.Pool().Exec(ctx, "DELETE FROM knowledge_embeddings"); err != nil {
		t.Fatal(err)
	}
	emb.calls = 0
	if err := leader.embedAll(ctx); err == nil || emb.calls > 1+embedTries {
		t.Fatalf("a pass with the endpoint away: %v after %d requests", err, emb.calls)
	}
}

// held is the fake embedding model whose first batch waits for release:
// a pass of embeddings under way.
type held struct {
	topics
	started, release chan struct{}
	once             sync.Once
	mu               sync.Mutex
	batches          int
}

func (h *held) Embed(ctx context.Context, provider, model string, texts []string) ([][]float32, error) {
	if len(texts) > 1 {
		h.mu.Lock()
		h.batches++
		h.mu.Unlock()
		h.once.Do(func() {
			close(h.started)
			<-h.release
		})
	}
	return h.topics.Embed(ctx, provider, model, texts)
}

func (h *held) asked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.batches
}

// knowledge#6: a pass of embeddings under way no longer holds back the
// index: a removal is out of it at once, not when the pass ends; setting
// the model to none stops the pass before its next request; and a
// replica never answers what its copy says is retired or gone, whatever
// the index still holds.
func TestAnEmbeddingPassDoesNotHoldBackTheIndex(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	emb := &held{started: make(chan struct{}), release: make(chan struct{})}
	leader.o.Embedder = emb
	page := Page{Path: "pages/runbook/old-restart.md", Title: "Old restart", Kind: "runbook", Body: "Restart the shop by rebooting every node."}
	changes := []Change{
		excerptFile("documents:customers.md", "Customer list", "The zebrafish account and its contacts."),
		{Path: page.Path, Body: page.Format()},
	}
	for i := range 80 {
		changes = append(changes, excerptFile(fmt.Sprintf("documents:b-%02d.md", i), fmt.Sprintf("Note %d", i), fmt.Sprintf("Backups of the shop's database, copy %d.", i)))
	}
	changes = append(changes, Change{Path: ManifestPath, Body: newManifest().encode()})
	if err := store.Write(ctx, changes, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if !leader.pg.features(ctx).vector {
		t.Skip("no pgvector here")
	}
	// A follower reads the wiki too, and never writes the index.
	follower := pgReplica(t, d, store, false)
	if err := follower.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			close(emb.release)
		}
		leader.Wait()
	}()
	select {
	case <-emb.started:
	case <-time.After(10 * time.Second):
		t.Fatal("no pass of embeddings started")
	}
	// The customer list is removed, and the page retired, while the pass
	// waits on the endpoint.
	m := newManifest()
	m.Retired = map[string]Retirement{page.Path: {Reason: "outdated"}}
	m.Items[itemKey("documents", "customers.md")] = &ItemState{Source: "documents", ID: "customers.md", Title: "Customer list", Gone: true}
	empty, _ := json.Marshal(Excerpt{Key: "documents:customers.md", Chunks: []string{}})
	if err := store.Write(ctx, []Change{{Path: excerptPath("documents:customers.md"), Body: empty}, {Path: ManifestPath, Body: m.encode()}}, "test"); err != nil {
		t.Fatal(err)
	}
	// The follower's copy knows at once: the index's rows are not answered.
	if err := follower.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if hits := follower.Search("zebrafish account", "", 6); len(hits) != 0 {
		t.Fatalf("a removed item answered from the index: %+v", hits)
	}
	if hits := follower.Search("restart the shop by rebooting", "page", 6); len(hits) != 0 {
		t.Fatalf("a retired page answered from the index: %+v", hits)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM knowledge_documents WHERE path = ANY($1)", []string{excerptPath("documents:customers.md"), page.Path}).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the index kept a removal back while a pass of embeddings ran")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// None chosen while the pass waits: no request after the one under way.
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{}); err != nil {
		t.Fatal(err)
	}
	close(emb.release)
	released = true
	leader.Wait()
	if n := emb.asked(); n != 1 {
		t.Fatalf("%d batches were sent, the model set to none after the first", n)
	}
}

// twoProviders is the fake embedding model on two providers, whose
// embeddings by the same model's name differ.
type twoProviders struct{ topics }

func (e *twoProviders) Embed(ctx context.Context, provider, model string, texts []string) ([][]float32, error) {
	if provider == "cloud" {
		return e.topics.Embed(ctx, "a5000", "other", texts)
	}
	return e.topics.Embed(ctx, provider, model, texts)
}

func (e *twoProviders) Providers(context.Context) []EmbeddingProvider {
	return []EmbeddingProvider{{ID: "a5000", Name: "A5000"}, {ID: "cloud", Name: "Cloud"}}
}

// knowledge-cut-12: the same model's name on another provider is another
// model: moving the embeddings to it embeds every passage again, since
// each embedding is its provider's (check-7).
func TestAnotherProviderOfTheSameModelEmbedsAgain(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	leader.o.Embedder = &twoProviders{}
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
	vector := func() []float32 {
		t.Helper()
		var v []float32
		if err := d.Pool().QueryRow(ctx, "SELECT embedding FROM knowledge_embeddings").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	before := vector()
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "cloud", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if after := vector(); fmt.Sprint(after) == fmt.Sprint(before) {
		t.Fatalf("the passages keep the other provider's embeddings: %v", after)
	}
}

// knowledge-cut-5, db-cut-5: changing only what a source is about (its
// product or version) tags its documents again in place: their passages
// and paid embeddings are kept.
func TestRetaggingASourceKeepsItsEmbeddings(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	leader.o.Embedder = &topics{}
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
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	var at time.Time
	if err := d.Pool().QueryRow(ctx, "SELECT embedded_at FROM knowledge_embeddings").Scan(&at); err != nil {
		t.Fatal(err)
	}
	if _, err := leader.SetSourceIndex(ctx, admin, "documents", SourceIndex{Product: "kubernetes", ProductVersion: "1.33"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	var product, version string
	if err := d.Pool().QueryRow(ctx, "SELECT product, product_version FROM knowledge_documents").Scan(&product, &version); err != nil || product != "kubernetes" || version != "1.33" {
		t.Fatalf("the document's tags: %q %q %v", product, version, err)
	}
	var again time.Time
	if err := d.Pool().QueryRow(ctx, "SELECT embedded_at FROM knowledge_embeddings").Scan(&again); err != nil || !again.Equal(at) {
		t.Fatalf("the embedding was made again: %v %v (before %v)", again, err, at)
	}
}

// knowledge-cut-15: a search for a request ends with it: the index is
// not searched past it, and the replica's pages answer.
func TestASearchEndsWithItsRequest(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	if err := store.Write(ctx, []Change{
		excerptFile("documents:network.md", "Network", "The database db-3 sits behind the firewall fw-1."),
		{Path: ManifestPath, Body: newManifest().encode()},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if hits := leader.SearchContext(ctx, "firewall", "", 6); len(hits) != 1 {
		t.Fatalf("the search: %+v", hits)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if hits := leader.SearchContext(gone, "firewall", "", 6); len(hits) != 0 {
		t.Fatalf("a search past its request: %+v", hits)
	}
	if found := leader.FindContext(gone, "firewall", nil, 10, nil); found.Counts["excerpt"] != 0 {
		t.Fatalf("a search for people past its request: %+v", found)
	}
}

// knowledge-cut-1: the search for people kept to the excerpts finds an
// excerpt the hundred best pages would hide.
func TestASearchForOneKindSeesPastTheOthers(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	changes := []Change{excerptFile("documents:notes.md", "Notes", "A note on the backup of the shop, once.")}
	for i := range 120 {
		p := Page{Path: fmt.Sprintf("pages/runbook/backup-%03d.md", i), Title: fmt.Sprintf("Backup %d", i), Kind: "runbook",
			Body: fmt.Sprintf("The backup of the shop's backup %d: backup, backup, backup of the shop.", i)}
		changes = append(changes, Change{Path: p.Path, Body: p.Format()})
	}
	changes = append(changes, Change{Path: ManifestPath, Body: newManifest().encode()})
	if err := store.Write(ctx, changes, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	found := leader.FindContext(ctx, "backup of the shop", []string{"excerpt"}, 10, nil)
	if len(found.Hits) != 1 || found.Hits[0].Title != "Notes" || found.Counts["excerpt"] != 1 {
		t.Fatalf("the excerpts alone: %d hits, counts %v", len(found.Hits), found.Counts)
	}
}

// db-out-4: the extensions in a schema of their own, outside the
// console's search_path, serve the fuzzy and the semantic search: their
// operators, functions and types are named in their schema.
func TestTheExtensionsOutsideTheSearchPathServe(t *testing.T) {
	d := dbtest.Open(t)
	store := NewMemoryStore()
	leader := pgReplica(t, d, store, true)
	leader.o.Embedder = &topics{}
	if err := store.Write(ctx, []Change{
		excerptFile("documents:nodes.md", "Nodes", "When the kubelet stops, the node goes NotReady and its pods are evicted."),
		excerptFile("documents:backups.md", "Backups", "Copies are kept on the NAS for thirty days, and an archive monthly."),
		{Path: ManifestPath, Body: newManifest().encode()},
	}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := leader.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	if f := leader.pg.features(ctx); !f.trgm || !f.vector {
		t.Skip("no pg_trgm or pgvector here")
	}
	if err := leader.SetEmbeddings(ctx, admin, EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	for _, sql := range []string{"CREATE SCHEMA ext", "ALTER EXTENSION pg_trgm SET SCHEMA ext", "ALTER EXTENSION vector SET SCHEMA ext"} {
		if _, err := d.Pool().Exec(ctx, sql); err != nil {
			t.Skipf("%s: %v", sql, err)
		}
	}
	leader.pg.feat.mu.Lock()
	leader.pg.feat.at = time.Time{}
	leader.pg.feat.mu.Unlock()
	if hits, err := leader.searchModes(ctx, "kubelte", "", 6, []string{ModeFuzzy}); err != nil || len(hits) == 0 || hits[0].Title != "Nodes" {
		t.Fatalf("fuzzy search with pg_trgm in its own schema: %+v %v", hits, err)
	}
	if hits, err := leader.searchModes(ctx, "how do I recover lost data", "", 6, []string{ModeSemantic}); err != nil || len(hits) == 0 || hits[0].Title != "Backups" {
		t.Fatalf("semantic search with pgvector in its own schema: %+v %v", hits, err)
	}
}
