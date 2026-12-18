package lestrade

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/db/dbtest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- An anomaly's own points, kept for its row (MX-52) ---

// line is n points from a moment, one each step, with values v(i).
func line(from time.Time, step time.Duration, n int, v func(i int) float64) []metrics.Point {
	out := make([]metrics.Point, n)
	for i := range out {
		out[i] = metrics.Point{T: from.Add(time.Duration(i) * step).UTC(), V: v(i)}
	}
	return out
}

// Thinned, a line keeps its first and last points, the number asked, in
// order, and a peak that averaging would flatten.
func TestAnAnomalysLineKeepsItsShapeThinnedMX52(t *testing.T) {
	ps := line(t0, laneStep, 300, func(i int) float64 {
		if i == 137 {
			return 100
		}
		return float64(i % 7)
	})
	got := keepShape(ps, SketchPoints)
	if len(got) != SketchPoints || got[0] != ps[0] || got[len(got)-1] != ps[len(ps)-1] {
		t.Fatalf("thinned: %d points, first %v, last %v", len(got), got[0], got[len(got)-1])
	}
	peak := false
	for i, p := range got {
		if i > 0 && !p.T.After(got[i-1].T) {
			t.Fatalf("out of order at %d: %v after %v", i, p.T, got[i-1].T)
		}
		peak = peak || p.V == 100
	}
	if !peak {
		t.Fatal("the peak was lost")
	}
	if short := keepShape(ps[:10], SketchPoints); len(short) != 10 {
		t.Fatalf("a short line is kept whole: %d", len(short))
	}
}

// A look's points cover the chart's window, from two hours before the
// onset; what the look no longer reaches is kept from before.
func TestAnAnomalysPointsCoverItsWindowMX52(t *testing.T) {
	onset := t0
	// The first look reads six hours, from four before the onset.
	first := sketchOf(nil, line(onset.Add(-4*time.Hour), laneStep, 73, func(i int) float64 { return float64(i) }), onset, onset.Add(2*time.Hour))
	if len(first) == 0 || len(first) > SketchPoints || first[0].T.Before(onset.Add(-2*time.Hour)) || !first[len(first)-1].T.Equal(onset.Add(2*time.Hour)) {
		t.Fatalf("the first look's: %d points, %v to %v", len(first), first[0].T, first[len(first)-1].T)
	}
	if !first[0].T.Equal(onset.Add(-2 * time.Hour)) {
		t.Fatalf("the window begins two hours before the onset: %v", first[0].T)
	}
	// Ten hours on, the look reads six hours only: the start is kept.
	now := onset.Add(12 * time.Hour)
	later := sketchOf(first, line(now.Add(-6*time.Hour), laneStep, 73, func(i int) float64 { return 1000 + float64(i) }), onset, now)
	if len(later) > SketchPoints || !later[0].T.Equal(first[0].T) || later[0].V != first[0].V || !later[len(later)-1].T.Equal(now) {
		t.Fatalf("a later look's: %d points, %v to %v", len(later), later[0], later[len(later)-1])
	}
	// The look's own replace what was kept where they meet.
	for _, p := range later {
		if !p.T.Before(now.Add(-6*time.Hour)) && p.V < 1000 {
			t.Fatalf("a kept point where the look read its own: %v", p)
		}
	}
	// A counter's line is its increase in the hour before each point, from
	// its first whole hour.
	total := line(onset.Add(-3*time.Hour), laneStep, 37, func(i int) float64 { return float64(12 * i) })
	inc := drawnSeries([]metrics.Series{{Points: total}}, true, nil)
	if len(inc) == 0 || inc[0].T.Before(total[0].T.Add(time.Hour)) || inc[0].V != 144 {
		t.Fatalf("a counter's: %v", inc)
	}
	v := 1.0
	if drawnSeries([]metrics.Series{{Points: total}}, false, &stats.Profile{Constant: &v}) != nil {
		t.Fatal("a constant's line was drawn from its pods' median")
	}
}

