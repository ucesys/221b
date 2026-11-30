package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// A drift difference a person decided stays quiet (owner-36): after its
// card is approved or rejected, the same difference is not proposed again
// until what differs changes, or it goes away and comes back. A card that
// expired, or that a newer one replaced, was not decided.
//
// Two differences are the same when they are of the same cluster, host
// (its name in lower case) and field (address, answering or documented),
// with the same value in the document and the same in the console. Which
// document says it, its title and its version are not part of it.
//
// A difference has a row from the check that first proposes it until a
// check no longer finds it. A decision made while it has its row is kept
// on the row, at once (DriftDecided) and, for one made where that did not
// reach (a replica that stopped, or of an earlier release), at the next
// check, from the cards (Decider). An older decision on the same values
// is of a time before the difference went away, and is not counted.

// The decisions on a difference.
const (
	DriftApproved = "approved"
	DriftRejected = "rejected"
)

// DriftDecision is what was decided on a drift check's card.
type DriftDecision struct {
	// Args are the arguments of the card's record of the difference.
	Args map[string]any
	// Card is the card's id ("PC-12").
	Card string
	// Verdict is DriftApproved or DriftRejected.
	Verdict string
	At      time.Time
}

// Decider is a Proposer that also gives the decisions on the drift
// checks' cards it keeps.
type Decider interface {
	DriftDecisions(ctx context.Context) ([]DriftDecision, error)
}

// difference is one difference a check found.
type difference struct {
	driftRow
	dedup, title, reasoning, rule string
	// st is the document that says otherwise; nil for none.
	st *ItemState
	h  ConsoleHost
	// off says its document's source is off: it is there still, and is
	// not proposed.
	off bool
}

func (d difference) args() map[string]any {
	return map[string]any{"record": "host", "name": d.Name, "cluster": d.Cluster, "field": d.Field, "document": d.Document, "console": d.Console}
}

// driftRow is a difference as it is kept.
type driftRow struct {
	ID                         string
	Cluster, Kind, Name, Field string
	Document, Console          string
	Found                      time.Time
	Decision                   string
	Decided                    time.Time
	Card                       string
}

// words say what was decided, for the run's report.
func (r driftRow) words() string {
	out := r.Decision + " on " + r.Decided.UTC().Format("2006-01-02")
	if r.Card != "" {
		out += " (" + r.Card + ")"
	}
	return out + ", and nothing about it has changed since"
}

// kept is a text as a column takes it.
func kept(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(strings.TrimSpace(s), "�"), "\x00", "�")
}

// driftID names a difference by what makes it the one it is.
func driftID(cluster, name, field, document, console string) string {
	b, _ := json.Marshal([]string{kept(cluster), strings.ToLower(kept(name)), kept(field), kept(document), kept(console)})
	return hashOf(b)
}

// driftBook keeps the differences: in the database, or in memory without
// one (a test).
type driftBook interface {
	all(ctx context.Context) (map[string]driftRow, error)
	get(ctx context.Context, id string) (driftRow, bool, error)
	// change adds the rows not there yet and deletes those gone, at once.
	change(ctx context.Context, add []driftRow, gone []string) error
	// decide keeps a decision on an undecided difference found by then.
	decide(ctx context.Context, id string, d DriftDecision) error
}

// DriftDecided keeps what was decided on a drift check's card, on
// whichever replica it was.
func (s *Service) DriftDecided(ctx context.Context, d DriftDecision) error {
	str := func(k string) string { v, _ := d.Args[k].(string); return v }
	if str("name") == "" || str("field") == "" || (d.Verdict != DriftApproved && d.Verdict != DriftRejected) || d.At.IsZero() {
		return nil
	}
	return s.drifts.decide(ctx, driftID(str("cluster"), str("name"), str("field"), str("document"), str("console")), d)
}

