package knowledge

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// indexState is an index's oid and whether it is valid; 0 for none.
func indexState(t *testing.T, d *db.DB, like string) (oid uint32, name string, valid bool) {
	t.Helper()
	rows, err := d.Pool().Query(ctx, `SELECT c.oid, c.relname, i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname LIKE $1`, like)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		n++
		if err := rows.Scan(&oid, &name, &valid); err != nil {
			t.Fatal(err)
		}
	}
	if n > 1 {
		t.Fatalf("%d indexes are like %s", n, like)
	}
	return oid, name, valid
}

// writing keeps a transaction open that has written to a table, which a
// concurrent build of an index on it waits for; the function ends it.
func writing(t *testing.T, d *db.DB, sql string) func() {
	t.Helper()
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, sql); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	end := func() { once.Do(func() { _ = tx.Rollback(ctx) }) }
	t.Cleanup(end)
	return end
}

const writesPassages = "UPDATE knowledge_passages SET position = position"
const writesEmbeddings = "UPDATE knowledge_embeddings SET dimensions = dimensions"

// interrupt starts a concurrent build of an index and has the server end
// it half-way, as a database that restarts or fails over does: the index
// stays, invalid. A console that goes away does not end it: the server
// finishes a build whose connection was dropped, so an invalid index
// whose console is gone may still be being built.
func interrupt(t *testing.T, d *db.DB, writes, create, like string) uint32 {
	t.Helper()
	end := writing(t, d, writes)
	done := make(chan error, 1)
	go func() {
		_, err := d.Pool().Exec(ctx, create)
		done <- err
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if oid, _, _ := indexState(t, d, like); oid != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the build did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := d.Pool().Exec(ctx, `SELECT pg_cancel_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND query LIKE 'CREATE INDEX%'`); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil {
		t.Fatal("the build was not interrupted")
	}
	end()
	oid, _, valid := indexState(t, d, like)
	if oid == 0 || valid {
		t.Fatalf("the interrupted build left no invalid index: oid %d, valid %v", oid, valid)
	}
	return oid
}

// embeddedDB is a database whose one passage has an embedding.
func embeddedDB(t *testing.T) (*db.DB, *PGIndex, EmbeddingSettings) {
	t.Helper()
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
	e := EmbeddingSettings{Provider: "a5000", Model: "qwen3-embedding"}
	if err := leader.SetEmbeddings(ctx, admin, e); err != nil {
		t.Fatal(err)
	}
	leader.Wait()
	return d, leader.pg, e
}

// check-8: an index of the search left invalid by an interrupted
// CREATE INDEX CONCURRENTLY is made again by the next console to look.
// CREATE INDEX … IF NOT EXISTS took it for the index it is not, so the
// semantic and the fuzzy search read every row ever after, and every
// write kept an index no search uses.
func TestAnIndexLeftInvalidIsMadeAgain(t *testing.T) {
	d, _, e := embeddedDB(t)
	_, hnsw, valid := indexState(t, d, "%_hnsw_idx")
	if hnsw == "" || !valid {
		t.Fatalf("no index of the embeddings: %q, valid %v", hnsw, valid)
	}
	var create string
	if err := d.Pool().QueryRow(ctx, "SELECT pg_get_indexdef($1::regclass)", hnsw).Scan(&create); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, "DROP INDEX "+hnsw); err != nil {
		t.Fatal(err)
	}
	was := interrupt(t, d, writesEmbeddings, strings.Replace(create, "CREATE INDEX", "CREATE INDEX CONCURRENTLY", 1), hnsw)
	// Another console, or this one after a restart, looks.
	var dims int
	if err := d.Pool().QueryRow(ctx, "SELECT dimensions FROM knowledge_embeddings").Scan(&dims); err != nil {
		t.Fatal(err)
	}
	NewPGIndex(d, slog.New(slog.DiscardHandler)).vectorIndex(ctx, e.Model, dims)
	if oid, _, valid := indexState(t, d, hnsw); !valid || oid == was {
		t.Fatalf("the index of the embeddings was not made again: oid %d (was %d), valid %v", oid, was, valid)
	}
	// The fuzzy search's, the same.
	if !NewPGIndex(d, slog.New(slog.DiscardHandler)).ensureExtensions(ctx).trgm {
		t.Skip("no pg_trgm here")
	}
	const trgm = "knowledge_passages_body_trgm_idx"
	if err := d.Pool().QueryRow(ctx, "SELECT pg_get_indexdef($1::regclass)", trgm).Scan(&create); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, "DROP INDEX "+trgm); err != nil {
		t.Fatal(err)
	}
	was = interrupt(t, d, writesPassages, strings.Replace(create, "CREATE INDEX", "CREATE INDEX CONCURRENTLY", 1), trgm)
	NewPGIndex(d, slog.New(slog.DiscardHandler)).ensureExtensions(ctx)
	if oid, _, valid := indexState(t, d, trgm); !valid || oid == was {
		t.Fatalf("the fuzzy search's index was not made again: oid %d (was %d), valid %v", oid, was, valid)
	}
}

