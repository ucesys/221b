package earlywarnings

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// Memory keeps the watched namespaces in memory, for tests; Sigs stands in
// for the signatures.
type Memory struct {
	mu   sync.Mutex
	rows map[string][]Namespace
	Sigs []SignatureChannels
}

// NewMemory keeps the watched namespaces in memory.
func NewMemory() *Memory { return &Memory{rows: map[string][]Namespace{}} }

func (m *Memory) Watched(context.Context) ([]Namespace, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	clusters := make([]string, 0, len(m.rows))
	for c := range m.rows {
		clusters = append(clusters, c)
	}
	sort.Strings(clusters)
	out := []Namespace{}
	for _, c := range clusters {
		out = append(out, m.rows[c]...)
	}
	return out, nil
}

func (m *Memory) SetWatched(_ context.Context, cluster string, names []string, by string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := m.rows[cluster]
	var next []Namespace
	for i, n := range names {
		ns := Namespace{Cluster: cluster, Name: n, Position: i, AddedAt: at.UTC(), AddedBy: by}
		if j := slices.IndexFunc(old, func(o Namespace) bool { return o.Name == n }); j >= 0 {
			ns.AddedAt, ns.AddedBy = old[j].AddedAt, old[j].AddedBy
		}
		next = append(next, ns)
	}
	if len(next) == 0 {
		delete(m.rows, cluster)
	} else {
		m.rows[cluster] = next
	}
	return nil
}

func (m *Memory) Signatures(context.Context) ([]SignatureChannels, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SignatureChannels, len(m.Sigs))
	for i, s := range m.Sigs {
		s.Channels = append([]string{}, s.Channels...)
		out[i] = s
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Check < out[j].Check })
	return out, nil
}

// PG keeps the watched namespaces in the database, a row each of
// observability_watched_namespaces, and reads the signatures' tables.
type PG struct{ d *db.DB }

// NewPG keeps the watched namespaces in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

func scanNamespace(row pgx.CollectableRow) (Namespace, error) {
	var n Namespace
	err := row.Scan(&n.Cluster, &n.Name, &n.Position, &n.AddedAt, &n.AddedBy)
	n.AddedAt = n.AddedAt.UTC()
	return n, err
}

func (p *PG) Watched(ctx context.Context) ([]Namespace, error) {
	out := []Namespace{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT cluster_id, namespace_name, position, added_at, added_by FROM observability_watched_namespaces
			ORDER BY cluster_id, position, namespace_name`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanNamespace)
		return err
	})
	return out, err
}

func (p *PG) SetWatched(ctx context.Context, cluster string, names []string, by string, at time.Time) error {
	if names == nil {
		names = []string{}
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		// Two saves of one cluster's list take turns.
		if err := db.LockName(ctx, tx, "observability_watched_namespaces/"+cluster); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM observability_watched_namespaces WHERE cluster_id = $1 AND NOT (namespace_name = ANY($2))", cluster, names); err != nil {
			return err
		}
		for i, n := range names {
			if _, err := tx.Exec(ctx, `INSERT INTO observability_watched_namespaces (cluster_id, namespace_name, position, added_at, added_by)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (cluster_id, namespace_name) DO UPDATE SET position = excluded.position`, cluster, n, i, at.UTC(), by); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) Signatures(ctx context.Context) ([]SignatureChannels, error) {
	out := []SignatureChannels{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT s.signature_id::text, s.check_name, s.state,
				coalesce(array_agg(c.notification_channel_id ORDER BY c.notification_channel_id) FILTER (WHERE c.notification_channel_id IS NOT NULL), '{}')
			FROM signatures s LEFT JOIN signature_version_channels c ON c.signature_version_id = s.live_signature_version_id
			WHERE s.state IN ('pilot', 'live')
			GROUP BY s.signature_id, s.check_name, s.state ORDER BY s.check_name`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (SignatureChannels, error) {
			var s SignatureChannels
			err := row.Scan(&s.SignatureID, &s.Check, &s.State, &s.Channels)
			return s, err
		})
		return err
	})
	return out, err
}
