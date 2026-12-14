package db_test

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The step of the evidence's lines (MX-28) only adds and widens a check: a
// line written before it keeps its role and has no query or label of its
// own, a line of each role the drawers draw is taken after it, with its
// query and the label that tells its series apart, and a role that is none
// is still refused.
func TestTheEvidenceKeepsEveryRoleTheChartsDraw(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	if _, err := d.MigrateTo(ctx, stepNamed(t, "case_evidence_lines")-1); err != nil {
		t.Fatal(err)
	}
	run := func(sql string, args ...any) error {
		_, err := d.Pool().Exec(ctx, sql, args...)
		return err
	}
	at := time.Date(2026, 12, 14, 9, 10, 0, 0, time.UTC)
	kase, chart := db.NewID(), db.NewID()
	if err := run("INSERT INTO cases (case_id, object_name, case_number) VALUES ($1, '7', 7)", kase); err != nil {
		t.Fatal(err)
	}
	if err := run(`INSERT INTO case_evidence_charts (case_evidence_chart_id, case_id, position, window_start_at, window_end_at, step_seconds, reason, taken_at)
		VALUES ($1, $2, 0, $3, $3, 60, 'trend', $3)`, chart, kase, at); err != nil {
		t.Fatal(err)
	}
	line := func(position int, role string) error {
		return run(`INSERT INTO case_evidence_series (case_evidence_series_id, case_evidence_chart_id, position, line_role) VALUES ($1, $2, $3, $4)`, db.NewID(), chart, position, role)
	}
	if err := line(0, "main"); err != nil {
		t.Fatal(err)
	}
	if err := line(1, "allocatable"); err == nil {
		t.Fatal("allocatable was taken before the step")
	}
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var role, query, label string
	if err := d.Pool().QueryRow(ctx, "SELECT line_role, query_text, split_label FROM case_evidence_series WHERE case_evidence_chart_id = $1 AND position = 0", chart).Scan(&role, &query, &label); err != nil || role != "main" || query != "" || label != "" {
		t.Errorf("the line of before: %q %q %q %v", role, query, label, err)
	}
	if err := run(`INSERT INTO case_evidence_series (case_evidence_series_id, case_evidence_chart_id, position, line_role, query_text, split_label) VALUES ($1, $2, 20, 'main', 'up', 'pod')`, db.NewID(), chart); err != nil {
		t.Errorf("a line with its query: %v", err)
	}
	for i, role := range []string{"limit", "request", "requested", "allocatable", "size", "bars"} {
		if err := line(i+1, role); err != nil {
			t.Errorf("%s: %v", role, err)
		}
	}
	if err := line(9, "sideways"); err == nil {
		t.Error("a role that is none was taken")
	}
}
