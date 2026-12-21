package lestrade

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// The anomalies and trends in the database: alert_history's rows of kind
// anomaly and trend, their rows of metric_anomalies,
// metric_anomaly_deliveries, and metric_anomaly_points (MX-52). The verdict on a metric is read from
// metric_verdicts by its key, and a channel's name from
// notification_channels; neither is written here.

const anomalyColumns = `h.alert_history_id, h.cluster_id, h.alert_kind, h.object_kind, h.object_namespace, h.object_name, h.object_uid, h.severity,
	h.reason, h.message, h.began_at, h.ended_at, h.seen_at, coalesce(a.series_profile_id::text, ''), coalesce(a.metric_verdict_id::text, ''),
	a.check_name, a.finding_kind, a.metric_name, a.series_query, a.workload_kind, a.workload_name, a.node_name, a.profile_kind,
	a.onset_at, a.window_start_at, a.window_end_at, a.detail_text, a.basis_text, a.observed_value, a.baseline_value,
	a.slope_per_hour, a.slope_low_per_hour, a.slope_high_per_hour, a.limit_value, a.limit_text, a.is_limit_below, a.arrives_from_at, a.arrives_to_at,
	a.peers_count, a.peers_showing_count, a.peers_words, a.change_kind, a.change_ref, a.change_words,
	a.is_confirmed, a.confirmed_at, a.confirmed_by, a.looks_count, a.case_key, a.is_case_joined, a.diagnosis_started_at, a.ended_reason,
	a.dismissed_at, a.dismissed_by, a.dismissed_by_kind, a.dismissed_reason, a.dismissed_reason_kind, a.anomaly_number, a.risk_level, a.risk_reason_text, a.risk_peak_level,
	a.usual_low_value, a.usual_high_value,
	a.leak_stage, a.leak_climb_seconds, a.leak_restarts_count, a.leak_ceiling_value, a.leak_pods_count, a.leak_pods_of_count, a.leak_is_following_vcpu,
	a.together_metric, a.together_change, a.together_is_same, coalesce(a.event_alert_history_id::text, ''),
	v.metric_verdict_id, coalesce(v.metric_name, ''), coalesce(v.metric_type, ''), coalesce(v.help_text, ''), coalesce(v.state, ''),
	coalesce(v.reason_text, ''), coalesce(v.first_cluster_id, ''), v.first_seen_at, coalesce(v.breaks_count, 0), v.asked_at, v.answered_at,
	coalesce(v.job_run_key, ''), coalesce(v.error_text, '')`

const anomalyFrom = ` FROM alert_history h JOIN metric_anomalies a ON a.alert_history_id = h.alert_history_id
	LEFT JOIN metric_verdicts v ON v.metric_verdict_id = a.metric_verdict_id`