// The points are kept with the anomaly, in place of those it had, in time
// order, with their usual range; never more than the cap; and they go with
// the anomaly when the history is swept.
func TestAnAnomalysPointsAreKeptMX52(t *testing.T) {
	for name, mk := range anomalyStores() {
		t.Run(name, func(t *testing.T) {
			s, _ := mk(t)
			ctx := context.Background()
			a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
				Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1})
			if err != nil {
				t.Fatal(err)
			}
			if len(a.Points) != 0 || a.Usual != nil {
				t.Fatalf("raised with points: %v %v", a.Points, a.Usual)
			}
			ps := line(t0.Add(-2*time.Hour), laneStep, SketchPoints, func(i int) float64 { return 2e9 + float64(i)*1e7 })
			if err := s.KeepAnomalyPoints(ctx, a.ID, ps, &Usual{Low: 1.8e9, High: 2.5e9}); err != nil {
				t.Fatal(err)
			}
			x, _, err := s.Anomaly(ctx, a.ID)
			if err != nil || len(x.Points) != SketchPoints || x.Points[0] != ps[0] || x.Points[SketchPoints-1] != ps[SketchPoints-1] || x.Usual == nil || x.Usual.High != 2.5e9 {
				t.Fatalf("read back: %d points, usual %+v, %v", len(x.Points), x.Usual, err)
			}
			// The list and the open ones carry them too.
			if list, _ := s.Anomalies(ctx, AnomalyQuery{At: t0, Unconfirmed: true}); len(list) != 1 || len(list[0].Points) != SketchPoints {
				t.Fatalf("listed: %+v", list)
			}
			if open, _ := s.OpenAnomalies(ctx, "c1"); len(open) != 1 || len(open[0].Points) != SketchPoints {
				t.Fatalf("open: %+v", open)
			}
			// Kept again: in place of the others, with no usual range.
			again := ps[10:15]
			if err := s.KeepAnomalyPoints(ctx, a.ID, again, nil); err != nil {
				t.Fatal(err)
			}
			if x, _, _ = s.Anomaly(ctx, a.ID); len(x.Points) != 5 || x.Points[0] != again[0] || x.Usual != nil {
				t.Fatalf("kept again: %v %+v", x.Points, x.Usual)
			}
			if err := s.KeepAnomalyPoints(ctx, a.ID, line(t0, time.Minute, MaxSketchPoints+1, func(int) float64 { return 1 }), nil); err == nil {
				t.Fatal("more points than the cap were kept")
			}
			if x, _, _ = s.Anomaly(ctx, a.ID); len(x.Points) != 5 {
				t.Fatalf("a refused keep changed them: %d", len(x.Points))
			}
		})
	}
}

