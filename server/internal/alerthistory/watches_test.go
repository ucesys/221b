package alerthistory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/views"
)

// barsNow draws c1's bars as Home does.
func barsNow(t *testing.T, repo Repo, now time.Time) string {
	t.Helper()
	ctx, ids, from := context.Background(), []string{"c1"}, BarsFrom(now)
	alerts, err := repo.During(ctx, ids, from, now)
	if err != nil {
		t.Fatal(err)
	}
	watches, err := repo.Watches(ctx, ids, from)
	if err != nil {
		t.Fatal(err)
	}
	since, err := repo.WatchedSince(ctx, ids)
	if err != nil {
		t.Fatal(err)
	}
	return Bars(alerts, watches, since["c1"], from, now)
}

// HM-19: a half hour the console did not watch is hollow, never healthy:
// two hours in which it was stopped are four hollow bars, and so are two
// in which the connection was lost, though an alert was open all the
// while. The sweep takes the stretches that ended before it.
func TestTheConsoleKnowsWhenItWatched(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			// t0 is 14:00; it looks every 30 seconds.
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			ctx := context.Background()
			rec := recorder(repo, c, clk, nil)
			watch := func(d time.Duration) {
				t.Helper()
				for end := clk.now().Add(d); clk.now().Before(end); clk.add(30 * time.Second) {
					rec.Look(ctx)
				}
			}
			watch(4 * time.Hour)      // to 18:00
			clk.add(2 * time.Hour)    // stopped to 20:00
			watch(2 * time.Hour)      // to 22:00
			clk.add(90 * time.Second) // a failover, too short to say
			watch(28*time.Minute + 30*time.Second)
			c.set("c1", pod("web", "shop-1", "u1", views.SevFailed, "Error"))
			watch(30 * time.Minute) // to 23:00, with the alert from 22:30
			c.listed("c1", false)
			watch(2 * time.Hour) // the connection is lost, to 01:00
			c.listed("c1", true)
			watch(time.Hour) // to 02:00, the alert still on

			got := barsNow(t, repo, clk.now())
			// From 02:00 the day before: twelve hours before the first look.
			want := strings.Repeat("-", 24) + "oooooooo" + "----" + "ooooo" + "e" + "----" + "ee"
			if len(got) != 48 || got != want {
				t.Errorf("the bars\n got %s\nwant %s", got, want)
			}
			ws, err := repo.Watches(ctx, []string{"c1"}, t0)
			if err != nil || len(ws) != 3 {
				t.Fatalf("the stretches of c1: %v %+v", err, ws)
			}
			if !ws[0].Began.Equal(t0) || !ws[0].Seen.Equal(t0.Add(4*time.Hour-30*time.Second)) || !ws[1].Began.Equal(t0.Add(6*time.Hour)) || !ws[1].Seen.Equal(t0.Add(9*time.Hour-30*time.Second)) {
				t.Errorf("the stretches: %+v", ws)
			}
			if two, err := repo.Watches(ctx, []string{"c2"}, t0); err != nil || len(two) != 2 {
				t.Errorf("c2 was looked at all the while the console ran: %v %+v", err, two)
			}

			n, err := repo.Sweep(ctx, clk.now(), t0.Add(5*time.Hour))
			if err != nil || n != 0 {
				t.Errorf("the sweep counts alerts, and there was none to delete: %d %v", n, err)
			}
			if ws, _ = repo.Watches(ctx, []string{"c1"}, t0); len(ws) != 2 || !ws[0].Began.Equal(t0.Add(6*time.Hour)) {
				t.Errorf("after the sweep: %+v", ws)
			}
		})
	}
}

// HM-18: the bars are the alerts of each half hour, at the worst seen.
func TestBarsAreTheWorstOfEachHalfHour(t *testing.T) {
	now := time.Date(2026, 12, 2, 7, 12, 0, 0, time.UTC)
	from := BarsFrom(now)
	if !from.Equal(time.Date(2026, 12, 1, 7, 30, 0, 0, time.UTC)) || !BarsFrom(from).Equal(from.Add(-24*time.Hour)) {
		t.Fatalf("the bars begin %s", from)
	}
	clock := func(hm string) time.Time {
		c, err := time.Parse("15:04", hm)
		if err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 12, 1, c.Hour(), c.Minute(), 0, 0, time.UTC)
		if at.Before(from) {
			at = at.Add(24 * time.Hour)
		}
		return at
	}
	alert := func(sev, began, ended string) Alert {
		a := pod("web", "x", "", sev, "r")
		a.Began, a.Seen = clock(began), now
		if ended != "" {
			end := clock(ended)
			a.Ended = &end
		}
		return a
	}
	always := []Watch{{Cluster: "c1", Began: from.Add(-time.Hour), Seen: now.Add(-20 * time.Second)}}
	for name, x := range map[string]struct {
		alerts []Alert
		want   map[string]byte
	}{
		"from 10:40 to 11:10 marks two":     {[]Alert{alert(views.SevPending, "10:40", "11:10")}, map[string]byte{"10:30": 'w', "11:00": 'w'}},
		"ended as the next began marks one": {[]Alert{alert(views.SevPending, "10:40", "11:00")}, map[string]byte{"10:30": 'w'}},
		"an error over a warning":           {[]Alert{alert(views.SevWarning, "10:40", "11:40"), alert(views.SevFailed, "11:05", "11:06")}, map[string]byte{"10:30": 'w', "11:00": 'e', "11:30": 'w'}},
		"one still on, to now":              {[]Alert{alert(views.SevError, "06:10", "")}, map[string]byte{"06:00": 'e', "06:30": 'e', "07:00": 'e'}},
		"seen in one look alone":            {[]Alert{alert(views.SevFailed, "09:00", "09:00")}, map[string]byte{"09:00": 'e'}},
		"one that recovered marks nothing":  {[]Alert{alert(views.SevRecovered, "10:40", "11:10")}, nil},
		"on since before the day marks it all": {[]Alert{func() Alert {
			a := alert(views.SevWarning, "10:40", "08:10")
			a.Began = from.Add(-time.Hour)
			e := from.Add(40 * time.Minute)
			a.Ended = &e
			return a
		}()}, map[string]byte{"07:30": 'w', "08:00": 'w'}},
	} {
		want := []byte(strings.Repeat("o", 48))
		for hm, b := range x.want {
			want[int(clock(hm).Sub(from)/BarFor)] = b
		}
		if got := Bars(x.alerts, always, from.Add(-time.Hour), from, now); got != string(want) {
			t.Errorf("%s\n got %s\nwant %s", name, got, want)
		}
	}
	// Before the console kept when it watches (an upgrade) an alert still
	// shows, and the rest is not said to be healthy.
	since := from.Add(12 * time.Hour)
	got := Bars([]Alert{alert(views.SevFailed, "10:40", "11:10")}, []Watch{{Began: since, Seen: now}}, since, from, now)
	want := []byte(strings.Repeat("-", 24) + strings.Repeat("o", 24))
	want[6], want[7] = 'e', 'e'
	if got != string(want) {
		t.Errorf("before it was kept\n got %s\nwant %s", got, want)
	}
	if got := Bars(nil, nil, time.Time{}, from, now); got != strings.Repeat("-", 48) {
		t.Errorf("never watched: %s", got)
	}
}