// check-8: an index still being built is invalid too, until it is done.
// Another console leaves it alone, whichever release or role builds it,
// and looks again later; the build it did not touch ends valid.
func TestAnIndexBeingBuiltIsLeftAlone(t *testing.T) {
	d := dbtest.Open(t)
	if _, err := d.Pool().Exec(ctx, `INSERT INTO knowledge_documents (knowledge_document_id, path, kind, content_hash) VALUES ('00000000-0000-4000-8000-000000000001', 'pages/a.md', 'page', 'h')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO knowledge_passages (knowledge_passage_id, knowledge_document_id, position, body, search) VALUES (gen_random_uuid(), '00000000-0000-4000-8000-000000000001', 0, 'a', to_tsvector('a'))`); err != nil {
		t.Fatal(err)
	}
	const name = "check8_idx"
	const create = "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + name + " ON knowledge_passages (position)"
	end := writing(t, d, writesPassages)
	built := make(chan error, 1)
	go func() {
		_, err := d.Pool().Exec(ctx, create)
		built <- err
	}()
	deadline := time.Now().Add(20 * time.Second)
	var building uint32
	for building == 0 {
		if building, _, _ = indexState(t, d, name); building == 0 && time.Now().After(deadline) {
			t.Fatal("the build did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	other := NewPGIndex(d, slog.New(slog.DiscardHandler))
	if err := other.ensureIndex(ctx, "knowledge_passages", name, create); !errors.Is(err, errIndexBusy) {
		t.Fatalf("an index being built, seen by another console: %v", err)
	}
	if oid, _, _ := indexState(t, d, name); oid != building {
		t.Fatalf("the index being built (oid %d) was dropped: oid %d", building, oid)
	}
	end()
	if err := <-built; err != nil {
		t.Fatalf("the build the other console saw: %v", err)
	}
	if err := other.ensureIndex(ctx, "knowledge_passages", name, create); err != nil {
		t.Fatal(err)
	}
	if oid, _, valid := indexState(t, d, name); oid != building || !valid {
		t.Fatalf("after the build: oid %d (was %d), valid %v", oid, building, valid)
	}
}

// check-8: several consoles that find the same invalid index at once make
// it again once between them, and none drops the one another made.
func TestSeveralReplicasRepairOneIndex(t *testing.T) {
	d := dbtest.Open(t)
	if _, err := d.Pool().Exec(ctx, `INSERT INTO knowledge_documents (knowledge_document_id, path, kind, content_hash) VALUES ('00000000-0000-4000-8000-000000000001', 'pages/a.md', 'page', 'h')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO knowledge_passages (knowledge_passage_id, knowledge_document_id, position, body, search)
		SELECT gen_random_uuid(), '00000000-0000-4000-8000-000000000001', n, 'a', to_tsvector('a') FROM generate_series(1, 2000) n`); err != nil {
		t.Fatal(err)
	}
	const name = "check8_idx"
	const create = "CREATE INDEX CONCURRENTLY IF NOT EXISTS " + name + " ON knowledge_passages (position)"
	interrupt(t, d, writesPassages, create, name)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			x := NewPGIndex(d, slog.New(slog.DiscardHandler))
			for range 100 {
				if errs[i] = x.ensureIndex(ctx, "knowledge_passages", name, create); !errors.Is(errs[i], errIndexBusy) {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil && !errors.Is(err, errIndexBusy) {
			t.Errorf("replica %d: %v", i, err)
		}
	}
	oid, _, valid := indexState(t, d, name)
	if !valid {
		t.Fatalf("the index is not valid after %s", fmt.Sprint(errs))
	}
	for range 3 {
		if err := NewPGIndex(d, slog.New(slog.DiscardHandler)).ensureIndex(ctx, "knowledge_passages", name, create); err != nil {
			t.Fatal(err)
		}
	}
	if again, _, _ := indexState(t, d, name); again != oid {
		t.Fatalf("a valid index was made again: oid %d, was %d", again, oid)
	}
}

// check-8: an index that could not be looked at (busy) or made is tried
// again later, not only by the next process, and one found valid is not
// looked at again.
func TestAnIndexNotThereIsTriedAgain(t *testing.T) {
	var tries indexTries
	now := time.Now()
	if !tries.due("a", now) || tries.due("a", now) {
		t.Fatal("one attempt at a time")
	}
	if tries.ended("a", errIndexBusy, now) || tries.due("a", now.Add(indexBusyAgain-time.Second)) || !tries.due("a", now.Add(indexBusyAgain)) {
		t.Fatal("a busy index is tried again after indexBusyAgain")
	}
	if !tries.ended("a", errors.New("no hnsw"), now) || tries.due("a", now.Add(indexAgain-time.Second)) || !tries.due("a", now.Add(indexAgain)) {
		t.Fatal("one that failed is logged, and tried again after indexAgain")
	}
	if tries.ended("a", errors.New("no hnsw"), now) {
		t.Fatal("one that failed again is logged again")
	}
	tries.ended("a", nil, now)
	if tries.due("a", now.Add(1000*time.Hour)) {
		t.Fatal("a valid index is looked at again")
	}
}
