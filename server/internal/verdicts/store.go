package verdicts

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// Store keeps the verdicts (metric_verdicts), one row for each metric name
// across the console: in the database (PG), or in memory for the tests
// (Memory). Both keep the same promises, tested by one set of tests.
type Store interface {
	// Note records a break of a metric: its row the first time, waiting,
	// with where and when it first broke and what the store says of it;
	// one more break every time. It returns the verdict as it stands.
	Note(ctx context.Context, cluster, metric, help, typ string, at time.Time) (Verdict, error)
	// Of is a metric's verdict; false when it never broke.
	Of(ctx context.Context, metric string) (Verdict, bool, error)
	// Due are the verdicts to ask, the oldest first, at most limit: those
	// waiting or with no AI, and those that failed before since.
	Due(ctx context.Context, since time.Time, limit int) ([]Verdict, error)
	// Claim marks a verdict asked at at, when it is due (waiting, no-ai, or
	// failed before since) and fewer than perDay were asked in at's UTC
	// day: true when it did. Two replicas, or two looks, claim one
	// question once.
	Claim(ctx context.Context, metric string, at, since time.Time, perDay int) (bool, error)
	// Answer records the judge's answer or why there is none: the state
	// (credible, not-credible or failed), the reason or the error, the run
	// that asked, and when.
	Answer(ctx context.Context, metric, state, reason, runKey, errText string, at time.Time) (Verdict, bool, error)
	// Wait leaves a verdict that was claimed, or is due, waiting (or no-ai)
	// with the reason: a question that could not be started. A verdict
	// asked and not answered goes back to waiting, its asked_at cleared,
	// so that it does not count in the day's cap.
	Wait(ctx context.Context, metric, state, reason string) error
	// Stale fails the verdicts asked before before and never answered:
	// their run went with the replica that ran it, or never ran.
	Stale(ctx context.Context, before, at time.Time) (int, error)
}

// The stores it is.
var (
	_ Store = (*PG)(nil)
	_ Store = (*Memory)(nil)
)

// MaxHelp is the most a verdict keeps of a metric's help text, in bytes.
const MaxHelp = 500

// clipBytes cuts s to at most n bytes, on a character's boundary.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// dayOf is the UTC day at is in: its start and its end.
func dayOf(at time.Time) (time.Time, time.Time) {
	y, m, d := at.UTC().Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return start, start.Add(24 * time.Hour)
}

// due says a verdict may be asked: waiting, with no AI, or failed before
// since.
func due(v Verdict, since time.Time) bool {
	switch v.State {
	case StateWaiting, StateNoAI:
		return true
	case StateFailed:
		return v.AskedAt == nil || v.AskedAt.Before(since)
	}
	return false
}

// ---------- in the database ----------

// PG keeps the verdicts in the database.
type PG struct{ d *db.DB }

// NewPG keeps the verdicts in d.
func NewPG(d *db.DB) *PG { return &PG{d: d} }

const columns = `metric_verdict_id, metric_name, metric_type, help_text, state, first_cluster_id, first_seen_at, breaks_count,
	asked_at, answered_at, reason_text, job_run_key, error_text`

func scan(r pgx.CollectableRow) (Verdict, error) {
	var v Verdict
	err := r.Scan(&v.ID, &v.Metric, &v.Type, &v.Help, &v.State, &v.FirstCluster, &v.FirstSeen, &v.Breaks, &v.AskedAt, &v.AnsweredAt, &v.Reason, &v.RunKey, &v.Error)
	v.FirstSeen = v.FirstSeen.UTC()
	for _, t := range []**time.Time{&v.AskedAt, &v.AnsweredAt} {
		if *t != nil {
			u := (*t).UTC()
			*t = &u
		}
	}
	return v, err
}

func one(ctx context.Context, q db.Querier, metric string) (Verdict, bool, error) {
	rows, err := q.Query(ctx, `SELECT `+columns+` FROM metric_verdicts WHERE metric_name = $1`, metric)
	if err != nil {
		return Verdict{}, false, err
	}
	v, err := pgx.CollectExactlyOneRow(rows, scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return Verdict{}, false, nil
	}
	return v, err == nil, err
}

