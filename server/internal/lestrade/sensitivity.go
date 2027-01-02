package lestrade

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The general tests, adjusted from what people did with their
// anomalies (Phase 14 M4; docs/observability.md, Learning from cases,
// point 7) ---
//
// Where people dismissed most of what a check raised on a workload, the
// check is less sensitive there: a move is raised only when it is half as
// large again as the middle of those dismissed. Nothing is kept: it is
// worked out from the last 30 days at each look, so that Restore undoes a
// dismissal's part in it, and a workload is watched as any other again
// once its dismissals are 30 days old. It is shown in Administration ›
// Observability › Detection, and in the drawer of an anomaly of the check
// on that workload.
//
// It holds for the general tests of the steady lane only. A signature is
// never changed without a person; a trend to a limit, a leak, a constant
// that changed, and whatever is within a tenth of its limit are raised as
// before; and while an
// anomaly of the check is open on the workload the adjustment waits, so
// that it does not end that one. What was dismissed as a leak or a
// changed constant is not counted either, as it would change nothing.

const (
	// LessSensitiveWithin is how far back the anomalies are looked at.
	LessSensitiveWithin = 30 * 24 * time.Hour
	// LessSensitiveLeast is how many a person must have dismissed, and
	// LessSensitiveShare which part of all those confirmed they must be.
	LessSensitiveLeast = 3
	LessSensitiveShare = 0.75
	// LessSensitiveTimes is how many times the middle move of those
	// dismissed the next must be.
	LessSensitiveTimes = 1.5
)

// LessSensitive is a check made less sensitive on an object.
type LessSensitive struct {
	Cluster, Check, Metric string
	// Object is the workload, or the object itself when it has none.
	Object firetest.Object
	// Dismissed is how many of its Of confirmed anomalies people dismissed,
	// the last at Last.
	Dismissed, Of int
	Last          time.Time
	// Middle is the middle move of those dismissed, and Least the least
	// that is raised now.
	Middle, Least float64
	// Open says an anomaly of the check is open on it: the adjustment
	// waits for its end.
	Open bool
}

// Concerns says whether an anomaly is of the check on the object.
func (x LessSensitive) Concerns(a Anomaly) bool {
	return x.Cluster == a.Cluster && lessKey(x.Check, x.Metric, x.Object) == lessKey(a.Check, a.Finding.Metric, a.Object)
}

// lessKey is a check of a metric on an object: a signature's metrics are all
// of one check.
func lessKey(check, metric string, o firetest.Object) string {
	if w := workloadOf(o); w != nil {
		o = *w
	}
	return check + "\x00" + metric + "\x00" + o.Kind + "\x00" + o.Namespace + "\x00" + o.Name
}

// mostlyDismissed says whether the counts make a check less sensitive.
func mostlyDismissed(dismissed, of int) bool {
	return dismissed >= LessSensitiveLeast && float64(dismissed) >= LessSensitiveShare*float64(of)
}

func sortLess(out []LessSensitive) {
	slices.SortFunc(out, func(a, b LessSensitive) int {
		return cmp.Or(cmp.Compare(a.Check, b.Check), cmp.Compare(a.Metric, b.Metric), cmp.Compare(a.Object.Namespace, b.Object.Namespace),
			cmp.Compare(a.Object.Name, b.Object.Name), cmp.Compare(a.Object.Kind, b.Object.Kind))
	})
}

// lessSensitive are the adjustments of a cluster as of now; none when they
// cannot be read, so that everything is raised.
func (w *Watch) lessSensitive(ctx context.Context, cluster string, now time.Time) map[string]LessSensitive {
	store := w.triages()
	if store == nil {
		return nil
	}
	list, err := store.LessSensitive(ctx, cluster, now.Add(-LessSensitiveWithin))
	if err != nil {
		w.o.Logger.Warn("what people dismissed cannot be read: every check is as sensitive as usual", "cluster", cluster, "err", err)
		return nil
	}
	out := make(map[string]LessSensitive, len(list))
	for _, x := range list {
		out[lessKey(x.Check, x.Metric, x.Object)] = x
	}
	return out
}

// adjusts says whether a test is made less sensitive: of a leak or of a
// constant that changed, how far it moved is not what counts.
func adjusts(test string) bool {
	return test != stats.FindingLeak && test != stats.FindingConstantBreak
}

