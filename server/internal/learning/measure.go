package learning

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// The span a fingerprint is measured over: a day before the problem began,
// the first third of which says what was usual, and half an hour after it,
// at the profiles' step.
const (
	measureBefore = 24 * time.Hour
	measureAfter  = 30 * time.Minute
	measureStep   = 5 * time.Minute
	// leastBase is the fewest points that say what was usual: an hour.
	leastBase = 12
	// smoothOver is how many points the level is a median of, so that the
	// saw of a cache or a collector is no shift: 25 minutes.
	smoothOver = 5
)

// leastShare is the least move that is a shift, as a share of the usual
// level.
const leastShare = 0.15

// leastMove is the least move of a catalogue item that is a shift,
// whatever it is in percent (MX-62's figures).
func leastMove(it profiles.Item) float64 {
	th := stats.DefaultThresholds()
	switch it.Key {
	case "workload.memory-floor", "volume.space", "node.memory-available", "node.filesystem":
		return th.MinBytes
	case "workload.cpu":
		return th.MinVCPU
	case "workload.cpu-throttling":
		return 0.1
	case "workload.threads":
		return th.MinThreads
	case "workload.sockets":
		return th.MinSockets
	case "workload.open-files":
		return th.MinFiles
	case "node.conntrack":
		return 1000
	}
	return 1
}

// objectKind is the catalogue's word for an object's kind; "" for one the
// catalogue does not watch.
func objectKind(kind string) string {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet":
		return profiles.ObjectWorkload
	case "Node":
		return profiles.ObjectNode
	case "PersistentVolumeClaim":
		return profiles.ObjectVolume
	}
	return ""
}

// ErrNotWatched is an object of which the catalogue has no metric.
var ErrNotWatched = errors.New("the catalogue has no metric of such an object")

// watched is the object whose metrics are read for an object: a pod's
// workload, any other itself.
func watched(ctx context.Context, q firetest.Querier, cache platform.Source, obj firetest.Object, at time.Time) (firetest.Object, *profiles.Owners, error) {
	owners := profiles.NewOwners(q, cache, at, measureBefore)
	if obj.Kind == "Pod" {
		if obj.WorkloadName != "" {
			obj = firetest.Object{Cluster: obj.Cluster, Kind: obj.WorkloadKind, Namespace: obj.Namespace, Name: obj.WorkloadName}
		} else {
			if err := owners.Learn(ctx, obj.Namespace); err != nil {
				return obj, owners, err
			}
			if w, ok := owners.Workload(obj.Namespace, obj.Name); ok {
				w.Cluster = obj.Cluster
				obj = w
			}
		}
	}
	if objectKind(obj.Kind) == "" {
		return obj, owners, ErrNotWatched
	}
	return obj, owners, nil
}

// Measure reads the metrics of an object around a moment and gives those
// that left their usual level, in the order they began to, with the object
// they are of (a pod's is its workload) and the window read. A metric the
// store cannot answer is left out; when none could be read, the error says
// why.
func Measure(ctx context.Context, q firetest.Querier, cache platform.Source, obj firetest.Object, at, now time.Time) (Fingerprint, error) {
	at, now = at.UTC(), now.UTC()
	to := at.Add(measureAfter)
	if to.After(now) {
		to = now
	}
	out := Fingerprint{Cluster: obj.Cluster, ProblemBegan: at, From: at.Add(-measureBefore).Truncate(measureStep), To: to.Truncate(measureStep), Measured: now}
	obj, owners, err := watched(ctx, q, cache, obj, to)
	out.Object = obj
	if err != nil {
		return out, err
	}
	address := ""
	if obj.Kind == "Node" {
		// What the store says of the nodes' addresses, read once.
		if _, err := owners.Node(ctx, ""); err != nil {
			return out, err
		}
		if address = owners.Address(obj.Name); address == "" {
			return out, ErrNotWatched
		}
	}
	var errs []error
	read := 0
	for _, it := range profiles.Catalogue() {
		if it.ObjectKind != objectKind(obj.Kind) {
			continue
		}
		label := it.By
		list, _, err := profiles.WholeRange(ctx, q, profiles.ObjectQuery(it, obj, address), label, metrics.Range{Start: out.From, End: out.To, Step: measureStep})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		read++
		if s, ok := shiftOf(together(list, it), it, at); ok {
			out.Shifts = append(out.Shifts, s)
		}
	}
	if read == 0 && len(errs) > 0 {
		return out, errors.Join(errs...)
	}
	slices.SortStableFunc(out.Shifts, func(a, b Shift) int { return cmp.Or(a.Began.Compare(b.Began), cmp.Compare(a.Check, b.Check)) })
	return out, nil
}

