package jobs

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/backup"
	"github.com/ucesys/221b/server/internal/schedule"
)

// owner-2: the backups' schedule is set from the Backup to S3 job's drawer,
// by a SuperAdmin as on Administration › Backup before, and kept where it
// was, in the backups' settings (ADR-81), so the schedule there carries
// over. Job editors still run it, and only a SuperAdmin pauses and
// resumes it (owner-33); its bucket, budget and the rest are not set here.
func TestTheBackupScheduleIsSetFromItsJobOwner2(t *testing.T) {
	w := setup(t)
	ctx := context.Background()
	b := backup.NewScheduler(backup.Options{Now: w.clock.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	w.kinds.Register(BackupKind(b))
	var caller Caller
	mux := http.NewServeMux()
	for _, rt := range w.s.Routes(func(*http.Request) (Caller, bool) { return caller, true }) {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	put := func(path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest("PUT", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	admin := Caller{Person: Person{Subject: "oidc|root", Email: "root@example.com"}, Admin: true, Read: true}
	editor := Caller{Person: Person{Email: "sv@example.com"}, Roles: []string{"superViewer"}, Read: true}
	la := `{"when": {"schedule": {"kind": "daily", "at": "02:30", "timeZone": "America/Los_Angeles"}}}`

	caller = admin
	if code, out := put("/api/v1/jobs/"+KindBackup, la); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "save a bucket") {
		t.Fatalf("a schedule before a bucket: %d %v", code, out)
	}
	set := backup.DefaultSettings()
	set.Bucket, set.Credentials, set.Enabled, set.Retention = "backups", backup.CredentialsIdentity, true, backup.Retention{Mode: backup.KeepCount, Count: 7}
	if _, _, err := b.Save(ctx, set, backup.KeysChange{}, "root@example.com"); err != nil {
		t.Fatal(err)
	}
	code, out := put("/api/v1/jobs/"+KindBackup, la)
	if code != http.StatusOK || out["whenText"] != "Every day at 02:30, America/Los_Angeles" || out["setsSchedule"] != true || out["on"] != true {
		t.Fatalf("a SuperAdmin sets the schedule: %d %v", code, out)
	}
	got, _, _ := b.Settings(ctx)
	if sp := got.Schedule; sp.Kind != schedule.Daily || sp.At != "02:30" || sp.TimeZone != "America/Los_Angeles" || got.Bucket != "backups" || !got.Enabled || got.Retention.Count != 7 || got.By != "root@example.com" {
		t.Fatalf("the backups' settings: %+v", got)
	}
	if a := w.audit.String(); !strings.Contains(a, "Backup to S3 when Every day at 03:00, UTC → Every day at 02:30, America/Los_Angeles (kept in Administration › Backup's settings)") {
		t.Fatalf("the change is not audited: %s", a)
	}
	for _, body := range []string{
		`{"when": {"schedule": {"kind": "cron", "cron": "61 * * * *"}}}`,
		`{"when": {"event": "alert"}}`,
		`{"budget": {"runUSD": 1}}`,
	} {
		if code, out := put("/api/v1/jobs/"+KindBackup, body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v", body, code, out)
		}
	}
	// A job editor who is not a SuperAdmin runs it, as before, and is
	// refused its schedule.
	if code, _ := put("/api/v1/jobs/settings", `{"editors": ["superViewer"]}`); code != http.StatusOK {
		t.Fatal("settings", code)
	}
	caller = editor
	if code, out := put("/api/v1/jobs/"+KindBackup, `{"when": {"schedule": {"kind": "daily", "at": "05:00"}}}`); code != http.StatusForbidden || !strings.Contains(out["error"].(string), "Only a SuperAdmin") {
		t.Fatalf("an editor sets the schedule: %d %v", code, out)
	}
	// Pausing and resuming is a SuperAdmin's too (owner-33).
	for _, on := range []string{"false", "true"} {
		if code, out := put("/api/v1/jobs/"+KindBackup, `{"on": `+on+`}`); code != http.StatusForbidden || !strings.Contains(out["error"].(string), "Only a SuperAdmin pauses and resumes Backup to S3") {
			t.Fatalf("an editor sets it on %s: %d %v", on, code, out)
		}
	}
	if got, _, _ := b.Settings(ctx); !got.Enabled || got.Schedule.At != "02:30" {
		t.Fatalf("after what was refused: %+v", got)
	}
	// They still pause another job.
	if code, out := put("/api/v1/jobs/test", `{"on": false}`); code != http.StatusOK || out["on"] != false {
		t.Fatalf("an editor pauses another job: %d %v", code, out)
	}
	caller = admin
	if code, out := put("/api/v1/jobs/"+KindBackup, `{"on": false}`); code != http.StatusOK || out["on"] != false {
		t.Fatalf("a SuperAdmin pauses it: %d %v", code, out)
	}
	if got, _, _ := b.Settings(ctx); got.Enabled || got.Schedule.At != "02:30" {
		t.Fatalf("after the pause: %+v", got)
	}
}
