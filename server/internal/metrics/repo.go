package metrics

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// Repo keeps the metrics sources, one a cluster (ADR-162): the table
// metric_sources.
type Repo interface {
	// Get is a cluster's saved source; false when it has none.
	Get(ctx context.Context, cluster string) (Source, bool, error)
	// List is every saved source, by cluster.
	List(ctx context.Context) ([]Source, error)
	// Save writes a cluster's source over the version that was read (0:
	// there was none), and returns it as saved; ErrConflict when someone
	// saved it since. The last test is kept while the source reads from
	// the same place, and dropped when it does not.
	Save(ctx context.Context, s Source, version int) (Source, error)
	// Remove takes a cluster's source away; none is not an error.
	Remove(ctx context.Context, cluster string) error
	// NoteTest records the outcome of a test of the source as saved at
	// version; a source saved since keeps its own.
	NoteTest(ctx context.Context, cluster string, version int, t LastTest) error
}

// ErrConflict is a save over a version that is no longer the source's.
var ErrConflict = errors.New("someone else saved this cluster's metrics source in the meantime: open it again and redo your change")

// MemoryRepo keeps the sources in memory, for tests.
type MemoryRepo struct {
	mu   sync.Mutex
	rows map[string]Source
	now  func() time.Time
}

// NewMemoryRepo keeps the sources in memory.
func NewMemoryRepo() *MemoryRepo {
	return &MemoryRepo{rows: map[string]Source{}, now: time.Now}
}

func (m *MemoryRepo) Get(_ context.Context, cluster string) (Source, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[cluster]
	return copySource(s), ok, nil
}

func (m *MemoryRepo) List(context.Context) ([]Source, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Source, 0, len(m.rows))
	for _, s := range m.rows {
		out = append(out, copySource(s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cluster < out[j].Cluster })
	return out, nil
}

func (m *MemoryRepo) Save(_ context.Context, s Source, version int) (Source, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.rows[s.Cluster]
	if (ok && old.Version != version) || (!ok && version != 0) {
		return Source{}, ErrConflict
	}
	s.Test = nil
	if ok {
		s.ID, s.Created = old.ID, old.Created
		if SameReach(old, s) {
			s.Test = old.Test
		}
	} else {
		s.ID, s.Created = db.NewID(), m.now().UTC()
	}
	s.Version = version + 1
	m.rows[s.Cluster] = copySource(s)
	return copySource(s), nil
}

func (m *MemoryRepo) Remove(_ context.Context, cluster string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, cluster)
	return nil
}

func (m *MemoryRepo) NoteTest(_ context.Context, cluster string, version int, t LastTest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[cluster]
	if !ok || s.Version != version {
		return nil
	}
	s.Test = &t
	m.rows[cluster] = s
	return nil
}

func copySource(s Source) Source {
	if s.Test != nil {
		t := *s.Test
		s.Test = &t
	}
	return s
}

// PGRepo keeps the sources in the database: a row of metric_sources each.
type PGRepo struct{ d *db.DB }

// NewPGRepo keeps the sources in d.
func NewPGRepo(d *db.DB) *PGRepo { return &PGRepo{d: d} }

const sourceColumns = `metric_source_id, cluster_id, kind, namespace, service, port, path_prefix, address, coalesce(credential_id, ''),
	cluster_label, cluster_label_value, detected_stack, confirmed_by, confirmed_at, created_at, version,
	tested_at, tested_by, is_test_ok, test_failed_step, test_error, retention_seconds, scrape_interval_seconds`

func scanSource(row pgx.CollectableRow) (Source, error) {
	var s Source
	var confirmed, created, tested *time.Time
	var t LastTest
	err := row.Scan(&s.ID, &s.Cluster, &s.Kind, &s.Namespace, &s.Service, &s.Port, &s.PathPrefix, &s.Address, &s.Credential,
		&s.ClusterLabel, &s.ClusterValue, &s.Stack, &s.ConfirmedBy, &confirmed, &created, &s.Version,
		&tested, &t.By, &t.OK, &t.FailedStep, &t.Error, &t.RetentionSeconds, &t.ScrapeIntervalSeconds)
	if confirmed != nil {
		s.ConfirmedAt = confirmed.UTC()
	}
	if created != nil {
		s.Created = created.UTC()
	}
	if tested != nil {
		t.At = tested.UTC()
		s.Test = &t
	}
	return s, err
}

