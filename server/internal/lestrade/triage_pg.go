package lestrade

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
)

// The triages in the database (after M3): anomaly_triages, a row of each
// triage of an anomaly, anomaly_triage_outcomes, what people did since,
// and the dismissal's columns of metric_anomalies. A triage goes with its
// anomaly when the history is swept (ON DELETE CASCADE).

func errNoAnomaly(id string) error { return fmt.Errorf("there is no anomaly %q", id) }
func errNoTriage(id string) error  { return fmt.Errorf("there is no triage %q", id) }

const triageColumns = `t.anomaly_triage_id, t.alert_history_id, t.created_at, t.asked_at, t.answered_at, t.state, t.mode, t.verdict, t.reason_text,
	t.confidence, t.title, t.priority, t.model, t.ai_provider_name, t.cost_usd::float8, t.attempts_count, t.job_run_key, t.error_text, t.case_key,
	t.second_verdict, t.second_reason_text, t.second_model, t.second_ai_provider_name, t.second_error_text`

func scanTriage(r pgx.Row, more ...any) (Triage, error) {
	var t Triage
	var s SecondVerdict
	dest := []any{&t.ID, &t.Anomaly, &t.Created, &t.Asked, &t.Answered, &t.State, &t.Mode, &t.Verdict, &t.Reason, &t.Confidence, &t.Title, &t.Priority,
		&t.Model, &t.Provider, &t.CostUSD, &t.Attempts, &t.RunKey, &t.Error, &t.Case, &s.Verdict, &s.Reason, &s.Model, &s.Provider, &s.Error}
	if err := r.Scan(append(dest, more...)...); err != nil {
		return t, err
	}
	t.Created = t.Created.UTC()
	for _, p := range []**time.Time{&t.Asked, &t.Answered} {
		if *p != nil {
			v := (*p).UTC()
			*p = &v
		}
	}
	if s != (SecondVerdict{}) {
		t.Second = &s
	}
	return t, nil
}

// triages reads triages by a condition on t, with their outcomes, in the
// order given.
func (p *PG) triages(ctx context.Context, q db.Querier, where, order string, args ...any) ([]Triage, error) {
	rows, err := q.Query(ctx, `SELECT `+triageColumns+` FROM anomaly_triages t WHERE `+where+` ORDER BY `+order, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Triage, error) { return scanTriage(r) })
	if err != nil || len(list) == 0 {
		return list, err
	}
	return list, p.outcomesOf(ctx, q, list)
}

// outcomesOf fills in each triage's outcomes, the oldest first.
func (p *PG) outcomesOf(ctx context.Context, q db.Querier, list []Triage) error {
	ids := make([]string, len(list))
	at := map[string][]int{}
	for i, t := range list {
		ids[i] = t.ID
		at[t.ID] = append(at[t.ID], i)
	}
	rows, err := q.Query(ctx, `SELECT anomaly_triage_id, anomaly_triage_outcome_id, outcome_kind, is_overruled, given_by, given_at, case_key
		FROM anomaly_triage_outcomes WHERE anomaly_triage_id = ANY($1::uuid[]) ORDER BY given_at, anomaly_triage_outcome_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var o TriageOutcome
		if err := rows.Scan(&id, &o.ID, &o.Kind, &o.Overruled, &o.By, &o.At, &o.Case); err != nil {
			return err
		}
		o.At = o.At.UTC()
		for _, i := range at[id] {
			list[i].Outcomes = append(list[i].Outcomes, o)
		}
	}
	return rows.Err()
}

func (p *PG) AddTriage(ctx context.Context, t Triage) (Triage, error) {
	if !isID(t.Anomaly) {
		return Triage{}, errNoAnomaly(t.Anomaly)
	}
	if t.ID == "" {
		t.ID = db.NewID()
	}
	t.Created = t.Created.UTC()
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		var there bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM metric_anomalies WHERE alert_history_id = $1)`, t.Anomaly).Scan(&there); err != nil {
			return err
		}
		if !there {
			return errNoAnomaly(t.Anomaly)
		}
		_, err := tx.Exec(ctx, `INSERT INTO anomaly_triages (anomaly_triage_id, alert_history_id, created_at, state, mode) VALUES ($1, $2, $3, $4, $5)`,
			t.ID, t.Anomaly, t.Created, t.State, t.Mode)
		if err != nil {
			return err
		}
		return saveTriage(ctx, tx, t)
	})
	return t, err
}

