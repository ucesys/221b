package issues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ucesys/221b/server/internal/db"
)

// --- A case's evidence snapshot (Phase 14 M3, MX-28) ---
//
// A case keeps a few charts of the series that explain it, so that it
// still shows them after the store has forgotten the data: the owner's one
// exception to keeping no sample (decision 3 of docs/observability.md). A
// chart keeps its query as the catalogue or the finding writes it, never
// as narrowed, its window and step, why and when it was taken, and its
// lines, each with the namespace of its series, by which a reader who may
// not see it is given the chart without it; and the points of each line.
// They are the Cases domain's rows (case_evidence_charts,
// case_evidence_series, case_evidence_points), keyed to the case and going
// with it. EvidenceStore is their repository: EvidencePG in the database,
// EvidenceMemory for the tests; both keep the same promises, tested by one
// set of tests (pg_evidence_test.go). A case is named by its number, as
// the cases are.

// MaxEvidenceCharts is the most charts a case keeps (decision 24 of the M3
// contract); MaxEvidenceLines the most lines a chart, and
// MaxEvidencePoints the most points a line.
const (
	MaxEvidenceCharts = 4
	MaxEvidenceLines  = 10
	MaxEvidencePoints = 300
)

// EvidenceChart is a chart of a case's snapshot (case_evidence_charts),
// with its lines.
type EvidenceChart struct {
	// ID is case_evidence_chart_id; Position its place among the case's
	// charts, from 0.
	ID       string `json:"id"`
	Position int    `json:"position"`
	// Cluster, Title, Unit and Metric say what it draws; Query is its
	// main line's query as written, never narrowed (query_text).
	Cluster string `json:"cluster"`
	Title   string `json:"title"`
	Unit    string `json:"unit"`
	Metric  string `json:"metric"`
	Query   string `json:"query"`
	// ObjectKind, ObjectNamespace and ObjectName are what it is about.
	ObjectKind      string `json:"objectKind"`
	ObjectNamespace string `json:"objectNamespace,omitempty"`
	ObjectName      string `json:"objectName"`
	// From and To are its window, Step its step.
	From time.Time     `json:"from"`
	To   time.Time     `json:"to"`
	Step time.Duration `json:"step"`
	// Reason is why it was taken (the casework Evidence constants);
	// AlertHistoryID the row of the history it was taken for ("" for
	// none); TakenAt and TakenBy when and by whom; RefreshedAt when it was
	// extended to the case's completion (nil: not since).
	Reason         string     `json:"reason"`
	AlertHistoryID string     `json:"alertHistoryId,omitempty"`
	TakenAt        time.Time  `json:"takenAt"`
	TakenBy        string     `json:"takenBy"`
	RefreshedAt    *time.Time `json:"refreshedAt,omitempty"`
	// Lines are its lines, in order.
	Lines []EvidenceLine `json:"lines"`
}

// EvidenceLine is a line of a chart (case_evidence_series) with its points.
type EvidenceLine struct {
	// Name is its name in the legend; Role how it is drawn (main for the
	// series itself, or the drawers' limit, request, requested,
	// allocatable, size, bars).
	Name string `json:"name"`
	Role string `json:"role"`
	// Namespace is the namespace of its series, by which it is filtered
	// when read; "" for a node's series or the cluster's.
	Namespace string `json:"namespace,omitempty"`
	// Query is the line's own query as written, never narrowed; By the
	// label that tells its series apart ("" for one series): what asks
	// it again for the extension to the case's completion.
	Query  string          `json:"query,omitempty"`
	By     string          `json:"by,omitempty"`
	Points []EvidencePoint `json:"points"`
}

// EvidencePoint is a point of a line (case_evidence_points).
type EvidencePoint struct {
	At    time.Time
	Value float64
}

// MarshalJSON writes a point as Prometheus does, [seconds, "value"], so
// that a value that is no number (NaN, an infinity) is written too.
func (p EvidencePoint) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{float64(p.At.UnixMilli()) / 1000, strconv.FormatFloat(p.Value, 'f', -1, 64)})
}

