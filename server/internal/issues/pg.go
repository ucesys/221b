package issues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/kv"
)

// The cases, the known issues and the service catalogue in the database
// (Phase 13, DB-52 to DB-54), every field a column. The service is
// unchanged.
//
//   - A case is an object with several keys and one version (kv.Objects):
//     CasesPG keeps it as a row of cases with a version column, the case's
//     messages and people in tables of their own. The keys other packages
//     keep in the object (the work on the case, its conversation with
//     Sherlock) are CaseParts they give.
//   - The index, the known issues and the settings are read and saved at
//     one version: a db.DocSet. The index's lines are not kept: every line
//     is lineOf(case), so they are read from the cases' rows, and the
//     index's document writes only its counter and the archived counts.

const (
	indexScope  = "case-index"
	knownScope  = "known-issues"
	issuesScope = "issues"
)

func pgSame(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func pgList[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func pgListOf[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return append([]T(nil), s...)
}

// Times as columns take them and give them: UTC; none for a zero time
// where the document leaves it out.
func pgAt(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

func pgAtOrNone(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return pgAt(t)
}

func pgAtPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return pgAt(*t)
}

func pgTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}

// A person as four columns, the first none for no person, and back.
func pgPerson(p *Person) (*string, string, string, bool) {
	if p == nil {
		return nil, "", "", false
	}
	id := p.ID
	return &id, p.Name, p.Email, p.System
}

func pgPersonOf(key *string, name, email string, system bool) *Person {
	if key == nil {
		return nil
	}
	return &Person{ID: *key, Name: name, Email: email, System: system}
}

func pgActor(a *Actor) (*string, string) {
	if a == nil {
		return nil, ""
	}
	n := a.Name
	return &n, a.Kind
}

func pgActorOf(name *string, kind string) *Actor {
	if name == nil {
		return nil
	}
	return &Actor{Name: *name, Kind: kind}
}

func pgLoadScope(ctx context.Context, q db.Querier, scope string, v any) (bool, error) {
	b, _, err := db.LoadScope(ctx, q, scope)
	if errors.Is(err, db.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func pgSaveScope(ctx context.Context, tx pgx.Tx, scope string, v any) error {
	b, _ := json.Marshal(v)
	_, err := db.SaveScope(ctx, tx, scope, b, db.AnyVersion, "")
	return err
}

// ---------- a case's row ----------

// caseRow is the columns of cases that hold a case, in the order they
// are written.
type caseRow struct {
	Number       int      `col:"case_number"`
	Title        string   `col:"title"`
	LineTitle    string   `col:"line_title"`
	Involved     []string `col:"involved"`
	Source       string   `col:"source"`
	Cluster      string   `col:"cluster_id"`
	Object       string   `col:"object"`
	OpenedKey    *string  `col:"opened_by_key"`
	OpenedName   string   `col:"opened_by_name"`
	OpenedEmail  string   `col:"opened_by_email"`
	OpenedSystem bool     `col:"opened_by_is_system"`
	KeyCluster   *string  `col:"key_cluster_id"`
	KeyObject    string   `col:"key_object"`
	KeyCheck     string   `col:"key_check"`
	Job          string   `col:"job_id"`
	Run          string   `col:"run_key"`
	Finding      string   `col:"finding_key"`
	Severity     string   `col:"severity"`

	SeenCount   *int       `col:"seen_count"`
	SeenFirst   *time.Time `col:"seen_first_at"`
	SeenLast    *time.Time `col:"seen_last_at"`
	SeenRun     string     `col:"seen_run_key"`
	SeenFinding string     `col:"seen_finding_key"`
	SeenAs      string     `col:"seen_as"`

	PrevCase    *int       `col:"previous_case_number"`
	PrevOutcome string     `col:"previous_outcome"`
	PrevExplain string     `col:"previous_explanation"`
	PrevBy      string     `col:"previous_by"`
	PrevAt      *time.Time `col:"previous_at"`

	Exception     string     `col:"exception_key"`
	RCA           string     `col:"rca_key"`
	RCACause      string     `col:"rca_cause"`
	VerifyPending bool       `col:"is_verify_pending"`
	Verified      *time.Time `col:"verified_at"`
	VerRun        *string    `col:"verified_run_key"`
	VerJob        string     `col:"verified_job_id"`
	VerAt         *time.Time `col:"verified_run_at"`
	VerEvidence   string     `col:"verified_evidence"`
	Unchecked     int        `col:"unchecked_count"`
	UncheckedWhy  string     `col:"unchecked_why"`
	UncheckedRun  string     `col:"unchecked_run_key"`
	SLAFrom       *time.Time `col:"sla_from_at"`

	ClosedKey    *string `col:"closed_by_key"`
	ClosedName   string  `col:"closed_by_name"`
	ClosedEmail  string  `col:"closed_by_email"`
	ClosedSystem bool    `col:"closed_by_is_system"`
	FixProposed  bool    `col:"is_fix_proposed"`

	AppliedCard  *string    `col:"applied_change_key"`
	AppliedTitle string     `col:"applied_title"`
	AppliedBy    string     `col:"applied_by"`
	AppliedAt    *time.Time `col:"applied_at"`
	Verification string     `col:"verification"`
	Type         string     `col:"type"`
	Incident     string     `col:"incident"`

	CreatedByName *string    `col:"created_by_name"`
	CreatedByKind string     `col:"created_by_kind"`
	LastByName    *string    `col:"last_by_name"`
	LastByKind    string     `col:"last_by_kind"`
	LastAt        *time.Time `col:"last_at"`
	Queued        *time.Time `col:"analysis_queued_at"`

	Text     string `col:"body"`
	Scrubbed bool   `col:"is_scrubbed"`
	Pruned   bool   `col:"is_pruned"`

	ReporterKey    string  `col:"reporter_key"`
	ReporterName   string  `col:"reporter_name"`
	ReporterEmail  string  `col:"reporter_email"`
	ReporterSystem bool    `col:"reporter_is_system"`
	FiledKey       *string `col:"filed_by_key"`
	FiledName      string  `col:"filed_by_name"`
	FiledEmail     string  `col:"filed_by_email"`
	FiledSystem    bool    `col:"filed_by_is_system"`

	Created     *time.Time `col:"created_at"`
	Updated     *time.Time `col:"updated_at"`
	Status      string     `col:"status"`
	StatusAt    *time.Time `col:"status_at"`
	Outcome     string     `col:"outcome"`
	Explanation string     `col:"explanation"`
	Priority    int        `col:"priority"`
	PriorityBy  string     `col:"priority_by"`

	OwnerKey    *string `col:"owner_key"`
	OwnerName   string  `col:"owner_name"`
	OwnerEmail  string  `col:"owner_email"`
	OwnerSystem bool    `col:"owner_is_system"`

	Service           string   `col:"service_key"`
	ServiceConfidence int      `col:"service_confidence"`
	ServiceBy         string   `col:"service_by"`
	KnownIssue        string   `col:"known_issue_key"`
	MatchConfidence   int      `col:"match_confidence"`
	Rejected          []string `col:"rejected"`

	Waiting   *time.Time `col:"waiting_at"`
	Technical string     `col:"technical"`
	Plain     string     `col:"plain"`
	Cause     string     `col:"cause"`
	Evidence  []string   `col:"evidence"`

	Acknowledged  *time.Time `col:"acknowledged_at"`
	FirstResponse *time.Time `col:"first_response_at"`
	Resolved      *time.Time `col:"resolved_at"`
	Closed        *time.Time `col:"closed_at"`
	LastReporter  *time.Time `col:"last_reporter_at"`
	Reopened      int        `col:"reopened_count"`

	// One case for one failure (CF-117, CF-119): the key its alerts are
	// grouped under, and the case it was merged into, by its number (the
	// key, merged_into_case_id, is written beside it).
	CorrelationKey string `col:"correlation_key"`
	MergedInto     int    `col:"merged_into_case_number"`
}

func caseToRow(c *Case) caseRow {
	r := caseRow{Number: c.Number, Title: c.Title, Source: c.Source, Cluster: c.Cluster, Object: c.Object, Job: c.Job, Run: c.Run, Finding: c.Finding, Severity: c.Severity,
		Exception: c.Exception, RCA: c.RCA, RCACause: c.RCACause, VerifyPending: c.VerifyPending, Verified: pgAtPtr(c.Verified), Unchecked: c.Unchecked,
		UncheckedWhy: c.UncheckedWhy, UncheckedRun: c.UncheckedRun, SLAFrom: pgAtPtr(c.SLAFrom), FixProposed: c.FixProposed, Verification: c.Verification, Type: c.Type,
		Incident: c.Incident, LastAt: pgAtPtr(c.LastAt), Queued: pgAtPtr(c.AnalysisQueued), Text: c.Text, Scrubbed: c.Scrubbed, Pruned: c.Pruned,
		ReporterKey: c.Reporter.ID, ReporterName: c.Reporter.Name, ReporterEmail: c.Reporter.Email, ReporterSystem: c.Reporter.System,
		Created: pgAt(c.Created), Updated: pgAt(c.Updated), Status: string(c.Status), StatusAt: pgAt(c.StatusAt), Outcome: string(c.Outcome), Explanation: c.Explanation,
		Priority: c.Priority, PriorityBy: c.PriorityBy, Service: c.Service, ServiceConfidence: c.ServiceConfidence, ServiceBy: c.ServiceBy, KnownIssue: c.KnownIssue,
		MatchConfidence: c.MatchConfidence, Rejected: pgList(c.Rejected), Waiting: pgAtPtr(c.Waiting), Technical: c.Technical, Plain: c.Plain, Cause: c.Cause,
		Evidence: pgList(c.Evidence), Acknowledged: pgAtPtr(c.Acknowledged), FirstResponse: pgAtPtr(c.FirstResponse), Resolved: pgAtPtr(c.Resolved), Closed: pgAtPtr(c.Closed),
		LastReporter: pgAt(c.LastReporter), Reopened: c.Reopened, CorrelationKey: c.CorrelationKey, MergedInto: c.MergedInto}
	r.OpenedKey, r.OpenedName, r.OpenedEmail, r.OpenedSystem = pgPerson(c.OpenedBy)
	r.ClosedKey, r.ClosedName, r.ClosedEmail, r.ClosedSystem = pgPerson(c.ClosedBy)
	r.FiledKey, r.FiledName, r.FiledEmail, r.FiledSystem = pgPerson(c.FiledBy)
	r.OwnerKey, r.OwnerName, r.OwnerEmail, r.OwnerSystem = pgPerson(c.Owner)
	r.CreatedByName, r.CreatedByKind = pgActor(c.CreatedBy)
	r.LastByName, r.LastByKind = pgActor(c.LastBy)
	if k := c.Key; k != nil {
		r.KeyCluster, r.KeyObject, r.KeyCheck = &k.Cluster, k.Object, k.Check
	}
	if s := c.Seen; s != nil {
		r.SeenCount, r.SeenFirst, r.SeenLast, r.SeenRun, r.SeenFinding, r.SeenAs = &s.Count, pgAt(s.First), pgAt(s.Last), s.Run, s.Finding, s.As
	}
	if p := c.Previous; p != nil {
		r.PrevCase, r.PrevOutcome, r.PrevExplain, r.PrevBy, r.PrevAt = &p.Case, string(p.Outcome), p.Explanation, p.By, pgAt(p.At)
	}
	if v := c.VerifiedBy; v != nil {
		r.VerRun, r.VerJob, r.VerAt, r.VerEvidence = &v.Run, v.Job, pgAt(v.At), v.Evidence
	}
	if a := c.AppliedBy; a != nil {
		r.AppliedCard, r.AppliedTitle, r.AppliedBy, r.AppliedAt = &a.Card, a.Title, a.By, pgAt(a.At)
	}
	// What the case's line in the list shows that the row's other columns
	// do not say: the title worked out from the text, and who is involved,
	// worked out from the messages.
	line := lineOf(c)
	r.LineTitle, r.Involved = line.Title, pgList(line.Involved)
	return r
}

// rowToCase is the case a row holds, without its messages, watchers and
// approvers.
func rowToCase(r *caseRow) Case {
	c := Case{Number: r.Number, Title: r.Title, Source: r.Source, Cluster: r.Cluster, Object: r.Object, Job: r.Job, Run: r.Run, Finding: r.Finding, Severity: r.Severity,
		Exception: r.Exception, RCA: r.RCA, RCACause: r.RCACause, VerifyPending: r.VerifyPending, Verified: pgAtPtr(r.Verified), Unchecked: r.Unchecked,
		UncheckedWhy: r.UncheckedWhy, UncheckedRun: r.UncheckedRun, SLAFrom: pgAtPtr(r.SLAFrom), FixProposed: r.FixProposed, Verification: r.Verification, Type: r.Type,
		Incident: r.Incident, LastAt: pgAtPtr(r.LastAt), AnalysisQueued: pgAtPtr(r.Queued), Text: r.Text, Scrubbed: r.Scrubbed, Pruned: r.Pruned,
		Reporter: Person{ID: r.ReporterKey, Name: r.ReporterName, Email: r.ReporterEmail, System: r.ReporterSystem},
		Created:  pgTime(r.Created), Updated: pgTime(r.Updated), Status: Status(r.Status), StatusAt: pgTime(r.StatusAt), Outcome: Outcome(r.Outcome), Explanation: r.Explanation,
		Priority: r.Priority, PriorityBy: r.PriorityBy, Service: r.Service, ServiceConfidence: r.ServiceConfidence, ServiceBy: r.ServiceBy, KnownIssue: r.KnownIssue,
		MatchConfidence: r.MatchConfidence, Rejected: pgListOf(r.Rejected), Waiting: pgAtPtr(r.Waiting), Technical: r.Technical, Plain: r.Plain, Cause: r.Cause,
		Evidence: pgListOf(r.Evidence), Acknowledged: pgAtPtr(r.Acknowledged), FirstResponse: pgAtPtr(r.FirstResponse), Resolved: pgAtPtr(r.Resolved), Closed: pgAtPtr(r.Closed),
		LastReporter: pgTime(r.LastReporter), Reopened: r.Reopened, CorrelationKey: r.CorrelationKey, MergedInto: r.MergedInto}
	c.OpenedBy = pgPersonOf(r.OpenedKey, r.OpenedName, r.OpenedEmail, r.OpenedSystem)
	c.ClosedBy = pgPersonOf(r.ClosedKey, r.ClosedName, r.ClosedEmail, r.ClosedSystem)
	c.FiledBy = pgPersonOf(r.FiledKey, r.FiledName, r.FiledEmail, r.FiledSystem)
	c.Owner = pgPersonOf(r.OwnerKey, r.OwnerName, r.OwnerEmail, r.OwnerSystem)
	c.CreatedBy, c.LastBy = pgActorOf(r.CreatedByName, r.CreatedByKind), pgActorOf(r.LastByName, r.LastByKind)
	if r.KeyCluster != nil {
		c.Key = &Key{Cluster: *r.KeyCluster, Object: r.KeyObject, Check: r.KeyCheck}
	}
	if r.SeenCount != nil {
		c.Seen = &Seen{Count: *r.SeenCount, First: pgTime(r.SeenFirst), Last: pgTime(r.SeenLast), Run: r.SeenRun, Finding: r.SeenFinding, As: r.SeenAs}
	}
	if r.PrevCase != nil {
		c.Previous = &PreviousClose{Case: *r.PrevCase, Outcome: Outcome(r.PrevOutcome), Explanation: r.PrevExplain, By: r.PrevBy, At: pgTime(r.PrevAt)}
	}
	if r.VerRun != nil {
		c.VerifiedBy = &VerifiedBy{Run: *r.VerRun, Job: r.VerJob, At: pgTime(r.VerAt), Evidence: r.VerEvidence}
	}
	if r.AppliedCard != nil {
		c.AppliedBy = &AppliedChange{Card: *r.AppliedCard, Title: r.AppliedTitle, By: r.AppliedBy, At: pgTime(r.AppliedAt)}
	}
	return c
}

// The two roles of case_people.
const (
	roleWatcher  = "watcher"
	roleApprover = "approver"
)

// readCase is the case a row holds, whole.
func readCase(ctx context.Context, q db.Querier, id string) (Case, error) {
	var row caseRow
	if err := q.QueryRow(ctx, db.SelectSQL("cases", &row, "WHERE case_id = $1"), id).Scan(db.Fields(&row)...); err != nil {
		return Case{}, err
	}
	c := rowToCase(&row)
	var err error
	if c.Messages, err = readMessages(ctx, q, id); err != nil {
		return c, err
	}
	people, err := readPeople(ctx, q, id)
	if err != nil {
		return c, err
	}
	c.Watchers, c.Approvers = people[roleWatcher], people[roleApprover]
	links, err := readLinks(ctx, q, id)
	if err != nil {
		return c, err
	}
	links.set(&c)
	if c.Signals, err = readSignals(ctx, q, id); err != nil {
		return c, err
	}
	return c, nil
}

// ---------- a case's signals (CF-117) ----------

// readSignals are the alerts attached to a case, in order.
func readSignals(ctx context.Context, q db.Querier, id string) ([]Signal, error) {
	rows, err := q.Query(ctx, `SELECT cluster_id, alert_key, alert_name, object, attached_at, attached_by_key, attached_by_name, reason
		FROM case_signals WHERE case_id = $1 ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	var out []Signal
	var g Signal
	_, err = pgx.ForEachRow(rows, []any{&g.Cluster, &g.Key, &g.Name, &g.Object, &g.At, &g.ByKey, &g.By, &g.Why}, func() error {
		x := g
		x.At = x.At.UTC()
		out = append(out, x)
		return nil
	})
	return out, err
}

// signalValues are a signal's columns after case_id and position.
func signalValues(g *Signal) []any {
	return []any{g.Cluster, g.Key, g.Name, g.Object, pgAt(g.At), g.ByKey, g.By, g.Why}
}

// writeSignals changes a case's signals to next, touching only the rows
// that changed: an alert attached is one row inserted.
func writeSignals(b *pgx.Batch, id string, was, next []Signal) {
	for i := range next {
		now := signalValues(&next[i])
		if i < len(was) {
			if sameValues(signalValues(&was[i]), now) {
				continue
			}
			b.Queue(`UPDATE case_signals SET cluster_id = $3, alert_key = $4, alert_name = $5, object = $6, attached_at = $7, attached_by_key = $8, attached_by_name = $9, reason = $10
				WHERE case_id = $1 AND position = $2`, append([]any{id, i}, now...)...)
			continue
		}
		b.Queue(`INSERT INTO case_signals (case_signal_id, case_id, position, cluster_id, alert_key, alert_name, object, attached_at, attached_by_key, attached_by_name, reason)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`, append([]any{db.NewID(), id, i}, now...)...)
	}
	if len(was) > len(next) {
		b.Queue("DELETE FROM case_signals WHERE case_id = $1 AND position >= $2", id, len(next))
	}
}

// ---------- a case's links ----------

// The kinds of case_links: the other cases a case names.
const (
	linkDuplicateOf = "duplicate_of"
	linkRegression  = "regression_of"
	linkSameAs      = "same_as"
	linkPossibleDup = "possible_duplicate_of"
	linkSimilar     = "similar"
)

// caseLink is a row of case_links but its case and its key.
type caseLink struct {
	kind     string
	position int
	number   int
}

type caseLinks []caseLink

// linksOf are the links a case names, in the order they are written.
func linksOf(c *Case) caseLinks {
	var out caseLinks
	for _, l := range []struct {
		kind string
		n    int
	}{{linkDuplicateOf, c.DuplicateOf}, {linkRegression, c.RegressionOf}, {linkSameAs, c.SameAs}, {linkPossibleDup, c.PossibleDuplicateOf}} {
		if l.n != 0 {
			out = append(out, caseLink{l.kind, 0, l.n})
		}
	}
	for i, n := range c.Similar {
		out = append(out, caseLink{linkSimilar, i, n})
	}
	return out
}

// set gives a case the links.
func (ls caseLinks) set(c *Case) {
	c.DuplicateOf, c.RegressionOf, c.SameAs, c.PossibleDuplicateOf, c.Similar = 0, 0, 0, 0, nil
	for _, l := range ls {
		switch l.kind {
		case linkDuplicateOf:
			c.DuplicateOf = l.number
		case linkRegression:
			c.RegressionOf = l.number
		case linkSameAs:
			c.SameAs = l.number
		case linkPossibleDup:
			c.PossibleDuplicateOf = l.number
		case linkSimilar:
			c.Similar = append(c.Similar, l.number)
		}
	}
}

func readLinks(ctx context.Context, q db.Querier, id string) (caseLinks, error) {
	rows, err := q.Query(ctx, `SELECT kind, position, linked_case_number FROM case_links WHERE case_id = $1
		ORDER BY array_position(ARRAY['duplicate_of', 'regression_of', 'same_as', 'possible_duplicate_of', 'similar'], kind), position`, id)
	if err != nil {
		return nil, err
	}
	var out caseLinks
	var l caseLink
	_, err = pgx.ForEachRow(rows, []any{&l.kind, &l.position, &l.number}, func() error {
		out = append(out, l)
		return nil
	})
	return out, err
}

// sqlCaseOf is the key of the case a number names, none when it has no
// row: a case's object is named by its number.
const sqlCaseOf = "(SELECT t.case_id FROM cases t WHERE t.object_name = ($1::integer)::text)"

// keyLink is a statement that gives the links naming a case the case's
// key ($1) once it has a row: by its number ($2), or byName by the id
// people read ("C-12", DB-90).
type keyLink struct {
	sql    string
	byName bool
}

// keyLinks are what keyLinksTo runs, each through an index: a case's
// making reads no other case (issues#13). A case merged into one made
// after it is keyed by relinkMerged instead, which only a copy or a
// restore needs: a merge's target is open, so it has a row already.
var keyLinks = []keyLink{
	{"UPDATE case_links SET linked_case_id = $1 WHERE linked_case_id IS NULL AND linked_case_number = $2", false},
	// What other domains name it by, as people read it (DB-90).
	{"UPDATE rca_cases SET linked_case_id = $1 WHERE linked_case_id IS NULL AND linked_case_key = $2", true},
	{"UPDATE findings SET case_id = $1 WHERE case_id IS NULL AND case_key = $2", true},
	{"UPDATE exceptions SET case_id = $1 WHERE case_id IS NULL AND case_key = $2", true},
	{"UPDATE change_resolves SET resolved_case_id = $1 WHERE resolved_case_id IS NULL AND resolved_key = $2", true},
}

// keyLinksTo gives the links that name a case by its number the case's
// key, now that it has a row: a case made after a case that names it, or
// copied after it (DB-89).
func keyLinksTo(ctx context.Context, tx pgx.Tx, id, name string) error {
	n, err := strconv.Atoi(name)
	if err != nil || strconv.Itoa(n) != name {
		return nil
	}
	for _, k := range keyLinks {
		var arg any = n
		if k.byName {
			arg = "C-" + name
		}
		if _, err := tx.Exec(ctx, k.sql, id, arg); err != nil {
			return err
		}
	}
	return nil
}

// sqlRelinkMerged keys every case merged into a case that has a row now,
// in one statement: after a copy or a restore made the target after it.
const sqlRelinkMerged = `UPDATE cases c SET merged_into_case_id = t.case_id FROM cases t
	WHERE c.merged_into_case_id IS NULL AND c.merged_into_case_number > 0 AND t.object_name = c.merged_into_case_number::text`

// RelinkMerged keys the cases merged into a case made after them (DB-98).
func (s *CasesPG) RelinkMerged(ctx context.Context) error {
	return s.DB.Tx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sqlRelinkMerged)
		return err
	})
}

// readMessages are a case's messages, in order.
func readMessages(ctx context.Context, q db.Querier, id string) ([]Message, error) {
	rows, err := q.Query(ctx, `SELECT message_number, at, kind, from_key, from_name, from_email, from_is_system, body, is_draft, draft_by, is_internal,
			sent_by_key, sent_by_name, sent_by_email, sent_by_is_system
		FROM case_messages WHERE case_id = $1 ORDER BY position`, id)
	if err != nil {
		return nil, err
	}
	var out []Message
	var m Message
	var when time.Time
	var kind, sentName, sentEmail string
	var sentKey *string
	var sentSystem bool
	_, err = pgx.ForEachRow(rows, []any{&m.ID, &when, &kind, &m.From.ID, &m.From.Name, &m.From.Email, &m.From.System, &m.Text, &m.Draft, &m.DraftBy, &m.Internal,
		&sentKey, &sentName, &sentEmail, &sentSystem}, func() error {
		x := m
		x.At, x.Kind, x.SentBy = when.UTC(), MessageKind(kind), pgPersonOf(sentKey, sentName, sentEmail, sentSystem)
		out = append(out, x)
		return nil
	})
	return out, err
}

// readPeople are a case's watchers and approvers, by role, in order.
func readPeople(ctx context.Context, q db.Querier, id string) (map[string][]Person, error) {
	rows, err := q.Query(ctx, "SELECT role, person_key, person_name, person_email, person_is_system FROM case_people WHERE case_id = $1 ORDER BY role, position", id)
	if err != nil {
		return nil, err
	}
	out := map[string][]Person{}
	var role string
	var p Person
	_, err = pgx.ForEachRow(rows, []any{&role, &p.ID, &p.Name, &p.Email, &p.System}, func() error {
		out[role] = append(out[role], p)
		return nil
	})
	return out, err
}

// messageValues are a message's columns after case_id and position, as
// they are written.
func messageValues(m *Message) []any {
	sk, sn, se, ss := pgPerson(m.SentBy)
	return []any{m.ID, pgAt(m.At), string(m.Kind), m.From.ID, m.From.Name, m.From.Email, m.From.System, m.Text, m.Draft, m.DraftBy, m.Internal, sk, sn, se, ss}
}

// sameValues says two rows' values are the same as the database keeps
// them: times to the microsecond.
func sameValues(a, b []any) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, isTime := a[i].(*time.Time)
		if y, ok := b[i].(*time.Time); isTime && ok {
			if (x == nil) != (y == nil) || x != nil && !x.Truncate(time.Microsecond).Equal(y.Truncate(time.Microsecond)) {
				return false
			}
			continue
		}
		if !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

// writeCase changes a case's row and what hangs from it to hold c,
// touching only its own rows, and of those only what changed: a message
// added is one row inserted (DB-88). The case's row is updated once, with
// its service's key and the object's version moved on (the twelfth
// cluster test's F3: three updates a save).
func writeCase(ctx context.Context, tx pgx.Tx, id string, c *Case) error {
	row := caseToRow(c)
	was, err := readMessages(ctx, tx, id)
	if err != nil {
		return err
	}
	people, err := readPeople(ctx, tx, id)
	if err != nil {
		return err
	}
	links, err := readLinks(ctx, tx, id)
	if err != nil {
		return err
	}
	signals, err := readSignals(ctx, tx, id)
	if err != nil {
		return err
	}
	b := &pgx.Batch{}
	writeSignals(b, id, signals, c.Signals)
	// The links, written again only when they changed: each with the key
	// of the case it names, while that case has a row, and its number.
	if next := linksOf(c); !reflect.DeepEqual(links, next) && (len(links) > 0 || len(next) > 0) {
		b.Queue("DELETE FROM case_links WHERE case_id = $1", id)
		for _, l := range next {
			b.Queue("INSERT INTO case_links (case_id, kind, position, linked_case_id, linked_case_number) VALUES ($2, $3, $4, "+sqlCaseOf+", $1)", l.number, id, l.kind, l.position)
		}
	}
	// Its service's key, beside the service's id, while the service has a row.
	cols := db.Columns(&row)
	service := "$" + strconv.Itoa(slices.Index(cols, "service_key")+1)
	// And the key of the case it was merged into, beside its number.
	merged := "$" + strconv.Itoa(slices.Index(cols, "merged_into_case_number")+1)
	b.Queue(strings.Replace(db.UpdateSQL("cases", &row, "case_id = $"+strconv.Itoa(len(cols)+1)), " WHERE ",
		", is_case_kept = true, service_id = (SELECT s.service_id FROM services s WHERE s.service_id = "+service+"), "+
			"merged_into_case_id = (SELECT t.case_id FROM cases t WHERE "+merged+"::integer > 0 AND t.object_name = ("+merged+"::integer)::text), version = version + 1 WHERE ", 1), append(db.Fields(&row), id)...)
	for i := range c.Messages {
		now := messageValues(&c.Messages[i])
		if i < len(was) {
			if sameValues(messageValues(&was[i]), now) {
				continue
			}
			b.Queue(`UPDATE case_messages SET message_number = $3, at = $4, kind = $5, from_key = $6, from_name = $7, from_email = $8, from_is_system = $9, body = $10,
					is_draft = $11, draft_by = $12, is_internal = $13, sent_by_key = $14, sent_by_name = $15, sent_by_email = $16, sent_by_is_system = $17
				WHERE case_id = $1 AND position = $2`, append([]any{id, i}, now...)...)
			continue
		}
		b.Queue(`INSERT INTO case_messages (case_id, position, message_number, at, kind, from_key, from_name, from_email, from_is_system, body, is_draft, draft_by, is_internal,
				sent_by_key, sent_by_name, sent_by_email, sent_by_is_system)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`, append([]any{id, i}, now...)...)
	}
	if len(was) > len(c.Messages) {
		b.Queue("DELETE FROM case_messages WHERE case_id = $1 AND position >= $2", id, len(c.Messages))
	}
	for _, role := range []string{roleWatcher, roleApprover} {
		next := c.Watchers
		if role == roleApprover {
			next = c.Approvers
		}
		had := people[role]
		for i, p := range next {
			if i < len(had) {
				if had[i] == p {
					continue
				}
				b.Queue("UPDATE case_people SET person_key = $4, person_name = $5, person_email = $6, person_is_system = $7 WHERE case_id = $1 AND role = $2 AND position = $3",
					id, role, i, p.ID, p.Name, p.Email, p.System)
				continue
			}
			b.Queue("INSERT INTO case_people (case_id, role, position, person_key, person_name, person_email, person_is_system) VALUES ($1, $2, $3, $4, $5, $6, $7)",
				id, role, i, p.ID, p.Name, p.Email, p.System)
		}
		if len(had) > len(next) {
			b.Queue("DELETE FROM case_people WHERE case_id = $1 AND role = $2 AND position >= $3", id, role, len(next))
		}
	}
	return tx.SendBatch(ctx, b).Close()
}

// ---------- the case objects ----------

// CasePart is a key of a case's object that another package keeps: the
// work on the case, its conversation with Sherlock. name is the object's
// name, the case's number.
type CasePart interface {
	// Read returns the key's document, and whether the case keeps one.
	Read(ctx context.Context, q db.Querier, caseID, name string) ([]byte, bool, error)
	// Write changes the rows to hold doc.
	Write(ctx context.Context, tx pgx.Tx, caseID, name string, doc []byte) error
	// Drop removes what the part keeps that does not go with the case's row.
	Drop(ctx context.Context, tx pgx.Tx, caseID, name string) error
}

// CasesPG keeps the case objects in the database: one row of cases an
// object, with one version for all its keys.
type CasesPG struct {
	DB *db.DB
	// Parts are the keys other packages keep in a case's object.
	Parts map[string]CasePart
	// Set is the service's documents, where they are this database's
	// (NewSetPG): a new case's row is then written in one transaction with
	// the index that numbers it (SaveNew). Nil saves them apart.
	Set *db.DocSet
}

// NewObject is a case object to make: its name and its case.
type NewObject struct {
	Name string
	Case []byte
}

// errApart is SaveNew's answer when no set is given.
var errApart = errors.New("the case objects are not saved with the service's documents")

// SaveNew makes the new case objects and saves the service's documents
// over version, in one transaction (issues#8, #10), and returns each new
// object's version and the documents' new version. Nothing is written on
// kv.ErrConflict: a number taken, or a document saved since. Before, a new
// case's row was committed, and listed, before the index that numbers it
// was saved: a save that failed then had to delete it, which could wipe
// another process's change to it, and when the delete failed too, the
// retry opened a second case for the same report.
func (s *CasesPG) SaveNew(ctx context.Context, news []NewObject, docs []db.KeyDoc, version string) ([]string, string, error) {
	if s.Set == nil {
		return nil, "", errApart
	}
	var versions []string
	next, err := s.Set.SaveKeysWith(ctx, version, docs, func(ctx context.Context, tx pgx.Tx) error {
		versions = versions[:0]
		for _, n := range news {
			v, err := s.saveIn(ctx, tx, n.Name, CaseKey, n.Case, "")
			if err != nil {
				return err
			}
			versions = append(versions, v)
		}
		return nil
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return nil, "", kv.ErrConflict
	}
	if err != nil {
		return nil, "", err
	}
	return versions, next, nil
}

// NewCasesPG keeps the case objects in d.
func NewCasesPG(d *db.DB, parts map[string]CasePart) *CasesPG { return &CasesPG{DB: d, Parts: parts} }

func (s *CasesPG) partKeys() []string {
	keys := make([]string, 0, len(s.Parts))
	for k := range s.Parts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Load returns every key of an object and its version.
func (s *CasesPG) Load(ctx context.Context, name string) (map[string][]byte, string, error) {
	out := map[string][]byte{}
	version := ""
	err := s.DB.Snapshot(ctx, func(q db.Querier) error {
		var id string
		var v int64
		var kept bool
		err := q.QueryRow(ctx, "SELECT case_id::text, version, is_case_kept FROM cases WHERE object_name = $1", name).Scan(&id, &v, &kept)
		if errors.Is(err, pgx.ErrNoRows) {
			return kv.ErrNotFound
		}
		if err != nil {
			return err
		}
		version = strconv.FormatInt(v, 10)
		if kept {
			c, err := readCase(ctx, q, id)
			if err != nil {
				return err
			}
			if out[CaseKey], err = json.Marshal(&c); err != nil {
				return err
			}
		}
		for _, key := range s.partKeys() {
			b, ok, err := s.Parts[key].Read(ctx, q, id, name)
			if err != nil {
				return err
			}
			if ok {
				out[key] = b
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, version, nil
}

// Save writes one key of an object over the version read: "" makes the
// object, and is refused when it is there; any other version is refused
// unless the object is still at it.
func (s *CasesPG) Save(ctx context.Context, name, key string, b []byte, version string) (string, error) {
	out := ""
	err := s.DB.Tx(ctx, func(tx pgx.Tx) (err error) {
		out, err = s.saveIn(ctx, tx, name, key, b, version)
		return err
	})
	// Two writers that both make the object: the second finds its name taken.
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", kv.ErrConflict
	}
	return out, err
}

// saveIn is Save inside tx.
func (s *CasesPG) saveIn(ctx context.Context, tx pgx.Tx, name, key string, b []byte, version string) (string, error) {
	part, isPart := s.Parts[key]
	if key != CaseKey && !isPart {
		return "", fmt.Errorf("a case's object has no key %s in the database", key)
	}
	out := ""
	err := func() error {
		var id string
		var v int64
		err := tx.QueryRow(ctx, "SELECT case_id::text, version FROM cases WHERE object_name = $1 FOR UPDATE", name).Scan(&id, &v)
		found := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if (version == "" && found) || (version != "" && (!found || strconv.FormatInt(v, 10) != version)) {
			return kv.ErrConflict
		}
		if !found {
			id = db.NewID()
			number, _ := strconv.Atoi(name)
			if _, err := tx.Exec(ctx, "INSERT INTO cases (case_id, object_name, case_number) VALUES ($1, $2, $3)", id, name, number); err != nil {
				return err
			}
			if err := keyLinksTo(ctx, tx, id, name); err != nil {
				return err
			}
		}
		if key == CaseKey {
			// The case's own row moves the version on as it is written.
			var c Case
			if err := json.Unmarshal(b, &c); err != nil {
				return err
			}
			if err := writeCase(ctx, tx, id, &c); err != nil {
				return err
			}
			v++
		} else {
			if err := part.Write(ctx, tx, id, name, b); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, "UPDATE cases SET version = version + 1 WHERE case_id = $1 RETURNING version", id).Scan(&v); err != nil {
				return err
			}
		}
		out = strconv.FormatInt(v, 10)
		return nil
	}()
	return out, err
}

// Delete removes an object with every key; one that is not there is no error.
func (s *CasesPG) Delete(ctx context.Context, name string) error {
	return s.DB.Tx(ctx, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, "SELECT case_id::text FROM cases WHERE object_name = $1 FOR UPDATE", name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, key := range s.partKeys() {
			if err := s.Parts[key].Drop(ctx, tx, id, name); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "DELETE FROM cases WHERE case_id = $1", id)
		return err
	})
}

// DeleteAt removes an object with every key while it is still at
// version; kv.ErrConflict when another writer changed it since. One that
// is not there is no error.
func (s *CasesPG) DeleteAt(ctx context.Context, name, version string) error {
	return s.DB.Tx(ctx, func(tx pgx.Tx) error {
		var id string
		var v int64
		err := tx.QueryRow(ctx, "SELECT case_id::text, version FROM cases WHERE object_name = $1 FOR UPDATE", name).Scan(&id, &v)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if strconv.FormatInt(v, 10) != version {
			return kv.ErrConflict
		}
		for _, key := range s.partKeys() {
			if err := s.Parts[key].Drop(ctx, tx, id, name); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, "DELETE FROM cases WHERE case_id = $1", id)
		return err
	})
}

// List returns the names of the objects, sorted as text.
func (s *CasesPG) List(ctx context.Context) ([]string, error) {
	var out []string
	err := s.DB.Do(ctx, func(q db.Querier) error {
		rows, err := q.Query(ctx, "SELECT object_name FROM cases ORDER BY object_name")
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

// CasesImportID is the name the one-time copy of the case objects is
// recorded under.
const CasesImportID = "cases/objects"

// ImportID is the name the copy is recorded under.
func (s *CasesPG) ImportID() string { return CasesImportID }

// Import copies the case objects another store kept, once (DB-17), and
// says how many. An object the database already holds is left alone.
func (s *CasesPG) Import(ctx context.Context, from kv.Objects, source string) (int, error) {
	copied := 0
	_, err := s.DB.ImportOnce(ctx, s.ImportID(), source, func(ctx context.Context, tx pgx.Tx) (int, error) {
		copied = 0
		names, err := from.List(ctx)
		if err != nil {
			return 0, err
		}
		for _, name := range names {
			keys, _, err := from.Load(ctx, name)
			if errors.Is(err, kv.ErrNotFound) {
				continue
			}
			if err != nil {
				return 0, err
			}
			var held int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM cases WHERE object_name = $1", name).Scan(&held); err != nil {
				return 0, err
			}
			if held > 0 {
				continue
			}
			id := db.NewID()
			number, _ := strconv.Atoi(name)
			if _, err := tx.Exec(ctx, "INSERT INTO cases (case_id, object_name, case_number, version) VALUES ($1, $2, $3, 1)", id, name, number); err != nil {
				return 0, err
			}
			if err := keyLinksTo(ctx, tx, id, name); err != nil {
				return 0, err
			}
			if b := keys[CaseKey]; len(b) > 0 {
				var c Case
				// What cannot be read was not readable before either.
				if json.Unmarshal(b, &c) == nil {
					if err := writeCase(ctx, tx, id, &c); err != nil {
						return 0, err
					}
				}
			}
			for _, key := range s.partKeys() {
				if b := keys[key]; len(b) > 0 && json.Valid(b) {
					if err := s.Parts[key].Write(ctx, tx, id, name, b); err != nil {
						return 0, err
					}
				}
			}
			copied++
		}
		// The merges into cases copied after them (DB-98), all at once.
		if _, err := tx.Exec(ctx, sqlRelinkMerged); err != nil {
			return 0, err
		}
		return copied, nil
	})
	return copied, err
}

// ---------- the index ----------

// indexKept is what the scope "case-index" holds: what the index says
// that no case does.
type indexKept struct {
	Next     int            `json:"next"`
	Archived map[string]int `json:"archived,omitempty"`
}

func readIndex(ctx context.Context, q db.Querier) (indexDoc, bool, error) {
	doc, found, err := readIndexKept(ctx, q)
	if err != nil {
		return doc, false, err
	}
	rows, err := q.Query(ctx, "SELECT "+lineColumns()+" FROM cases WHERE is_case_kept ORDER BY case_number, object_name")
	if err != nil {
		return doc, false, err
	}
	if doc.Lines, err = scanLines(rows); err != nil {
		return doc, false, err
	}
	// The next case is numbered past every case row, whatever the counter
	// says: a row a failed save could not delete is skipped by every
	// process, and the counter moves past it at the next save of the index
	// (issues#10).
	var highest int
	if err := q.QueryRow(ctx, "SELECT coalesce(max(case_number), 0) FROM cases").Scan(&highest); err != nil {
		return doc, false, err
	}
	doc.Next = max(doc.Next, highest+1)
	return doc, found || len(doc.Lines) > 0, nil
}

// readIndexKept is what the index keeps that no case does: the counter
// and the archived counts, without the lines. It is what a save of the
// index compares with, so that a case's save reads no other case (DB-88).
func readIndexKept(ctx context.Context, q db.Querier) (indexDoc, bool, error) {
	var doc indexDoc
	var kept indexKept
	found, err := pgLoadScope(ctx, q, indexScope, &kept)
	if err != nil {
		return doc, false, err
	}
	doc.Next, doc.Archived = kept.Next, kept.Archived
	return doc, found, nil
}

// writeIndex writes the counter and the archived counts. The lines are
// the cases' own rows, written when a case is saved.
func writeIndex(ctx context.Context, tx pgx.Tx, old, next indexDoc) error {
	was, now := indexKept{old.Next, old.Archived}, indexKept{next.Next, next.Archived}
	if pgSame(was, now) {
		return nil
	}
	return pgSaveScope(ctx, tx, indexScope, now)
}

// ---------- the known issues ----------

func readKnown(ctx context.Context, q db.Querier) (knownDoc, bool, error) {
	var doc knownDoc
	var n struct {
		Next int `json:"next"`
	}
	found, err := pgLoadScope(ctx, q, knownScope, &n)
	if err != nil {
		return doc, false, err
	}
	doc.Next = n.Next
	var id string
	var when time.Time
	updates := map[string][]Update{}
	rows, err := q.Query(ctx, "SELECT known_issue_id::text, at, by_key, by_name, by_email, by_is_system, body, status FROM known_issue_updates ORDER BY known_issue_id, position")
	if err != nil {
		return doc, false, err
	}
	var u Update
	var status string
	if _, err := pgx.ForEachRow(rows, []any{&id, &when, &u.By.ID, &u.By.Name, &u.By.Email, &u.By.System, &u.Text, &status}, func() error {
		x := u
		x.At, x.Status = when.UTC(), KnownStatus(status)
		updates[id] = append(updates[id], x)
		return nil
	}); err != nil {
		return doc, false, err
	}
	followers := map[string][]Person{}
	rows, err = q.Query(ctx, "SELECT known_issue_id::text, person_key, person_name, person_email, person_is_system FROM known_issue_followers ORDER BY known_issue_id, position")
	if err != nil {
		return doc, false, err
	}
	var p Person
	if _, err := pgx.ForEachRow(rows, []any{&id, &p.ID, &p.Name, &p.Email, &p.System}, func() error {
		followers[id] = append(followers[id], p)
		return nil
	}); err != nil {
		return doc, false, err
	}
	keys := map[string][]KnownFound{}
	rows, err = q.Query(ctx, "SELECT known_issue_id::text, cluster_id, object, check_name, job_id FROM known_issue_keys ORDER BY known_issue_id, position")
	if err != nil {
		return doc, false, err
	}
	var kf KnownFound
	if _, err := pgx.ForEachRow(rows, []any{&id, &kf.Cluster, &kf.Object, &kf.Check, &kf.Job}, func() error {
		keys[id] = append(keys[id], kf)
		return nil
	}); err != nil {
		return doc, false, err
	}
	services := map[string][]string{}
	rows, err = q.Query(ctx, "SELECT known_issue_id::text, service_key FROM known_issue_services ORDER BY known_issue_id, position")
	if err != nil {
		return doc, false, err
	}
	var svc string
	if _, err := pgx.ForEachRow(rows, []any{&id, &svc}, func() error {
		services[id] = append(services[id], svc)
		return nil
	}); err != nil {
		return doc, false, err
	}
	rows, err = q.Query(ctx, `SELECT known_issue_id::text, known_issue_key, title, symptoms, status, workaround, expected, owner_key, owner_name, owner_email, owner_is_system,
			kind, window_start_at, window_end_at, source, is_draft, link, created_by_key, created_by_name, created_by_email, created_by_is_system, created_at, updated_at,
			resolved_at, still_present_count, still_present_last_at, still_present_run_key, verify_jobs, is_pending, is_inactive, duplicate_of_known_issue_key
		FROM known_issues ORDER BY position`)
	if err != nil {
		return doc, false, err
	}
	var k KnownIssue
	var symptoms, verify []string
	var ownerKey, byKey *string
	var ownerName, ownerEmail, byName, byEmail, stillRun string
	var ownerSystem, bySystem bool
	var winStart, winEnd, resolved, stillLast *time.Time
	var created, updated time.Time
	var stillCount *int
	if _, err := pgx.ForEachRow(rows, []any{&id, &k.ID, &k.Title, &symptoms, &status, &k.Workaround, &k.Expected, &ownerKey, &ownerName, &ownerEmail, &ownerSystem,
		&k.Kind, &winStart, &winEnd, &k.Source, &k.Draft, &k.Link, &byKey, &byName, &byEmail, &bySystem, &created, &updated,
		&resolved, &stillCount, &stillLast, &stillRun, &verify, &k.Pending, &k.Inactive, &k.DuplicateOf}, func() error {
		x := k
		x.Symptoms, x.Services, x.VerifyJobs, x.Status = pgListOf(symptoms), services[id], pgListOf(verify), KnownStatus(status)
		x.Owner, x.CreatedBy = pgPersonOf(ownerKey, ownerName, ownerEmail, ownerSystem), pgPersonOf(byKey, byName, byEmail, bySystem)
		x.Created, x.Updated, x.Resolved = created.UTC(), updated.UTC(), pgAtPtr(resolved)
		x.Window, x.StillPresent = nil, nil
		if winStart != nil {
			x.Window = &Window{Start: winStart.UTC(), End: pgTime(winEnd)}
		}
		if stillCount != nil {
			x.StillPresent = &StillPresent{Count: *stillCount, Last: pgTime(stillLast), Run: stillRun}
		}
		x.Updates, x.Followers, x.Keys = updates[id], followers[id], keys[id]
		doc.Known = append(doc.Known, x)
		return nil
	}); err != nil {
		return doc, false, err
	}
	return doc, found || len(doc.Known) > 0, nil
}

func writeKnown(ctx context.Context, tx pgx.Tx, old, next knownDoc) error {
	if old.Next != next.Next {
		if err := pgSaveScope(ctx, tx, knownScope, struct {
			Next int `json:"next"`
		}{next.Next}); err != nil {
			return err
		}
	}
	placed, err := db.Placed(ctx, tx, "known_issues", "known_issue_key")
	if err != nil {
		return err
	}
	before := map[string]KnownIssue{}
	for _, k := range old.Known {
		before[k.ID] = k
	}
	kept := make([]string, len(next.Known))
	for i, k := range next.Known {
		kept[i] = k.ID
	}
	places := db.Places(kept, placed)
	// A known issue keeps its row, and so its key, for as long as it is
	// kept (DB-90): a change updates the row and writes again what hangs
	// from it.
	ids := map[string]string{}
	rows, err := tx.Query(ctx, "SELECT known_issue_key, known_issue_id::text FROM known_issues")
	if err != nil {
		return err
	}
	var key, kid string
	if _, err := pgx.ForEachRow(rows, []any{&key, &kid}, func() error {
		ids[key] = kid
		return nil
	}); err != nil {
		return err
	}
	b := &pgx.Batch{}
	for i, k := range next.Known {
		if was, had := before[k.ID]; had && pgSame(was, k) {
			if placed[k.ID] != places[i] {
				b.Queue("UPDATE known_issues SET position = $2 WHERE known_issue_key = $1", k.ID, places[i])
			}
			continue
		}
		ok, on, oe, os := pgPerson(k.Owner)
		ck, cn, ce, cs := pgPerson(k.CreatedBy)
		var winStart, winEnd, stillLast *time.Time
		var stillCount *int
		stillRun := ""
		if w := k.Window; w != nil {
			winStart, winEnd = pgAt(w.Start), pgAt(w.End)
		}
		if sp := k.StillPresent; sp != nil {
			stillCount, stillLast, stillRun = &sp.Count, pgAt(sp.Last), sp.Run
		}
		id, held := ids[k.ID]
		if held {
			for _, t := range []string{"known_issue_services", "known_issue_updates", "known_issue_followers", "known_issue_keys"} {
				b.Queue("DELETE FROM "+t+" WHERE known_issue_id = $1", id)
			}
			b.Queue(`UPDATE known_issues SET position = $3, title = $4, symptoms = $5, status = $6, workaround = $7, expected = $8, owner_key = $9, owner_name = $10,
					owner_email = $11, owner_is_system = $12, kind = $13, window_start_at = $14, window_end_at = $15, source = $16, is_draft = $17, link = $18,
					created_by_key = $19, created_by_name = $20, created_by_email = $21, created_by_is_system = $22, created_at = $23, updated_at = $24, resolved_at = $25,
					still_present_count = $26, still_present_last_at = $27, still_present_run_key = $28, verify_jobs = $29, is_pending = $30, is_inactive = $31,
					duplicate_of_known_issue_key = $32
				WHERE known_issue_id = $1 AND known_issue_key = $2`,
				id, k.ID, places[i], k.Title, pgList(k.Symptoms), string(k.Status), k.Workaround, k.Expected, ok, on, oe,
				os, k.Kind, winStart, winEnd, k.Source, k.Draft, k.Link, ck, cn, ce, cs, pgAt(k.Created),
				pgAt(k.Updated), pgAtPtr(k.Resolved), stillCount, stillLast, stillRun, pgList(k.VerifyJobs), k.Pending, k.Inactive, k.DuplicateOf)
		} else {
			id = db.NewID()
			b.Queue(`INSERT INTO known_issues (known_issue_id, known_issue_key, position, title, symptoms, status, workaround, expected, owner_key, owner_name, owner_email,
					owner_is_system, kind, window_start_at, window_end_at, source, is_draft, link, created_by_key, created_by_name, created_by_email, created_by_is_system, created_at,
					updated_at, resolved_at, still_present_count, still_present_last_at, still_present_run_key, verify_jobs, is_pending, is_inactive, duplicate_of_known_issue_key)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25, $26, $27, $28, $29, $30, $31, $32)`,
				id, k.ID, places[i], k.Title, pgList(k.Symptoms), string(k.Status), k.Workaround, k.Expected, ok, on, oe,
				os, k.Kind, winStart, winEnd, k.Source, k.Draft, k.Link, ck, cn, ce, cs, pgAt(k.Created),
				pgAt(k.Updated), pgAtPtr(k.Resolved), stillCount, stillLast, stillRun, pgList(k.VerifyJobs), k.Pending, k.Inactive, k.DuplicateOf)
			// What named it while it had no row takes its key.
			b.Queue("UPDATE findings SET known_issue_id = $1 WHERE known_issue_id IS NULL AND known_issue_key = $2", id, k.ID)
			b.Queue("UPDATE change_resolves SET resolved_known_issue_id = $1 WHERE resolved_known_issue_id IS NULL AND resolved_key = $2", id, k.ID)
		}
		// Its services: each with the service's key while the service is
		// there, and its id, which the known issue keeps when it goes (DB-89).
		for n, svc := range k.Services {
			b.Queue("INSERT INTO known_issue_services (known_issue_id, position, service_id, service_key) VALUES ($1, $2, (SELECT service_id FROM services WHERE service_id = $3), $3)",
				id, n, svc)
		}
		for n, u := range k.Updates {
			b.Queue("INSERT INTO known_issue_updates (known_issue_id, position, at, by_key, by_name, by_email, by_is_system, body, status) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)",
				id, n, pgAt(u.At), u.By.ID, u.By.Name, u.By.Email, u.By.System, u.Text, string(u.Status))
		}
		for n, p := range k.Followers {
			b.Queue("INSERT INTO known_issue_followers (known_issue_id, position, person_key, person_name, person_email, person_is_system) VALUES ($1, $2, $3, $4, $5, $6)",
				id, n, p.ID, p.Name, p.Email, p.System)
		}
		for n, f := range k.Keys {
			b.Queue("INSERT INTO known_issue_keys (known_issue_id, position, cluster_id, object, check_name, job_id) VALUES ($1, $2, $3, $4, $5, $6)", id, n, f.Cluster, f.Object, f.Check, f.Job)
		}
	}
	b.Queue("DELETE FROM known_issues WHERE NOT (known_issue_key = ANY($1))", kept)
	return tx.SendBatch(ctx, b).Close()
}

// ---------- the settings and the services ----------

// issuesKept is what the scope "issues" holds. The intake's API tokens
// from before 0.12.1, which nothing reads, are not kept in the database.
type issuesKept struct {
	Settings *Settings `json:"settings,omitempty"`
}

func readConfig(ctx context.Context, q db.Querier) (configDoc, bool, error) {
	var doc configDoc
	var kept issuesKept
	found, err := pgLoadScope(ctx, q, issuesScope, &kept)
	if err != nil {
		return doc, false, err
	}
	doc.Settings = kept.Settings
	runsOn := map[string][]RunsOn{}
	rows, err := q.Query(ctx, "SELECT service_id, kind, value, cluster_id FROM service_runs_on ORDER BY service_id, position")
	if err != nil {
		return doc, false, err
	}
	var id string
	var ro RunsOn
	if _, err := pgx.ForEachRow(rows, []any{&id, &ro.Kind, &ro.Value, &ro.Cluster}, func() error {
		runsOn[id] = append(runsOn[id], ro)
		return nil
	}); err != nil {
		return doc, false, err
	}
	rows, err = q.Query(ctx, "SELECT service_id, name, description, contacts, aliases, created_at, updated_at FROM services ORDER BY position")
	if err != nil {
		return doc, false, err
	}
	var s ServiceDef
	var contacts, aliases []string
	var created, updated time.Time
	if _, err := pgx.ForEachRow(rows, []any{&s.ID, &s.Name, &s.Description, &contacts, &aliases, &created, &updated}, func() error {
		x := s
		x.Contacts, x.Aliases, x.Created, x.Updated, x.RunsOn = pgListOf(contacts), pgListOf(aliases), created.UTC(), updated.UTC(), runsOn[x.ID]
		doc.Services = append(doc.Services, x)
		return nil
	}); err != nil {
		return doc, false, err
	}
	return doc, found || len(doc.Services) > 0, nil
}

func writeConfig(ctx context.Context, tx pgx.Tx, old, next configDoc) error {
	if !pgSame(old.Settings, next.Settings) {
		if err := pgSaveScope(ctx, tx, issuesScope, issuesKept{next.Settings}); err != nil {
			return err
		}
	}
	before, places := map[string]ServiceDef{}, map[string]int{}
	for i, s := range old.Services {
		before[s.ID], places[s.ID] = s, i
	}
	b := &pgx.Batch{}
	kept := make([]string, 0, len(next.Services))
	for i, s := range next.Services {
		kept = append(kept, s.ID)
		if was, had := before[s.ID]; had && pgSame(was, s) {
			if places[s.ID] != i {
				b.Queue("UPDATE services SET position = $2 WHERE service_id = $1", s.ID, i)
			}
			continue
		}
		// A service keeps its row through a change, so that what keys to
		// it keeps its key (DB-89); where it runs is written again.
		if _, had := before[s.ID]; had {
			b.Queue("UPDATE services SET position = $2, name = $3, description = $4, contacts = $5, aliases = $6, created_at = $7, updated_at = $8 WHERE service_id = $1",
				s.ID, i, s.Name, s.Description, pgList(s.Contacts), pgList(s.Aliases), pgAt(s.Created), pgAt(s.Updated))
			b.Queue("DELETE FROM service_runs_on WHERE service_id = $1", s.ID)
		} else {
			b.Queue("INSERT INTO services (service_id, position, name, description, contacts, aliases, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)",
				s.ID, i, s.Name, s.Description, pgList(s.Contacts), pgList(s.Aliases), pgAt(s.Created), pgAt(s.Updated))
			// What named it by its id while it had no row takes its key.
			b.Queue("UPDATE known_issue_services SET service_id = $1 WHERE service_id IS NULL AND service_key = $1", s.ID)
			b.Queue("UPDATE cases SET service_id = $1 WHERE service_id IS NULL AND service_key = $1", s.ID)
		}
		for n, r := range s.RunsOn {
			b.Queue("INSERT INTO service_runs_on (service_id, position, kind, value, cluster_id) VALUES ($1, $2, $3, $4, $5)", s.ID, n, r.Kind, r.Value, r.Cluster)
		}
	}
	b.Queue("DELETE FROM services WHERE NOT (service_id = ANY($1))", kept)
	return tx.SendBatch(ctx, b).Close()
}

// NewSetPG keeps the index, the known issues and the settings in d, at
// one version.
func NewSetPG(d *db.DB) *db.DocSet {
	return &db.DocSet{DB: d, Name: "issues", Members: map[string]db.SetMember{
		IndexKey:  db.MemberSavedOver(readIndex, readIndexKept, writeIndex),
		KnownKey:  db.Member(readKnown, writeKnown),
		ConfigKey: db.Member(readConfig, writeConfig),
	}}
}
