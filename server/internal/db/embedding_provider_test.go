package db_test

import (
	"fmt"
	"testing"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// stepNamed is the number of the step of that name.
func stepNamed(t *testing.T, name string) int {
	t.Helper()
	steps, err := db.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range steps {
		if m.Name == name {
			return m.ID
		}
	}
	t.Fatalf("no step %q", name)
	return 0
}

// check-7: the embeddings there before they name their provider are the
// chosen provider's when they are its model's, and of no known provider
// otherwise, also while none is chosen: they are never taken for the
// provider chosen later. An insert of an earlier release, which names no
// provider, goes in.
func TestTheEmbeddingsThereGetTheirProvider(t *testing.T) {
	for _, c := range []struct{ name, settings, chosen, other string }{
		{"a provider chosen", `{"embeddings": {"provider": "a5000", "model": "qwen"}}`, "a5000", ""},
		{"none chosen", `{"staleDays": 90}`, "", ""},
		{"no settings", "", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := dbtest.OpenConfig(t, dbtest.Config(t))
			ctx := ctxT(t)
			if _, err := d.MigrateTo(ctx, stepNamed(t, "embedding_provider")-1); err != nil {
				t.Fatal(err)
			}
			run := func(sql string, args ...any) {
				t.Helper()
				if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			if c.settings != "" {
				run("INSERT INTO settings (scope, value) VALUES ('knowledge', $1::text::jsonb)", c.settings)
			}
			doc := db.NewID()
			run("INSERT INTO knowledge_documents (knowledge_document_id, path, kind, content_hash) VALUES ($1, 'pages/a.md', 'page', 'h')", doc)
			embed := func(n int, model string) {
				t.Helper()
				id := db.NewID()
				run("INSERT INTO knowledge_passages (knowledge_passage_id, knowledge_document_id, position, body, search) VALUES ($1, $2, $3, 'a', to_tsvector('a'))", id, doc, n)
				run("INSERT INTO knowledge_embeddings (knowledge_passage_id, model, dimensions, embedding) VALUES ($1, $2, 1, '{1}')", id, model)
			}
			embed(0, "qwen")
			embed(1, "older")
			if _, err := d.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			embed(2, "qwen")
			got := map[string]string{}
			rows, err := d.Pool().Query(ctx, "SELECT p.position, e.model, e.provider FROM knowledge_embeddings e JOIN knowledge_passages p USING (knowledge_passage_id)")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var n int
				var model, provider string
				if err := rows.Scan(&n, &model, &provider); err != nil {
					t.Fatal(err)
				}
				got[fmt.Sprint(n)] = provider
			}
			if len(got) != 3 || got["0"] != c.chosen || got["1"] != c.other || got["2"] != "" {
				t.Fatalf("the providers by passage: %q", got)
			}
		})
	}
}
