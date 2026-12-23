package lestrade

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/signatures"
)

// PG is the firings in the database: alert_history's rows of kind
// early-warning and their rows of signature_firings, with
// signature_firing_deliveries. It reads the signatures' tables
// (signatures, signature_versions and their lists) by their keys, and
// notification_channels for a channel's name, but writes none of them:
// a firing's result and its version's score are the signatures'
// repository's (signatures.Repo.AddResult, decision 1).
type PG struct{ d *db.DB }

// NewPG is the firings kept in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

const firingColumns = `h.alert_history_id, h.cluster_id, h.object_kind, h.object_namespace, h.object_name, h.severity, h.reason, h.message,
	h.began_at, h.ended_at, h.seen_at, f.signature_id, f.signature_version_id, f.group_alert_history_id, f.is_pilot, f.is_raised,
	f.fired_value, f.workload_kind, f.workload_name, f.node_name, f.is_during_change, f.change_kind, f.change_ref, f.change_words, f.holds_until,
	f.outcome_due_at, f.ended_reason, f.result, f.result_at, f.outcome_seen_kind, f.outcome_seen_at, f.acted_ref, f.case_key, coalesce(f.anomaly_number, 0)`

const firingFrom = ` FROM alert_history h JOIN signature_firings f ON f.alert_history_id = h.alert_history_id`

func scanFiring(r pgx.CollectableRow) (Firing, error) {
	var f Firing
	err := r.Scan(&f.ID, &f.Cluster, &f.Object.Kind, &f.Object.Namespace, &f.Object.Name, &f.Severity, &f.Check, &f.Sentence,
		&f.Began, &f.Ended, &f.Seen, &f.SignatureID, &f.VersionID, &f.Group, &f.Pilot, &f.Raised,
		&f.Value, &f.Object.WorkloadKind, &f.Object.WorkloadName, &f.Object.Node, &f.DuringChange, &f.ChangeKind, &f.ChangeRef, &f.ChangeWords, &f.HoldsUntil,
		&f.OutcomeDue, &f.EndedReason, &f.Result, &f.ResultAt, &f.OutcomeSeenKind, &f.OutcomeSeenAt, &f.ActedRef, &f.Case, &f.Number)
	f.Object.Cluster = f.Cluster
	f.Began, f.Seen, f.HoldsUntil, f.OutcomeDue = f.Began.UTC(), f.Seen.UTC(), f.HoldsUntil.UTC(), f.OutcomeDue.UTC()
	for _, p := range []**time.Time{&f.Ended, &f.ResultAt, &f.OutcomeSeenAt} {
		if *p != nil {
			t := (*p).UTC()
			*p = &t
		}
	}
	return f, err
}

// firings reads firings by a condition on h and f.
func (p *PG) firings(ctx context.Context, q db.Querier, where string, args ...any) ([]Firing, error) {
	rows, err := q.Query(ctx, `SELECT `+firingColumns+firingFrom+` WHERE h.alert_kind = '`+signatures.AlertKind+`' AND `+where+`
		ORDER BY h.began_at, h.alert_history_id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanFiring)
}

func (p *PG) Recent(ctx context.Context, cluster string, since time.Time) ([]Firing, error) {
	var out []Firing
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = p.firings(ctx, q, `h.cluster_id = $1 AND (h.ended_at IS NULL OR h.began_at >= $2 OR h.seen_at >= $2)`, cluster, since.UTC())
		return err
	})
	return out, err
}

func (p *PG) Open(ctx context.Context) ([]Firing, error) {
	var out []Firing
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = p.firings(ctx, q, `f.is_raised AND h.ended_at IS NULL`)
		return err
	})
	return out, err
}

func (p *PG) Pending(ctx context.Context) ([]Pending, error) {
	var out []Pending
	err := p.d.Do(ctx, func(q db.Querier) error {
		list, err := p.firings(ctx, q, `f.result = ''`)
		if err != nil {
			return err
		}
		var ids []string
		for _, f := range list {
			ids = append(ids, f.VersionID)
		}
		outcomes, err := p.outcomes(ctx, q, ids)
		if err != nil {
			return err
		}
		for _, f := range list {
			pf := Pending{Firing: f}
			for _, o := range outcomes[f.VersionID] {
				pf.Outcomes = append(pf.Outcomes, firetest.OutcomeSpec{Kind: o.Kind, Query: o.Query})
			}
			out = append(out, pf)
		}
		return nil
	})
	return out, err
}

func (p *PG) outcomes(ctx context.Context, q db.Querier, versions []string) (map[string][]signatures.Outcome, error) {
	out := map[string][]signatures.Outcome{}
	if len(versions) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT signature_version_id, outcome_kind, outcome_query FROM signature_version_outcomes
		WHERE signature_version_id = ANY($1::uuid[]) ORDER BY signature_version_id, position`, uniq(versions))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var o signatures.Outcome
		if err := rows.Scan(&id, &o.Kind, &o.Query); err != nil {
			return nil, err
		}
		out[id] = append(out[id], o)
	}
	return out, rows.Err()
}