func scanAnomaly(r pgx.CollectableRow) (Anomaly, error) {
	var x Anomaly
	f := &x.Finding
	var low, high, slope, limit *float64
	var limitText string
	var below bool
	var arrFrom, arrTo *time.Time
	var peers, showing int
	var peersWords string
	var vID *string
	var v verdicts.Verdict
	var vSeen *time.Time
	var dismissedAt *time.Time
	var dis Dismissal
	var usualLow, usualHigh *float64
	var leak stats.Leak
	var climb int64
	var ceiling *float64
	var together stats.Together
	var togetherChange *float64
	err := r.Scan(&x.ID, &x.Cluster, &x.Kind, &x.Object.Kind, &x.Object.Namespace, &x.Object.Name, &x.ObjectUID, &x.Severity,
		&x.Check, &x.Sentence, &x.Began, &x.Ended, &x.Seen, &x.ProfileID, &x.VerdictID,
		&f.Check, &f.Kind, &f.Metric, &f.Query, &x.Object.WorkloadKind, &x.Object.WorkloadName, &x.Object.Node, &f.Profile,
		&f.Onset, &f.Window.From, &f.Window.To, &f.Detail, &f.Basis, &f.Value, &f.Baseline,
		&slope, &low, &high, &limit, &limitText, &below, &arrFrom, &arrTo,
		&peers, &showing, &peersWords, &x.ChangeKind, &x.ChangeRef, &f.CoincidesWith,
		&x.Confirmed, &x.ConfirmedAt, &x.ConfirmedBy, &x.Looks, &x.Case, &x.CaseJoined, &x.DiagnosisStarted, &x.EndedReason,
		&dismissedAt, &dis.By, &dis.ByKind, &dis.Reason, &dis.ReasonKind, &x.Number, &x.Risk.Level, &x.Risk.Reason, &x.PeakRisk,
		&usualLow, &usualHigh,
		&leak.Stage, &climb, &leak.Restarts, &ceiling, &leak.Pods, &leak.PodsOf, &leak.FollowsVCPU,
		&together.Other, &togetherChange, &together.Same, &x.Event,
		&vID, &v.Metric, &v.Type, &v.Help, &v.State, &v.Reason, &v.FirstCluster, &vSeen, &v.Breaks, &v.AskedAt, &v.AnsweredAt, &v.RunKey, &v.Error)
	if err != nil {
		return x, err
	}
	x.Object.Cluster = x.Cluster
	x.Began, x.Seen = x.Began.UTC(), x.Seen.UTC()
	if usualLow != nil && usualHigh != nil {
		x.Usual = &Usual{Low: *usualLow, High: *usualHigh}
	}
	if dismissedAt != nil {
		dis.At = dismissedAt.UTC()
		x.Dismissed = &dis
	}
	f.Onset, f.Window.From, f.Window.To = f.Onset.UTC(), f.Window.From.UTC(), f.Window.To.UTC()
	for _, p := range []**time.Time{&x.Ended, &x.ConfirmedAt, &x.DiagnosisStarted, &v.AskedAt, &v.AnsweredAt, &arrFrom, &arrTo} {
		if *p != nil {
			t := (*p).UTC()
			*p = &t
		}
	}
	if slope != nil {
		f.Slope = &stats.Slope{PerHour: *slope}
		if low != nil {
			f.Slope.Low = *low
		}
		if high != nil {
			f.Slope.High = *high
		}
	}
	if limit != nil {
		f.Limit = &stats.Limit{Value: *limit, Text: limitText, Below: below}
	}
	if arrFrom != nil && arrTo != nil {
		f.Arrives = &stats.Span{From: *arrFrom, To: *arrTo}
	}
	if peers > 0 || showing > 0 || peersWords != "" {
		f.Peers = &stats.Peers{Of: peers, Showing: showing, Words: peersWords}
	}
	if leak.Stage != "" || leak.PodsOf > 0 {
		leak.ClimbFor = time.Duration(climb) * time.Second
		if ceiling != nil {
			leak.Ceiling = *ceiling
		}
		f.Leak = &leak
	}
	if together.Other != "" {
		if togetherChange != nil {
			together.Change = *togetherChange
		}
		f.Together = &together
	}
	f.Object, f.Severity = x.Object, x.Severity
	if vID != nil {
		v.ID = *vID
		if vSeen != nil {
			v.FirstSeen = vSeen.UTC()
		}
		x.Verdict = &v
	}
	return x, nil
}