// saveTriage writes what a triage may change.
func saveTriage(ctx context.Context, q db.Querier, t Triage) error {
	var s SecondVerdict
	if t.Second != nil {
		s = *t.Second
	}
	tag, err := q.Exec(ctx, `UPDATE anomaly_triages SET asked_at = $2, answered_at = $3, state = $4, mode = $5, verdict = $6, reason_text = $7, confidence = $8,
			title = $9, priority = $10, model = $11, ai_provider_name = $12, cost_usd = $13, attempts_count = $14, job_run_key = $15, error_text = $16, case_key = $17,
			second_verdict = $18, second_reason_text = $19, second_model = $20, second_ai_provider_name = $21, second_error_text = $22
		WHERE anomaly_triage_id = $1`,
		t.ID, nullTime(t.Asked), nullTime(t.Answered), t.State, t.Mode, t.Verdict, cut(t.Reason, 1000), t.Confidence, cut(t.Title, 200), t.Priority,
		t.Model, t.Provider, finite(t.CostUSD), t.Attempts, t.RunKey, cut(t.Error, 1000), t.Case, s.Verdict, cut(s.Reason, 1000), s.Model, s.Provider, cut(s.Error, 1000))
	if err == nil && tag.RowsAffected() == 0 {
		return errNoTriage(t.ID)
	}
	return err
}

func (p *PG) SaveTriage(ctx context.Context, t Triage) error {
	if !isID(t.ID) {
		return errNoTriage(t.ID)
	}
	return p.d.Do(ctx, func(q db.Querier) error { return saveTriage(ctx, q, t) })
}

func (p *PG) Triage(ctx context.Context, id string) (Triage, bool, error) {
	if !isID(id) {
		return Triage{}, false, nil
	}
	var list []Triage
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.triages(ctx, q, `t.anomaly_triage_id = $1`, `t.created_at`, id)
		return err
	})
	if err != nil || len(list) == 0 {
		return Triage{}, false, err
	}
	return list[0], true, nil
}

func (p *PG) TriagesOf(ctx context.Context, anomaly string) ([]Triage, error) {
	if !isID(anomaly) {
		return nil, nil
	}
	var list []Triage
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.triages(ctx, q, `t.alert_history_id = $1`, `t.created_at DESC, t.anomaly_triage_id DESC`, anomaly)
		return err
	})
	return list, err
}

func (p *PG) LatestTriages(ctx context.Context, anomalies []string) (map[string]Triage, error) {
	var ids []string
	for _, id := range anomalies {
		if isID(id) {
			ids = append(ids, id)
		}
	}
	out := map[string]Triage{}
	if len(ids) == 0 {
		return out, nil
	}
	err := p.d.Do(ctx, func(q db.Querier) error {
		list, err := p.triages(ctx, q, `t.anomaly_triage_id IN (SELECT DISTINCT ON (alert_history_id) anomaly_triage_id FROM anomaly_triages
			WHERE alert_history_id = ANY($1::uuid[]) ORDER BY alert_history_id, created_at DESC, anomaly_triage_id DESC)`, `t.created_at`, ids)
		for _, t := range list {
			out[t.Anomaly] = t
		}
		return err
	})
	return out, err
}

// objectArgs are an object as the history keeps it: a node in no namespace.
func objectArgs(obj firetest.Object) (kind, namespace, name string) {
	ns := obj.Namespace
	if obj.Kind == "Node" {
		ns = ""
	}
	return obj.Kind, ns, obj.Name
}

