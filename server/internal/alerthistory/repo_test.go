package alerthistory

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/views"
)

// Both repositories keep the same promises; each test runs against each.
func repos() map[string]func(t *testing.T) Repo {
	return map[string]func(t *testing.T) Repo{
		"memory": func(*testing.T) Repo { return NewMemory() },
		"pg":     func(t *testing.T) Repo { return NewPG(dbtest.Open(t)) },
	}
}

var t0 = time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)

// clock is a time the test moves.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// cluster is what a test's cluster shows: its alerts, and whether it has
// listed everything.
type cluster struct {
	mu       sync.Mutex
	alerts   map[string][]Alert
	complete map[string]bool
}

func newCluster() *cluster {
	return &cluster{alerts: map[string][]Alert{}, complete: map[string]bool{"c1": true, "c2": true}}
}

func (c *cluster) set(id string, alerts ...Alert) {
	c.mu.Lock()
	c.alerts[id] = alerts
	c.mu.Unlock()
}

func (c *cluster) listed(id string, ok bool) {
	c.mu.Lock()
	c.complete[id] = ok
	c.mu.Unlock()
}

func (c *cluster) read(context.Context) []Seen {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []Seen
	for _, id := range []string{"c1", "c2"} {
		s := Seen{Cluster: id, Complete: c.complete[id]}
		if s.Complete {
			// A cluster not listed yet reads as having no alerts.
			for _, a := range c.alerts[id] {
				a.Cluster = id
				s.Alerts = append(s.Alerts, a)
			}
		}
		out = append(out, s)
	}
	return out
}

func pod(ns, name, uid, severity, reason string) Alert {
	return Alert{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: ns, Name: name, UID: uid, Severity: severity, Reason: reason, Message: reason + " in " + name}
}

func node(name, severity, reason string) Alert {
	return Alert{Kind: views.AlertNode, ObjectKind: "Node", Name: name, UID: "uid-" + name, Severity: severity, Reason: reason}
}

func recorder(repo Repo, c *cluster, clk *clock, leads func() bool) *Recorder {
	return NewRecorder(Options{Repo: repo, Read: c.read, Leads: leads, Now: clk.now, Days: func(context.Context) (int, error) { return DefaultDays, nil }})
}

func all(t *testing.T, repo Repo, at time.Time) []Alert {
	t.Helper()
	got, err := repo.Active(context.Background(), nil, at)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// everything is every row, active or not, by asking at each moment the
// test looked: the rows that were active at any of them.
func everything(t *testing.T, repo Repo, from time.Time, to time.Time) map[string]Alert {
	t.Helper()
	out := map[string]Alert{}
	for at := from; !at.After(to); at = at.Add(time.Second) {
		for _, a := range all(t, repo, at) {
			out[a.ID] = a
		}
	}
	return out
}

func describe(as map[string]Alert) string {
	s := ""
	for _, a := range as {
		end := "open"
		if a.Ended != nil {
			end = a.Ended.Format(time.TimeOnly)
		}
		s += fmt.Sprintf("\n  %s %s %s %s..%s", a.Cluster, a.Key(), a.Severity, a.Began.Format(time.TimeOnly), end)
	}
	return s
}

// MX-35: an alert that appears and clears leaves one row with both times,
// and the looks between change nothing but when it was seen.
func TestAnAlertThatAppearsAndClearsLeavesOneRowWithBothTimes(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			rec := recorder(repo, c, clk, nil)
			ctx := context.Background()
			rec.Look(ctx)
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"))
			clk.add(10 * time.Second)
			rec.Look(ctx) // 14:00:10, it appears
			for range 5 {
				clk.add(10 * time.Second)
				rec.Look(ctx)
			}
			c.set("c1")
			clk.add(10 * time.Second)
			rec.Look(ctx) // 14:01:10, it clears
			clk.add(10 * time.Second)
			rec.Look(ctx)
			rows := everything(t, repo, t0, clk.now())
			if len(rows) != 1 {
				t.Fatalf("%d rows:%s", len(rows), describe(rows))
			}
			for _, a := range rows {
				if a.Cluster != "c1" || a.Key() != "pod:web/api-0" || a.ObjectKind != "Pod" || a.UID != "u1" || a.Severity != views.SevFailed || a.Reason != "CrashLoopBackOff" || a.Message != "CrashLoopBackOff in api-0" {
					t.Errorf("the row: %+v", a)
				}
				if !a.Began.Equal(t0.Add(10*time.Second)) || a.Ended == nil || !a.Ended.Equal(t0.Add(70*time.Second)) || !a.Seen.Equal(t0.Add(70*time.Second)) {
					t.Errorf("began %v, ended %v, seen %v", a.Began, a.Ended, a.Seen)
				}
			}
			// As of a moment: what was active then.
			if got := all(t, repo, t0.Add(30*time.Second)); len(got) != 1 {
				t.Errorf("active at 14:00:30: %v", got)
			}
			if got := all(t, repo, t0.Add(5*time.Second)); len(got) != 0 {
				t.Errorf("active at 14:00:05, before it began: %v", got)
			}
			if got := all(t, repo, t0.Add(70*time.Second)); len(got) != 0 {
				t.Errorf("active at 14:01:10, when it ended: %v", got)
			}
			// It comes back: a second alert, a second row.
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"))
			clk.add(10 * time.Second)
			rec.Look(ctx)
			if rows := everything(t, repo, t0, clk.now()); len(rows) != 2 {
				t.Errorf("after it came back, %d rows:%s", len(rows), describe(rows))
			}
		})
	}
}