// anomalies reads anomalies by a condition on h and a, with what they told
// and their points.
func (p *PG) anomalies(ctx context.Context, q db.Querier, where string, args ...any) ([]Anomaly, error) {
	rows, err := q.Query(ctx, `SELECT `+anomalyColumns+anomalyFrom+` WHERE h.alert_kind IN ('anomaly', 'trend') AND `+where+`
		ORDER BY h.began_at DESC, h.alert_history_id`, args...)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, scanAnomaly)
	if err != nil || len(list) == 0 {
		return list, err
	}
	ids := make([]string, len(list))
	at := map[string]int{}
	for i, a := range list {
		ids[i], at[a.ID] = a.ID, i
	}
	rows, err = q.Query(ctx, `SELECT d.alert_history_id, d.notification_channel_id, coalesce(c.name, ''), d.delivered_at, d.error_text
		FROM metric_anomaly_deliveries d LEFT JOIN notification_channels c ON c.notification_channel_id = d.notification_channel_id
		WHERE d.alert_history_id = ANY($1::uuid[]) ORDER BY d.alert_history_id, d.notification_channel_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var t Told
		if err := rows.Scan(&id, &t.ChannelID, &t.Name, &t.At, &t.Error); err != nil {
			return nil, err
		}
		t.At = t.At.UTC()
		list[at[id]].Told = append(list[at[id]].Told, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// Their points, in time order (metric_anomaly_points_sampled).
	rows, err = q.Query(ctx, `SELECT alert_history_id, sampled_at, value FROM metric_anomaly_points
		WHERE alert_history_id = ANY($1::uuid[]) ORDER BY alert_history_id, sampled_at`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var pt metrics.Point
		if err := rows.Scan(&id, &pt.T, &pt.V); err != nil {
			return nil, err
		}
		pt.T = pt.T.UTC()
		list[at[id]].Points = append(list[at[id]].Points, pt)
	}
	return list, rows.Err()
}

func (p *PG) Anomalies(ctx context.Context, q AnomalyQuery) ([]Anomaly, error) {
	var out []Anomaly
	err := p.d.Do(ctx, func(dq db.Querier) error {
		clusters := q.Clusters
		if clusters == nil {
			clusters = []string{}
		}
		at := q.At.UTC()
		// An anomaly rated high stays until a person dismisses it, however
		// long ago it ended (MX-70): keep says which.
		list, err := p.anomalies(ctx, dq, `(cardinality($1::text[]) = 0 OR h.cluster_id = ANY($1)) AND h.began_at <= $2 AND h.began_at > $3
			AND (h.ended_at IS NULL OR h.ended_at > $4 OR (h.alert_kind = 'anomaly' AND a.risk_peak_level = 'high'
				AND (a.dismissed_at IS NULL OR a.dismissed_at > $2 OR a.dismissed_by_kind = 'wiggins')))`, clusters, at, at.Add(-maxAge), at.Add(-Within))
		if err != nil {
			return err
		}
		for _, a := range list {
			if q.keep(a) {
				out = append(out, asOfAnomaly(a, q.At))
			}
		}
		return nil
	})
	slices.SortFunc(out, newestAnomalyFirst)
	if len(out) > maxWarnings {
		out = out[:maxWarnings]
	}
	return out, err
}

func (p *PG) Anomaly(ctx context.Context, id string) (Anomaly, bool, error) {
	if !isID(id) {
		return Anomaly{}, false, nil
	}
	var list []Anomaly
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.anomalies(ctx, q, `h.alert_history_id = $1::uuid`, id)
		return err
	})
	if err != nil || len(list) == 0 {
		return Anomaly{}, false, err
	}
	return list[0], true, nil
}

func (p *PG) EndAnomaly(ctx context.Context, id string, at time.Time, reason string) (bool, error) {
	if !endReason(reason) {
		return false, fmt.Errorf("%q is no reason an anomaly ends", reason)
	}
	if !isID(id) {
		return false, nil
	}
	ended := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE alert_history SET ended_at = greatest(began_at, $2), seen_at = greatest(seen_at, $2)
			WHERE alert_history_id = $1 AND ended_at IS NULL AND alert_kind IN ('anomaly', 'trend')`, id, at.UTC())
		if err != nil {
			return err
		}
		if ended = tag.RowsAffected() > 0; !ended {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE metric_anomalies SET ended_reason = $2 WHERE alert_history_id = $1`, id, reason)
		return err
	})
	return ended, err
}

func (p *PG) Between(ctx context.Context, cluster string, objs []firetest.Object, from, to time.Time) ([]Anomaly, error) {
	var list []Anomaly
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.anomalies(ctx, q, `h.cluster_id = $1 AND h.began_at <= $3 AND (h.ended_at IS NULL OR h.ended_at >= $2)`, cluster, from.UTC(), to.UTC())
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []Anomaly
	for _, a := range list {
		if len(objs) == 0 || slices.ContainsFunc(objs, func(o firetest.Object) bool { return related(o, a.Object) }) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b Anomaly) int { return a.Began.Compare(b.Began) })
	return out, nil
}

func (p *PG) EndedSince(ctx context.Context, cluster string, since time.Time) ([]Anomaly, error) {
	var out []Anomaly
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = p.anomalies(ctx, q, `h.cluster_id = $1 AND h.ended_at >= $2`, cluster, since.UTC())
		return err
	})
	slices.SortFunc(out, latestEndFirst)
	return out, err
}

// EventAnomalies are the anomalies of a cluster event, the first raised
// first (MX-64): those that keep its ID, the first among them.
func (p *PG) EventAnomalies(ctx context.Context, event string) ([]Anomaly, error) {
	if !isID(event) {
		return nil, nil
	}
	var out []Anomaly
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = p.anomalies(ctx, q, `a.event_alert_history_id = $1::uuid`, event)
		return err
	})
	slices.SortFunc(out, func(a, b Anomaly) int { return a.Began.Compare(b.Began) })
	return out, err
}

func (p *PG) SetAnomalyEvent(ctx context.Context, id, event string) error {
	if !isID(id) || event != "" && !isID(event) {
		return fmt.Errorf("%q or %q is no anomaly", id, event)
	}
	return p.exec(ctx, `UPDATE metric_anomalies SET event_alert_history_id = $2 WHERE alert_history_id = $1`, id, orNil(event))
}

func (p *PG) OpenAnomalies(ctx context.Context, cluster string) ([]Anomaly, error) {
	var out []Anomaly
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = p.anomalies(ctx, q, `h.cluster_id = $1 AND h.ended_at IS NULL`, cluster)
		return err
	})
	slices.SortFunc(out, func(a, b Anomaly) int { return a.Began.Compare(b.Began) })
	return out, err
}

func nullable(v float64, ok bool) *float64 {
	if !ok {
		return nil
	}
	return &v
}

func nullTime(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

func orNil(id string) *string {
	if id == "" {
		return nil
	}
	return &id
}

// window is a finding's window, never ending before it began.
func window(f stats.Finding, began time.Time) (time.Time, time.Time) {
	from, to := f.Window.From, f.Window.To
	if from.IsZero() {
		from = began
	}
	if to.Before(from) {
		to = from
	}
	return from.UTC(), to.UTC()
}

// findingColumns are a finding's leak (MX-63), its other metric's move
// (MX-61) and its peers as metric_anomalies keeps them: each empty for none.
type findingColumns struct {
	stage          string
	climb          int64
	restarts       int
	ceiling        *float64
	pods, podsOf   int
	follows        bool
	other          string
	change         *float64
	same           bool
	peers, showing int
	peersWords     string
}

// columnsOf are a finding's leak, the other metric's move (MX-61) and its
// peers, as the columns take them.
func columnsOf(f stats.Finding) findingColumns {
	var c findingColumns
	if l := f.Leak; l != nil {
		c.stage, c.climb, c.restarts = l.Stage, int64(max(l.ClimbFor, 0)/time.Second), max(l.Restarts, 0)
		if l.Ceiling != 0 {
			c.ceiling = nullable(finite(l.Ceiling), true)
		}
		c.pods, c.podsOf, c.follows = max(l.Pods, 0), max(l.PodsOf, 0), l.FollowsVCPU
	}
	if t := f.Together; t != nil {
		c.other, c.change, c.same = t.Other, nullable(finite(t.Change), true), t.Same
	}
	if f.Peers != nil {
		c.peers, c.showing, c.peersWords = max(f.Peers.Of, 0), max(f.Peers.Showing, 0), f.Peers.Words
	}
	return c
}

func (p *PG) RaiseAnomaly(ctx context.Context, a Anomaly) (Anomaly, bool, error) {
	if a.Kind != AlertKindAnomaly && a.Kind != AlertKindTrend {
		return Anomaly{}, false, fmt.Errorf("%q is no kind of anomaly", a.Kind)
	}
	if a.ID == "" {
		a.ID = db.NewID()
	}
	f := a.Finding
	ns := a.Object.Namespace
	if a.Object.Kind == "Node" {
		ns = ""
	}
	var slope, low, high *float64
	if f.Slope != nil {
		slope, low, high = nullable(f.Slope.PerHour, true), nullable(f.Slope.Low, true), nullable(f.Slope.High, true)
	}
	var limit *float64
	limitText, below := "", false
	if f.Limit != nil {
		limit, limitText, below = nullable(f.Limit.Value, true), f.Limit.Text, f.Limit.Below
	}
	var arrFrom, arrTo *time.Time
	if f.Arrives != nil {
		arrFrom, arrTo = nullTime(&f.Arrives.From), nullTime(&f.Arrives.To)
	}
	c := columnsOf(f)
	from, to := window(f, a.Began)
	onset := f.Onset
	if onset.IsZero() {
		onset = a.Began
	}
	created := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name,
			object_uid, severity, reason, message, is_from_pods, began_at, seen_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, false, $11, $12)
			ON CONFLICT (cluster_id, alert_kind, reason, object_kind, object_namespace, object_name)
				WHERE ended_at IS NULL AND alert_kind IN ('anomaly', 'trend') DO NOTHING`,
			a.ID, a.Cluster, a.Kind, a.Object.Kind, ns, a.Object.Name, a.ObjectUID, a.Severity, a.Check, cut(a.Sentence, 500),
			a.Began.UTC(), later(a.Seen, a.Began).UTC())
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		created = true
		_, err = tx.Exec(ctx, `INSERT INTO metric_anomalies (alert_history_id, series_profile_id, metric_verdict_id, check_name, finding_kind,
			metric_name, series_query, workload_kind, workload_name, node_name, profile_kind, onset_at, window_start_at, window_end_at,
			detail_text, basis_text, observed_value, baseline_value, slope_per_hour, slope_low_per_hour, slope_high_per_hour, limit_value,
			limit_text, is_limit_below, arrives_from_at, arrives_to_at, peers_count, peers_showing_count, peers_words, change_kind, change_ref,
			change_words, is_confirmed, confirmed_at, confirmed_by, looks_count, case_key, is_case_joined, diagnosis_started_at, ended_reason,
			risk_level, risk_reason_text, leak_stage, leak_climb_seconds, leak_restarts_count, leak_ceiling_value, leak_pods_count,
			leak_pods_of_count, leak_is_following_vcpu, together_metric, together_change, together_is_same, event_alert_history_id, risk_peak_level)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26,
			$27, $28, $29, $30, $31, $32, $33, $34, $35, $36, $37, $38, $39, '', $40, $41, $42, $43, $44, $45, $46, $47, $48, $49, $50, $51, $52, $40)`,
			a.ID, orNil(a.ProfileID), orNil(a.VerdictID), a.Check, f.Kind, f.Metric, f.Query, a.Object.WorkloadKind, a.Object.WorkloadName,
			a.Object.Node, f.Profile, onset.UTC(), from, to, f.Detail, f.Basis, finite(f.Value), finite(f.Baseline), slope, low, high, limit,
			limitText, below, arrFrom, arrTo, c.peers, c.showing, c.peersWords, a.ChangeKind, a.ChangeRef, f.CoincidesWith,
			a.Confirmed, nullTime(a.ConfirmedAt), a.ConfirmedBy, max(a.Looks, 0), a.Case, a.CaseJoined, nullTime(a.DiagnosisStarted),
			a.Risk.Level, a.Risk.Reason, c.stage, c.climb, c.restarts, c.ceiling, c.pods, c.podsOf, c.follows, c.other, c.change, c.same, orNil(a.Event))
		return err
	})
	if err != nil {
		return Anomaly{}, false, err
	}
	if !created {
		var list []Anomaly
		err := p.d.Do(ctx, func(q db.Querier) error {
			var err error
			list, err = p.anomalies(ctx, q, `h.cluster_id = $1 AND h.alert_kind = $2 AND h.reason = $3 AND h.object_kind = $4
				AND h.object_namespace = $5 AND h.object_name = $6 AND h.ended_at IS NULL`, a.Cluster, a.Kind, a.Check, a.Object.Kind, ns, a.Object.Name)
			return err
		})
		if err != nil {
			return Anomaly{}, false, err
		}
		if len(list) == 0 {
			return Anomaly{}, false, errors.New("an anomaly open on the object was ended meanwhile: the next look tries again")
		}
		return list[0], false, nil
	}
	got, _, err := p.Anomaly(ctx, a.ID)
	return got, true, err
}

