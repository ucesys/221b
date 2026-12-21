package lestrade

import (
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/stats"
)

// Lestrade's words say a moment in UTC, with the zone, whatever the
// console's zone: the console shows them in the zone the person picked
// (MX-83). They said "at 09:10" in the console's zone, with no zone.
func TestLestradesTimesAreInUTCMX83(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no zone data:", err)
	}
	at := time.Date(2026, 12, 21, 9, 10, 0, 0, ny) // 14:10 UTC
	if got := MarkedRisk(Dismissal{By: "ann", At: at}).Reason; !strings.Contains(got, "marked by ann at 14:10 UTC.") {
		t.Errorf("marked: %q", got)
	}
	if got := changeWords(stats.Span{Ref: "the rollout", From: at}); got != "the rollout at 14:10 UTC" {
		t.Errorf("a change: %q", got)
	}
	if got := stamp(at); got != "14:10 UTC" {
		t.Errorf("stamp: %q", got)
	}
}