// An alert that grows more severe stays one row, which says the worst it
// reached and what it said then; one that grows milder keeps that. A pod
// made again under its name is another object: its alert another row.
func TestAnAlertKeepsItsRowWhileItChanges(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			rec := recorder(repo, c, clk, nil)
			ctx := context.Background()
			c.set("c1", pod("web", "api-0", "u1", views.SevPending, "ContainerCreating"), node("w-1", views.SevWarning, "Cordoned"))
			rec.Look(ctx)
			clk.add(time.Minute)
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "ImagePullBackOff"), node("w-1", views.SevError, "Not ready"))
			rec.Look(ctx)
			clk.add(time.Minute)
			c.set("c1", pod("web", "api-0", "u1", views.SevPending, "ContainerCreating"), node("w-1", views.SevWarning, "Cordoned"))
			rec.Look(ctx)
			got := all(t, repo, clk.now())
			if len(got) != 2 {
				t.Fatalf("%d alerts: %+v", len(got), got)
			}
			for _, a := range got {
				want := map[string]string{"pod": views.SevFailed + " ImagePullBackOff", "node": views.SevError + " Not ready"}[a.Kind]
				if a.Severity+" "+a.Reason != want || !a.Began.Equal(t0) || a.Ended != nil {
					t.Errorf("%s: %s %s, began %v", a.Key(), a.Severity, a.Reason, a.Began)
				}
			}
			clk.add(time.Minute)
			c.set("c1", pod("web", "api-0", "u2", views.SevPending, "ContainerCreating"), node("w-1", views.SevWarning, "Cordoned"))
			rec.Look(ctx)
			rows := everything(t, repo, t0, clk.now())
			if len(rows) != 3 {
				t.Fatalf("after the pod was made again, %d rows:%s", len(rows), describe(rows))
			}
			for _, a := range rows {
				if a.Kind == views.AlertPod && (a.UID == "u1") != (a.Ended != nil) {
					t.Errorf("%s of %s: ended %v", a.Key(), a.UID, a.Ended)
				}
			}
		})
	}
}

