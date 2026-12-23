package alerthistory

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// --- What the history keeps now, for Administration › Observability ›
// History (MX-35, MX-36; the drawing AdminHistory) ---

// Kept is what the history holds now: how many alerts of each kind, of
// each cluster, the oldest of each, and since when the console keeps it.
type Kept struct {
	// Kinds are the kinds kept (Kinds, in order), each with its rows,
	// none left out.
	Kinds []KindKept `json:"kinds"`
	// Clusters are the clusters that have rows, by their id.
	Clusters []ClusterKept `json:"clusters"`
	// Oldest is when the oldest alert kept began; none for no row.
	Oldest *time.Time `json:"oldest,omitempty"`
	// Since is when the console began to keep the history: the upgrade
	// that made its table; none when it is not known.
	Since *time.Time `json:"since,omitempty"`
	// LastSweep is the newest daily sweep; none before the first.
	LastSweep *Sweep `json:"lastSweep,omitempty"`
}

// Sweep is one daily sweep: when it ran, what it deleted older than, and
// how many rows.
type Sweep struct {
	At      time.Time `json:"at"`
	Before  time.Time `json:"before"`
	Deleted int64     `json:"deleted"`
}

// KindKept is one kind's rows.
type KindKept struct {
	Kind   string     `json:"kind"`
	Rows   int64      `json:"rows"`
	Oldest *time.Time `json:"oldest,omitempty"`
}

// ClusterKept is one cluster's rows.
type ClusterKept struct {
	Cluster string    `json:"cluster"`
	Rows    int64     `json:"rows"`
	Oldest  time.Time `json:"oldest"`
}

// Since is the moment from which the history says all that was active: when
// it began to be kept or, after a sweep, the moment the sweep deleted what
// ended before; nil where neither is known. An alert active at an earlier
// moment may not be in it.
func (m *Memory) Since(context.Context) (*time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return wholeSince(m.since, m.swept), nil
}

func (p *PG) Since(ctx context.Context) (*time.Time, error) {
	var since *time.Time
	var swept *Sweep
	err := p.d.Do(ctx, func(q db.Querier) (err error) {
		since, swept, err = keptFrom(ctx, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	return wholeSince(since, swept), nil
}

func wholeSince(since *time.Time, swept *Sweep) *time.Time {
	out := since
	if swept != nil && (out == nil || swept.Before.After(*out)) {
		out = &swept.Before
	}
	if out == nil {
		return nil
	}
	t := *out
	return &t
}

// Keeper says what the history keeps; *PG and *Memory implement it.
type Keeper interface {
	Kept(ctx context.Context) (Kept, error)
	// Since is the moment from which the history says all that was active.
	Since(ctx context.Context) (*time.Time, error)
}

// kept puts the counts in order, every kind of Kinds there, then any
// other.
func kept(kinds map[string]KindKept, clusters []ClusterKept, since *time.Time) Kept {
	k := Kept{Kinds: []KindKept{}, Clusters: clusters, Since: since}
	if k.Clusters == nil {
		k.Clusters = []ClusterKept{}
	}
	for _, kind := range Kinds {
		kk := kinds[kind]
		kk.Kind = kind
		k.Kinds = append(k.Kinds, kk)
		delete(kinds, kind)
	}
	var rest []string
	for kind := range kinds {
		rest = append(rest, kind)
	}
	slices.Sort(rest)
	for _, kind := range rest {
		k.Kinds = append(k.Kinds, kinds[kind])
	}
	for _, kk := range k.Kinds {
		if kk.Oldest != nil && (k.Oldest == nil || kk.Oldest.Before(*k.Oldest)) {
			o := *kk.Oldest
			k.Oldest = &o
		}
	}
	slices.SortFunc(k.Clusters, func(a, b ClusterKept) int { return cmp.Compare(a.Cluster, b.Cluster) })
	return k
}

func (m *Memory) Kept(_ context.Context) (Kept, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kinds := map[string]KindKept{}
	by := map[string]ClusterKept{}
	for _, a := range m.rows {
		kk := kinds[a.Kind]
		kk.Kind = a.Kind
		kk.Rows++
		if kk.Oldest == nil || a.Began.Before(*kk.Oldest) {
			b := a.Began
			kk.Oldest = &b
		}
		kinds[a.Kind] = kk
		ck, ok := by[a.Cluster]
		if !ok || a.Began.Before(ck.Oldest) {
			ck.Oldest = a.Began
		}
		ck.Cluster = a.Cluster
		ck.Rows++
		by[a.Cluster] = ck
	}
	var clusters []ClusterKept
	for _, c := range by {
		clusters = append(clusters, c)
	}
	k := kept(kinds, clusters, m.since)
	if m.swept != nil {
		s := *m.swept
		k.LastSweep = &s
	}
	return k, nil
}

// historyStep is the name of the schema step that made alert_history, as
// schema_migrations keeps it: when it was applied is when the history
// began to be kept.
const historyStep = "alert_history"

func (p *PG) Kept(ctx context.Context) (Kept, error) {
	kinds := map[string]KindKept{}
	var clusters []ClusterKept
	var since *time.Time
	var swept *Sweep
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT alert_kind, count(*), min(began_at) FROM alert_history GROUP BY alert_kind`)
		if err != nil {
			return err
		}
		var kind string
		var n int64
		var oldest time.Time
		if _, err := pgx.ForEachRow(rows, []any{&kind, &n, &oldest}, func() error {
			o := oldest.UTC()
			kinds[kind] = KindKept{Kind: kind, Rows: n, Oldest: &o}
			return nil
		}); err != nil {
			return err
		}
		rows, err = q.Query(ctx, `SELECT cluster_id, count(*), min(began_at) FROM alert_history GROUP BY cluster_id`)
		if err != nil {
			return err
		}
		var cluster string
		if _, err := pgx.ForEachRow(rows, []any{&cluster, &n, &oldest}, func() error {
			clusters = append(clusters, ClusterKept{Cluster: cluster, Rows: n, Oldest: oldest.UTC()})
			return nil
		}); err != nil {
			return err
		}
		since, swept, err = keptFrom(ctx, q)
		return err
	})
	if err != nil {
		return Kept{}, err
	}
	k := kept(kinds, clusters, since)
	k.LastSweep = swept
	return k, nil
}

// keptFrom is when the history began to be kept and its last sweep, each
// nil where it is not known.
func keptFrom(ctx context.Context, q db.Querier) (since *time.Time, swept *Sweep, err error) {
	var at time.Time
	switch err := q.QueryRow(ctx, `SELECT applied_at FROM schema_migrations WHERE name = $1`, historyStep).Scan(&at); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, nil, err
	default:
		at = at.UTC()
		since = &at
	}
	var s Sweep
	switch err := q.QueryRow(ctx, `SELECT swept_at, swept_before, alerts_deleted FROM alert_history_sweeps ORDER BY swept_at DESC LIMIT 1`).Scan(&s.At, &s.Before, &s.Deleted); {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, nil, err
	default:
		s.At, s.Before = s.At.UTC(), s.Before.UTC()
		swept = &s
	}
	return since, swept, nil
}
