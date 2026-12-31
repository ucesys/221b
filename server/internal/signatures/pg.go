package signatures

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// PG keeps the signatures in the database: signatures, signature_versions
// with their outcomes, checks and channels, signature_backtests and
// signature_cluster_states, and reads signature_firings with their rows of
// alert_history, which Lestrade writes.
type PG struct{ d *db.DB }

// NewPG keeps the signatures in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

// The interfaces it is.
var (
	_ Store     = (*PG)(nil)
	_ Store     = (*Memory)(nil)
	_ Repo      = (*PG)(nil)
	_ Watchlist = (*PG)(nil)
)

const sigColumns = `signature_id, check_name, state, origin, origin_case_key, coalesce(live_signature_version_id::text, ''),
	state_changed_at, state_changed_by, state_reason, created_at, created_by,
	suggestion_reason, suggestion_run_key, score_reviewed_at, score_reviewed_by, score_reviewed_not_followed`

func scanSignature(r pgx.CollectableRow) (Signature, error) {
	var s Signature
	err := r.Scan(&s.ID, &s.Check, &s.State, &s.Origin, &s.OriginCase, &s.LiveVersionID, &s.StateChangedAt, &s.StateChangedBy, &s.StateReason, &s.CreatedAt, &s.CreatedBy,
		&s.Suggestion, &s.SuggestionRun, &s.ReviewedAt, &s.ReviewedBy, &s.ReviewedNotFollowed)
	s.StateChangedAt, s.CreatedAt = s.StateChangedAt.UTC(), s.CreatedAt.UTC()
	if s.ReviewedAt != nil {
		at := s.ReviewedAt.UTC()
		s.ReviewedAt = &at
	}
	return s, err
}

const versionColumns = `signature_version_id, signature_id, version_number, form_text, title,
	applies_kind, applies_namespace, applies_selector, detector, metric_name, condition_query, fires, during_change, hold_seconds,
	predicts, within_seconds, likelihood_percent, lead_time_text, severity, known_issue_key,
	followed_count, prevented_count, not_followed_count, during_change_count, created_at, created_by, fires_after_seconds`

func scanVersion(r pgx.CollectableRow) (Version, error) {
	var v Version
	var hold, within, after int
	err := r.Scan(&v.ID, &v.SignatureID, &v.Number, &v.Form, &v.Title,
		&v.AppliesKind, &v.AppliesNamespace, &v.AppliesSelector, &v.Detector, &v.Metric, &v.Condition, &v.Fires, &v.DuringChange, &hold,
		&v.Predicts, &within, &v.Likelihood, &v.LeadTime, &v.Severity, &v.KnownIssue,
		&v.Counts.Followed, &v.Counts.Prevented, &v.Counts.NotFollowed, &v.Counts.DuringChange, &v.CreatedAt, &v.CreatedBy, &after)
	v.Hold, v.Within, v.CreatedAt = time.Duration(hold)*time.Second, time.Duration(within)*time.Second, v.CreatedAt.UTC()
	// fires_after_seconds (decision 32 of the M3 contract): 0 at once.
	v.FiresAfter = time.Duration(after) * time.Second
	return v, err
}

const backtestColumns = `b.signature_backtest_id, b.signature_version_id, v.version_number, b.cluster_id, b.state, b.window_start_at, b.window_end_at,
	b.fired_count, b.during_change_count, b.followed_count, b.lead_seconds_median, b.error_text, b.started_at, b.ended_at, b.started_by`