// The history is the Recorder's only memory: a restart, a new Recorder
// over the same history, goes on with every alert still there in its row,
// and ends only those that cleared while it was down.
func TestARestartContinuesTheAlertsStillThere(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			ctx := context.Background()
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"), pod("web", "batch-1", "u2", views.SevPending, "Unschedulable"))
			c.set("c2", node("w-7", views.SevError, "Not ready"))
			recorder(repo, c, clk, nil).Look(ctx)
			// The console stops; meanwhile one alert clears.
			clk.add(5 * time.Minute)
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"))
			// It starts again, with its caches not listed yet.
			c.listed("c1", false)
			c.listed("c2", false)
			again := recorder(repo, c, clk, nil)
			again.Look(ctx)
			if got := all(t, repo, clk.now()); len(got) != 3 {
				t.Errorf("before the clusters were listed, %d alerts open: %+v", len(got), got)
			}
			clk.add(10 * time.Second)
			c.listed("c1", true)
			c.listed("c2", true)
			again.Look(ctx)
			rows := everything(t, repo, t0, clk.now())
			if len(rows) != 3 {
				t.Fatalf("after the restart, %d rows:%s", len(rows), describe(rows))
			}
			for _, a := range rows {
				ended := a.Name == "batch-1"
				if (a.Ended != nil) != ended || !a.Began.Equal(t0) {
					t.Errorf("%s/%s: began %v, ended %v", a.Cluster, a.Key(), a.Began, a.Ended)
				}
				if ended && !a.Ended.Equal(clk.now()) {
					t.Errorf("the alert that cleared while the console was down ended at %v, the first look after", a.Ended)
				}
			}
		})
	}
}

// A failover: the replica that read the clusters stops leading, and the
// other one, which looked at nothing meanwhile, takes over; its caches
// were listed already (a warm standby), or are listed later (a cold one).
// Every alert goes on in its row; none is ended and begun again.
func TestAFailoverToTheOtherReplicaContinuesTheAlerts(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			for _, warm := range []bool{true, false} {
				repo, clk := open(t), &clock{at: t0}
				ctx := context.Background()
				// Each replica reads its own caches of the same clusters.
				first, second := newCluster(), newCluster()
				var leader atomic.Int32
				a := recorder(repo, first, clk, func() bool { return leader.Load() == 0 })
				b := recorder(repo, second, clk, func() bool { return leader.Load() == 1 })
				both := []Alert{pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"), node("w-7", views.SevError, "Not ready")}
				first.set("c1", both...)
				second.set("c1", both...)
				if !warm {
					second.listed("c1", false)
				}
				a.Look(ctx)
				b.Look(ctx) // a standby looks at nothing
				clk.add(30 * time.Second)
				leader.Store(1)
				a.Look(ctx) // nor does the replica that lost the lead
				b.Look(ctx)
				clk.add(30 * time.Second)
				second.listed("c1", true)
				b.Look(ctx)
				rows := everything(t, repo, t0, clk.now())
				if len(rows) != 2 {
					t.Fatalf("warm %v: %d rows:%s", warm, len(rows), describe(rows))
				}
				for _, r := range rows {
					if r.Ended != nil || !r.Began.Equal(t0) || !r.Seen.Equal(clk.now()) {
						t.Errorf("warm %v: %s began %v, ended %v, seen %v", warm, r.Key(), r.Began, r.Ended, r.Seen)
					}
				}
			}
		})
	}
}

// Two replicas that both think they lead, for the moment a Lease changes
// hands, record an alert that appeared once.
func TestTwoLooksAtOnceRecordAnAlertOnce(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"))
			var wg sync.WaitGroup
			for range 6 {
				wg.Go(func() { recorder(repo, c, clk, nil).Look(context.Background()) })
			}
			wg.Wait()
			if got := all(t, repo, t0); len(got) != 1 {
				t.Errorf("%d alerts: %+v", len(got), got)
			}
		})
	}
}

// The alerts of a moment are those of the clusters asked for, and the
// newest first.
func TestTheAlertsOfAMomentAreThoseOfTheClustersAsked(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			rec := recorder(repo, c, clk, nil)
			ctx := context.Background()
			c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"))
			rec.Look(ctx)
			clk.add(time.Minute)
			c.set("c2", node("w-7", views.SevError, "Not ready"))
			rec.Look(ctx)
			got, err := repo.Active(ctx, []string{"c2"}, clk.now())
			if err != nil || len(got) != 1 || got[0].Cluster != "c2" {
				t.Errorf("of c2: %+v %v", got, err)
			}
			got, err = repo.Active(ctx, []string{"c1", "c2"}, clk.now())
			if err != nil || len(got) != 2 || got[0].Cluster != "c2" || got[1].Cluster != "c1" {
				t.Errorf("of both, newest first: %+v %v", got, err)
			}
			if got, err := repo.Active(ctx, []string{"c3"}, clk.now()); err != nil || got == nil || len(got) != 0 {
				t.Errorf("of a cluster with none: %#v %v", got, err)
			}
		})
	}
}