func uniq(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

func (p *PG) Add(ctx context.Context, list []Firing) error {
	if len(list) == 0 {
		return nil
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		for i, f := range list {
			if f.ID == "" || f.Group == "" {
				return fmt.Errorf("a firing needs its id and its warning's")
			}
			ns := f.Object.Namespace
			if f.Object.Kind == "Node" {
				ns = ""
			}
			if _, err := tx.Exec(ctx, `INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name,
				object_uid, severity, reason, message, is_from_pods, began_at, ended_at, seen_at)
				VALUES ($1, $2, $3, $4, $5, $6, '', $7, $8, $9, false, $10, $11, $12)`,
				f.ID, f.Cluster, signatures.AlertKind, f.Object.Kind, ns, f.Object.Name, f.Severity, f.Check, f.Sentence,
				f.Began.UTC(), utcOrNil(f.Ended), later(f.Seen, f.Began).UTC()); err != nil {
				return err
			}
			var number *int64
			if err := tx.QueryRow(ctx, `INSERT INTO signature_firings (alert_history_id, signature_id, signature_version_id, group_alert_history_id,
				is_pilot, is_raised, fired_value, workload_kind, workload_name, node_name, is_during_change, change_kind, change_ref,
				change_words, holds_until, outcome_due_at, ended_reason, case_key, anomaly_number)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, CASE WHEN $19 THEN nextval('anomaly_numbers') END)
				RETURNING anomaly_number`,
				f.ID, f.SignatureID, f.VersionID, f.Group, f.Pilot, f.Raised, f.Value, f.Object.WorkloadKind, f.Object.WorkloadName,
				f.Object.Node, f.DuringChange, f.ChangeKind, f.ChangeRef, f.ChangeWords, f.HoldsUntil.UTC(), f.OutcomeDue.UTC(), f.EndedReason, f.Case,
				f.numbered()).Scan(&number); err != nil {
				return err
			}
			list[i].Number = 0
			if number != nil {
				list[i].Number = *number
			}
		}
		return nil
	})
}