// leastHere is the least move a test raises on its input beyond the
// thresholds': 0 for none.
func (l *laneLook) leastHere(test string, in stats.Input) float64 {
	x, ok := l.less[lessKey(in.Check, in.Metric, in.Object)]
	if !ok || x.Open || !adjusts(test) {
		return 0
	}
	if n := len(in.Points); n > 0 && nearLimit(in.Points[n-1].V, in.Limit) {
		return 0
	}
	return x.Least
}

func (m *Memory) LessSensitive(_ context.Context, cluster string, since time.Time) ([]LessSensitive, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type group struct {
		x     LessSensitive
		moves []float64
	}
	by := map[string]*group{}
	for _, a := range m.anomalies {
		if a.Kind != AlertKindAnomaly || a.Cluster != cluster || !a.Confirmed || a.Began.Before(since) || !adjusts(a.Finding.Kind) {
			continue
		}
		k := lessKey(a.Check, a.Finding.Metric, a.Object)
		g := by[k]
		if g == nil {
			o := firetest.Object{Cluster: cluster, Kind: a.Object.Kind, Namespace: a.Object.Namespace, Name: a.Object.Name}
			if w := workloadOf(a.Object); w != nil {
				o.Kind, o.Namespace, o.Name = w.Kind, w.Namespace, w.Name
			}
			g = &group{x: LessSensitive{Cluster: cluster, Check: a.Check, Metric: a.Finding.Metric, Object: o}}
			by[k] = g
		}
		g.x.Of++
		g.x.Open = g.x.Open || a.Ended == nil
		if d := a.Dismissed; d != nil && d.ByKind == DismissedByPerson {
			g.x.Dismissed++
			g.x.Last = later(g.x.Last, d.At)
			g.moves = append(g.moves, math.Abs(a.Finding.Value-a.Finding.Baseline))
		}
	}
	out := []LessSensitive{}
	for _, g := range by {
		if mostlyDismissed(g.x.Dismissed, g.x.Of) {
			g.x.Middle = stats.Median(g.moves)
			g.x.Least = LessSensitiveTimes * g.x.Middle
			out = append(out, g.x)
		}
	}
	sortLess(out)
	return out, nil
}

func (p *PG) LessSensitive(ctx context.Context, cluster string, since time.Time) ([]LessSensitive, error) {
	out := []LessSensitive{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		out = out[:0]
		rows, err := q.Query(ctx, `SELECT x.reason, x.kind, x.namespace, x.name, x.metric_name, count(*), count(*) FILTER (WHERE x.is_dismissed),
				max(x.dismissed_at) FILTER (WHERE x.is_dismissed), percentile_cont(0.5) WITHIN GROUP (ORDER BY x.move) FILTER (WHERE x.is_dismissed), bool_or(x.is_open)
			FROM (SELECT h.reason, CASE WHEN m.workload_name <> '' THEN m.workload_kind ELSE h.object_kind END AS kind, h.object_namespace AS namespace,
					CASE WHEN m.workload_name <> '' THEN m.workload_name ELSE h.object_name END AS name, m.metric_name, m.dismissed_at,
					m.dismissed_at IS NOT NULL AND m.dismissed_by_kind = 'person' AS is_dismissed, abs(m.observed_value - m.baseline_value) AS move, h.ended_at IS NULL AS is_open
				FROM alert_history h JOIN metric_anomalies m ON m.alert_history_id = h.alert_history_id
				WHERE h.cluster_id = $1 AND h.alert_kind = 'anomaly' AND m.is_confirmed AND m.finding_kind NOT IN ('leak', 'constant-break') AND h.began_at >= $2) x
			GROUP BY x.reason, x.metric_name, x.kind, x.namespace, x.name
			HAVING count(*) FILTER (WHERE x.is_dismissed) >= $3`, cluster, since.UTC(), LessSensitiveLeast)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x := LessSensitive{Cluster: cluster}
			if err := rows.Scan(&x.Check, &x.Object.Kind, &x.Object.Namespace, &x.Object.Name, &x.Metric, &x.Of, &x.Dismissed, &x.Last, &x.Middle, &x.Open); err != nil {
				return err
			}
			if mostlyDismissed(x.Dismissed, x.Of) {
				x.Object.Cluster, x.Last, x.Least = cluster, x.Last.UTC(), LessSensitiveTimes*x.Middle
				out = append(out, x)
			}
		}
		return rows.Err()
	})
	sortLess(out)
	return out, err
}
