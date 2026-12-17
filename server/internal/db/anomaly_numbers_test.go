package db_test

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The step of the numbers (MX-46) numbers what was kept before from the
// oldest, anomalies, trends and early warnings in one series, and leaves a
// warning's later firings and a pilot's without; what comes after follows
// the last, by the default too, as a replica of an earlier build writes.
func TestTheStepOfTheNumbersNumbersFromTheOldest(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	if _, err := d.MigrateTo(ctx, stepNamed(t, "anomaly_numbers_risk")-1); err != nil {
		t.Fatal(err)
	}
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	t0 := time.Date(2026, 12, 16, 9, 10, 0, 0, time.UTC)
	row := func(kind string, at time.Time) string {
		t.Helper()
		id := db.NewID()
		run(`INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name, severity, reason, began_at, seen_at)
			VALUES ($1, 'dev', $2, 'StatefulSet', 'analytics', $3, 'warning', 'workload.memory-floor', $4, $4)`, id, kind, "engine-"+id[len(id)-8:], at)
		return id
	}
	anomaly := func(kind string, at time.Time) string {
		t.Helper()
		id := row(kind, at)
		run(`INSERT INTO metric_anomalies (alert_history_id, check_name, finding_kind, onset_at, window_start_at, window_end_at)
			VALUES ($1, 'workload.memory-floor', 'level-shift', $2, $2, $2)`, id, at)
		return id
	}
	sig, ver := db.NewID(), db.NewID()
	run(`INSERT INTO signatures (signature_id, check_name, state, state_changed_at, created_at) VALUES ($1, 'engine.fabric-drop', 'live', now(), now())`, sig)
	run(`INSERT INTO signature_versions (signature_version_id, signature_id, version_number, title, detector, metric_name, during_change, hold_seconds, predicts, within_seconds, severity, created_at)
		VALUES ($1, $2, 1, 'Drop', 'invariant-break', 'x_total', 'record', 60, 'Loss', 60, 'error', now())`, ver, sig)
	firing := func(group string, pilot bool, at time.Time) string {
		t.Helper()
		id := row("early-warning", at)
		if group == "" {
			group = id
		}
		run(`INSERT INTO signature_firings (alert_history_id, signature_id, signature_version_id, group_alert_history_id, is_pilot, is_raised, holds_until, outcome_due_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7)`, id, sig, ver, group, pilot, !pilot, at.Add(time.Minute))
		return id
	}
	// Written in another order than they began.
	third := anomaly("trend", t0.Add(3*time.Hour))
	first := anomaly("anomaly", t0)
	second := firing("", false, t0.Add(time.Hour))
	member := firing(second, false, t0.Add(2*time.Hour))
	pilot := firing("", true, t0.Add(2*time.Hour))
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	number := func(table, id string) int64 {
		t.Helper()
		var n *int64
		if err := d.Pool().QueryRow(ctx, "SELECT anomaly_number FROM "+table+" WHERE alert_history_id = $1", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == nil {
			return 0
		}
		return *n
	}
	fourth := anomaly("anomaly", t0.Add(4*time.Hour))
	for _, c := range []struct {
		what, table, id string
		want            int64
	}{{"the oldest", "metric_anomalies", first, 1}, {"a warning", "signature_firings", second, 2}, {"a later firing of it", "signature_firings", member, 0},
		{"a pilot's", "signature_firings", pilot, 0}, {"a trend", "metric_anomalies", third, 3}, {"the next, by the default", "metric_anomalies", fourth, 4}} {
		if got := number(c.table, c.id); got != c.want {
			t.Errorf("%s has %d, want %d", c.what, got, c.want)
		}
	}
	for _, sql := range []string{"UPDATE metric_anomalies SET risk_level = 'huge'", "UPDATE metric_anomalies SET dismissed_reason_kind = 'bored'", "UPDATE metric_anomalies SET anomaly_number = 4"} {
		if _, err := d.Pool().Exec(ctx, sql); err == nil {
			t.Errorf("taken: %s", sql)
		}
	}
}
