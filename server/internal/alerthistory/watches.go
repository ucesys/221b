package alerthistory

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/views"
)

// WatchGap is how long after the last look a stretch of watching goes on:
// a look that comes later begins a new one (HM-19).
const WatchGap = 2 * time.Minute

// BarFor is how long each bar of Home's last day is.
const BarFor = 30 * time.Minute

// Watch is an unbroken stretch in which the console looked at a cluster's
// alerts, a row of cluster_watches: Look moves Seen on.
type Watch struct {
	ID      string
	Cluster string
	Began   time.Time
	Seen    time.Time
}

// watched records a look in memory; m is locked.
func (m *Memory) watched(cluster string, at time.Time) {
	last := -1
	for i, w := range m.watches {
		if w.Cluster == cluster && (last < 0 || w.Seen.After(m.watches[last].Seen)) {
			last = i
		}
	}
	if last >= 0 && at.Sub(m.watches[last].Seen) <= WatchGap {
		m.watches[last].Seen = later(m.watches[last].Seen, at)
		return
	}
	m.watches = append(m.watches, Watch{ID: db.NewID(), Cluster: cluster, Began: at.UTC(), Seen: at.UTC()})
}

// watched records a look, in the look's own transaction, which holds the
// cluster's lock.
func watched(ctx context.Context, tx pgx.Tx, cluster string, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE cluster_watches SET seen_at = greatest(seen_at, $2) WHERE cluster_watch_id =
		(SELECT cluster_watch_id FROM cluster_watches WHERE cluster_id = $1 ORDER BY seen_at DESC, cluster_watch_id DESC LIMIT 1) AND seen_at >= $3`,
		cluster, at, at.Add(-WatchGap))
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO cluster_watches (cluster_watch_id, cluster_id, began_at, seen_at) VALUES ($1, $2, $3, $3)`, db.NewID(), cluster, at)
	return err
}

func byWatch(a, b Watch) int { return a.Began.Compare(b.Began) }

func (m *Memory) Watches(_ context.Context, clusters []string, from time.Time) ([]Watch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Watch{}
	for _, w := range m.watches {
		if slices.Contains(clusters, w.Cluster) && !w.Seen.Before(from) {
			out = append(out, w)
		}
	}
	slices.SortStableFunc(out, byWatch)
	return out, nil
}

func (p *PG) Watches(ctx context.Context, clusters []string, from time.Time) ([]Watch, error) {
	out := []Watch{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT cluster_watch_id, cluster_id, began_at, seen_at FROM cluster_watches
			WHERE cluster_id = ANY($1) AND seen_at >= $2 ORDER BY began_at, cluster_watch_id`, clustersOrNone(clusters), from.UTC())
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Watch, error) {
			var w Watch
			err := r.Scan(&w.ID, &w.Cluster, &w.Began, &w.Seen)
			w.Began, w.Seen = w.Began.UTC(), w.Seen.UTC()
			return w, err
		})
		if list != nil {
			out = list
		}
		return err
	})
	return out, err
}

func (m *Memory) WatchedSince(_ context.Context, clusters []string) (map[string]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]time.Time{}
	for _, w := range m.watches {
		if t, ok := out[w.Cluster]; slices.Contains(clusters, w.Cluster) && (!ok || w.Began.Before(t)) {
			out[w.Cluster] = w.Began
		}
	}
	return out, nil
}

func (p *PG) WatchedSince(ctx context.Context, clusters []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT cluster_id, min(began_at) FROM cluster_watches WHERE cluster_id = ANY($1) GROUP BY cluster_id`, clustersOrNone(clusters))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			var t time.Time
			if err := rows.Scan(&c, &t); err != nil {
				return err
			}
			out[c] = t.UTC()
		}
		return rows.Err()
	})
	return out, err
}

func (m *Memory) During(_ context.Context, clusters []string, from, to time.Time) ([]Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Alert{}
	for _, a := range m.rows {
		if slices.Contains(clusters, a.Cluster) && slices.Contains(Kinds, a.Kind) && a.Began.Before(to) && (a.Ended == nil || a.Ended.After(from)) {
			out = append(out, cloneAlert(a))
		}
	}
	slices.SortFunc(out, newest)
	return out, nil
}

func (p *PG) During(ctx context.Context, clusters []string, from, to time.Time) ([]Alert, error) {
	out := []Alert{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT `+columns+` FROM alert_history
			WHERE cluster_id = ANY($1) AND began_at < $3 AND (ended_at IS NULL OR ended_at > $2) AND alert_kind = ANY($4)
			ORDER BY began_at DESC, cluster_id, alert_kind, object_namespace, object_name, alert_history_id`, clustersOrNone(clusters), from.UTC(), to.UTC(), Kinds)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, scanAlert)
		if list != nil {
			out = list
		}
		return err
	})
	return out, err
}

// BarsFrom is when the bars of the day that ends now begin: 48 half hours,
// on the clock's half hours, the last one running to now.
func BarsFrom(now time.Time) time.Time {
	end := now.UTC().Truncate(BarFor)
	if end.Before(now) {
		end = end.Add(BarFor)
	}
	return end.Add(-24 * time.Hour)
}

// Bars is a letter for each half hour from a moment to now, the oldest
// first (HM-18, HM-19): e where an alert that is an error was on, w where a
// warning was and no error, o where the console was watching and saw
// neither, - where it watched less than half of the time and saw none.
//
// alerts and watches are one cluster's; since is when the console first
// recorded that it watches the cluster. An alert marks a half hour only
// where the console was watching: one left open while nothing looked says
// nothing of that time. Before since nothing was recorded, and an alert
// counts from its own times.
func Bars(alerts []Alert, watches []Watch, since, from, now time.Time) string {
	type span struct{ from, to time.Time }
	var on []span
	if since.IsZero() || since.After(from) {
		first := now
		if !since.IsZero() {
			first = since
		}
		on = append(on, span{from, first})
	}
	unrecorded := len(on)
	for _, w := range watches {
		end := w.Seen
		if age := now.Sub(end); age > 0 && age <= WatchGap {
			end = now
		}
		on = append(on, span{w.Began, end})
	}
	var out []byte
	for at := from; at.Before(now); at = at.Add(BarFor) {
		end := earlier(at.Add(BarFor), now)
		var seen time.Duration
		for _, s := range on[unrecorded:] {
			if d := earlier(s.to, end).Sub(later(s.from, at)); d > 0 {
				seen += d
			}
		}
		worst := 0
		for _, a := range alerts {
			rank := views.AlertRank(a.Severity)
			if rank <= worst {
				continue
			}
			until := now
			if a.Ended != nil {
				until = *a.Ended
			}
			for _, s := range on {
				lo, hi := later(later(a.Began, s.from), at), earlier(earlier(until, s.to), end)
				// An alert that ended as the half hour began is not of it.
				if lo.Before(end) && !hi.Before(lo) && (hi.After(at) || !a.Began.Before(at)) {
					worst = rank
					break
				}
			}
		}
		switch {
		case worst > 1:
			out = append(out, 'e')
		case worst == 1:
			out = append(out, 'w')
		case 2*seen >= end.Sub(at):
			out = append(out, 'o')
		default:
			out = append(out, '-')
		}
	}
	return string(out)
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