// UnmarshalJSON reads a point MarshalJSON wrote.
func (p *EvidencePoint) UnmarshalJSON(b []byte) error {
	var pair []json.RawMessage
	if err := json.Unmarshal(b, &pair); err != nil || len(pair) != 2 {
		return fmt.Errorf("a point of the evidence is not [seconds, \"value\"]: %s", clip(string(b), 80))
	}
	var sec float64
	var text string
	if err := json.Unmarshal(pair[0], &sec); err != nil {
		return err
	}
	if err := json.Unmarshal(pair[1], &text); err != nil {
		return err
	}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return err
	}
	p.At, p.Value = time.UnixMilli(int64(math.Round(sec*1000))).UTC(), v
	return nil
}

// SameChart says two charts are the same chart of a case: taken for the
// same row of the history, of the same query and object. A chart taken
// again replaces it rather than taking another place.
func (c EvidenceChart) SameChart(o EvidenceChart) bool {
	return c.AlertHistoryID == o.AlertHistoryID && c.Query == o.Query && c.Cluster == o.Cluster &&
		c.ObjectKind == o.ObjectKind && c.ObjectNamespace == o.ObjectNamespace && c.ObjectName == o.ObjectName
}

// ErrEvidenceFull is a chart refused because the case keeps
// MaxEvidenceCharts already.
var ErrEvidenceFull = fmt.Errorf("a case keeps at most %d charts of its evidence", MaxEvidenceCharts)

// EvidenceStore keeps the cases' evidence snapshots.
type EvidenceStore interface {
	// Charts are a case's charts, by position, with their lines and
	// points; none for a case that keeps none.
	Charts(ctx context.Context, number int) ([]EvidenceChart, error)
	// Put keeps a chart in a case's snapshot: in place of the same chart
	// (SameChart), keeping its place, its id and when it was first
	// taken; else at the next place, or ErrEvidenceFull when the case
	// keeps MaxEvidenceCharts. ErrNotFound when there is no such case.
	// It returns the chart as kept.
	Put(ctx context.Context, number int, c EvidenceChart) (EvidenceChart, error)
	// Refresh replaces a chart's window, step and lines and sets when it
	// was refreshed (the extension to the case's completion); false when
	// the chart is gone.
	Refresh(ctx context.Context, chartID string, c EvidenceChart) (bool, error)
	// All is every case's snapshot, by case number: a backup's.
	All(ctx context.Context) (map[int][]EvidenceChart, error)
	// Restore gives a case the charts of a backup when it keeps none, and
	// says whether it did: a case that keeps a snapshot keeps it as it is,
	// so a restore twice brings the charts back once. ErrNotFound when
	// there is no such case.
	Restore(ctx context.Context, number int, charts []EvidenceChart) (bool, error)
}

// The stores it is.
var (
	_ EvidenceStore = (*EvidencePG)(nil)
	_ EvidenceStore = (*EvidenceMemory)(nil)
)

// clip keeps a chart within the caps: its lines, and each line's points
// (the newest kept).
func (c EvidenceChart) clip() EvidenceChart {
	c.Lines = slices.Clone(c.Lines)
	if len(c.Lines) > MaxEvidenceLines {
		c.Lines = c.Lines[:MaxEvidenceLines]
	}
	for i := range c.Lines {
		pts := c.Lines[i].Points
		if len(pts) > MaxEvidencePoints {
			pts = pts[len(pts)-MaxEvidencePoints:]
		}
		c.Lines[i].Points = slices.Clone(pts)
		for j := range c.Lines[i].Points {
			c.Lines[i].Points[j].At = c.Lines[i].Points[j].At.UTC()
		}
		if c.Lines[i].Role == "" {
			c.Lines[i].Role = "main"
		}
	}
	c.From, c.To, c.TakenAt = c.From.UTC(), c.To.UTC(), c.TakenAt.UTC()
	if c.RefreshedAt != nil {
		t := c.RefreshedAt.UTC()
		c.RefreshedAt = &t
	}
	return c
}

// stepSeconds is a step as kept: whole seconds, at least one.
func stepSeconds(d time.Duration) int { return max(int(d/time.Second), 1) }

// ---------- in the database ----------

// EvidencePG keeps the snapshots in the database.
type EvidencePG struct{ d *db.DB }

// NewEvidencePG keeps the snapshots in d.
func NewEvidencePG(d *db.DB) *EvidencePG { return &EvidencePG{d: d} }

const evidenceChartColumns = `e.case_evidence_chart_id, e.position, e.cluster_id, e.title, e.unit, e.metric_name, e.query_text, e.object_kind, e.object_namespace, e.object_name,
	e.window_start_at, e.window_end_at, e.step_seconds, e.reason, coalesce(e.alert_history_id::text, ''), e.taken_at, e.taken_by, e.refreshed_at`