// load reads the entries of the signatures that where selects, by check
// name.
func load(ctx context.Context, q db.Querier, where string, args ...any) ([]Entry, error) {
	rows, err := q.Query(ctx, `SELECT `+sigColumns+` FROM signatures WHERE `+where+` ORDER BY check_name`, args...)
	if err != nil {
		return nil, err
	}
	sigs, err := pgx.CollectRows(rows, scanSignature)
	if err != nil || len(sigs) == 0 {
		return []Entry{}, err
	}
	ids := make([]string, len(sigs))
	at := map[string]int{}
	out := make([]Entry, len(sigs))
	for i, s := range sigs {
		ids[i], at[s.ID], out[i] = s.ID, i, Entry{Signature: s}
	}
	rows, err = q.Query(ctx, `SELECT `+versionColumns+` FROM signature_versions WHERE signature_id = ANY($1::uuid[]) ORDER BY signature_id, version_number`, ids)
	if err != nil {
		return nil, err
	}
	versions, err := pgx.CollectRows(rows, scanVersion)
	if err != nil {
		return nil, err
	}
	vat := map[string][2]int{}
	for _, v := range versions {
		i := at[v.SignatureID]
		v.Check = out[i].Signature.Check
		vat[v.ID] = [2]int{i, len(out[i].Versions)}
		out[i].Versions = append(out[i].Versions, v)
	}
	version := func(id string) *Version {
		p, ok := vat[id]
		if !ok {
			return nil
		}
		return &out[p[0]].Versions[p[1]]
	}
	// The versions' lists.
	rows, err = q.Query(ctx, `SELECT o.signature_version_id, o.outcome_kind, o.outcome_query FROM signature_version_outcomes o
		JOIN signature_versions v USING (signature_version_id) WHERE v.signature_id = ANY($1::uuid[]) ORDER BY o.signature_version_id, o.position`, ids)
	if err != nil {
		return nil, err
	}
	var vid string
	var o Outcome
	if _, err := pgx.ForEachRow(rows, []any{&vid, &o.Kind, &o.Query}, func() error {
		if v := version(vid); v != nil {
			v.Outcomes = append(v.Outcomes, o)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT c.signature_version_id, c.check_text FROM signature_version_checks c
		JOIN signature_versions v USING (signature_version_id) WHERE v.signature_id = ANY($1::uuid[]) ORDER BY c.signature_version_id, c.position`, ids)
	if err != nil {
		return nil, err
	}
	var text string
	if _, err := pgx.ForEachRow(rows, []any{&vid, &text}, func() error {
		if v := version(vid); v != nil {
			v.Checks = append(v.Checks, text)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT c.signature_version_id, c.notification_channel_id FROM signature_version_channels c
		JOIN signature_versions v USING (signature_version_id)
		LEFT JOIN notification_channels n USING (notification_channel_id)
		WHERE v.signature_id = ANY($1::uuid[]) ORDER BY c.signature_version_id, n.position, c.notification_channel_id`, ids)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&vid, &text}, func() error {
		if v := version(vid); v != nil {
			v.Channels = append(v.Channels, text)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// The backtests, the states on the clusters, and what the firings
	// still kept say.
	rows, err = q.Query(ctx, `SELECT `+backtestColumns+`, v.signature_id FROM signature_backtests b
		JOIN signature_versions v USING (signature_version_id) WHERE v.signature_id = ANY($1::uuid[])
		ORDER BY b.started_at DESC, b.signature_backtest_id DESC`, ids)
	if err != nil {
		return nil, err
	}
	if _, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (struct{}, error) {
		var sid string
		var b Backtest
		var lead int
		err := r.Scan(&b.ID, &b.VersionID, &b.VersionNumber, &b.Cluster, &b.State, &b.From, &b.To,
			&b.Fired, &b.DuringChange, &b.Followed, &lead, &b.Error, &b.StartedAt, &b.EndedAt, &b.StartedBy, &sid)
		if err != nil {
			return struct{}{}, err
		}
		b.MedianLead, b.From, b.To, b.StartedAt = time.Duration(lead)*time.Second, b.From.UTC(), b.To.UTC(), b.StartedAt.UTC()
		if b.EndedAt != nil {
			t := b.EndedAt.UTC()
			b.EndedAt = &t
		}
		i := at[sid]
		out[i].Backtests = append(out[i].Backtests, b)
		return struct{}{}, nil
	}); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT signature_id, cluster_id, state, reason, checked_at FROM signature_cluster_states
		WHERE signature_id = ANY($1::uuid[]) ORDER BY signature_id, cluster_id`, ids)
	if err != nil {
		return nil, err
	}
	var cs ClusterState
	if _, err := pgx.ForEachRow(rows, []any{&cs.SignatureID, &cs.Cluster, &cs.State, &cs.Reason, &cs.CheckedAt}, func() error {
		cs.CheckedAt = cs.CheckedAt.UTC()
		out[at[cs.SignatureID]].ClusterStates = append(out[at[cs.SignatureID]].ClusterStates, cs)
		return nil
	}); err != nil {
		return nil, err
	}
	rows, err = q.Query(ctx, `SELECT f.signature_id, max(a.began_at),
			count(*) FILTER (WHERE f.signature_version_id = s.live_signature_version_id AND f.result = 'followed' AND f.outcome_seen_at IS NOT NULL),
			coalesce(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM f.outcome_seen_at - a.began_at))
				FILTER (WHERE f.signature_version_id = s.live_signature_version_id AND f.result = 'followed' AND f.outcome_seen_at IS NOT NULL), 0)
		FROM signature_firings f JOIN alert_history a USING (alert_history_id) JOIN signatures s USING (signature_id)
		WHERE f.signature_id = ANY($1::uuid[]) GROUP BY f.signature_id`, ids)
	if err != nil {
		return nil, err
	}
	var last time.Time
	var leads int
	var lead float64
	if _, err := pgx.ForEachRow(rows, []any{&vid, &last, &leads, &lead}, func() error {
		i := at[vid]
		t := last.UTC()
		out[i].LastFired, out[i].Leads, out[i].MedianLead = &t, leads, time.Duration(lead*float64(time.Second)).Round(time.Second)
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func (p *PG) List(ctx context.Context) ([]Entry, error) {
	var out []Entry
	err := p.d.Snapshot(ctx, func(q db.Querier) error {
		var err error
		out, err = load(ctx, q, `true`)
		return err
	})
	return out, err
}

func (p *PG) Get(ctx context.Context, id string) (Entry, error) {
	var out []Entry
	if validID(id) {
		err := p.d.Snapshot(ctx, func(q db.Querier) error {
			var err error
			out, err = load(ctx, q, `signature_id = $1`, id)
			return err
		})
		if err != nil {
			return Entry{}, err
		}
	}
	if len(out) == 0 {
		return Entry{}, ErrNotFound
	}
	return out[0], nil
}

// channelIDs resolves the channels a version names, within the
// transaction that saves it.
func channelIDs(ctx context.Context, q db.Querier, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	all, err := channels(ctx, q)
	if err != nil {
		return nil, err
	}
	return resolveChannels(all, names)
}

// insertVersion writes a version and its lists.
func insertVersion(ctx context.Context, tx pgx.Tx, v Version) error {
	if _, err := tx.Exec(ctx, `INSERT INTO signature_versions (`+versionColumns+`)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, 0, 0, 0, 0, $21, $22, $23)`,
		v.ID, v.SignatureID, v.Number, v.Form, v.Title,
		v.AppliesKind, v.AppliesNamespace, v.AppliesSelector, v.Detector, v.Metric, v.Condition, v.Fires, v.DuringChange, int(v.Hold/time.Second),
		v.Predicts, int(v.Within/time.Second), v.Likelihood, v.LeadTime, v.Severity, v.KnownIssue, v.CreatedAt.UTC(), v.CreatedBy, int(v.FiresAfter/time.Second)); err != nil {
		return err
	}
	for i, o := range v.Outcomes {
		if _, err := tx.Exec(ctx, `INSERT INTO signature_version_outcomes (signature_version_id, position, outcome_kind, outcome_query) VALUES ($1, $2, $3, $4)`, v.ID, i, o.Kind, o.Query); err != nil {
			return err
		}
	}
	for i, c := range v.Checks {
		if _, err := tx.Exec(ctx, `INSERT INTO signature_version_checks (signature_version_id, position, check_text) VALUES ($1, $2, $3)`, v.ID, i, c); err != nil {
			return err
		}
	}
	for _, c := range v.Channels {
		if _, err := tx.Exec(ctx, `INSERT INTO signature_version_channels (signature_version_id, notification_channel_id) VALUES ($1, $2)`, v.ID, c); err != nil {
			return err
		}
	}
	return nil
}

// validID says id is a key the database can hold: a request's id that is
// not one names no signature.
func validID(id string) bool {
	_, err := uuid.Parse(id)
	return err == nil
}

func (p *PG) Create(ctx context.Context, s Signature, v Version) (Entry, error) {
	if s.ID == "" {
		s.ID = db.NewID()
	}
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		ids, err := channelIDs(ctx, tx, v.Channels)
		if err != nil {
			return err
		}
		w := v
		w.ID, w.SignatureID, w.Number, w.Channels = db.NewID(), s.ID, 1, ids
		tag, err := tx.Exec(ctx, `INSERT INTO signatures (signature_id, check_name, state, origin, origin_case_key, live_signature_version_id,
			state_changed_at, state_changed_by, state_reason, created_at, created_by, suggestion_reason, suggestion_run_key)
			VALUES ($1, $2, $3, $4, $5, NULL, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT (check_name) DO NOTHING`,
			s.ID, s.Check, s.State, s.Origin, s.OriginCase, s.StateChangedAt.UTC(), s.StateChangedBy, s.StateReason, s.CreatedAt.UTC(), s.CreatedBy, s.Suggestion, s.SuggestionRun)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			taken := &CheckTakenError{Check: s.Check}
			_ = tx.QueryRow(ctx, `SELECT signature_id FROM signatures WHERE check_name = $1`, s.Check).Scan(&taken.ID)
			return taken
		}
		return insertVersion(ctx, tx, w)
	})
	if err != nil {
		return Entry{}, err
	}
	return p.Get(ctx, s.ID)
}

func (p *PG) AddVersion(ctx context.Context, signatureID string, v Version) (Entry, error) {
	if !validID(signatureID) {
		return Entry{}, ErrNotFound
	}
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		// Saves of one signature take turns, so that each has its number.
		var n int
		if err := tx.QueryRow(ctx, `SELECT coalesce((SELECT max(version_number) FROM signature_versions WHERE signature_id = s.signature_id), 0)
			FROM signatures s WHERE s.signature_id = $1 FOR UPDATE`, signatureID).Scan(&n); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		ids, err := channelIDs(ctx, tx, v.Channels)
		if err != nil {
			return err
		}
		w := v
		w.ID, w.SignatureID, w.Number, w.Channels = db.NewID(), signatureID, n+1, ids
		return insertVersion(ctx, tx, w)
	})
	if err != nil {
		return Entry{}, err
	}
	return p.Get(ctx, signatureID)
}

func (p *PG) ChangeState(ctx context.Context, id string, decide func(Entry) (StateChange, error)) (Entry, StateChange, error) {
	if !validID(id) {
		return Entry{}, StateChange{}, ErrNotFound
	}
	var c StateChange
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM signatures WHERE signature_id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		list, err := load(ctx, tx, `signature_id = $1`, id)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return ErrNotFound
		}
		if c, err = decide(list[0]); err != nil {
			return err
		}
		if c.VersionID != "" {
			if _, ok := list[0].VersionByID(c.VersionID); !ok {
				return fmt.Errorf("version %s is not one of %s's", c.VersionID, list[0].Signature.Check)
			}
		}
		// The version in effect is checked to be the signature's own here
		// too, for the key alone does not say whose it is.
		tag, err := tx.Exec(ctx, `UPDATE signatures SET state = $2, state_changed_at = $3, state_changed_by = $4, state_reason = $5,
			live_signature_version_id = CASE WHEN $6 = '' THEN live_signature_version_id ELSE $6::uuid END
			WHERE signature_id = $1 AND ($6 = '' OR EXISTS (SELECT 1 FROM signature_versions WHERE signature_version_id = $6::uuid AND signature_id = $1))`,
			id, c.To, c.At.UTC(), c.By, c.Reason, c.VersionID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("version %s is not one of the signature's", c.VersionID)
		}
		return nil
	})
	if err != nil {
		return Entry{}, StateChange{}, err
	}
	e, err := p.Get(ctx, id)
	return e, c, err
}

func (p *PG) ReviewScore(ctx context.Context, id string, at time.Time, by string, notFollowed int) (Entry, error) {
	if !validID(id) {
		return Entry{}, ErrNotFound
	}
	err := p.d.Do(ctx, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `UPDATE signatures SET score_reviewed_at = $2, score_reviewed_by = $3, score_reviewed_not_followed = $4 WHERE signature_id = $1`, id, at.UTC(), by, notFollowed)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return Entry{}, err
	}
	return p.Get(ctx, id)
}

func (p *PG) StartBacktest(ctx context.Context, b Backtest) (Backtest, error) {
	b.ID, b.State, b.EndedAt = db.NewID(), BacktestRunning, nil
	err := p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO signature_backtests (signature_backtest_id, signature_version_id, cluster_id, state,
			window_start_at, window_end_at, started_at, started_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			b.ID, b.VersionID, b.Cluster, b.State, b.From.UTC(), b.To.UTC(), b.StartedAt.UTC(), b.StartedBy)
		return err
	})
	return b, err
}

func (p *PG) EndBacktest(ctx context.Context, b Backtest) error {
	var ended *time.Time
	if b.EndedAt != nil {
		t := b.EndedAt.UTC()
		ended = &t
	}
	return p.d.Do(ctx, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `UPDATE signature_backtests SET state = $2, fired_count = $3, during_change_count = $4, followed_count = $5,
			lead_seconds_median = $6, error_text = $7, ended_at = $8 WHERE signature_backtest_id = $1`,
			b.ID, b.State, b.Fired, b.DuringChange, b.Followed, int(b.MedianLead/time.Second), b.Error, ended)
		if err == nil && tag.RowsAffected() != 1 {
			err = fmt.Errorf("no backtest %s", b.ID)
		}
		return err
	})
}

func (p *PG) Firings(ctx context.Context, signatureID string, limit int) ([]Firing, error) {
	out := []Firing{}
	if !validID(signatureID) {
		return out, nil
	}
	if limit <= 0 {
		limit = 1000
	}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT f.alert_history_id, f.signature_id, f.signature_version_id, v.version_number, f.group_alert_history_id,
			a.cluster_id, a.object_kind, a.object_namespace, a.object_name, a.began_at, a.ended_at,
			f.is_pilot, f.is_raised, f.fired_value, f.workload_kind, f.workload_name, f.node_name, f.is_during_change, f.change_kind, f.change_ref,
			f.holds_until, f.outcome_due_at, f.ended_reason, f.result, f.result_at, f.outcome_seen_kind, f.outcome_seen_at, f.acted_ref, f.case_key
			FROM signature_firings f JOIN alert_history a USING (alert_history_id) JOIN signature_versions v ON v.signature_version_id = f.signature_version_id
			WHERE f.signature_id = $1 ORDER BY a.began_at DESC, f.alert_history_id LIMIT $2`, signatureID, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Firing, error) {
			var f Firing
			err := r.Scan(&f.AlertHistoryID, &f.SignatureID, &f.VersionID, &f.VersionNumber, &f.GroupID,
				&f.Cluster, &f.ObjectKind, &f.Namespace, &f.Name, &f.Began, &f.Ended,
				&f.Pilot, &f.Raised, &f.Value, &f.WorkloadKind, &f.WorkloadName, &f.Node, &f.DuringChange, &f.ChangeKind, &f.ChangeRef,
				&f.HoldsUntil, &f.OutcomeDueAt, &f.EndedReason, &f.Result, &f.ResultAt, &f.OutcomeSeenKind, &f.OutcomeSeenAt, &f.ActedRef, &f.CaseKey)
			f.Began, f.HoldsUntil, f.OutcomeDueAt = f.Began.UTC(), f.HoldsUntil.UTC(), f.OutcomeDueAt.UTC()
			for _, t := range []**time.Time{&f.Ended, &f.ResultAt, &f.OutcomeSeenAt} {
				if *t != nil {
					u := (**t).UTC()
					*t = &u
				}
			}
			return f, err
		})
		return err
	})
	return out, err
}