func utcOrNil(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (p *PG) Touch(ctx context.Context, list []Touch) error {
	if len(list) == 0 {
		return nil
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		for _, t := range list {
			if _, err := tx.Exec(ctx, `UPDATE alert_history SET seen_at = greatest(seen_at, $2) WHERE alert_history_id = $1`, t.ID, t.Seen.UTC()); err != nil {
				return err
			}
			if t.HoldsUntil.IsZero() {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE signature_firings SET holds_until = greatest(holds_until, $2) WHERE alert_history_id = $1`, t.ID, t.HoldsUntil.UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) End(ctx context.Context, group string, at time.Time, reason string) (bool, error) {
	ended := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE alert_history h SET ended_at = greatest(h.began_at, $2), seen_at = greatest(h.seen_at, $2)
			FROM signature_firings f WHERE f.alert_history_id = h.alert_history_id AND f.group_alert_history_id = $1 AND h.ended_at IS NULL`, group, at.UTC())
		if err != nil {
			return err
		}
		ended = tag.RowsAffected() > 0
		if !ended {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE signature_firings SET ended_reason = $2 WHERE group_alert_history_id = $1 AND ended_reason = '' AND is_raised`, group, reason)
		return err
	})
	return ended, err
}

func (p *PG) SetCase(ctx context.Context, group, caseKey string) error {
	return p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `UPDATE signature_firings SET case_key = $2 WHERE group_alert_history_id = $1`, group, caseKey)
		return err
	})
}

func (p *PG) AddDeliveries(ctx context.Context, group string, list []cards.Delivery) error {
	if len(list) == 0 {
		return nil
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		for _, d := range list {
			if _, err := tx.Exec(ctx, `INSERT INTO signature_firing_deliveries (alert_history_id, notification_channel_id, delivered_at, error_text)
				VALUES ($1, $2, $3, $4) ON CONFLICT (alert_history_id, notification_channel_id) DO UPDATE SET delivered_at = excluded.delivered_at, error_text = excluded.error_text`,
				group, d.ChannelID, d.At.UTC(), d.Error); err != nil {
				return err
			}
		}
		return nil
	})
}

// maxAge bounds how far back Warnings looks for a warning still active: a
// hold of more than this is no signature's.
const maxAge = 30 * 24 * time.Hour

func (p *PG) Warnings(ctx context.Context, q Query) ([]Warning, error) {
	var out []Warning
	err := p.d.Do(ctx, func(dq db.Querier) error {
		clusters := q.Clusters
		if clusters == nil {
			clusters = []string{}
		}
		at := q.At.UTC()
		// A span's warnings may have begun and ended before it was over.
		oldest, endedAfter := at.Add(-maxAge), at.Add(-Within)
		if !q.Since.IsZero() {
			oldest, endedAfter = q.Since.UTC().Add(-maxAge), q.Since.UTC().Add(-time.Microsecond)
		}
		heads, err := p.firings(ctx, dq, `f.group_alert_history_id = f.alert_history_id AND NOT f.is_pilot
			AND (cardinality($1::text[]) = 0 OR h.cluster_id = ANY($1)) AND h.began_at <= $2 AND h.began_at > $3
			AND (h.ended_at IS NULL OR h.ended_at > $4)`, clusters, at, oldest, endedAfter)
		if err != nil {
			return err
		}
		list, err := p.load(ctx, dq, heads)
		if err != nil {
			return err
		}
		for _, w := range list {
			if q.keep(w) {
				out = append(out, q.said(w))
			}
		}
		return nil
	})
	slices.SortFunc(out, newestFirst)
	if len(out) > maxWarnings {
		out = out[:maxWarnings]
	}
	return out, err
}

func (p *PG) Warning(ctx context.Context, id string) (Warning, bool, error) {
	if !isID(id) {
		return Warning{}, false, nil
	}
	var w Warning
	found := false
	err := p.d.Do(ctx, func(q db.Querier) error {
		heads, err := p.firings(ctx, q, `f.alert_history_id = (SELECT group_alert_history_id FROM signature_firings WHERE alert_history_id = $1::uuid)`, id)
		if err != nil || len(heads) == 0 {
			return err
		}
		list, err := p.load(ctx, q, heads)
		if err != nil || len(list) == 0 {
			return err
		}
		w, found = list[0], true
		return nil
	})
	return w, found, err
}

// idPattern is a firing's key, a UUID.
var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// isID says whether text can be a firing's key.
func isID(text string) bool { return idPattern.MatchString(text) }

// load completes the warnings of their first firings: their other
// firings, what they told, and their signatures and versions.
func (p *PG) load(ctx context.Context, q db.Querier, heads []Firing) ([]Warning, error) {
	if len(heads) == 0 {
		return nil, nil
	}
	var groups, versions []string
	for _, h := range heads {
		groups, versions = append(groups, h.ID), append(versions, h.VersionID)
	}
	members, err := p.firings(ctx, q, `f.group_alert_history_id = ANY($1::uuid[])`, groups)
	if err != nil {
		return nil, err
	}
	byGroup := map[string][]Firing{}
	for _, f := range members {
		byGroup[f.Group] = append(byGroup[f.Group], f)
	}
	told := map[string][]Told{}
	rows, err := q.Query(ctx, `SELECT d.alert_history_id, d.notification_channel_id, coalesce(c.name, ''), d.delivered_at, d.error_text
		FROM signature_firing_deliveries d LEFT JOIN notification_channels c ON c.notification_channel_id = d.notification_channel_id
		WHERE d.alert_history_id = ANY($1::uuid[]) ORDER BY d.alert_history_id, d.notification_channel_id`, groups)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var g string
		var t Told
		if err := rows.Scan(&g, &t.ChannelID, &t.Name, &t.At, &t.Error); err != nil {
			rows.Close()
			return nil, err
		}
		t.At = t.At.UTC()
		told[g] = append(told[g], t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sigs, vers, err := p.versions(ctx, q, versions)
	if err != nil {
		return nil, err
	}
	var out []Warning
	for _, h := range heads {
		w := Warning{Firings: byGroup[h.ID], Told: told[h.ID], Version: vers[h.VersionID], Signature: sigs[h.SignatureID]}
		if len(w.Firings) == 0 {
			continue
		}
		sortFirings(w.Firings)
		out = append(out, w)
	}
	return out, nil
}

// versions reads versions with their lists, and their signatures, by key.
func (p *PG) versions(ctx context.Context, q db.Querier, ids []string) (map[string]signatures.Signature, map[string]signatures.Version, error) {
	sigs, vers := map[string]signatures.Signature{}, map[string]signatures.Version{}
	rows, err := q.Query(ctx, `SELECT v.signature_version_id, v.signature_id, v.version_number, s.check_name, s.state, s.origin, v.title,
		v.applies_kind, v.applies_namespace, v.applies_selector, v.detector, v.metric_name, v.condition_query, v.fires, v.during_change, v.hold_seconds,
		v.predicts, v.within_seconds, v.likelihood_percent, v.lead_time_text, v.severity, v.known_issue_key,
		v.followed_count, v.prevented_count, v.not_followed_count, v.during_change_count, v.fires_after_seconds
		FROM signature_versions v JOIN signatures s ON s.signature_id = v.signature_id WHERE v.signature_version_id = ANY($1::uuid[])`, uniq(ids))
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var v signatures.Version
		var s signatures.Signature
		var hold, within, after int
		if err := rows.Scan(&v.ID, &v.SignatureID, &v.Number, &v.Check, &s.State, &s.Origin, &v.Title,
			&v.AppliesKind, &v.AppliesNamespace, &v.AppliesSelector, &v.Detector, &v.Metric, &v.Condition, &v.Fires, &v.DuringChange, &hold,
			&v.Predicts, &within, &v.Likelihood, &v.LeadTime, &v.Severity, &v.KnownIssue,
			&v.Counts.Followed, &v.Counts.Prevented, &v.Counts.NotFollowed, &v.Counts.DuringChange, &after); err != nil {
			rows.Close()
			return nil, nil, err
		}
		v.Hold, v.Within, v.FiresAfter = time.Duration(hold)*time.Second, time.Duration(within)*time.Second, time.Duration(after)*time.Second
		s.ID, s.Check = v.SignatureID, v.Check
		vers[v.ID], sigs[s.ID] = v, s
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	outcomes, err := p.outcomes(ctx, q, ids)
	if err != nil {
		return nil, nil, err
	}
	rows, err = q.Query(ctx, `SELECT signature_version_id, check_text FROM signature_version_checks
		WHERE signature_version_id = ANY($1::uuid[]) ORDER BY signature_version_id, position`, uniq(ids))
	if err != nil {
		return nil, nil, err
	}
	checks := map[string][]string{}
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			rows.Close()
			return nil, nil, err
		}
		checks[id] = append(checks[id], text)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for id, v := range vers {
		v.Outcomes, v.Checks = outcomes[id], checks[id]
		vers[id] = v
	}
	return sigs, vers, nil
}

// --- join: A provides these. ---
//
// A firing's result and its version's score are the signatures'
// repository's (signatures.Repo, part A). Until it is joined, PG gives
// them as the contract says, so that this part runs on its own: the
// result once, with its count, in one transaction (decision 1), and each
// signature's state on each cluster. The lead wires A's repository in
// their place (cmd/221b/lestrade.go).

// AddResult gives a firing its result and adds it to its version's
// counts, once (signatures.Repo).
func (p *PG) AddResult(ctx context.Context, r signatures.FiringResult) error {
	column := map[string]string{signatures.ResultFollowed: "followed_count", signatures.ResultPrevented: "prevented_count",
		signatures.ResultNotFollowed: "not_followed_count", signatures.ResultDuringChange: "during_change_count"}[r.Result]
	if column == "" {
		return fmt.Errorf("%q is no result", r.Result)
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		var seenAt *time.Time
		if !r.OutcomeSeenAt.IsZero() {
			t := r.OutcomeSeenAt.UTC()
			seenAt = &t
		}
		tag, err := tx.Exec(ctx, `UPDATE signature_firings SET result = $2, result_at = $3, outcome_seen_kind = $4, outcome_seen_at = $5, acted_ref = $6
			WHERE alert_history_id = $1 AND signature_version_id = $7 AND result = ''`,
			r.AlertHistoryID, r.Result, r.At.UTC(), r.OutcomeSeenKind, seenAt, r.ActedRef, r.VersionID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE signature_versions SET `+column+` = `+column+` + 1 WHERE signature_version_id = $1`, r.VersionID)
		return err
	})
}

// SetClusterStates keeps each signature's state on each cluster
// (signatures.Repo).
func (p *PG) SetClusterStates(ctx context.Context, states []signatures.ClusterState) error {
	if len(states) == 0 {
		return nil
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		for _, s := range states {
			if _, err := tx.Exec(ctx, `INSERT INTO signature_cluster_states (signature_id, cluster_id, state, reason, checked_at) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (signature_id, cluster_id) DO UPDATE SET state = excluded.state, reason = excluded.reason, checked_at = excluded.checked_at`,
				s.SignatureID, s.Cluster, s.State, s.Reason, s.CheckedAt.UTC()); err != nil {
				return err
			}
		}
		return nil
	})
}
