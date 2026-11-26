package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ucesys/221b/server/internal/db"
)

// Hybrid search (phase-13.1-ai, part B, KN-54): three rankings of the
// passages, merged by reciprocal rank fusion (each passage scores 1/(60 +
// its rank) in each ranking it is in, summed).
//
//   - Keyword: PostgreSQL's full-text search, the query's words stemmed.
//   - Fuzzy: pg_trgm's word similarity of each of the query's words to the
//     passage (typos: "kubelte" finds "kubelet"), and the word's letters
//     and digits found in the passage's (spellings: "r740a" finds
//     "R740-A", and "r740-a" "r740a"). Without pg_trgm, the second alone.
//   - Semantic: the cosine distance of the query's embedding to each
//     passage's, by the embedding model chosen in Administration › AI ›
//     Knowledge (KN-55), with pgvector. None without either: keyword and
//     fuzzy search answer.

// The ways of searching, as IndexQuery.Modes names them.
const (
	ModeKeyword  = "keyword"
	ModeFuzzy    = "fuzzy"
	ModeSemantic = "semantic"
)

// features are the extensions the database has, each with the schema it
// is in, quoted: its operators, functions, types and operator classes are
// named in it, so an extension outside the console's search_path works
// too (db-out-4).
type features struct {
	trgm, vector             bool
	trgmSchema, vectorSchema string
}

// trgmOp is pg_trgm's name, an operator's (OPERATOR(s.<%)), a function's
// or an operator class's, in its schema.
func (f features) trgmOp(name string) string { return qualified(f.trgmSchema, name) }

// vectorOp is pgvector's name, in its schema.
func (f features) vectorOp(name string) string { return qualified(f.vectorSchema, name) }

func qualified(schema, name string) string {
	if schema == "" {
		return name
	}
	if strings.Trim(name, "<>=%~!@#&|-+*/^") == "" {
		return "OPERATOR(" + schema + "." + name + ")"
	}
	return schema + "." + name
}

// featureCache keeps what the database has for a while: a replica looks
// again every featureTTL, so an extension created later is used.
type featureCache struct {
	mu   sync.Mutex
	at   time.Time
	have features
	// made says the trigram indexes were made; vectors which indexes of
	// the embeddings were made or tried, by model and size (db#6).
	made    bool
	vectors map[string]bool
}

const featureTTL = 2 * time.Minute

// features are the extensions the database has now.
func (x *PGIndex) features(ctx context.Context) features {
	x.feat.mu.Lock()
	defer x.feat.mu.Unlock()
	if !x.feat.at.IsZero() && time.Since(x.feat.at) < featureTTL {
		return x.feat.have
	}
	var f features
	err := x.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, "SELECT e.extname, n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname IN ('pg_trgm', 'vector')")
		if err != nil {
			return err
		}
		var name, schema string
		_, err = pgx.ForEachRow(rows, []any{&name, &schema}, func() error {
			switch name {
			case "pg_trgm":
				f.trgm, f.trgmSchema = true, pgx.Identifier{schema}.Sanitize()
			case "vector":
				f.vector, f.vectorSchema = true, pgx.Identifier{schema}.Sanitize()
			}
			return nil
		})
		return err
	})
	if err != nil {
		return x.feat.have
	}
	x.feat.at, x.feat.have = time.Now(), f
	return f
}

