package lestrade

import (
	"testing"

	"github.com/ucesys/221b/server/internal/signatures"
)

// The estimate starts from the stated likelihood weighed as ten
// occurrences; prevented firings and those during a change count neither
// way; with no stated figure it is the plain ratio once there are five
// results (decision 4).
func TestTheEstimate(t *testing.T) {
	eighty := 80
	for _, c := range []struct {
		name   string
		stated *int
		counts signatures.Counts
		want   int // -1: none
	}{
		{"no firing yet", &eighty, signatures.Counts{}, 80},
		{"one followed", &eighty, signatures.Counts{Followed: 1}, 82},
		{"one did not follow", &eighty, signatures.Counts{NotFollowed: 1}, 73},
		{"ten, as drawn", &eighty, signatures.Counts{Followed: 4, NotFollowed: 1, Prevented: 2, DuringChange: 3}, 80},
		{"ten, all followed", &eighty, signatures.Counts{Followed: 10}, 90},
		{"none stated, four results", nil, signatures.Counts{Followed: 3, NotFollowed: 1}, -1},
		{"none stated, five results", nil, signatures.Counts{Followed: 4, NotFollowed: 1, Prevented: 5}, 80},
	} {
		got := Estimate(signatures.Version{Likelihood: c.stated, Counts: c.counts})
		switch {
		case c.want < 0 && got != nil:
			t.Errorf("%s: %d, want none", c.name, *got)
		case c.want >= 0 && (got == nil || *got != c.want):
			t.Errorf("%s: %v, want %d", c.name, got, c.want)
		}
	}
}
