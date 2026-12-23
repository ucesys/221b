package signatures

import "testing"

// The estimate after 0, 1 and 10 firings (MX-20, decision 4): it starts
// from the stated likelihood, weighed as ten occurrences, and moves
// towards what was seen; prevented firings and those during a change
// count neither way. With no stated figure it is the plain ratio, once
// there are five results.
func TestEstimateAfter0And1And10Firings(t *testing.T) {
	eighty := 80
	for _, c := range []struct {
		name   string
		stated *int
		counts Counts
		want   int
		ok     bool
	}{
		{"stated, 0 firings", &eighty, Counts{}, 80, true},
		{"stated, 1 followed", &eighty, Counts{Followed: 1}, 82, true},        // (8+1)/11
		{"stated, 1 not followed", &eighty, Counts{NotFollowed: 1}, 73, true}, // 8/11
		{"stated, 1 prevented", &eighty, Counts{Prevented: 1}, 80, true},
		{"stated, 1 during a change", &eighty, Counts{DuringChange: 1}, 80, true},
		{"stated, 10 followed", &eighty, Counts{Followed: 10}, 90, true},            // 18/20
		{"stated, 10 not followed", &eighty, Counts{NotFollowed: 10}, 40, true},     // 8/20
		{"stated, 5 and 5", &eighty, Counts{Followed: 5, NotFollowed: 5}, 65, true}, // 13/20
		{"as drawn: 4, 1, 2 prevented", &eighty, Counts{Followed: 4, NotFollowed: 1, Prevented: 2}, 80, true},
		{"none stated, 0 firings", nil, Counts{}, 0, false},
		{"none stated, 1 followed", nil, Counts{Followed: 1}, 0, false},
		{"none stated, 4 results and prevented ones", nil, Counts{Followed: 3, NotFollowed: 1, Prevented: 6}, 0, false},
		{"none stated, 5 results", nil, Counts{Followed: 4, NotFollowed: 1}, 80, true},
		{"none stated, 10 firings", nil, Counts{Followed: 3, NotFollowed: 4, Prevented: 2, DuringChange: 1}, 43, true}, // 3/7
	} {
		got, ok := Estimate(c.stated, c.counts)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %d %v, want %d %v", c.name, got, ok, c.want, c.ok)
		}
	}
}