// The table holds no more than the cap of one anomaly, whoever writes it,
// and its points go with it when the history is swept.
func TestTheTableCapsAndSweepsAnAnomalysPointsMX52(t *testing.T) {
	d := dbtest.Open(t)
	s := NewPG(d)
	ctx := context.Background()
	a, _, err := s.RaiseAnomaly(ctx, Anomaly{Kind: AlertKindAnomaly, Cluster: "c1", Check: "workload.memory-floor", Severity: "warning",
		Object: engine(), Finding: floorFinding(t0), Began: t0, Seen: t0, Looks: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.KeepAnomalyPoints(ctx, a.ID, line(t0, time.Minute, MaxSketchPoints, func(int) float64 { return 1 }), nil); err != nil {
		t.Fatalf("the cap itself: %v", err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO metric_anomaly_points (alert_history_id, position, sampled_at, value) VALUES ($1, $2, $3, 1)`,
		a.ID, MaxSketchPoints, t0.Add(-time.Hour)); err == nil || !strings.Contains(err.Error(), "check") {
		t.Fatalf("a point beyond the cap: %v", err)
	}
	if _, err := s.EndAnomaly(ctx, a.ID, t0.Add(time.Hour), AnomalyReturned); err != nil {
		t.Fatal(err)
	}
	if n, err := alerthistory.NewPG(d).Sweep(ctx, t0.Add(100*24*time.Hour), t0.Add(2*time.Hour)); err != nil || n != 1 {
		t.Fatalf("swept: %d %v", n, err)
	}
	var left int
	if err := d.Pool().QueryRow(ctx, `SELECT count(*) FROM metric_anomaly_points`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("points left after the sweep: %d %v", left, err)
	}
}

// Lestrade keeps an anomaly's points at the look that finds it, from what
// the lane read, and again at each look that finds it, never more than
// SketchPoints; what a look no longer reaches is kept from the looks
// before. The usual range is its profile's (MX-52).
func TestLestradeKeepsAnAnomalysPointsAtEachLookMX52(t *testing.T) {
	start := t0.Add(time.Hour)
	m := newM3(t, start, map[string]time.Time{"leak-after-rollout": t0}, nil)
	if err := m.profiles.Upsert(context.Background(), []stats.Profile{{Object: leakEngine, WatchedFor: stats.WatchedCatalogue, CatalogueKey: "workload.memory-floor",
		Metric: "container_memory_working_set_bytes", Kind: stats.ProfileOscillating, Median: 2.1e9, Low: 1.8e9, High: 2.5e9,
		HistoryStart: t0.Add(-14 * 24 * time.Hour), HistoryEnd: t0.Add(-time.Hour), ProfiledAt: t0.Add(-time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	m.tests.set(stats.FindingLevelShift, on("query-engine", "workload.memory-floor", shift))
	m.steadyAt(start)
	list := m.anomalies(AlertKindAnomaly)
	if len(list) != 1 {
		t.Fatalf("anomalies: %+v", list)
	}
	a := list[0]
	onset := a.Finding.Onset
	if len(a.Points) < 2 || len(a.Points) > SketchPoints || a.Points[0].T.Before(onset.Add(-2*time.Hour)) || a.Points[len(a.Points)-1].T.After(start) {
		t.Fatalf("its first look's points: %d, %v", len(a.Points), a.Points)
	}
	if a.Usual == nil || a.Usual.Low != 1.8e9 || a.Usual.High != 2.5e9 {
		t.Fatalf("its usual range: %+v", a.Usual)
	}
	// The points are what the test read, pooled: the last at the look's end.
	in := m.tests.inputs("workload.memory-floor")
	last := in[0].Points[len(in[0].Points)-1]
	if got := a.Points[len(a.Points)-1]; got != last {
		t.Fatalf("its last point %v; the test's %v", got, last)
	}
	firstPoint := a.Points[0]
	// Looks every half hour, past the time the lane's six hours no longer
	// reach the window's start, two hours before the onset (the scenario's
	// series stop four hours after its zero, and the anomaly with them).
	for at := start.Add(30 * time.Minute); !at.After(start.Add(4*time.Hour + 30*time.Minute)); at = at.Add(30 * time.Minute) {
		m.steadyAt(at)
		x := m.anomalies(AlertKindAnomaly)
		if len(x) != 1 || x[0].ID != a.ID {
			t.Fatalf("at %v: %+v", at, x)
		}
		if n := len(x[0].Points); n < 2 || n > SketchPoints {
			t.Fatalf("at %v: %d points", at, n)
		}
		// They end where what the look read ends.
		in := m.tests.inputs("workload.memory-floor")
		read := in[len(in)-1].Points
		if end := x[0].Points[len(x[0].Points)-1]; end != read[len(read)-1] {
			t.Fatalf("at %v the points end at %v, what the look read at %v: not kept up to date", at, end, read[len(read)-1])
		}
	}
	x := m.anomalies(AlertKindAnomaly)[0]
	if x.Points[0] != firstPoint {
		t.Fatalf("the window's start, out of the lane's reach, was lost: %v, was %v", x.Points[0], firstPoint)
	}
}

// A trend keeps its points from the slow lane's day, with no usual range
// while its profile has too little history (MX-52).
func TestATrendKeepsItsPointsMX52(t *testing.T) {
	m := newM3(t, t0.Add(3*time.Hour), map[string]time.Time{"leak-after-rollout": t0}, func(o *Options) {
		o.ObservationCases, o.Evidence, o.Verdicts, o.Notifier = nil, nil, nil, nil
		o.Tests, o.Classify, o.Cycle = stats.Tests, stats.Classify, stats.Cycle
	})
	ctx := context.Background()
	m.w.RunPass(ctx, Cluster{ID: "c1"})
	// Its first look keeps them, before it is raised at the second.
	m.slowAt(t0.Add(3 * time.Hour))
	if list := m.anomalies(AlertKindTrend); len(list) != 1 || len(list[0].Points) < 2 {
		t.Fatalf("after its first look: %+v", list)
	}
	m.slowAt(t0.Add(3*time.Hour + 30*time.Minute))
	list := m.anomalies(AlertKindTrend)
	if len(list) != 1 || !list[0].Confirmed {
		t.Fatalf("trends: %+v", list)
	}
	tr := list[0]
	if len(tr.Points) < 2 || len(tr.Points) > SketchPoints || tr.Usual != nil {
		t.Fatalf("its points: %d, usual %+v", len(tr.Points), tr.Usual)
	}
	// Each look after keeps them up to date.
	m.slowAt(t0.Add(4 * time.Hour))
	if later := m.anomalies(AlertKindTrend)[0].Points; !later[len(later)-1].T.After(tr.Points[len(tr.Points)-1].T) {
		t.Fatalf("a later look did not keep them: ends %v, was %v", later[len(later)-1].T, tr.Points[len(tr.Points)-1].T)
	}
	// The leak rises: its last point is above its first.
	if first, last := tr.Points[0], tr.Points[len(tr.Points)-1]; !last.T.After(first.T) || last.V <= first.V {
		t.Fatalf("the leak's line: %v to %v", first, last)
	}
}
