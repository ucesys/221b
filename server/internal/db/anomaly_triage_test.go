package db_test

import (
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/db/dbtest"
)

// The step of the anomaly triage (after M3) only adds: a replica of the
// release before, still running during the rolling update, keeps reading
// and writing anomalies and jobs with the statements it has; the rows it
// wrote before read as not dismissed and with no mode. The new checks take
// what the triage writes and refuse what nobody should, and a triage and
// its outcomes go with their anomaly when the history is swept.
func TestTheStepOfAnomalyTriageOnlyAdds(t *testing.T) {
	d := dbtest.OpenConfig(t, dbtest.Config(t))
	ctx := ctxT(t)
	if _, err := d.MigrateTo(ctx, stepNamed(t, "anomaly_triage")-1); err != nil {
		t.Fatal(err)
	}
	run := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	refused := func(why, sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool().Exec(ctx, sql, args...); err == nil {
			t.Errorf("%s was taken: %s", why, sql)
		}
	}
	at := time.Date(2026, 12, 16, 9, 10, 0, 0, time.UTC)
	anomaly := func() string {
		t.Helper()
		id := db.NewID()
		run(`INSERT INTO alert_history (alert_history_id, cluster_id, alert_kind, object_kind, object_namespace, object_name, severity, reason, began_at, seen_at)
			VALUES ($1, 'dev', 'anomaly', 'StatefulSet', 'analytics', $2, 'warning', 'workload.memory-floor', $3, $3)`, id, "engine-"+id[len(id)-8:], at)
		run(`INSERT INTO metric_anomalies (alert_history_id, check_name, finding_kind, onset_at, window_start_at, window_end_at)
			VALUES ($1, 'workload.memory-floor', 'level-shift', $2, $2, $2)`, id, at)
		return id
	}
	// What the release before writes, as its statements write it.
	before := anomaly()
	run(`INSERT INTO jobs (job_id, is_kept, kind, name, task, cluster_ids, is_enabled, set_by) VALUES ('alert-diagnosis', true, 'alert-diagnosis', '', '', '{}', true, 'ann')`)
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	var dismissed *time.Time
	var by, kind, reason, mode, second string
	if err := d.Pool().QueryRow(ctx, `SELECT dismissed_at, dismissed_by, dismissed_by_kind, dismissed_reason FROM metric_anomalies WHERE alert_history_id = $1`, before).
		Scan(&dismissed, &by, &kind, &reason); err != nil || dismissed != nil || by != "" || kind != "" || reason != "" {
		t.Fatalf("an anomaly of before: %v %q %q %q %v", dismissed, by, kind, reason, err)
	}
	if err := d.Pool().QueryRow(ctx, `SELECT mode, second_ai_provider_id FROM jobs WHERE job_id = 'alert-diagnosis'`).Scan(&mode, &second); err != nil || mode != "" || second != "" {
		t.Fatalf("a job of before: %q %q %v", mode, second, err)
	}
	// The release before still writes both.
	after := anomaly()
	run(`INSERT INTO jobs (job_id, is_kept, kind, name, task, cluster_ids, is_enabled, set_by) VALUES ('daily-digest', true, 'daily-digest', '', '', '{}', false, 'ann')`)

	// A triage and its outcome; the checks.
	tr, o := db.NewID(), db.NewID()
	run(`INSERT INTO anomaly_triages (anomaly_triage_id, alert_history_id, created_at, state, mode, verdict, confidence, priority) VALUES ($1, $2, $3, 'answered', 'pilot', 'case', 'high', 'P2')`, tr, after, at)
	run(`INSERT INTO anomaly_triage_outcomes (anomaly_triage_outcome_id, anomaly_triage_id, outcome_kind, is_overruled, given_by, given_at) VALUES ($1, $2, 'dismissed', true, 'ann', $3)`, o, tr, at)
	run(`UPDATE metric_anomalies SET dismissed_at = $2, dismissed_by = 'Wiggins', dismissed_by_kind = 'wiggins', dismissed_reason = 'A rollout.' WHERE alert_history_id = $1`, after, at)
	run(`UPDATE jobs SET mode = 'live', second_ai_provider_id = 'in-house', second_model = 'qwen3.8-27b' WHERE job_id = 'alert-diagnosis'`)
	refused("a state of none", "UPDATE anomaly_triages SET state = 'thinking' WHERE anomaly_triage_id = $1", tr)
	refused("a mode of none", "UPDATE anomaly_triages SET mode = 'canary' WHERE anomaly_triage_id = $1", tr)
	refused("a verdict of none", "UPDATE anomaly_triages SET verdict = 'maybe' WHERE anomaly_triage_id = $1", tr)
	refused("a confidence of none", "UPDATE anomaly_triages SET confidence = 'sure' WHERE anomaly_triage_id = $1", tr)
	refused("a priority Wiggins may not give", "UPDATE anomaly_triages SET priority = 'P1' WHERE anomaly_triage_id = $1", tr)
	refused("a negative cost", "UPDATE anomaly_triages SET cost_usd = -1 WHERE anomaly_triage_id = $1", tr)
	refused("an outcome of none", "UPDATE anomaly_triage_outcomes SET outcome_kind = 'liked' WHERE anomaly_triage_outcome_id = $1", o)
	refused("a dismissal by nobody known", "UPDATE metric_anomalies SET dismissed_by_kind = 'robot' WHERE alert_history_id = $1", after)
	refused("a job's mode of none", "UPDATE jobs SET mode = 'canary' WHERE job_id = 'alert-diagnosis'")
	refused("a triage of no anomaly", `INSERT INTO anomaly_triages (anomaly_triage_id, alert_history_id, created_at, state, mode) VALUES ($1, $2, $3, 'waiting', 'pilot')`, db.NewID(), db.NewID(), at)

	// Swept with its anomaly.
	run("DELETE FROM alert_history WHERE alert_history_id = $1", after)
	var triages, outcomes int
	if err := d.Pool().QueryRow(ctx, "SELECT (SELECT count(*) FROM anomaly_triages), (SELECT count(*) FROM anomaly_triage_outcomes)").Scan(&triages, &outcomes); err != nil || triages != 0 || outcomes != 0 {
		t.Fatalf("after the sweep: %d triages, %d outcomes, %v", triages, outcomes, err)
	}
}
