package firetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/metrics"
)

// replayBreak is a hook that replays the invariant break as if it were a
// profile test: each scrape's hits over the window, their objects
// completed from kube-state-metrics as they were then.
func replayBreak(ctx context.Context, q Querier, spec Spec, from, to time.Time, step, scrape time.Duration) ([]Hit, error) {
	expr, err := Expr(Spec{Detector: DetectorInvariantBreak, Metric: spec.Metric}, scrape)
	if err != nil {
		return nil, err
	}
	series, err := rangeSeries(ctx, q, expr, from, to, step)
	if err != nil {
		return nil, err
	}
	var hits []Hit
	for _, s := range series {
		for _, p := range s.Points {
			hits = append(hits, hitsOf(metrics.Result{Series: []metrics.Series{{Labels: s.Labels, Points: []metrics.Point{p}}}}, p.T, "fabric_connection_drops_total")...)
		}
	}
	return hits, completeAt(ctx, q, hits)
}

// A signature whose detector is a profile test is backtested through the
// hook, replayed at its step (decision 33): an object's run of hits is
// one firing, grouped and left out during a change and followed by its
// outcomes as Backtest does. Replaying fabric-drop's break as such a test
// gives the four numbers Backtest gives it (MX-18).
func TestAProfileTestIsBacktestedThroughItsHook(t *testing.T) {
	s := newStore(t, []string{"fabric-drop-history"})
	now := zero.Add(time.Minute)
	s.c.set(now)
	spec := fabricDrop()
	spec.Detector = DetectorRisingFloor
	o := BacktestOptions{ProfileTest: replayBreak, Step: 30 * time.Second}
	r, err := o.Backtest(context.Background(), s.q, spec, StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Result{Fired: 6, DuringChange: 1, Followed: 4, MedianLead: 11 * time.Minute}); r != want {
		t.Fatalf("through the hook: %+v, want %+v", r, want)
	}
	// Every other signature is Backtest's.
	r, err = o.Backtest(context.Background(), s.q, fabricDrop(), StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil || r != (Result{Fired: 6, DuringChange: 1, Followed: 4, MedianLead: 11 * time.Minute}) {
		t.Fatalf("an invariant break: %+v %v", r, err)
	}
	// With no hook wired, a profile test cannot be backtested, and says so.
	if _, err := (BacktestOptions{}).Backtest(context.Background(), s.q, spec, StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-time.Hour), now, 30*time.Second); err == nil ||
		!strings.Contains(err.Error(), "not wired") {
		t.Fatalf("no hook: %v", err)
	}
}

// A store holding too little of the metric says how much; an object's
// hits at evaluations one step apart are one firing, and one already under
// way when the replay begins, or whose within runs past its end, is left
// out.
func TestAProfileTestsReplayIsTooLittleOrMadeOfRuns(t *testing.T) {
	s := newStore(t, []string{"fabric-drop"})
	now := s.c.now()
	spec := fabricDrop()
	spec.Detector = DetectorLevelShift
	o := BacktestOptions{ProfileTest: replayBreak}
	r, err := o.Backtest(context.Background(), s.q, spec, StoreOutcomes(s.q, 30*time.Second), 20*time.Minute, now.Add(-15*24*time.Hour), now, 30*time.Second)
	if err != nil || !r.TooLittle || !strings.Contains(r.Reason, "fabric_connection_drops_total") {
		t.Fatalf("too little: %+v %v", r, err)
	}
	start, step := zero, 5*time.Minute
	a := Object{Kind: "Pod", Namespace: "analytics", Name: "executor-1"}
	b := Object{Kind: "Pod", Namespace: "analytics", Name: "executor-2"}
	hits := []Hit{
		{Object: a, At: start},                                    // under way at the start: left out
		{Object: a, At: start.Add(step)},                          // its run
		{Object: b, At: start.Add(2 * step)},                      // a firing
		{Object: b, At: start.Add(3 * step)},                      // its run
		{Object: b, At: start.Add(5 * step)},                      // after a gap: another
		{Object: a, At: start.Add(23*time.Hour + 50*time.Minute)}, // within runs past the end
	}
	got := firstOfRuns(hits, step, start, start.Add(24*time.Hour), 20*time.Minute)
	if len(got) != 2 || got[0].Object.Name != "executor-2" || !got[0].At.Equal(start.Add(2*step)) || !got[1].At.Equal(start.Add(5*step)) {
		t.Fatalf("the firings: %+v", got)
	}
}