func (p *PG) TriagedSince(ctx context.Context, cluster, check string, obj firetest.Object, since time.Time) (bool, error) {
	kind, ns, name := objectArgs(obj)
	var done bool
	err := p.d.Do(ctx, func(q db.Querier) error {
		return q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM anomaly_triages t JOIN alert_history h ON h.alert_history_id = t.alert_history_id
			WHERE h.cluster_id = $1 AND h.alert_kind = 'anomaly' AND h.reason = $2 AND h.object_kind = $3 AND h.object_namespace = $4 AND h.object_name = $5
			AND t.created_at >= $6)`, cluster, check, kind, ns, name, since.UTC()).Scan(&done)
	})
	return done, err
}

func (p *PG) TriagesAsked(ctx context.Context, since time.Time) (int, error) {
	var n int
	err := p.d.Do(ctx, func(q db.Querier) error {
		return q.QueryRow(ctx, `SELECT count(*) FROM anomaly_triages WHERE created_at >= $1 AND state <> 'capped'`, since.UTC()).Scan(&n)
	})
	return n, err
}

func (p *PG) WaitingTriages(ctx context.Context, cluster string, stale time.Time) ([]Triage, error) {
	var list []Triage
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.triages(ctx, q, `t.alert_history_id IN (SELECT alert_history_id FROM alert_history WHERE cluster_id = $1 AND ended_at IS NULL AND alert_kind = 'anomaly')
			AND (t.state = 'waiting' OR t.state = 'asked' AND (t.asked_at IS NULL OR t.asked_at < $2))`, `t.created_at`, cluster, stale.UTC())
		return err
	})
	return list, err
}

func (p *PG) PastTriages(ctx context.Context, cluster, check string, obj firetest.Object, exclude string, limit int) ([]PastTriage, error) {
	kind, ns, name := objectArgs(obj)
	wk, wn := obj.WorkloadKind, obj.WorkloadName
	if w := workloadOf(obj); w != nil {
		wk, wn = w.Kind, w.Name
	}
	if !isID(exclude) {
		exclude = "00000000-0000-0000-0000-000000000000"
	}
	var out []PastTriage
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT `+triageColumns+`, h.object_kind, h.object_namespace, h.object_name, m.workload_kind, m.workload_name, m.node_name,
				h.began_at, h.message, m.dismissed_at, m.dismissed_by, m.dismissed_by_kind, m.dismissed_reason, m.dismissed_reason_kind
			FROM anomaly_triages t JOIN alert_history h ON h.alert_history_id = t.alert_history_id JOIN metric_anomalies m ON m.alert_history_id = t.alert_history_id
			WHERE h.cluster_id = $1 AND h.reason = $2 AND t.state = 'answered' AND t.alert_history_id <> $9::uuid
				AND (h.object_kind = $3 AND h.object_namespace = $4 AND h.object_name = $5
					OR $6 <> '' AND m.workload_kind = $6 AND m.workload_name = $7 AND h.object_namespace = $8)
			ORDER BY t.created_at DESC, t.anomaly_triage_id DESC LIMIT $10`, cluster, check, kind, ns, name, wk, wn, obj.Namespace, exclude, limit)
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (PastTriage, error) {
			var pt PastTriage
			var dAt *time.Time
			var d Dismissal
			t, err := scanTriage(r, &pt.Object.Kind, &pt.Object.Namespace, &pt.Object.Name, &pt.Object.WorkloadKind, &pt.Object.WorkloadName, &pt.Object.Node,
				&pt.Began, &pt.Sentence, &dAt, &d.By, &d.ByKind, &d.Reason, &d.ReasonKind)
			pt.Triage, pt.Began, pt.Object.Cluster = t, pt.Began.UTC(), cluster
			if dAt != nil {
				d.At = dAt.UTC()
				pt.Dismissed = &d
			}
			return pt, err
		})
		if err != nil || len(list) == 0 {
			out = list
			return err
		}
		ts := make([]Triage, len(list))
		for i := range list {
			ts[i] = list[i].Triage
		}
		if err := p.outcomesOf(ctx, q, ts); err != nil {
			return err
		}
		for i := range list {
			list[i].Triage = ts[i]
		}
		out = list
		return nil
	})
	return out, err
}

