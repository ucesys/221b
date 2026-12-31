package learning

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// PG keeps it in the database: case_fingerprints and
// case_fingerprint_shifts, metric_anomaly_similar_cases and
// capacity_findings. A fingerprint goes with its case, and what an anomaly
// resembled with either.
type PG struct{ d *db.DB }

// NewPG keeps it in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

func (p *PG) PutFingerprint(ctx context.Context, f Fingerprint) error {
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		var id string
		rows, err := tx.Query(ctx, `SELECT case_id FROM cases WHERE case_number = $1 FOR UPDATE`, f.Number)
		if err != nil {
			return err
		}
		if id, err = pgx.CollectOneRow(rows, pgx.RowTo[string]); err != nil {
			if err == pgx.ErrNoRows {
				return ErrNoCase
			}
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM case_fingerprints WHERE case_id = $1`, id); err != nil {
			return err
		}
		if len(f.Shifts) == 0 {
			return nil
		}
		key := db.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO case_fingerprints (case_fingerprint_id, case_id, cluster_id, object_kind, object_namespace, object_name,
				problem_began_at, window_from_at, window_to_at, measured_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			key, id, f.Cluster, f.Object.Kind, f.Object.Namespace, f.Object.Name, f.ProblemBegan.UTC(), f.From.UTC(), f.To.UTC(), f.Measured.UTC()); err != nil {
			return err
		}
		for i, s := range f.Shifts {
			if _, err := tx.Exec(ctx, `INSERT INTO case_fingerprint_shifts (case_fingerprint_id, position, check_name, metric_name, direction, began_at, size, value_before, value_after)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, key, i, s.Check, s.Metric, s.Direction, s.Began.UTC(), s.Size, s.Before, s.After); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) Fingerprints(ctx context.Context, kinds ...string) ([]Fingerprint, error) {
	var out []Fingerprint
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT c.case_number, f.cluster_id, f.object_kind, f.object_namespace, f.object_name, f.problem_began_at, f.window_from_at, f.window_to_at, f.measured_at,
				s.check_name, s.metric_name, s.direction, s.began_at, s.size, s.value_before, s.value_after
			FROM case_fingerprints f JOIN cases c ON c.case_id = f.case_id JOIN case_fingerprint_shifts s ON s.case_fingerprint_id = f.case_fingerprint_id
			WHERE f.object_kind = ANY($1) ORDER BY c.case_number DESC, s.position`, kinds)
		if err != nil {
			return err
		}
		out = nil
		var f Fingerprint
		var s Shift
		_, err = pgx.ForEachRow(rows, []any{&f.Number, &f.Cluster, &f.Object.Kind, &f.Object.Namespace, &f.Object.Name, &f.ProblemBegan, &f.From, &f.To, &f.Measured,
			&s.Check, &s.Metric, &s.Direction, &s.Began, &s.Size, &s.Before, &s.After}, func() error {
			s.Began = s.Began.UTC()
			if n := len(out); n == 0 || out[n-1].Number != f.Number {
				x := f
				x.Object.Cluster, x.Shifts = f.Cluster, nil
				x.ProblemBegan, x.From, x.To, x.Measured = f.ProblemBegan.UTC(), f.From.UTC(), f.To.UTC(), f.Measured.UTC()
				out = append(out, x)
			}
			l := &out[len(out)-1]
			l.Shifts = append(l.Shifts, s)
			return nil
		})
		return err
	})
	return out, err
}

func (p *PG) SetSimilar(ctx context.Context, anomaly string, list []Similar) error {
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM metric_anomaly_similar_cases WHERE alert_history_id = $1`, anomaly); err != nil {
			return err
		}
		for i, s := range list {
			// A case deleted meanwhile is none.
			if _, err := tx.Exec(ctx, `INSERT INTO metric_anomaly_similar_cases (alert_history_id, case_id, position, score, shared_check_names, compared_at)
				SELECT $1, c.case_id, $3, $4, $5, $6 FROM cases c WHERE c.case_number = $2`, anomaly, s.Number, i, s.Score, s.Shared, s.Compared.UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) SimilarOf(ctx context.Context, anomaly string) ([]Similar, error) {
	var out []Similar
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT c.case_number, s.score, s.shared_check_names, s.compared_at
			FROM metric_anomaly_similar_cases s JOIN cases c ON c.case_id = s.case_id WHERE s.alert_history_id = $1 ORDER BY s.position`, anomaly)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Similar, error) {
			var s Similar
			err := r.Scan(&s.Number, &s.Score, &s.Shared, &s.Compared)
			s.Compared = s.Compared.UTC()
			return s, err
		})
		return err
	})
	return out, err
}

func (p *PG) ReplaceCapacity(ctx context.Context, cluster string, list []CapacityFinding) error {
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM capacity_findings WHERE cluster_id = $1`, cluster); err != nil {
			return err
		}
		for _, f := range list {
			var slope *float64
			var from, to *time.Time
			if f.Kind == CapacityTrend {
				a, b := f.From.UTC(), f.To.UTC()
				slope, from, to = &f.PerHour, &a, &b
			}
			if _, err := tx.Exec(ctx, `INSERT INTO capacity_findings (capacity_finding_id, cluster_id, finding_kind, object_kind, object_namespace, object_name, check_name,
					value_now, value_against, unit_name, slope_per_hour, arrives_from_at, arrives_to_at, detail, window_from_at, window_to_at, run_key, found_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18)`,
				db.NewID(), cluster, f.Kind, f.Object.Kind, f.Object.Namespace, f.Object.Name, f.Check, f.Now, f.Against, f.Unit, slope, from, to, f.Detail,
				f.WindowFrom.UTC(), f.WindowTo.UTC(), f.RunKey, f.Found.UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) Capacity(ctx context.Context, clusters []string) ([]CapacityFinding, error) {
	var out []CapacityFinding
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT cluster_id, finding_kind, object_kind, object_namespace, object_name, check_name, value_now, value_against, unit_name,
				slope_per_hour, arrives_from_at, arrives_to_at, detail, window_from_at, window_to_at, run_key, found_at
			FROM capacity_findings WHERE cluster_id = ANY($1)`, clusters)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (CapacityFinding, error) {
			var f CapacityFinding
			var slope *float64
			var from, to *time.Time
			err := r.Scan(&f.Cluster, &f.Kind, &f.Object.Kind, &f.Object.Namespace, &f.Object.Name, &f.Check, &f.Now, &f.Against, &f.Unit,
				&slope, &from, &to, &f.Detail, &f.WindowFrom, &f.WindowTo, &f.RunKey, &f.Found)
			f.Object.Cluster = f.Cluster
			if slope != nil && from != nil && to != nil {
				f.PerHour, f.From, f.To = *slope, from.UTC(), to.UTC()
			}
			f.WindowFrom, f.WindowTo, f.Found = f.WindowFrom.UTC(), f.WindowTo.UTC(), f.Found.UTC()
			return f, err
		})
		return err
	})
	slices.SortStableFunc(out, inOrder)
	return out, err
}