// ensureExtensions, on the leader, creates the extensions where the
// console's role may (pg_trgm is trusted; vector needs a superuser, which
// the bundled database's extensions.sh is, KN-51) and the trigram indexes
// once pg_trgm is there.
func (x *PGIndex) ensureExtensions(ctx context.Context) features {
	f := x.features(ctx)
	if !f.trgm || !f.vector {
		for _, ext := range []string{"pg_trgm", "vector"} {
			if (ext == "pg_trgm" && f.trgm) || (ext == "vector" && f.vector) {
				continue
			}
			if err := x.d.Do(ctx, func(q db.Querier) error {
				_, err := q.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS "+ext)
				return err
			}); err != nil {
				x.log.Debug("an extension of the knowledge search could not be created", "extension", ext, "err", err)
			}
		}
		x.feat.mu.Lock()
		x.feat.at = time.Time{}
		x.feat.mu.Unlock()
		f = x.features(ctx)
	}
	x.feat.mu.Lock()
	made := x.feat.made
	x.feat.mu.Unlock()
	if f.trgm && !made {
		err := x.d.Do(ctx, func(q db.Querier) error {
			for _, col := range []string{"body", "squashed"} {
				if _, err := q.Exec(ctx, fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS knowledge_passages_%s_trgm_idx ON knowledge_passages USING gin (%s %s)", col, col, f.trgmOp("gin_trgm_ops"))); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			x.log.Warn("the knowledge search's trigram indexes could not be made; fuzzy search reads every passage", "err", err)
		} else {
			x.feat.mu.Lock()
			x.feat.made = true
			x.feat.mu.Unlock()
		}
	}
	return f
}

// fuzzyWords are a query's words for fuzzy search, each with its letters
// and digits: a word of four letters or more, or of three with a digit,
// stop words left out. A word keeps its dashes, dots and slashes, so
// "r740-a" is one.
func fuzzyWords(text string) (words, squashed []string) {
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '.' && r != '/' && r != '_'
	}) {
		f = strings.Trim(f, "-./_")
		sq := squash(f)
		digit := strings.IndexFunc(sq, unicode.IsDigit) >= 0
		// In letters, not bytes (knowledge-cut-17).
		n := utf8.RuneCountInString(sq)
		if stopWords[f] || seen[sq] || n < 3 || (n < 4 && !digit) {
			continue
		}
		seen[sq] = true
		words, squashed = append(words, f), append(squashed, sq)
	}
	return words, squashed
}

// fuzzyThreshold is the word similarity a passage's closest words need
// to a query's word to match it (pg_trgm's default is 0.6, which a typo
// in a short word does not reach).
const fuzzyThreshold = 0.45

// fuzzy ranks the passages by how many of the query's words they hold
// close to as written.
func (x *PGIndex) fuzzy(ctx context.Context, q IndexQuery, f features) ([]string, error) {
	words, squashed := fuzzyWords(q.Text)
	if len(words) == 0 {
		return nil, nil
	}
	where, args := docFilter(q, 4)
	var sql string
	if f.trgm {
		sql = `SELECT p.knowledge_passage_id FROM knowledge_passages p JOIN knowledge_documents d USING (knowledge_document_id)
				CROSS JOIN unnest($1::text[], $2::text[]) AS t(word, sq)
			WHERE (t.word ` + f.trgmOp("<%") + ` p.body OR p.squashed LIKE '%' || t.sq || '%') AND ` + where + `
			GROUP BY p.knowledge_passage_id
			ORDER BY sum(greatest(` + f.trgmOp("word_similarity") + `(t.word, p.body), CASE WHEN p.squashed LIKE '%' || t.sq || '%' THEN 1 ELSE 0 END)) DESC, p.knowledge_passage_id
			LIMIT $3`
	} else {
		sql = `SELECT p.knowledge_passage_id FROM knowledge_passages p JOIN knowledge_documents d USING (knowledge_document_id)
				CROSS JOIN unnest($1::text[], $2::text[]) AS t(word, sq)
			WHERE p.squashed LIKE '%' || t.sq || '%' AND ` + where + `
			GROUP BY p.knowledge_passage_id
			ORDER BY count(*) DESC, p.knowledge_passage_id
			LIMIT $3`
	}
	var out []string
	err := x.d.Tx(ctx, func(tx pgx.Tx) error {
		out = out[:0]
		if f.trgm {
			if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL pg_trgm.word_similarity_threshold = %g", fuzzyThreshold)); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, sql, append([]any{words, squashed, candidates}, args...)...)
		if err != nil {
			return err
		}
		var id string
		_, err = pgx.ForEachRow(rows, []any{&id}, func() error { out = append(out, id); return nil })
		return err
	})
	return out, err
}

// semantic ranks the passages by how close their embeddings are to the
// query's, by the model that made it. The nearest embeddings of that
// model and size are found first, by themselves, so that the index of
// their kind serves the search (db#6, vectorIndex): candidates of them,
// or four times as many when the search keeps to a kind or to the
// clusters' versions, and those of the passages it keeps are ranked.
func (x *PGIndex) semantic(ctx context.Context, q IndexQuery) ([]string, error) {
	if len(q.Vector) == 0 || q.Model == "" {
		return nil, nil
	}
	n := len(q.Vector)
	where, args := docFilter(q, 4)
	nearest := candidates
	if len(args) > 0 {
		nearest = 4 * candidates
	}
	f := x.features(ctx)
	vec := fmt.Sprintf("%s(%d)", f.vectorOp("vector"), n)
	sql := fmt.Sprintf(`SELECT c.id FROM (
			SELECT e.knowledge_passage_id AS id, (e.embedding::%[1]s) %[5]s $1::real[]::%[1]s AS dist FROM knowledge_embeddings e
			WHERE e.model = %[2]s AND e.dimensions = %[3]d
			ORDER BY (e.embedding::%[1]s) %[5]s $1::real[]::%[1]s LIMIT $2) c
		JOIN knowledge_passages p ON p.knowledge_passage_id = c.id JOIN knowledge_documents d USING (knowledge_document_id)
		WHERE %[4]s
		ORDER BY c.dist, c.id LIMIT $3`, vec, sqlLiteral(q.Model), n, where, f.vectorOp("<=>"))
	var out []string
	err := x.d.Tx(ctx, func(tx pgx.Tx) error {
		out = out[:0]
		// The index's search looks at ef_search candidates (40 by
		// default): as many as the nearest asked.
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL hnsw.ef_search = %d", max(40, nearest))); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, sql, append([]any{q.Vector, nearest, candidates}, args...)...)
		if err != nil {
			return err
		}
		var id string
		_, err = pgx.ForEachRow(rows, []any{&id}, func() error { out = append(out, id); return nil })
		return err
	})
	return out, err
}

// sqlLiteral is a string as an SQL literal (standard_conforming_strings,
// PostgreSQL's default since 9.1).
func sqlLiteral(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, "\x00", ""), "'", "''") + "'"
}

