package sherlock

import (
	"strings"
	"testing"
	"time"
)

// The time Sherlock is told says the zone the person reads times in, as
// their browser picks it, so its answer gives times there (MX-77). A zone
// the console does not know, or none, adds nothing.
func TestTheTimeSaysTheReadersZone(t *testing.T) {
	now := time.Date(2026, 12, 21, 15, 4, 0, 0, time.UTC)
	b := systemPrompt(Question{Cluster: "lab", Zone: "Europe/Paris"}, now)
	want := "It is Monday 21 December 2026, 15:04 UTC.\nThe person reads times in Europe/Paris, where it is 16:04 CET: give every time in that zone, with its short name."
	if got := b[len(b)-1].Text; got != want {
		t.Fatalf("time block:\n%q\nwant\n%q", got, want)
	}
	// Across a change of the clocks: New York in July is EDT.
	summer := time.Date(2026, 7, 1, 15, 4, 0, 0, time.UTC)
	if got := timeText("America/New_York", summer); !strings.HasSuffix(got, "where it is 11:04 EDT: give every time in that zone, with its short name.") {
		t.Errorf("summer: %q", got)
	}
	if got := timeText("UTC", now); !strings.Contains(got, "reads times in UTC, where it is 15:04 UTC") {
		t.Errorf("UTC: %q", got)
	}
	for _, z := range []string{"", "Local", "Nowhere/Atlantis", "../../etc/passwd", "/etc/localtime", strings.Repeat("A", 65)} {
		if got := timeText(z, now); got != "It is Monday 21 December 2026, 15:04 UTC." {
			t.Errorf("%q: %q", z, got)
		}
	}
}
