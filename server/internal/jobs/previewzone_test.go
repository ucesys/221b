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

// check-9: a schedule with no time zone is previewed in the zone it will
// run in. The backups' runs in UTC, whatever the jobs' zone; another
// job's in the jobs' zone, which its save fills in. A zone given stays.
func TestThePreviewIsInTheZoneTheJobRunsInCheck9(t *testing.T) {
	w := setup(t)
	w.s.o.TimeZone = "America/Los_Angeles"
	b := backup.NewScheduler(backup.Options{Now: w.clock.Now, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	w.kinds.Register(BackupKind(b))
	mux := http.NewServeMux()
	for _, rt := range w.s.Routes(func(*http.Request) (Caller, bool) { return Caller{Admin: true, Read: true}, true }) {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	preview := func(query, zone string) (string, []string) {
		t.Helper()
		body, _ := json.Marshal(schedule.Spec{Kind: schedule.Daily, At: "02:30", TimeZone: zone})
		req := httptest.NewRequest("POST", "/api/v1/jobs/schedule"+query, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out struct {
			Description string
			Next        []string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Next) != 3 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return out.Description, out.Next
	}
	words, next := preview("?job="+KindBackup, "")
	if words != "Every day at 02:30, UTC" || !strings.HasSuffix(next[0], "T02:30:00Z") {
		t.Errorf("the backups' preview with no zone: %s, %v", words, next)
	}
	// What is saved so runs at the times shown.
	set := backup.DefaultSettings()
	set.Bucket, set.Credentials, set.Enabled = "backups", backup.CredentialsIdentity, true
	set.Schedule = schedule.Spec{Kind: schedule.Daily, At: "02:30"}
	if _, _, err := b.Save(context.Background(), set, backup.KeysChange{}, "root"); err != nil {
		t.Fatal(err)
	}
	saved, _, _ := b.Settings(context.Background())
	if at := b.Next(saved).UTC().Format("2006-01-02T15:04:05Z"); at != next[0] {
		t.Errorf("the preview says %s, and the backups run at %s", next[0], at)
	}
	for _, query := range []string{"", "?job=test", "?job=none"} {
		if words, _ := preview(query, ""); words != "Every day at 02:30, America/Los_Angeles" {
			t.Errorf("the preview of %q with no zone: %s", query, words)
		}
	}
	if words, _ := preview("?job="+KindBackup, "Europe/Berlin"); words != "Every day at 02:30, Europe/Berlin" {
		t.Errorf("the backups' preview in a zone given: %s", words)
	}
}