// cut keeps text within n bytes, on a character's boundary.
func cut(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n > 0 && text[n]&0xC0 == 0x80 {
		n--
	}
	return text[:n]
}

func (p *PG) exec(ctx context.Context, sql string, args ...any) error {
	return p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, sql, args...)
		return err
	})
}

func (p *PG) SawAnomaly(ctx context.Context, id string, at time.Time, looks int, f stats.Finding, sentence string) error {
	var slope, low, high *float64
	if f.Slope != nil {
		slope, low, high = nullable(f.Slope.PerHour, true), nullable(f.Slope.Low, true), nullable(f.Slope.High, true)
	}
	var arrFrom, arrTo *time.Time
	if f.Arrives != nil {
		arrFrom, arrTo = nullTime(&f.Arrives.From), nullTime(&f.Arrives.To)
	}
	// The leak, the other metric and the peers are as this look found
	// them, as Memory's sighted keeps them: a leak's stage moves on, and
	// how many pods show it changes with the pods; a leak found later is
	// the anomaly's kind (MX-63, MX-64). Its sentence is this look's too
	// (MX-71).
	c := columnsOf(f)
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE alert_history SET seen_at = greatest(seen_at, $2), message = CASE WHEN $3 = '' THEN message ELSE $3 END
			WHERE alert_history_id = $1`, id, at.UTC(), cut(sentence, 500)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE metric_anomalies SET looks_count = $2, window_end_at = greatest(window_start_at, $3),
			detail_text = CASE WHEN $4 = '' THEN detail_text ELSE $4 END, basis_text = CASE WHEN $5 = '' THEN basis_text ELSE $5 END,
			observed_value = $6, slope_per_hour = coalesce($7, slope_per_hour), slope_low_per_hour = coalesce($8, slope_low_per_hour),
			slope_high_per_hour = coalesce($9, slope_high_per_hour), arrives_from_at = coalesce($10, arrives_from_at),
			arrives_to_at = coalesce($11, arrives_to_at), profile_kind = CASE WHEN $12 = '' THEN profile_kind ELSE $12 END,
			baseline_value = $13, peers_count = $14, peers_showing_count = $15, peers_words = $16, leak_stage = $17, leak_climb_seconds = $18,
			leak_restarts_count = $19, leak_ceiling_value = $20, leak_pods_count = $21, leak_pods_of_count = $22, leak_is_following_vcpu = $23,
			together_metric = $24, together_change = $25, together_is_same = $26,
			finding_kind = CASE WHEN $27 = 'leak' THEN $27 ELSE finding_kind END WHERE alert_history_id = $1`,
			id, max(looks, 0), later(f.Window.To, at).UTC(), f.Detail, f.Basis, finite(f.Value), slope, low, high, arrFrom, arrTo, f.Profile, finite(f.Baseline),
			c.peers, c.showing, c.peersWords, c.stage, c.climb, c.restarts, c.ceiling, c.pods, c.podsOf, c.follows, c.other, c.change, c.same, f.Kind)
		return err
	})
}