func (p *PG) EnsureBuiltin(ctx context.Context, s Signature, v Version) (bool, error) {
	if s.ID == "" {
		s.ID = db.NewID()
	}
	made := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		made = false
		w := v
		w.ID, w.SignatureID, w.Number, w.Channels = db.NewID(), s.ID, 1, nil
		// Two replicas that start together: the second waits for the
		// first's row and makes nothing.
		tag, err := tx.Exec(ctx, `INSERT INTO signatures (signature_id, check_name, state, origin, origin_case_key, live_signature_version_id,
			state_changed_at, state_changed_by, state_reason, created_at, created_by)
			VALUES ($1, $2, $3, $4, '', $5, $6, $7, $8, $9, $10) ON CONFLICT (check_name) DO NOTHING`,
			s.ID, s.Check, s.State, s.Origin, w.ID, s.StateChangedAt.UTC(), s.StateChangedBy, s.StateReason, s.CreatedAt.UTC(), s.CreatedBy)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		made = true
		return insertVersion(ctx, tx, w)
	})
	return made, err
}

// channels reads the notification channels.
func channels(ctx context.Context, q db.Querier) ([]Channel, error) {
	// is_early_warning_enabled is each channel's switch for early warnings
	// (decision 2).
	rows, err := q.Query(ctx, `SELECT notification_channel_id, name, kind, is_early_warning_enabled FROM notification_channels ORDER BY position, notification_channel_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Channel, error) {
		var c Channel
		err := r.Scan(&c.ID, &c.Name, &c.Kind, &c.EarlyWarnings)
		return c, err
	})
}

func (p *PG) Channels(ctx context.Context) ([]Channel, error) {
	var out []Channel
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		out, err = channels(ctx, q)
		return err
	})
	return out, err
}

func (p *PG) Naming(ctx context.Context, channelID string) ([]string, error) {
	out := []string{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT s.check_name FROM signatures s
			JOIN signature_version_channels c ON c.signature_version_id = s.live_signature_version_id
			WHERE s.state IN ('pilot', 'live') AND c.notification_channel_id = $1 ORDER BY s.check_name`, channelID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if out == nil {
		out = []string{}
	}
	return out, err
}

func (p *PG) Watched(ctx context.Context) ([]Watched, error) {
	var list []Entry
	err := p.d.Snapshot(ctx, func(q db.Querier) error {
		var err error
		list, err = load(ctx, q, `state IN ('pilot', 'live') AND live_signature_version_id IS NOT NULL`)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := []Watched{}
	for _, e := range list {
		if v, ok := e.InEffect(); ok {
			out = append(out, Watched{Signature: e.Signature, Version: v})
		}
	}
	return out, nil
}

func (p *PG) AddResult(ctx context.Context, r FiringResult) error {
	if !validResult(r.Result) {
		return fmt.Errorf("%q is not a firing's result", r.Result)
	}
	var seen *time.Time
	if !r.OutcomeSeenAt.IsZero() {
		t := r.OutcomeSeenAt.UTC()
		seen = &t
	}
	if !validID(r.AlertHistoryID) {
		return fmt.Errorf("%w: %s", ErrNoFiring, r.AlertHistoryID)
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		// The result is given once: a second call, or another replica's,
		// finds it given and counts nothing (decision 1).
		var version string
		err := tx.QueryRow(ctx, `UPDATE signature_firings SET result = $2, result_at = $3, outcome_seen_kind = $4, outcome_seen_at = $5, acted_ref = $6
			WHERE alert_history_id = $1 AND result = '' RETURNING signature_version_id::text`,
			r.AlertHistoryID, r.Result, r.At.UTC(), r.OutcomeSeenKind, seen, r.ActedRef).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			var there bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM signature_firings WHERE alert_history_id = $1)`, r.AlertHistoryID).Scan(&there); err != nil {
				return err
			}
			if !there {
				return fmt.Errorf("%w: %s", ErrNoFiring, r.AlertHistoryID)
			}
			return nil
		}
		if err != nil {
			return err
		}
		column := map[string]string{ResultFollowed: "followed_count", ResultPrevented: "prevented_count", ResultNotFollowed: "not_followed_count", ResultDuringChange: "during_change_count"}[r.Result]
		_, err = tx.Exec(ctx, `UPDATE signature_versions SET `+column+` = `+column+` + 1 WHERE signature_version_id = $1`, version)
		return err
	})
}

func (p *PG) SetClusterStates(ctx context.Context, states []ClusterState) error {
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