// MX-35: rows older than the option's days are swept: an alert that ended
// longer ago, and an open one not seen for as long; an alert still active
// is kept however old. When the option cannot be read nothing is swept.
func TestRowsOlderThanTheOptionAreSwept(t *testing.T) {
	for name, open := range repos() {
		t.Run(name, func(t *testing.T) {
			repo, c, clk := open(t), newCluster(), &clock{at: t0}
			ctx := context.Background()
			days := 90
			var unreadable error
			rec := NewRecorder(Options{Repo: repo, Read: c.read, Now: clk.now, Days: func(context.Context) (int, error) { return days, unreadable }})
			// At day 120: an alert that ended 100 days ago, one that ended
			// 10 days ago, one active for 120 days, and one of a cluster
			// last looked at 100 days ago.
			c.set("c1", pod("web", "old", "u1", views.SevFailed, "Error"), pod("web", "steady", "u2", views.SevPending, "Unschedulable"))
			c.set("c2", node("w-7", views.SevError, "Not ready"))
			rec.Look(ctx)
			clk.add(20 * 24 * time.Hour)
			c.set("c1", pod("web", "steady", "u2", views.SevPending, "Unschedulable"))
			rec.Look(ctx) // "old" ended at day 20
			clk.add(5 * 24 * time.Hour)
			c.listed("c2", false) // c2 is looked at no more from day 25
			c.set("c1", pod("web", "steady", "u2", views.SevPending, "Unschedulable"), pod("web", "recent", "u3", views.SevFailed, "Error"))
			rec.Look(ctx)
			clk.add(85 * 24 * time.Hour)
			c.set("c1", pod("web", "steady", "u2", views.SevPending, "Unschedulable"))
			rec.Look(ctx) // "recent" ended at day 110
			clk.add(10 * 24 * time.Hour)
			rec.Look(ctx)                         // day 120
			before := everything(t, repo, t0, t0) // as of day 0: all three that began then
			if len(before) != 3 {
				t.Fatalf("as of day 0, before the sweep:%s", describe(before))
			}
			unreadable = errors.New("the database is unavailable")
			rec.Sweep(ctx)
			if after := everything(t, repo, t0, t0); len(after) != 3 {
				t.Errorf("swept with the days unknown:%s", describe(after))
			}
			unreadable = nil
			rec.Sweep(ctx)
			left := map[string]bool{}
			for _, at := range []time.Time{t0, t0.Add(30 * 24 * time.Hour), t0.Add(100 * 24 * time.Hour), clk.now()} {
				for _, a := range all(t, repo, at) {
					left[a.Cluster+"/"+a.Key()] = true
				}
			}
			want := map[string]bool{"c1/pod:web/steady": true, "c1/pod:web/recent": true}
			if fmt.Sprint(left) != fmt.Sprint(want) {
				t.Errorf("after the sweep at day 120 with 90 days: %v, want %v", left, want)
			}
			// A shorter time sweeps more.
			days = 5
			rec.Sweep(ctx)
			if got := all(t, repo, t0.Add(100*24*time.Hour)); len(got) != 1 || got[0].Name != "steady" {
				t.Errorf("with 5 days: %+v", got)
			}
		})
	}
}

// Only the replica that reads the clusters looks.
func TestAStandbyLooksAtNothing(t *testing.T) {
	repo, c, clk := NewMemory(), newCluster(), &clock{at: t0}
	c.set("c1", pod("web", "api-0", "u1", views.SevFailed, "CrashLoopBackOff"))
	recorder(repo, c, clk, func() bool { return false }).Look(context.Background())
	if got := all(t, repo, t0); len(got) != 0 {
		t.Errorf("a standby recorded %+v", got)
	}
}