func (p *PG) ConfirmAnomaly(ctx context.Context, id string, at time.Time, by string) error {
	return p.exec(ctx, `UPDATE metric_anomalies SET is_confirmed = true, confirmed_at = $2, confirmed_by = $3 WHERE alert_history_id = $1 AND NOT is_confirmed`,
		id, at.UTC(), by)
}

func (p *PG) SetAnomalyCase(ctx context.Context, id, caseKey string, joined bool) error {
	return p.exec(ctx, `UPDATE metric_anomalies SET case_key = $2, is_case_joined = $3 WHERE alert_history_id = $1`, id, caseKey, joined)
}

func (p *PG) AnomalyDiagnosed(ctx context.Context, id string, at time.Time) error {
	return p.exec(ctx, `UPDATE metric_anomalies SET diagnosis_started_at = coalesce(diagnosis_started_at, $2) WHERE alert_history_id = $1`, id, at.UTC())
}

func (p *PG) DiagnosedSince(ctx context.Context, cluster, kind, check string, obj firetest.Object, since time.Time) (bool, error) {
	ns := obj.Namespace
	if obj.Kind == "Node" {
		ns = ""
	}
	var done bool
	err := p.d.Do(ctx, func(q db.Querier) error {
		return q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert_history h JOIN metric_anomalies m USING (alert_history_id)
			WHERE h.cluster_id = $1 AND h.alert_kind = $2 AND h.reason = $3 AND h.object_kind = $4 AND h.object_namespace = $5
			AND h.object_name = $6 AND m.diagnosis_started_at >= $7)`, cluster, kind, check, obj.Kind, ns, obj.Name, since.UTC()).Scan(&done)
	})
	return done, err
}

func (p *PG) SetAnomalyRisk(ctx context.Context, id string, r Risk) error {
	// The highest level is kept beside the last (MX-70): a lower rating
	// leaves it.
	return p.exec(ctx, `UPDATE metric_anomalies SET risk_level = $2, risk_reason_text = $3,
		risk_peak_level = CASE WHEN array_position(ARRAY['', 'low', 'medium', 'high'], $2::text) > array_position(ARRAY['', 'low', 'medium', 'high'], risk_peak_level)
			THEN $2::text ELSE risk_peak_level END WHERE alert_history_id = $1`, id, r.Level, cut(r.Reason, 500))
}

func (p *PG) KeepAnomalyPoints(ctx context.Context, id string, points []metrics.Point, usual *Usual) error {
	if len(points) > MaxSketchPoints {
		return fmt.Errorf("%d points: an anomaly keeps at most %d", len(points), MaxSketchPoints)
	}
	at, vs := make([]time.Time, len(points)), make([]float64, len(points))
	for i, pt := range points {
		at[i], vs[i] = pt.T.UTC(), finite(pt.V)
	}
	var low, high *float64
	if usual != nil {
		low, high = nullable(finite(usual.Low), true), nullable(finite(usual.High), true)
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		// The anomaly's row first: it takes the anomaly's turn, so that two
		// looks at once keep one look's points whole.
		tag, err := tx.Exec(ctx, `UPDATE metric_anomalies SET usual_low_value = $2, usual_high_value = $3 WHERE alert_history_id = $1`, id, low, high)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM metric_anomaly_points WHERE alert_history_id = $1`, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO metric_anomaly_points (alert_history_id, position, sampled_at, value)
			SELECT $1, p.n - 1, p.sampled_at, p.value FROM unnest($2::timestamptz[], $3::double precision[]) WITH ORDINALITY AS p (sampled_at, value, n)`,
			id, at, vs)
		return err
	})
}

func (p *PG) EscalateAnomaly(ctx context.Context, id, severity, sentence string) error {
	return p.exec(ctx, `UPDATE alert_history SET severity = $2, message = CASE WHEN $3 = '' THEN message ELSE $3 END WHERE alert_history_id = $1`,
		id, severity, cut(sentence, 500))
}

func (p *PG) AddAnomalyDeliveries(ctx context.Context, id string, list []cards.Delivery) error {
	if len(list) == 0 {
		return nil
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		for _, d := range list {
			if _, err := tx.Exec(ctx, `INSERT INTO metric_anomaly_deliveries (alert_history_id, notification_channel_id, delivered_at, error_text)
				VALUES ($1, $2, $3, $4) ON CONFLICT (alert_history_id, notification_channel_id) DO UPDATE SET delivered_at = excluded.delivered_at,
				error_text = excluded.error_text`, id, d.ChannelID, d.At.UTC(), d.Error); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) SetAnomalyVerdict(ctx context.Context, id, verdictID string) error {
	return p.exec(ctx, `UPDATE metric_anomalies SET metric_verdict_id = $2 WHERE alert_history_id = $1`, id, orNil(verdictID))
}

func (p *PG) Abnormal(ctx context.Context, cluster string, from, to time.Time) ([]profiles.ObjectSpan, error) {
	var out []profiles.ObjectSpan
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT h.alert_history_id, h.alert_kind, h.object_kind, h.object_namespace, h.object_name,
				coalesce(f.workload_kind, a.workload_kind, ''), coalesce(f.workload_name, a.workload_name, ''), coalesce(f.node_name, a.node_name, ''),
				h.began_at, coalesce(h.ended_at, CASE WHEN f.is_raised THEN greatest(h.seen_at, f.holds_until) ELSE h.seen_at END)
			FROM alert_history h LEFT JOIN signature_firings f ON f.alert_history_id = h.alert_history_id
				LEFT JOIN metric_anomalies a ON a.alert_history_id = h.alert_history_id
			WHERE h.cluster_id = $1 AND h.began_at <= $3 AND coalesce(h.ended_at, greatest(h.seen_at, coalesce(f.holds_until, h.seen_at))) >= $2
				AND (h.alert_kind = 'early-warning' AND f.alert_history_id IS NOT NULL OR h.alert_kind IN ('anomaly', 'trend') AND a.is_confirmed
					AND NOT (a.dismissed_at IS NOT NULL AND a.dismissed_by_kind = 'person' AND a.dismissed_reason_kind = 'normal'))
			ORDER BY h.began_at, h.alert_history_id`, cluster, from.UTC(), to.UTC())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s profiles.ObjectSpan
			var kind string
			o := &s.Object
			if err := rows.Scan(&s.Span.Ref, &kind, &o.Kind, &o.Namespace, &o.Name, &o.WorkloadKind, &o.WorkloadName, &o.Node, &s.Span.From, &s.Span.To); err != nil {
				return err
			}
			o.Cluster = cluster
			s.Span.From, s.Span.To = s.Span.From.UTC(), later(s.Span.To.UTC(), s.Span.From.UTC())
			s.Span.Reason = stats.SpanAnomaly
			if kind == "early-warning" {
				s.Span.Reason = stats.SpanEarlyWarning
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}

func (p *PG) LatestExpected(ctx context.Context, cluster, check string, obj firetest.Object, since time.Time, exclude string) (Anomaly, bool, error) {
	kind, ns, name := objectArgs(obj)
	if !isID(exclude) {
		exclude = "00000000-0000-0000-0000-000000000000"
	}
	var list []Anomaly
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		list, err = p.anomalies(ctx, q, `h.alert_history_id = (SELECT x.alert_history_id FROM alert_history x JOIN metric_anomalies y ON y.alert_history_id = x.alert_history_id
			WHERE x.cluster_id = $1 AND x.alert_kind = 'anomaly' AND x.reason = $2 AND x.object_kind = $3 AND x.object_namespace = $4 AND x.object_name = $5
				AND y.dismissed_at >= $6 AND y.dismissed_by_kind = 'person' AND y.dismissed_reason_kind = 'normal' AND x.alert_history_id <> $7::uuid
			ORDER BY y.dismissed_at DESC, x.alert_history_id DESC LIMIT 1)`, cluster, check, kind, ns, name, since.UTC(), exclude)
		return err
	})
	if err != nil || len(list) == 0 {
		return Anomaly{}, false, err
	}
	return list[0], true, nil
}