// maxIndexedDims is the most dimensions pgvector's HNSW index takes for
// the type vector.
const maxIndexedDims = 2000

// vectorIndex, on the leader, makes the HNSW index of a model's
// embeddings of a size, once a process: the expression the semantic
// search orders by, for that model and size alone (db#6). It is made
// concurrently, so the embeddings are written meanwhile. One that cannot
// be made (no HNSW in an old pgvector, more than 2,000 dimensions) is
// logged once, and the search reads every embedding of the model.
func (x *PGIndex) vectorIndex(ctx context.Context, model string, dims int) {
	key := fmt.Sprintf("%s\x00%d", model, dims)
	x.feat.mu.Lock()
	if x.feat.vectors == nil {
		x.feat.vectors = map[string]bool{}
	}
	done := x.feat.vectors[key]
	x.feat.vectors[key] = true
	x.feat.mu.Unlock()
	if done || dims <= 0 {
		return
	}
	if dims > maxIndexedDims {
		x.log.Info("the knowledge search's embeddings have more dimensions than an index takes; semantic search reads every embedding", "model", model, "dimensions", dims)
		return
	}
	name := "knowledge_embeddings_" + hashOf([]byte(key))[:16] + "_hnsw_idx"
	f := x.features(ctx)
	sql := fmt.Sprintf("CREATE INDEX CONCURRENTLY IF NOT EXISTS %s ON knowledge_embeddings USING hnsw ((embedding::%s(%d)) %s) WHERE model = %s AND dimensions = %d",
		name, f.vectorOp("vector"), dims, f.vectorOp("vector_cosine_ops"), sqlLiteral(model), dims)
	if err := x.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, sql)
		return err
	}); err != nil {
		x.log.Warn("the index of the knowledge search's embeddings could not be made; semantic search reads every embedding", "model", model, "dimensions", dims, "err", err)
	}
}

