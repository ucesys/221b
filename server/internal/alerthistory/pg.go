package alerthistory

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// PG is the history in the database, the table alert_history.
type PG struct{ d *db.DB }

// NewPG is the history kept in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

// sweepName is the sweep's lock (db.Sweep): one replica sweeps at a time.
const sweepName = "alert-history-retention"

const columns = `alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name, object_uid,
	severity, reason, message, is_from_pods, began_at, ended_at, seen_at`

func scanAlert(r pgx.CollectableRow) (Alert, error) {
	var a Alert
	err := r.Scan(&a.ID, &a.Cluster, &a.Kind, &a.ObjectKind, &a.Namespace, &a.Name, &a.UID,
		&a.Severity, &a.Reason, &a.Message, &a.FromPods, &a.Began, &a.Ended, &a.Seen)
	a.Began, a.Seen = a.Began.UTC(), a.Seen.UTC()
	if a.Ended != nil {
		end := a.Ended.UTC()
		a.Ended = &end
	}
	return a, err
}

func (p *PG) Look(ctx context.Context, cluster string, at time.Time, decide func(open []Alert) Changes) error {
	at = at.UTC()
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		// Looks at one cluster take turns: a replica that has just lost the
		// lead and the one that has just won it never record one alert
		// twice, and the unique index on the open alerts holds that too.
		if err := db.LockName(ctx, tx, "alert-history/"+cluster); err != nil {
			return err
		}
		if err := watched(ctx, tx, cluster, at); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+columns+` FROM alert_history
			WHERE cluster_id = $1 AND ended_at IS NULL AND alert_kind = ANY($2) ORDER BY began_at, alert_history_id`, cluster, Kinds)
		if err != nil {
			return err
		}
		open, err := pgx.CollectRows(rows, scanAlert)
		if err != nil {
			return err
		}
		c := decide(open)
		if len(c.End) > 0 {
			if _, err := tx.Exec(ctx, `UPDATE alert_history SET ended_at = greatest(began_at, $3), seen_at = greatest(seen_at, $3)
				WHERE cluster_id = $1 AND alert_history_id = ANY($2::uuid[]) AND ended_at IS NULL`, cluster, c.End, at); err != nil {
				return err
			}
		}
		for _, r := range c.Raise {
			if _, err := tx.Exec(ctx, `UPDATE alert_history SET severity = $3, reason = $4, message = $5, is_from_pods = $6
				WHERE cluster_id = $1 AND alert_history_id = $2 AND ended_at IS NULL`, cluster, r.ID, r.Severity, r.Reason, r.Message, r.FromPods); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE alert_history SET seen_at = greatest(seen_at, $2)
			WHERE cluster_id = $1 AND ended_at IS NULL AND alert_kind = ANY($3)`, cluster, at, Kinds); err != nil {
			return err
		}
		for _, b := range c.Begin {
			// An object with an open alert already keeps it (the unique
			// index alert_history_open).
			if _, err := tx.Exec(ctx, `INSERT INTO alert_history (`+columns+`)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULL, $12) ON CONFLICT DO NOTHING`,
				db.NewID(), cluster, b.Kind, b.ObjectKind, b.Namespace, b.Name, b.UID, b.Severity, b.Reason, b.Message, b.FromPods, at); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) Active(ctx context.Context, clusters []string, at time.Time) ([]Alert, error) {
	var out []Alert
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT `+columns+` FROM alert_history
			WHERE began_at <= $1 AND (ended_at IS NULL OR ended_at > $1) AND (cardinality($2::text[]) = 0 OR cluster_id = ANY($2))
				AND alert_kind = ANY($3)
			ORDER BY began_at DESC, cluster_id, alert_kind, object_namespace, object_name, alert_history_id`, at.UTC(), clustersOrNone(clusters), Kinds)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanAlert)
		return err
	})
	if out == nil && err == nil {
		out = []Alert{}
	}
	return out, err
}

func (p *PG) Between(ctx context.Context, cluster string, from, to time.Time) ([]Alert, error) {
	var out []Alert
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT `+columns+` FROM alert_history
			WHERE cluster_id = $1 AND began_at > $2 AND began_at <= $3 AND alert_kind = ANY($4)
			ORDER BY began_at, alert_kind, object_namespace, object_name, alert_history_id`, cluster, from.UTC(), to.UTC(), Kinds)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanAlert)
		return err
	})
	if out == nil && err == nil {
		out = []Alert{}
	}
	return out, err
}

// clustersOrNone is the list as an array the query takes: none is empty,
// never null.
func clustersOrNone(clusters []string) []string {
	if clusters == nil {
		return []string{}
	}
	return clusters
}

func (p *PG) Sweep(ctx context.Context, at, before time.Time) (int64, error) {
	var n int64
	_, err := p.d.Sweep(ctx, sweepName, func(ctx context.Context) error {
		return p.d.Tx(ctx, func(q pgx.Tx) error {
			tag, err := q.Exec(ctx, `DELETE FROM alert_history WHERE coalesce(ended_at, seen_at) < $1`, before.UTC())
			if err != nil {
				return err
			}
			n = tag.RowsAffected()
			if _, err := q.Exec(ctx, `DELETE FROM cluster_watches WHERE seen_at < $1`, before.UTC()); err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `DELETE FROM alert_history_sweeps WHERE swept_at < $1`, before.UTC()); err != nil {
				return err
			}
			_, err = q.Exec(ctx, `INSERT INTO alert_history_sweeps (alert_history_sweep_id, swept_at, swept_before, alerts_deleted) VALUES ($1, $2, $3, $4)`,
				db.NewID(), at.UTC(), before.UTC(), n)
			return err
		})
	})
	return n, err
}