// together is an object's one series: at each moment the pod nearest its
// limit, since a leak or a failure is most often on some of a workload's
// pods, and their median would hide it. A counter is how much its pods
// counted in the hour before each moment.
func together(list []metrics.Series, it profiles.Item) []metrics.Point {
	at := map[int64]float64{}
	for _, s := range list {
		pts := s.Points
		if it.Counter {
			pts = lastHour(pts)
		}
		for _, p := range pts {
			if math.IsNaN(p.V) || math.IsInf(p.V, 0) {
				continue
			}
			k := p.T.UnixMilli()
			v, ok := at[k]
			switch {
			case !ok:
				v = p.V
			case it.Counter:
				v += p.V
			case it.LimitBelow:
				v = min(v, p.V)
			default:
				v = max(v, p.V)
			}
			at[k] = v
		}
	}
	keys := make([]int64, 0, len(at))
	for k := range at {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]metrics.Point, len(keys))
	for i, k := range keys {
		out[i] = metrics.Point{T: time.UnixMilli(k).UTC(), V: at[k]}
	}
	return out
}

// lastHour is a counter as how much it counted in the hour before each
// moment, a reset counting from zero.
func lastHour(pts []metrics.Point) []metrics.Point {
	out := make([]metrics.Point, 0, len(pts))
	first, sum := 0, 0.0
	step := func(i int) float64 {
		if d := pts[i].V - pts[i-1].V; d >= 0 {
			return d
		}
		return pts[i].V
	}
	for i := range pts {
		if i > 0 {
			sum += step(i)
		}
		for pts[i].T.Sub(pts[first].T) > time.Hour {
			first++
			sum -= step(first)
		}
		out = append(out, metrics.Point{T: pts[i].T, V: max(sum, 0)})
	}
	return out
}

// smooth is each point as the median of itself and the ones before it,
// smoothOver in all.
func smooth(pts []metrics.Point) []metrics.Point {
	out := make([]metrics.Point, len(pts))
	for i := range pts {
		vs := make([]float64, 0, smoothOver)
		for j := max(0, i-smoothOver+1); j <= i; j++ {
			vs = append(vs, pts[j].V)
		}
		out[i] = metrics.Point{T: pts[i].T, V: stats.Median(vs)}
	}
	return out
}

// shiftOf says whether a series left its usual level by the moment the
// problem began, or in the half hour after, and since when: the usual
// level is the median of the first third of what there is before it. A
// level that moved and came back before the problem is none.
func shiftOf(pts []metrics.Point, it profiles.Item, at time.Time) (Shift, bool) {
	if !it.Counter {
		pts = smooth(pts)
	}
	last := -1
	for i, p := range pts {
		if !p.T.After(at) {
			last = i
		}
	}
	base := (last + 1) / 3
	if base < leastBase {
		return Shift{}, false
	}
	vs := make([]float64, base)
	for i := range vs {
		vs[i] = pts[i].V
	}
	usual, spread := stats.Median(vs), stats.MAD(vs)
	need := max(3*spread, leastShare*math.Abs(usual), leastMove(it))
	shift := func(began time.Time, level float64) Shift {
		s := Shift{Check: it.Key, Metric: it.Metric, Direction: Up, Began: began, Before: usual, After: level}
		if level < usual {
			s.Direction = Down
		}
		// The spread is never less than a third of what counts as a shift,
		// so that a level that never moved gives no endless size.
		s.Size = math.Abs(level-usual) / max(spread, need/3)
		return s
	}
	if d := pts[last].V - usual; math.Abs(d) >= need {
		// Back to where it left its usual level, over one point that was
		// within it.
		first := last
		for i := last - 1; i >= 0; i-- {
			if away := (pts[i].V - usual) * math.Copysign(1, d); away >= need/3 {
				first = i
			} else if first-i > 1 {
				break
			}
		}
		return shift(pts[first].T, pts[last].V), true
	}
	for _, p := range pts[last+1:] {
		if math.Abs(p.V-usual) >= need {
			return shift(p.T, p.V), true
		}
	}
	return Shift{}, false
}