// caseIDOf is the key of a case by its number; ErrNotFound when it has no
// row.
func caseIDOf(ctx context.Context, q db.Querier, number int) (string, error) {
	var id string
	err := q.QueryRow(ctx, `SELECT case_id::text FROM cases WHERE case_number = $1 AND case_number <> 0`, number).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: no case C-%d", ErrNotFound, number)
	}
	return id, err
}

// readEvidence reads the charts of the cases where says, by case number.
func readEvidence(ctx context.Context, q db.Querier, where string, args ...any) (map[int][]EvidenceChart, error) {
	rows, err := q.Query(ctx, `SELECT c.case_number, `+evidenceChartColumns+` FROM case_evidence_charts e JOIN cases c USING (case_id) WHERE `+where+` ORDER BY c.case_number, e.position`, args...)
	if err != nil {
		return nil, err
	}
	out := map[int][]EvidenceChart{}
	byID := map[string]*EvidenceChart{}
	var order []string
	type kept struct {
		number int
		c      EvidenceChart
	}
	var list []kept
	for rows.Next() {
		var k kept
		var step int
		if err := rows.Scan(&k.number, &k.c.ID, &k.c.Position, &k.c.Cluster, &k.c.Title, &k.c.Unit, &k.c.Metric, &k.c.Query, &k.c.ObjectKind, &k.c.ObjectNamespace, &k.c.ObjectName,
			&k.c.From, &k.c.To, &step, &k.c.Reason, &k.c.AlertHistoryID, &k.c.TakenAt, &k.c.TakenBy, &k.c.RefreshedAt); err != nil {
			rows.Close()
			return nil, err
		}
		k.c.Step = time.Duration(step) * time.Second
		list = append(list, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return out, nil
	}
	for i := range list {
		byID[list[i].c.ID] = &list[i].c
		order = append(order, list[i].c.ID)
	}
	type lineKey struct {
		chart string
		index int
	}
	lineOf := map[string]lineKey{}
	lrows, err := q.Query(ctx, `SELECT case_evidence_series_id, case_evidence_chart_id, line_name, line_role, series_namespace, query_text, split_label FROM case_evidence_series
		WHERE case_evidence_chart_id = ANY($1::uuid[]) ORDER BY case_evidence_chart_id, position`, order)
	if err != nil {
		return nil, err
	}
	var seriesIDs []string
	for lrows.Next() {
		var id, chart string
		var l EvidenceLine
		if err := lrows.Scan(&id, &chart, &l.Name, &l.Role, &l.Namespace, &l.Query, &l.By); err != nil {
			lrows.Close()
			return nil, err
		}
		c := byID[chart]
		lineOf[id] = lineKey{chart, len(c.Lines)}
		c.Lines = append(c.Lines, l)
		seriesIDs = append(seriesIDs, id)
	}
	lrows.Close()
	if err := lrows.Err(); err != nil {
		return nil, err
	}
	if len(seriesIDs) > 0 {
		prows, err := q.Query(ctx, `SELECT case_evidence_series_id, sampled_at, value FROM case_evidence_points
			WHERE case_evidence_series_id = ANY($1::uuid[]) ORDER BY case_evidence_series_id, position`, seriesIDs)
		if err != nil {
			return nil, err
		}
		var id string
		var p EvidencePoint
		_, err = pgx.ForEachRow(prows, []any{&id, &p.At, &p.Value}, func() error {
			k := lineOf[id]
			l := &byID[k.chart].Lines[k.index]
			l.Points = append(l.Points, EvidencePoint{At: p.At.UTC(), Value: p.Value})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, k := range list {
		c := *byID[k.c.ID]
		c.From, c.To, c.TakenAt = c.From.UTC(), c.To.UTC(), c.TakenAt.UTC()
		if c.RefreshedAt != nil {
			t := c.RefreshedAt.UTC()
			c.RefreshedAt = &t
		}
		out[k.number] = append(out[k.number], c)
	}
	return out, nil
}

// writeLines writes a chart's lines and their points, after any it had
// are deleted.
func writeLines(ctx context.Context, tx pgx.Tx, chartID string, lines []EvidenceLine) error {
	if _, err := tx.Exec(ctx, `DELETE FROM case_evidence_series WHERE case_evidence_chart_id = $1`, chartID); err != nil {
		return err
	}
	var points [][]any
	for i, l := range lines {
		id := db.NewID()
		if _, err := tx.Exec(ctx, `INSERT INTO case_evidence_series (case_evidence_series_id, case_evidence_chart_id, position, line_name, line_role, series_namespace, query_text, split_label)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, id, chartID, i, l.Name, l.Role, l.Namespace, l.Query, l.By); err != nil {
			return err
		}
		for j, p := range l.Points {
			points = append(points, []any{id, j, p.At, p.Value})
		}
	}
	if len(points) == 0 {
		return nil
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"case_evidence_points"}, []string{"case_evidence_series_id", "position", "sampled_at", "value"}, pgx.CopyFromRows(points))
	return err
}

// insertChart writes a new chart at its position, with its lines.
func insertChart(ctx context.Context, tx pgx.Tx, caseID string, c EvidenceChart) error {
	if _, err := tx.Exec(ctx, `INSERT INTO case_evidence_charts (case_evidence_chart_id, case_id, position, cluster_id, title, unit, metric_name, query_text,
		object_kind, object_namespace, object_name, window_start_at, window_end_at, step_seconds, reason, alert_history_id, taken_at, taken_by, refreshed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, nullif($16, '')::uuid, $17, $18, $19)`,
		c.ID, caseID, c.Position, c.Cluster, c.Title, c.Unit, c.Metric, c.Query, c.ObjectKind, c.ObjectNamespace, c.ObjectName,
		c.From, c.To, stepSeconds(c.Step), c.Reason, c.AlertHistoryID, c.TakenAt, c.TakenBy, c.RefreshedAt); err != nil {
		return err
	}
	return writeLines(ctx, tx, c.ID, c.Lines)
}

func (p *EvidencePG) Charts(ctx context.Context, number int) ([]EvidenceChart, error) {
	var out []EvidenceChart
	err := p.d.Snapshot(ctx, func(q db.Querier) error {
		m, err := readEvidence(ctx, q, `c.case_number = $1`, number)
		out = m[number]
		return err
	})
	return out, err
}

func (p *EvidencePG) Put(ctx context.Context, number int, c EvidenceChart) (EvidenceChart, error) {
	c = c.clip()
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		caseID, err := caseIDOf(ctx, tx, number)
		if err != nil {
			return err
		}
		// The case's row is locked, so that two charts taken at once take
		// two places.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM cases WHERE case_id = $1 FOR UPDATE`, caseID); err != nil {
			return err
		}
		m, err := readEvidence(ctx, tx, `e.case_id = $1`, caseID)
		if err != nil {
			return err
		}
		have := m[number]
		for _, o := range have {
			if o.SameChart(c) {
				c.ID, c.Position, c.TakenAt = o.ID, o.Position, o.TakenAt
				if _, err := tx.Exec(ctx, `UPDATE case_evidence_charts SET title = $2, unit = $3, metric_name = $4, window_start_at = $5, window_end_at = $6,
					step_seconds = $7, reason = $8, taken_by = $9, refreshed_at = $10 WHERE case_evidence_chart_id = $1`,
					c.ID, c.Title, c.Unit, c.Metric, c.From, c.To, stepSeconds(c.Step), c.Reason, c.TakenBy, c.RefreshedAt); err != nil {
					return err
				}
				return writeLines(ctx, tx, c.ID, c.Lines)
			}
		}
		if len(have) >= MaxEvidenceCharts {
			return ErrEvidenceFull
		}
		c.ID, c.Position = db.NewID(), 0
		for _, o := range have {
			c.Position = max(c.Position, o.Position+1)
		}
		return insertChart(ctx, tx, caseID, c)
	})
	return c, err
}

func (p *EvidencePG) Refresh(ctx context.Context, chartID string, c EvidenceChart) (bool, error) {
	c = c.clip()
	found := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE case_evidence_charts SET window_start_at = $2, window_end_at = $3, step_seconds = $4, refreshed_at = $5 WHERE case_evidence_chart_id = $1`,
			chartID, c.From, c.To, stepSeconds(c.Step), c.RefreshedAt)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		found = true
		return writeLines(ctx, tx, chartID, c.Lines)
	})
	return found, err
}

func (p *EvidencePG) All(ctx context.Context) (map[int][]EvidenceChart, error) {
	var out map[int][]EvidenceChart
	err := p.d.Snapshot(ctx, func(q db.Querier) error {
		var err error
		out, err = readEvidence(ctx, q, `true`)
		return err
	})
	return out, err
}

func (p *EvidencePG) Restore(ctx context.Context, number int, charts []EvidenceChart) (bool, error) {
	done := false
	err := p.d.Tx(ctx, func(tx pgx.Tx) error {
		done = false
		caseID, err := caseIDOf(ctx, tx, number)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM cases WHERE case_id = $1 FOR UPDATE`, caseID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM case_evidence_charts WHERE case_id = $1`, caseID).Scan(&n); err != nil {
			return err
		}
		if n > 0 || len(charts) == 0 {
			return nil
		}
		for i, c := range charts {
			if i >= MaxEvidenceCharts {
				break
			}
			c = c.clip()
			// A chart restored is a row of this console's: a key of its own.
			c.ID, c.Position = db.NewID(), i
			if err := insertChart(ctx, tx, caseID, c); err != nil {
				return err
			}
		}
		done = true
		return nil
	})
	return done, err
}

// ---------- in memory ----------

// EvidenceMemory keeps the snapshots in memory, for the tests. Cases names
// the cases there are, when set: a case it does not name is ErrNotFound,
// as in the database.
type EvidenceMemory struct {
	mu     sync.Mutex
	charts map[int][]EvidenceChart
	// Cases says a case is there; nil takes every case.
	Cases func(number int) bool
}

// NewEvidenceMemory is an empty store.
func NewEvidenceMemory() *EvidenceMemory { return &EvidenceMemory{charts: map[int][]EvidenceChart{}} }

func (m *EvidenceMemory) there(number int) error {
	if number <= 0 || m.Cases != nil && !m.Cases(number) {
		return fmt.Errorf("%w: no case C-%d", ErrNotFound, number)
	}
	return nil
}

func cloneCharts(list []EvidenceChart) []EvidenceChart {
	out := make([]EvidenceChart, len(list))
	for i, c := range list {
		out[i] = c.clip()
	}
	return out
}

func (m *EvidenceMemory) Charts(_ context.Context, number int) ([]EvidenceChart, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.charts[number]) == 0 {
		return nil, nil
	}
	return cloneCharts(m.charts[number]), nil
}

func (m *EvidenceMemory) Put(_ context.Context, number int, c EvidenceChart) (EvidenceChart, error) {
	if err := m.there(number); err != nil {
		return EvidenceChart{}, err
	}
	c = c.clip()
	m.mu.Lock()
	defer m.mu.Unlock()
	have := m.charts[number]
	for i, o := range have {
		if o.SameChart(c) {
			c.ID, c.Position, c.TakenAt = o.ID, o.Position, o.TakenAt
			have[i] = c
			return c.clip(), nil
		}
	}
	if len(have) >= MaxEvidenceCharts {
		return EvidenceChart{}, ErrEvidenceFull
	}
	c.ID, c.Position = db.NewID(), 0
	for _, o := range have {
		c.Position = max(c.Position, o.Position+1)
	}
	m.charts[number] = append(have, c)
	return c.clip(), nil
}

func (m *EvidenceMemory) Refresh(_ context.Context, chartID string, c EvidenceChart) (bool, error) {
	c = c.clip()
	m.mu.Lock()
	defer m.mu.Unlock()
	for n, list := range m.charts {
		for i, o := range list {
			if o.ID == chartID {
				o.From, o.To, o.Step, o.RefreshedAt, o.Lines = c.From, c.To, c.Step, c.RefreshedAt, c.Lines
				m.charts[n][i] = o
				return true, nil
			}
		}
	}
	return false, nil
}

func (m *EvidenceMemory) All(context.Context) (map[int][]EvidenceChart, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int][]EvidenceChart{}
	for n, list := range m.charts {
		if len(list) > 0 {
			out[n] = cloneCharts(list)
		}
	}
	return out, nil
}

func (m *EvidenceMemory) Restore(_ context.Context, number int, charts []EvidenceChart) (bool, error) {
	if err := m.there(number); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.charts[number]) > 0 || len(charts) == 0 {
		return false, nil
	}
	var list []EvidenceChart
	for i, c := range charts {
		if i >= MaxEvidenceCharts {
			break
		}
		c = c.clip()
		c.ID, c.Position = db.NewID(), i
		list = append(list, c)
	}
	m.charts[number] = list
	return true, nil
}

// Forget drops a case's snapshot, as the database does when the case goes.
func (m *EvidenceMemory) Forget(number int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.charts, number)
}
