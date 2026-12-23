package lestrade

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The earlier seasons of a seasonal departure (after M3) ---
//
// A departure from the same hour compares the last hour with the same
// moments on at least 3 earlier days (decision 4), and a lane reads at
// most a day, so on the lanes it could never be found. For the objects
// whose profile is seasonal, and whose tests hold the departure, a look
// also reads the lane's window as it was one, two and three seasons back:
// the subject's own query narrowed to those objects, one range query a
// season back for each batch of them. Where the store does not reach the
// third season back, nothing is read, and the test says so.

const (
	// earlierSeasons is how many seasons back a look reads: the fewest the
	// departure needs (stats.DepartureDays), so that its cost stays three
	// reads of the window.
	earlierSeasons = stats.DepartureDays
	// seasonalBatch is the most objects one query is narrowed to, which
	// keeps it well under the 8 KiB a query sent as GET may be.
	seasonalBatch = 20
)

// seasonalPerLook is the most seasonal objects a look reads earlier
// seasons for on a cluster: three batches, so at most nine more range
// queries a look where the objects share one subject and one season.
// Beyond it, the objects are taken in the subjects' order (the
// catalogue's first, as for the profiles' cap) and the rest are left out.
var seasonalPerLook = 60

// storeReach is the oldest moment the cluster's store holds, read once a
// look; false when it is not known.
func (l *laneLook) storeReach(ctx context.Context) (time.Time, bool) {
	if !l.reachRead {
		l.reachRead = true
		if l.w.o.Reach != nil {
			l.reach, l.reachKnown = l.w.o.Reach(ctx, l.c.ID)
		}
	}
	return l.reach, l.reachKnown
}

// earlierSeasons reads the earlier seasons of a subject's seasonal objects
// over the window: each object's pooled points on them, by its key.
func (l *laneLook) earlierSeasons(ctx context.Context, s *subject, groups map[string]*objectSeries, order []string, window time.Duration) map[string][]metrics.Point {
	reach, known := l.storeReach(ctx)
	end := l.now.Truncate(laneStep)
	bySeason := map[time.Duration][]string{}
	var seasons []time.Duration
	left := 0
	for _, k := range order {
		p, ok := s.profiles[k]
		if !ok || p.Kind != stats.ProfileSeasonal || p.Season <= 0 {
			continue
		}
		if s.appliesKind != "" && !strings.EqualFold(s.appliesKind, groups[k].obj.Kind) {
			continue
		}
		if s.testsFor != nil && !slices.Contains(s.testsFor(&p), stats.FindingSeasonalDeparture) {
			continue
		}
		// The store must hold the third season back, else the departure
		// says it has too few earlier days, and why (Input.Reach).
		if known && reach.After(end.Add(-time.Duration(earlierSeasons)*p.Season-window)) {
			continue
		}
		if l.seasonal >= seasonalPerLook {
			left++
			continue
		}
		l.seasonal++
		if bySeason[p.Season] == nil {
			seasons = append(seasons, p.Season)
		}
		bySeason[p.Season] = append(bySeason[p.Season], k)
	}
	if left > 0 {
		l.w.o.Logger.Debug("a look reads the earlier seasons of so many objects at most: the rest are not judged for a departure",
			"cluster", l.c.ID, "check", s.check(stats.FindingSeasonalDeparture), "left", left, "cap", seasonalPerLook)
	}
	read := map[string][]metrics.Series{}
	for _, season := range seasons {
		keys := bySeason[season]
		for i := 0; i < len(keys); i += seasonalBatch {
			batch := keys[i:min(i+seasonalBatch, len(keys))]
			q, match, err := l.narrowed(ctx, s, groups, batch)
			if err != nil {
				l.w.o.Logger.Debug("the earlier seasons cannot be asked: the departure has too few earlier days", "cluster", l.c.ID, "err", err)
				continue
			}
			for back := 1; back <= earlierSeasons; back++ {
				at := end.Add(-time.Duration(back) * season)
				r := metrics.Range{Start: at.Add(-window), End: at, Step: laneStep}
				var list []metrics.Series
				var cut string
				var err error
				if s.item != nil && s.by != "" {
					list, cut, err = profiles.WholeRange(ctx, l.q, q, s.by, r)
				} else {
					var res metrics.Result
					res, err = l.q.QueryRange(ctx, q, r)
					list, cut = res.Series, strings.Join(res.Cut, "; ")
				}
				if err != nil {
					l.w.o.Logger.Debug("an earlier season cannot be read: the departure has too few earlier days", "cluster", l.c.ID, "err", err)
					continue
				}
				if cut != "" {
					l.w.o.Logger.Warn("an earlier season's answer was cut", "cluster", l.c.ID, "cut", cut)
				}
				for _, sr := range list {
					if k := match(sr.Labels); k != "" {
						read[k] = append(read[k], sr)
					}
				}
			}
		}
	}
	out := map[string][]metrics.Point{}
	for k, ss := range read {
		out[k] = profiles.Pool(ss)
	}
	return out
}