func (p *PG) PastDismissals(ctx context.Context, cluster, check string, obj firetest.Object, exclude string, limit int) ([]PastDismissal, error) {
	kind, ns, name := objectArgs(obj)
	wk, wn := obj.WorkloadKind, obj.WorkloadName
	if w := workloadOf(obj); w != nil {
		wk, wn = w.Kind, w.Name
	}
	if !isID(exclude) {
		exclude = "00000000-0000-0000-0000-000000000000"
	}
	var out []PastDismissal
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT h.object_kind, h.object_namespace, h.object_name, m.workload_kind, m.workload_name, m.node_name, h.began_at, h.message,
				m.dismissed_at, m.dismissed_by, m.dismissed_by_kind, m.dismissed_reason, m.dismissed_reason_kind
			FROM alert_history h JOIN metric_anomalies m ON m.alert_history_id = h.alert_history_id
			WHERE h.cluster_id = $1 AND h.alert_kind = 'anomaly' AND h.reason = $2 AND m.dismissed_at IS NOT NULL AND m.dismissed_by_kind = 'person'
				AND h.alert_history_id <> $9::uuid
				AND (h.object_kind = $3 AND h.object_namespace = $4 AND h.object_name = $5
					OR $6 <> '' AND m.workload_kind = $6 AND m.workload_name = $7 AND h.object_namespace = $8)
				AND NOT EXISTS (SELECT 1 FROM anomaly_triages t WHERE t.alert_history_id = h.alert_history_id AND t.state = 'answered')
			ORDER BY m.dismissed_at DESC, h.alert_history_id DESC LIMIT $10`, cluster, check, kind, ns, name, wk, wn, obj.Namespace, exclude, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PastDismissal, error) {
			var d PastDismissal
			err := r.Scan(&d.Object.Kind, &d.Object.Namespace, &d.Object.Name, &d.Object.WorkloadKind, &d.Object.WorkloadName, &d.Object.Node, &d.Began, &d.Sentence,
				&d.At, &d.By, &d.ByKind, &d.Reason, &d.ReasonKind)
			d.Began, d.At, d.Object.Cluster = d.Began.UTC(), d.At.UTC(), cluster
			return d, err
		})
		return err
	})
	return out, err
}

func (p *PG) TriagesOfCase(ctx context.Context, caseKey string) ([]Triage, error) {
	if caseKey == "" {
		return nil, nil
	}
	var list []Triage
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.triages(ctx, q, `t.case_key = $1`, `t.created_at`, caseKey)
		return err
	})
	return list, err
}

func (p *PG) AddOutcome(ctx context.Context, triage string, o TriageOutcome) error {
	if !isID(triage) {
		return errNoTriage(triage)
	}
	if o.ID == "" {
		o.ID = db.NewID()
	}
	return p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO anomaly_triage_outcomes (anomaly_triage_outcome_id, anomaly_triage_id, outcome_kind, is_overruled, given_by, given_at, case_key)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, o.ID, triage, o.Kind, o.Overruled, cut(o.By, 200), o.At.UTC(), o.Case)
		var fk interface{ SQLState() string }
		if errors.As(err, &fk) && fk.SQLState() == "23503" {
			return errNoTriage(triage)
		}
		return err
	})
}

func (p *PG) CountTriages(ctx context.Context, since time.Time) (TriageCounts, error) {
	var list []Triage
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.triages(ctx, q, `t.created_at >= $1`, `t.created_at`, since.UTC())
		return err
	})
	if err != nil {
		return TriageCounts{}, err
	}
	return countTriages(list), nil
}

func (p *PG) DismissAnomaly(ctx context.Context, id string, d Dismissal) (bool, error) {
	if !isID(id) {
		return false, nil
	}
	var done bool
	err := p.d.Do(ctx, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `UPDATE metric_anomalies SET dismissed_at = $2, dismissed_by = $3, dismissed_by_kind = $4, dismissed_reason = $5, dismissed_reason_kind = $6
			WHERE alert_history_id = $1 AND (dismissed_at IS NULL OR dismissed_by_kind = 'wiggins' AND $4 <> 'wiggins')`,
			id, d.At.UTC(), cut(d.By, 200), d.ByKind, cut(d.Reason, 1100), d.ReasonKind)
		done = err == nil && tag.RowsAffected() > 0
		return err
	})
	return done, err
}

func (p *PG) RestoreAnomaly(ctx context.Context, id string) (Dismissal, bool, error) {
	if !isID(id) {
		return Dismissal{}, false, nil
	}
	var d Dismissal
	var at *time.Time
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT dismissed_at, dismissed_by, dismissed_by_kind, dismissed_reason, dismissed_reason_kind FROM metric_anomalies WHERE alert_history_id = $1 FOR UPDATE`, id).
			Scan(&at, &d.By, &d.ByKind, &d.Reason, &d.ReasonKind)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && at == nil {
			at = nil
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE metric_anomalies SET dismissed_at = NULL, dismissed_by = '', dismissed_by_kind = '', dismissed_reason = '', dismissed_reason_kind = '' WHERE alert_history_id = $1`, id)
		return err
	})
	if err != nil || at == nil {
		return Dismissal{}, false, err
	}
	d.At = at.UTC()
	return d, true, nil
}
