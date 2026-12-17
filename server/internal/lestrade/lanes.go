package lestrade

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- The lanes (decision 15 of the M3 contract) ---
//
// Lestrade looks on four lanes, each on its own interval, fixed in code:
// the fast lane every 30 s (M2's, and the watched namespaces' constant
// series), the steady lane every 5 minutes (the signatures that fire after
// a time, the profile tests), the slow lane every 30 minutes (trends to a
// limit) and the nightly lane (the profiles' pass). Each is chosen per
// Lestrade job in AIOps › Jobs (jobs.lanes); only the replica that reads
// the clusters runs any.

// The lanes' intervals, and the nightly pass's time (decisions 13, 15).
const (
	SteadyEvery = 5 * time.Minute
	SlowEvery   = 30 * time.Minute
	NightlyAt   = "03:30"
	// NightlyStale: a cluster whose profiles were last worked out longer
	// ago than this has its pass at once, the console's start included.
	NightlyStale = 26 * time.Hour
	// nightlyCheck is how often the nightly lane looks at the clock.
	nightlyCheck = time.Minute
)

// Lanes are the lanes Lestrade runs, in their order (Kind.Lanes).
var Lanes = []string{LaneFast, LaneSteady, LaneSlow, LaneNightly}

// AlertHistory is what the lanes read of the history of alerts
// (alerthistory.Repo): the pod, node and claim alerts open at a moment,
// a second sign for an anomaly, and those of a span, which the profiles
// leave out.
type AlertHistory interface {
	Active(ctx context.Context, clusters []string, at time.Time) ([]alerthistory.Alert, error)
	Between(ctx context.Context, cluster string, from, to time.Time) ([]alerthistory.Alert, error)
}

// runLanes starts the steady, slow and nightly lanes; each looks one
// interval after the start (the nightly lane a minute after it).
func (w *Watch) runLanes(ctx context.Context) {
	tick := func(every time.Duration, look func(context.Context)) {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			look(ctx)
		}
	}
	go tick(w.o.Steady, w.Steady)
	go tick(w.o.Slow, w.Slow)
	// The nightly lane's first look is a minute after the start too, once
	// the console is wired: a cluster whose profiles are stale gets its
	// pass then.
	go tick(nightlyCheck, w.Nightly)
}

// laneOn says whether a lane runs on a cluster: Lestrade's job is on
// there with the lane ticked (an empty choice is every lane).
func (w *Watch) laneOn(ctx context.Context, lane, cluster string) bool {
	if w.o.LanesOn != nil {
		return slices.Contains(w.o.LanesOn(ctx, KindID, cluster), lane)
	}
	if w.o.KindOn != nil {
		return w.o.KindOn(ctx, KindID, cluster)
	}
	return true
}

// laneEvery is a lane's interval.
func (w *Watch) laneEvery(lane string) time.Duration {
	switch lane {
	case LaneSteady:
		return w.o.Steady
	case LaneSlow:
		return w.o.Slow
	}
	return w.o.Every
}

// leads says this replica reads the clusters: a standby runs no lane.
func (w *Watch) leads() bool { return w.o.Leads == nil || w.o.Leads() }

// Steady is one look of the steady lane on each cluster it runs on: the
// signatures that fire after their condition held and those whose
// detector is a profile test (but trend-to-limit), and the catalogue's
// and the signatures' metrics' profile tests, whose findings are
// anomalies (decisions 15 to 19, 33).
func (w *Watch) Steady(ctx context.Context) {
	w.lane(ctx, LaneSteady)
}

// Slow is one look of the slow lane: trend-to-limit, on the catalogue and
// as a signature's detector; a trend arriving within a day is raised
// (decision 20).
func (w *Watch) Slow(ctx context.Context) {
	w.lane(ctx, LaneSlow)
}