func (p *PG) Note(ctx context.Context, cluster, metric, help, typ string, at time.Time) (Verdict, error) {
	var v Verdict
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		// The first break makes the row; another counts on it. Two replicas
		// that note one break at once keep one row.
		if _, err := tx.Exec(ctx, `INSERT INTO metric_verdicts (metric_verdict_id, metric_name, metric_type, help_text, state, first_cluster_id, first_seen_at, breaks_count)
			VALUES ($1, $2, $3, $4, 'waiting', $5, $6, 1)
			ON CONFLICT (metric_name) DO UPDATE SET breaks_count = metric_verdicts.breaks_count + 1,
				metric_type = CASE WHEN metric_verdicts.metric_type = '' THEN excluded.metric_type ELSE metric_verdicts.metric_type END,
				help_text = CASE WHEN metric_verdicts.help_text = '' THEN excluded.help_text ELSE metric_verdicts.help_text END`,
			db.NewID(), metric, typ, clipBytes(help, MaxHelp), cluster, at.UTC()); err != nil {
			return err
		}
		var err error
		v, _, err = one(ctx, tx, metric)
		return err
	})
	return v, err
}

func (p *PG) Of(ctx context.Context, metric string) (Verdict, bool, error) {
	var v Verdict
	var ok bool
	err := p.d.Do(ctx, func(q db.Querier) error {
		var err error
		v, ok, err = one(ctx, q, metric)
		return err
	})
	return v, ok, err
}

func (p *PG) Due(ctx context.Context, since time.Time, limit int) ([]Verdict, error) {
	var out []Verdict
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, `SELECT `+columns+` FROM metric_verdicts
			WHERE state IN ('waiting', 'no-ai') OR (state = 'failed' AND (asked_at IS NULL OR asked_at < $1))
			ORDER BY first_seen_at, metric_name LIMIT $2`, since.UTC(), limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scan)
		return err
	})
	return out, err
}

func (p *PG) Claim(ctx context.Context, metric string, at, since time.Time, perDay int) (bool, error) {
	claimed := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		claimed = false
		// One claim at a time across the replicas, so that the day's cap
		// is counted once.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('221b/metric-verdicts', 0))`); err != nil {
			return err
		}
		from, to := dayOf(at)
		var asked int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM metric_verdicts WHERE asked_at >= $1 AND asked_at < $2`, from, to).Scan(&asked); err != nil {
			return err
		}
		if asked >= perDay {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE metric_verdicts SET state = 'asked', asked_at = $2, answered_at = NULL, reason_text = '', error_text = '', job_run_key = ''
			WHERE metric_name = $1 AND (state IN ('waiting', 'no-ai') OR (state = 'failed' AND (asked_at IS NULL OR asked_at < $3)))`, metric, at.UTC(), since.UTC())
		claimed = err == nil && tag.RowsAffected() == 1
		return err
	})
	return claimed, err
}

