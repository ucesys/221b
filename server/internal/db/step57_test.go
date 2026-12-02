package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// A knowledge source that a console of 0.13.0 writes again after a
// rollback keeps its search index and its index settings (db#3,
// db-cut-2): 0.13.0 deletes a changed source's row and inserts it in one
// transaction, with none of the columns of step 0055. A source deleted for
// good still takes its documents with it, when the transaction ends.
func TestASourceWrittenAgainKeepsItsIndex(t *testing.T) {
	d := dbtest.Open(t)
	ctx := ctxT(t)
	doc := db.NewID()
	for _, q := range []string{
		`INSERT INTO knowledge_sources (knowledge_source_id, position, name, kind, trust, product, product_version, follows_cluster_versions)
			VALUES ('vendor-docs', 0, 'Vendor docs', 'web', 'high', 'rke2', '1.33', true), ('old-wiki', 1, 'Old wiki', 'web', '', '', '', false)`,
		`INSERT INTO knowledge_documents (knowledge_document_id, path, kind, knowledge_source_id, content_hash) VALUES
			('` + doc + `', 'excerpts/vendor-docs/a.md', 'excerpt', 'vendor-docs', 'h1'), ('` + db.NewID() + `', 'excerpts/old-wiki/b.md', 'excerpt', 'old-wiki', 'h2')`,
		`INSERT INTO knowledge_passages (knowledge_passage_id, knowledge_document_id, position, body, search) VALUES ('` + db.NewID() + `', '` + doc + `', 0, 'Restore etcd', to_tsvector('restore etcd'))`,
	} {
		if _, err := d.Pool().Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// 0.13.0 adds an exclusion to vendor-docs: its writeSettings.
	if err := pgx.BeginFunc(ctx, d.Pool(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM knowledge_sources WHERE knowledge_source_id = 'vendor-docs'"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO knowledge_sources (knowledge_source_id, position, name, kind, is_enabled) VALUES ('vendor-docs', 0, 'Vendor docs', 'web', true)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var trust, product, version string
	var follows bool
	if err := d.Pool().QueryRow(ctx, "SELECT trust, product, product_version, follows_cluster_versions FROM knowledge_sources WHERE knowledge_source_id = 'vendor-docs'").
		Scan(&trust, &product, &version, &follows); err != nil {
		t.Fatal(err)
	}
	if trust != "high" || product != "rke2" || version != "1.33" || !follows {
		t.Errorf("after 0.13.0 wrote the source again: trust %q, product %q %q, follows %v", trust, product, version, follows)
	}
	var docs, passages int
	if err := d.Pool().QueryRow(ctx, "SELECT (SELECT count(*) FROM knowledge_documents WHERE knowledge_source_id = 'vendor-docs'), (SELECT count(*) FROM knowledge_passages)").
		Scan(&docs, &passages); err != nil {
		t.Fatal(err)
	}
	if docs != 1 || passages != 1 {
		t.Errorf("after 0.13.0 wrote the source again its index holds %d documents and %d passages", docs, passages)
	}
	// A source deleted for good: its documents go at the end of the
	// transaction.
	if _, err := d.Pool().Exec(ctx, "DELETE FROM knowledge_sources WHERE NOT (knowledge_source_id = ANY($1))", []string{"vendor-docs"}); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool().QueryRow(ctx, "SELECT count(*) FROM knowledge_documents WHERE knowledge_source_id = 'old-wiki'").Scan(&docs); err != nil || docs != 0 {
		t.Errorf("a deleted source left %d documents: %v", docs, err)
	}
}

// Step 0057 on a database where an agent is on Model Auto, as the steps
// before kept it (the word in agents.model): the word goes, the mark
// stays (db#1).
func TestStep0057MarksModelAuto(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := context.Background()
	if _, err := d.MigrateTo(ctx, 56); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, "INSERT INTO agents (agent_id, model) VALUES ('troubleshooter', 'auto'), ('sherlock', 'claude-opus-5-5')"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var auto string
	if err := d.Pool().QueryRow(ctx, "SELECT string_agg(agent_id || '=' || model || ':' || is_model_auto::text, ',' ORDER BY agent_id) FROM agents").Scan(&auto); err != nil {
		t.Fatal(err)
	}
	if auto != "sherlock=claude-opus-5-5:false,troubleshooter=:true" {
		t.Fatalf("after the step: %s", auto)
	}
}