// unembeddedPassage is a passage to embed: its id and the text to embed,
// its document's title and heading, then its body.
type unembeddedPassage struct{ id, text string }

// embedCursor is where a pass of embeddings is in the index's order: the
// last passage it read, by its document's path and its position.
type embedCursor struct {
	path     string
	position int
}

// unembedded are passages after a cursor without an embedding by a
// model, in the index's order, with the cursor after them: a pass reads
// each passage once, not every passage at every batch (db#6).
func (x *PGIndex) unembedded(ctx context.Context, model string, after embedCursor, limit int) ([]unembeddedPassage, embedCursor, error) {
	var out []unembeddedPassage
	next := after
	err := x.d.Do(ctx, func(q db.Querier) error {
		out, next = out[:0], after
		rows, err := q.Query(ctx, `SELECT p.knowledge_passage_id, d.path, p.position, d.title, d.heading, p.body FROM knowledge_passages p JOIN knowledge_documents d USING (knowledge_document_id)
				LEFT JOIN knowledge_embeddings e ON e.knowledge_passage_id = p.knowledge_passage_id AND e.model = $1
			WHERE e.knowledge_passage_id IS NULL AND (d.path, p.position) > ($3, $4) ORDER BY d.path, p.position LIMIT $2`, model, limit, after.path, after.position)
		if err != nil {
			return err
		}
		var id, path, title, heading, body string
		var pos int
		_, err = pgx.ForEachRow(rows, []any{&id, &path, &pos, &title, &heading, &body}, func() error {
			t := title
			if heading != "" && !strings.Contains(title, heading) {
				t += " › " + heading
			}
			out = append(out, unembeddedPassage{id: id, text: t + "\n\n" + body})
			next = embedCursor{path: path, position: pos}
			return nil
		})
		return err
	})
	return out, next, err
}

// storeEmbeddings keeps passages' embeddings by a model, in place of any
// they had; a passage deleted meanwhile (a Sync runs beside a pass,
// knowledge#6) is left out.
func (x *PGIndex) storeEmbeddings(ctx context.Context, model string, ids []string, vecs [][]float32) error {
	store := func() error {
		return x.d.Tx(ctx, func(tx pgx.Tx) error {
			b := &pgx.Batch{}
			for i, id := range ids {
				b.Queue(`INSERT INTO knowledge_embeddings (knowledge_passage_id, model, dimensions, embedding, embedded_at)
					SELECT $1, $2, $3, $4, now() WHERE EXISTS (SELECT 1 FROM knowledge_passages WHERE knowledge_passage_id = $1)
					ON CONFLICT (knowledge_passage_id) DO UPDATE SET model = excluded.model, dimensions = excluded.dimensions, embedding = excluded.embedding, embedded_at = excluded.embedded_at`,
					id, model, len(vecs[i]), vecs[i])
			}
			return tx.SendBatch(ctx, b).Close()
		})
	}
	err := store()
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23503" {
		// Deleted between the check and the commit: once more.
		err = store()
	}
	return err
}

// forgetEmbeddings deletes a model's embeddings.
func (x *PGIndex) forgetEmbeddings(ctx context.Context, model string) error {
	return x.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM knowledge_embeddings WHERE model = $1", model)
		return err
	})
}

// dimensionsOf is the size of a model's embeddings, 0 when it has none.
func (x *PGIndex) dimensionsOf(ctx context.Context, model string) (int, error) {
	n := 0
	err := x.d.Do(ctx, func(q db.Querier) error {
		err := q.QueryRow(ctx, "SELECT dimensions FROM knowledge_embeddings WHERE model = $1 LIMIT 1", model).Scan(&n)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return n, err
}

// embedded is how many passages have an embedding by a model.
func (x *PGIndex) embedded(ctx context.Context, model string) (int, error) {
	n := 0
	err := x.d.Do(ctx, func(q db.Querier) error {
		return q.QueryRow(ctx, "SELECT count(*) FROM knowledge_embeddings WHERE model = $1", model).Scan(&n)
	})
	return n, err
}
