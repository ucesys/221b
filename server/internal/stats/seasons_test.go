package stats

import (
	"strings"
	"testing"
	"time"
)

// A departure from the same hour given its earlier days apart, as the
// lanes read them three seasons back (after M3).

func TestADepartureComparesWithTheEarlierDaysGivenApart(t *testing.T) {
	s := kinds()[ProfileSeasonal]
	pr := profileOf(s.points, false)
	r := noise(53)
	// Four days and two hours: the last two hours run 80 above the rhythm.
	n := days(4) + 24
	pts := made(t0, pstep, n, func(i int) float64 {
		v := 200 + 120*sinDay(i) + r.NormFloat64()*6
		if i >= n-24 {
			v += 80
		}
		return v
	})
	now := pts[len(pts)-1].T
	// The lane's day, and the three days before it apart.
	in := input("app.sessions", "http_sessions_active", now, pts[n-days(1):], pr)
	mustNotFire(t, "a day alone", SeasonalDeparture, in, Fine)
	in.Earlier = pts[:n-days(1)]
	f := mustFire(t, "with its earlier days", SeasonalDeparture, in, pts[n-24].T, pstep)
	if !strings.Contains(f.Basis, "on 4 earlier days") || !f.Window.From.Equal(pts[n-days(1)].T) {
		t.Errorf("the departure: %s, from %v", f.Basis, f.Window.From)
	}
	// Looked at 20 seconds past its last point, as a lane looks: the same.
	in.Now = now.Add(20 * time.Second)
	f = mustFire(t, "20 seconds later", SeasonalDeparture, in, pts[n-24].T, pstep)
	if !strings.Contains(f.Basis, "115 minutes at least") {
		t.Errorf("its basis: %s", f.Basis)
	}
	// Following its rhythm, nothing.
	in.Points, in.Earlier, in.Now = pts[n-days(1)-24:n-24], pts[:n-days(1)-24], pts[n-25].T
	mustNotFire(t, "before it", SeasonalDeparture, in, Fine)
}

func TestADepartureWithTooFewDaysSaysTheStoresReach(t *testing.T) {
	s := Profile{Kind: ProfileSeasonal, Season: 24 * time.Hour, Samples: 1000, Median: 1,
		HistoryStart: t0.Add(-4 * 24 * time.Hour), HistoryEnd: t0}
	pts := made(t0.Add(-24*time.Hour), pstep, 289, func(int) float64 { return 1 })
	in := Input{Points: pts, Profile: &s, Now: t0}
	r := mustNotFire(t, "a day", SeasonalDeparture, in, Fine)
	if r.Reason != "fewer than 3 earlier days to compare with" {
		t.Errorf("not told the reach: %s", r.Reason)
	}
	in.Reach = t0.Add(-36 * time.Hour)
	r = mustNotFire(t, "a store of 36 hours", SeasonalDeparture, in, Fine)
	if !strings.Contains(r.Reason, "fewer than 3 earlier days to compare with: the store reaches back 36 hours, and they need 3 days") {
		t.Errorf("its reason: %s", r.Reason)
	}
}