func (p *PG) Answer(ctx context.Context, metric, state, reason, runKey, errText string, at time.Time) (Verdict, bool, error) {
	var v Verdict
	var ok bool
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE metric_verdicts SET state = $2, reason_text = $3, job_run_key = $4, error_text = $5, answered_at = $6 WHERE metric_name = $1`,
			metric, state, reason, runKey, errText, at.UTC())
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		v, ok, err = one(ctx, tx, metric)
		return err
	})
	return v, ok, err
}

func (p *PG) Wait(ctx context.Context, metric, state, reason string) error {
	return p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `UPDATE metric_verdicts SET state = $2, reason_text = $3,
			asked_at = CASE WHEN state = 'asked' THEN NULL ELSE asked_at END
			WHERE metric_name = $1 AND state IN ('waiting', 'no-ai', 'asked', 'failed')`, metric, state, reason)
		return err
	})
}

func (p *PG) Stale(ctx context.Context, before, at time.Time) (int, error) {
	n := 0
	err := p.d.Do(ctx, func(q db.Querier) error {
		tag, err := q.Exec(ctx, `UPDATE metric_verdicts SET state = 'failed', error_text = 'no answer came back: the run that asked went, or never ran', answered_at = $2
			WHERE state = 'asked' AND asked_at < $1`, before.UTC(), at.UTC())
		n = int(tag.RowsAffected())
		return err
	})
	return n, err
}

// ---------- in memory ----------

// Memory keeps the verdicts in memory, for the tests.
type Memory struct {
	mu   sync.Mutex
	rows map[string]Verdict
}

// NewMemory is an empty store.
func NewMemory() *Memory { return &Memory{rows: map[string]Verdict{}} }

func clone(v Verdict) Verdict {
	for _, t := range []**time.Time{&v.AskedAt, &v.AnsweredAt} {
		if *t != nil {
			u := (*t).UTC()
			*t = &u
		}
	}
	return v
}

func (m *Memory) Note(_ context.Context, cluster, metric, help, typ string, at time.Time) (Verdict, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.rows[metric]
	if !ok {
		v = Verdict{ID: db.NewID(), Metric: metric, State: StateWaiting, FirstCluster: cluster, FirstSeen: at.UTC()}
	}
	v.Breaks++
	if v.Type == "" {
		v.Type = typ
	}
	if v.Help == "" {
		v.Help = clipBytes(help, MaxHelp)
	}
	m.rows[metric] = v
	return clone(v), nil
}

func (m *Memory) Of(_ context.Context, metric string) (Verdict, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.rows[metric]
	return clone(v), ok, nil
}

func (m *Memory) Due(_ context.Context, since time.Time, limit int) ([]Verdict, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Verdict
	for _, v := range m.rows {
		if due(v, since) {
			out = append(out, clone(v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].FirstSeen.Equal(out[j].FirstSeen) {
			return out[i].FirstSeen.Before(out[j].FirstSeen)
		}
		return out[i].Metric < out[j].Metric
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Memory) Claim(_ context.Context, metric string, at, since time.Time, perDay int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.rows[metric]
	if !ok || !due(v, since) {
		return false, nil
	}
	from, to := dayOf(at)
	asked := 0
	for _, x := range m.rows {
		if x.AskedAt != nil && !x.AskedAt.Before(from) && x.AskedAt.Before(to) {
			asked++
		}
	}
	if asked >= perDay {
		return false, nil
	}
	t := at.UTC()
	v.State, v.AskedAt, v.AnsweredAt, v.Reason, v.Error, v.RunKey = StateAsked, &t, nil, "", "", ""
	m.rows[metric] = v
	return true, nil
}

func (m *Memory) Answer(_ context.Context, metric, state, reason, runKey, errText string, at time.Time) (Verdict, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.rows[metric]
	if !ok {
		return Verdict{}, false, nil
	}
	t := at.UTC()
	v.State, v.Reason, v.RunKey, v.Error, v.AnsweredAt = state, reason, runKey, errText, &t
	m.rows[metric] = v
	return clone(v), true, nil
}

func (m *Memory) Wait(_ context.Context, metric, state, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.rows[metric]
	if !ok || !slices.Contains([]string{StateWaiting, StateNoAI, StateAsked, StateFailed}, v.State) {
		return nil
	}
	if v.State == StateAsked {
		v.AskedAt = nil
	}
	v.State, v.Reason = state, reason
	m.rows[metric] = v
	return nil
}

func (m *Memory) Stale(_ context.Context, before, at time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, v := range m.rows {
		if v.State == StateAsked && v.AskedAt != nil && v.AskedAt.Before(before) {
			t := at.UTC()
			v.State, v.Error, v.AnsweredAt = StateFailed, "no answer came back: the run that asked went, or never ran", &t
			m.rows[k] = v
			n++
		}
	}
	return n, nil
}