// narrowed is a subject's query narrowed to a batch of its objects, and
// what ties an answer's series to one of them: a pod by its workload's
// name pattern (a pod of three days ago may no longer be in
// kube-state-metrics' last day), a claim by its name, a node by its
// address.
func (l *laneLook) narrowed(ctx context.Context, s *subject, groups map[string]*objectSeries, batch []string) (string, func(map[string]string) string, error) {
	expr, err := promParser.ParseExpr(s.query)
	if err != nil {
		return "", nil, err
	}
	var add []*labels.Matcher
	var match func(map[string]string) string
	alt := func(xs []string) string {
		slices.Sort(xs)
		return strings.Join(slices.Compact(xs), "|")
	}
	switch s.by {
	case profiles.ByPod, profiles.ByClaim:
		label := "pod"
		if s.by == profiles.ByClaim {
			label = "persistentvolumeclaim"
		}
		var spaces, names []string
		type want struct {
			key string
			re  *regexp.Regexp
		}
		byNS := map[string][]want{}
		for _, k := range batch {
			o := groups[k].obj
			pat := regexp.QuoteMeta(o.Name)
			if s.by == profiles.ByPod {
				pat = profiles.PodPattern(o.Kind, o.Name)
			}
			re, err := regexp.Compile("^(?:" + pat + ")$")
			if err != nil {
				return "", nil, err
			}
			spaces, names = append(spaces, regexp.QuoteMeta(o.Namespace)), append(names, pat)
			byNS[o.Namespace] = append(byNS[o.Namespace], want{k, re})
		}
		add = []*labels.Matcher{labels.MustNewMatcher(labels.MatchRegexp, "namespace", alt(spaces)), labels.MustNewMatcher(labels.MatchRegexp, label, alt(names))}
		match = func(ls map[string]string) string {
			for _, w := range byNS[ls["namespace"]] {
				if w.re.MatchString(ls[label]) {
					return w.key
				}
			}
			return ""
		}
	case profiles.ByInstance:
		var addrs []string
		for _, k := range batch {
			a := l.owners.Address(groups[k].obj.Name)
			if a == "" {
				addrs = nil
				break
			}
			addrs = append(addrs, regexp.QuoteMeta(a)+`:[0-9]+`)
		}
		if len(addrs) > 0 {
			add = []*labels.Matcher{labels.MustNewMatcher(labels.MatchRegexp, "instance", alt(addrs))}
		}
		match = func(ls map[string]string) string {
			node := ls["node"]
			if node == "" {
				n, err := l.owners.Node(ctx, ls["instance"])
				if err != nil {
					return ""
				}
				node = n
			}
			for _, k := range batch {
				if groups[k].obj.Name == node {
					return k
				}
			}
			return ""
		}
	default:
		return "", nil, errUnknownBy(s.by)
	}
	if len(add) > 0 {
		parser.Inspect(expr, func(n parser.Node, _ []parser.Node) error {
			if vs, ok := n.(*parser.VectorSelector); ok {
				vs.LabelMatchers = append(vs.LabelMatchers, add...)
			}
			return nil
		})
	}
	return expr.String(), match, nil
}

type errUnknownBy string

func (e errUnknownBy) Error() string {
	return "series labelled by " + string(e) + " cannot be narrowed"
}
