package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/schedule"
)

// A missed or skipped run's note says its times in UTC, whatever the zone
// of its schedule, so the console shows them in the zone the person picked
// (MX-83): "21:00 EST" was read as the person's own 21:00.
func TestARunsNoteSaysItsTimesInUTCMX83(t *testing.T) {
	w := setup(t)
	no := false
	on(t, w.s, "test", Change{CatchUp: &no, When: &When{Schedule: &schedule.Spec{Kind: schedule.Hours, Every: 1, At: "00:00", TimeZone: "America/New_York"}}})
	w.clock.Set(day1.Add(2*time.Hour + 20*time.Minute))
	w.s.Tick(context.Background())
	w.s.Wait()
	r := runs(t, w.s)[0]
	if r.Status != StatusMissed {
		t.Fatalf("not missed: %+v", r)
	}
	if !strings.Contains(r.Note, "at 2 Nov 02:00 UTC") || !strings.Contains(r.Note, "the next is 2 Nov 03:00 UTC") || strings.Contains(r.Note, "EST") {
		t.Fatalf("its note: %q", r.Note)
	}
	if got := RunStamp(time.Date(2026, 12, 21, 14, 5, 0, 0, time.FixedZone("PST", -8*3600))); got != "21 Dec 22:05 UTC" {
		t.Errorf("RunStamp: %q", got)
	}
}