// driftTurn brings the differences kept up to those a check found: the
// decisions the cards hold, those gone, and those to propose, which have
// their row before they have a card. looked says whether the check could
// see whether a difference kept and not found is gone. It returns the
// differences kept then. An error proposes nothing: a difference decided
// must not be proposed, nor one gone stay decided.
func (s *Service) driftTurn(ctx context.Context, found []difference, propose []difference, looked func(driftRow) bool, now time.Time) error {
	if dec, ok := s.o.Proposer.(Decider); ok {
		list, err := dec.DriftDecisions(ctx)
		if err != nil {
			return fmt.Errorf("reading what was decided on the differences proposed before: %w", err)
		}
		for _, d := range list {
			if err := s.DriftDecided(ctx, d); err != nil {
				return fmt.Errorf("keeping what was decided on a difference: %w", err)
			}
		}
	}
	rows, err := s.drifts.all(ctx)
	if err != nil {
		return fmt.Errorf("reading the differences found before: %w", err)
	}
	var gone []string
	for id, r := range rows {
		if !slices.ContainsFunc(found, func(d difference) bool { return d.ID == id }) && looked(r) {
			gone = append(gone, id)
		}
	}
	var add []driftRow
	for _, d := range propose {
		if _, ok := rows[d.ID]; !ok {
			r := d.driftRow
			r.Found = now
			add = append(add, r)
		}
	}
	if err := s.drifts.change(ctx, add, gone); err != nil {
		return fmt.Errorf("keeping the differences found: %w", err)
	}
	return nil
}

// ---------- in memory ----------

type memoryDrifts struct {
	mu   sync.Mutex
	rows map[string]driftRow
}

func (m *memoryDrifts) all(context.Context) (map[string]driftRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]driftRow{}
	for id, r := range m.rows {
		out[id] = r
	}
	return out, nil
}

func (m *memoryDrifts) get(_ context.Context, id string) (driftRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	return r, ok, nil
}

func (m *memoryDrifts) change(_ context.Context, add []driftRow, gone []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[string]driftRow{}
	}
	for _, id := range gone {
		delete(m.rows, id)
	}
	for _, r := range add {
		if _, ok := m.rows[r.ID]; !ok {
			m.rows[r.ID] = r
		}
	}
	return nil
}

func (m *memoryDrifts) decide(_ context.Context, id string, d DriftDecision) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[id]; ok && r.Decision == "" && !d.At.Before(r.Found) {
		r.Decision, r.Decided, r.Card = d.Verdict, d.At, d.Card
		m.rows[id] = r
	}
	return nil
}

// ---------- in the database ----------

type pgDrifts struct{ d *db.DB }

const driftColumns = "drift_difference_id, cluster_id, kind, name, field, document_value, console_value, found_at, decision, decided_at, change_key"

func scanDrift(row pgx.CollectableRow) (driftRow, error) {
	var r driftRow
	var decided *time.Time
	err := row.Scan(&r.ID, &r.Cluster, &r.Kind, &r.Name, &r.Field, &r.Document, &r.Console, &r.Found, &r.Decision, &decided, &r.Card)
	r.Found, r.Decided = r.Found.UTC(), pgTimeOf(decided)
	return r, err
}

func (p pgDrifts) all(ctx context.Context) (map[string]driftRow, error) {
	out := map[string]driftRow{}
	err := p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, "SELECT "+driftColumns+" FROM drift_differences")
		if err != nil {
			return err
		}
		list, err := pgx.CollectRows(rows, scanDrift)
		for _, r := range list {
			out[r.ID] = r
		}
		return err
	})
	return out, err
}

func (p pgDrifts) get(ctx context.Context, id string) (r driftRow, ok bool, err error) {
	err = p.d.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, "SELECT "+driftColumns+" FROM drift_differences WHERE drift_difference_id = $1", id)
		if err != nil {
			return err
		}
		r, err = pgx.CollectExactlyOneRow(rows, scanDrift)
		ok = err == nil
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return r, ok, err
}

func (p pgDrifts) change(ctx context.Context, add []driftRow, gone []string) error {
	if len(add) == 0 && len(gone) == 0 {
		return nil
	}
	return p.d.Tx(ctx, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		if len(gone) > 0 {
			b.Queue("DELETE FROM drift_differences WHERE drift_difference_id = ANY($1)", gone)
		}
		for _, r := range add {
			b.Queue(`INSERT INTO drift_differences (drift_difference_id, cluster_id, kind, name, field, document_value, console_value, found_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (drift_difference_id) DO NOTHING`,
				r.ID, kept(r.Cluster), r.Kind, kept(r.Name), r.Field, kept(r.Document), kept(r.Console), pgAt(r.Found))
		}
		return tx.SendBatch(ctx, b).Close()
	})
}

func (p pgDrifts) decide(ctx context.Context, id string, d DriftDecision) error {
	return p.d.Do(ctx, func(q db.Querier) error {
		_, err := q.Exec(ctx, `UPDATE drift_differences SET decision = $2, decided_at = $3, change_key = $4
			WHERE drift_difference_id = $1 AND decision = '' AND found_at <= $3`, id, d.Verdict, pgAt(d.At), kept(d.Card))
		return err
	})
}