func (r *PGRepo) Get(ctx context.Context, cluster string) (Source, bool, error) {
	var out []Source
	err := r.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, "SELECT "+sourceColumns+" FROM metric_sources WHERE cluster_id = $1", cluster)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanSource)
		return err
	})
	if err != nil || len(out) == 0 {
		return Source{}, false, err
	}
	return out[0], true, nil
}

func (r *PGRepo) List(ctx context.Context) ([]Source, error) {
	var out []Source
	err := r.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, "SELECT "+sourceColumns+" FROM metric_sources ORDER BY cluster_id")
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanSource)
		return err
	})
	return out, err
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func nullText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (r *PGRepo) Save(ctx context.Context, s Source, version int) (Source, error) {
	var saved Source
	err := r.d.Tx(ctx, func(tx pgx.Tx) error {
		// What a source points at has its row, as everything that names a
		// cluster or a credential makes it (docs/data-model.md).
		if _, err := tx.Exec(ctx, "INSERT INTO clusters (cluster_id) VALUES ($1) ON CONFLICT (cluster_id) DO NOTHING", s.Cluster); err != nil {
			return err
		}
		if s.Credential != "" {
			if _, err := tx.Exec(ctx, "INSERT INTO credentials (credential_id) VALUES ($1) ON CONFLICT (credential_id) DO NOTHING", s.Credential); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, "SELECT "+sourceColumns+" FROM metric_sources WHERE cluster_id = $1 FOR UPDATE", s.Cluster)
		if err != nil {
			return err
		}
		old, err := pgx.CollectRows(rows, scanSource)
		if err != nil {
			return err
		}
		if (len(old) == 1 && old[0].Version != version) || (len(old) == 0 && version != 0) {
			return ErrConflict
		}
		args := []any{s.Cluster, s.Kind, s.Namespace, s.Service, s.Port, s.PathPrefix, s.Address, nullText(s.Credential),
			s.ClusterLabel, s.ClusterValue, s.Stack, s.ConfirmedBy, nullTime(s.ConfirmedAt)}
		if len(old) == 0 {
			_, err = tx.Exec(ctx, `INSERT INTO metric_sources (metric_source_id, cluster_id, kind, namespace, service, port, path_prefix, address, credential_id,
				cluster_label, cluster_label_value, detected_stack, confirmed_by, confirmed_at, created_at, version)
				VALUES ($14, $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, now(), 1)`, append(args, db.NewID())...)
		} else {
			// A source that reads from elsewhere has no test of its own yet.
			keep := SameReach(old[0], s)
			_, err = tx.Exec(ctx, `UPDATE metric_sources SET kind = $2, namespace = $3, service = $4, port = $5, path_prefix = $6, address = $7,
				credential_id = $8, cluster_label = $9, cluster_label_value = $10, detected_stack = $11, confirmed_by = $12, confirmed_at = $13,
				version = version + 1,
				tested_at = CASE WHEN $14 THEN tested_at END, tested_by = CASE WHEN $14 THEN tested_by ELSE '' END,
				is_test_ok = $14 AND is_test_ok, test_failed_step = CASE WHEN $14 THEN test_failed_step ELSE '' END,
				test_error = CASE WHEN $14 THEN test_error ELSE '' END,
				retention_seconds = CASE WHEN $14 THEN retention_seconds ELSE 0 END,
				scrape_interval_seconds = CASE WHEN $14 THEN scrape_interval_seconds ELSE 0 END
				WHERE cluster_id = $1`, append(args, keep)...)
		}
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, "SELECT "+sourceColumns+" FROM metric_sources WHERE cluster_id = $1", s.Cluster)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, scanSource)
		if err == nil && len(got) == 1 {
			saved = got[0]
		}
		return err
	})
	return saved, err
}

func (r *PGRepo) Remove(ctx context.Context, cluster string) error {
	return r.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, "DELETE FROM metric_sources WHERE cluster_id = $1", cluster)
		return err
	})
}

func (r *PGRepo) NoteTest(ctx context.Context, cluster string, version int, t LastTest) error {
	return r.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `UPDATE metric_sources SET tested_at = $3, tested_by = $4, is_test_ok = $5, test_failed_step = $6, test_error = $7,
			retention_seconds = $8, scrape_interval_seconds = $9 WHERE cluster_id = $1 AND version = $2`,
			cluster, version, nullTime(t.At), t.By, t.OK, t.FailedStep, t.Error, t.RetentionSeconds, t.ScrapeIntervalSeconds)
		return err
	})
}