func (w *Watch) lane(ctx context.Context, lane string) {
	if !w.leads() {
		return
	}
	began := time.Now()
	ctx, cancel := context.WithTimeout(ctx, max(w.laneEvery(lane), time.Minute))
	defer cancel()
	now := w.o.Now().UTC()
	var watched []signatures.Watched
	if w.o.Watchlist != nil {
		list, err := w.o.Watchlist.Watched(ctx)
		if err != nil {
			w.laneQuiet.Failed(w.o.Logger, "the signatures cannot be read: the "+lane+" lane evaluates none until they are", err)
		} else {
			watched = list
		}
	}
	var states []signatures.ClusterState
	var took []clusterLook
	var waiting []string
	for _, c := range w.inTurn(lane, w.o.Clusters()) {
		if ctx.Err() != nil {
			waiting = append(waiting, c.ID)
			continue
		}
		if !w.laneOn(ctx, lane, c.ID) {
			continue
		}
		at := time.Now()
		profiled := w.readProfiles(c)
		if len(watched) > 0 && w.o.Store != nil {
			states = append(states, w.lookAt(ctx, c, watched, now, lane, profiled)...)
		}
		w.findingsOn(ctx, c, watched, now, lane, profiled)
		took = append(took, clusterLook{cluster: c.ID, at: now, took: time.Since(at)})
	}
	w.beginWith(lane, waiting)
	if lane == LaneSteady {
		w.steadyTook(took, waiting, time.Since(began), ctx.Err() != nil)
	}
	if len(states) > 0 && w.o.Repo != nil {
		if err := w.o.Repo.SetClusterStates(ctx, states); err != nil {
			w.o.Logger.Warn("the signatures' states on the clusters cannot be kept", "err", err)
		}
	}
}

// inTurn are the clusters in the order a lane's look takes them: as they
// are listed, beginning with the one its last look did not reach. A look
// ends with its interval, so that under a fixed order clusters whose looks
// fill it would leave the same last ones unwatched.
func (w *Watch) inTurn(lane string, list []Cluster) []Cluster {
	w.firstMu.Lock()
	first := w.firstOn[lane]
	w.firstMu.Unlock()
	i := slices.IndexFunc(list, func(c Cluster) bool { return c.ID == first })
	if i <= 0 {
		return list
	}
	return slices.Concat(list[i:], list[:i])
}

// beginWith keeps the cluster a lane's next look begins with: the first
// this one did not reach.
func (w *Watch) beginWith(lane string, waiting []string) {
	w.firstMu.Lock()
	defer w.firstMu.Unlock()
	if w.firstOn == nil {
		w.firstOn = map[string]string{}
	}
	if len(waiting) == 0 {
		delete(w.firstOn, lane)
		return
	}
	w.firstOn[lane] = waiting[0]
}

// steadyTook counts a look of the steady lane, and says one that took
// longer than its interval, once, with what each cluster took (MX-43). The
// interval is the look's budget: what it had not done by then, it left.
func (w *Watch) steadyTook(took []clusterLook, waiting []string, all time.Duration, cut bool) {
	if len(took) == 0 {
		return
	}
	every := w.laneEvery(LaneSteady)
	long := cut || all >= every
	longest := slices.MaxFunc(took, func(a, b clusterLook) int { return cmp.Compare(a.took, b.took) })
	w.count(func(s *dayCounts) {
		s.steady++
		if !long {
			return
		}
		s.steadyLong++
		if longest.took > s.longest.took {
			s.longest = longest
		}
	})
	if !long {
		return
	}
	var each []string
	for _, t := range took {
		each = append(each, t.cluster+" "+t.took.Round(time.Second).String())
	}
	w.o.Logger.Warn("a steady look took longer than its interval: what it had not evaluated by then waits for the next", "every", every, "took", all.Round(time.Second),
		"clusters", strings.Join(each, ", "), "notReached", strings.Join(waiting, ", "))
}

// Nightly is one look of the nightly lane: on each cluster it runs on,
// the profiles' pass when it is due (decision 13): after the night's time
// (03:30 in the console's time zone) when none ran since, or at once when
// the cluster's profiles are older than 26 hours, the console's start
// included. The passes run one cluster at a time.
func (w *Watch) Nightly(ctx context.Context) {
	if !w.leads() || w.o.Profiles == nil {
		return
	}
	now := w.o.Now()
	for _, c := range w.o.Clusters() {
		if ctx.Err() != nil {
			return
		}
		if !w.laneOn(ctx, LaneNightly, c.ID) {
			continue
		}
		last, err := w.o.Profiles.Newest(ctx, c.ID)
		if err != nil {
			w.laneQuiet.Failed(w.o.Logger, "the profiles cannot be read: no pass runs until they are", err, "cluster", c.ID)
			return
		}
		if !w.passDue(last, now) {
			continue
		}
		w.RunPass(ctx, c)
	}
}

// passDue says whether a cluster's pass is due at now, its profiles last
// worked out at last.
func (w *Watch) passDue(last, now time.Time) bool {
	if last.IsZero() || now.Sub(last) > NightlyStale {
		return true
	}
	at, err := time.Parse("15:04", w.o.Nightly)
	if err != nil {
		at, _ = time.Parse("15:04", NightlyAt)
	}
	local := now.In(w.o.Location)
	tonight := time.Date(local.Year(), local.Month(), local.Day(), at.Hour(), at.Minute(), 0, 0, w.o.Location)
	return !local.Before(tonight) && last.Before(tonight)
}
