package lestrade

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/prometheus/model/labels"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// --- The fast lane's constant breaks (decisions 15 and 22) ---
//
// Every 30 s, the watched namespaces' constant series, as the nightly pass
// profiled them, get M2's invariant break: one query a metric name, with
// the namespaces' matcher (firetest.Expr), at most MaxConstantMetrics names
// a look and a cluster. Where there are more, the names asked longest ago go
// first, so that none is the one always left out, and a name's test reaches
// back to when it was last asked, so that no break falls between (MX-48). A
// break no signature covers is an anomaly, unconfirmed, of
// check metric.constant-break; the judge is told of it (Verdicts.Note),
// and a credible verdict on its metric confirms it.

// MaxConstantMetrics is how many metric names of constant series one look
// of the fast lane asks of a cluster (decision 15). More take turns.
const MaxConstantMetrics = 100

// constantTurns is when the fast lane asked each metric of constant series
// of each cluster.
type constantTurns struct {
	mu sync.Mutex
	on map[string]map[string]constantTurn
}

// constantTurn is when a metric was last asked, and last answered for.
type constantTurn struct{ asked, answered time.Time }

// next are the metrics a look asks of a cluster, the least recently asked
// first, with when each was last answered for.
func (t *constantTurns) next(cluster string, list []constantMetric) ([]constantMetric, map[string]time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	was := t.on[cluster]
	is := make(map[string]constantTurn, len(list))
	for _, m := range list {
		is[m.name] = was[m.name]
	}
	if t.on == nil {
		t.on = map[string]map[string]constantTurn{}
	}
	t.on[cluster] = is
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b constantMetric) int { return is[a.name].asked.Compare(is[b.name].asked) })
	list = list[:min(len(list), MaxConstantMetrics)]
	answered := make(map[string]time.Time, len(list))
	for _, m := range list {
		answered[m.name] = is[m.name].answered
	}
	return list, answered
}

// took says a metric had its turn at now, and whether it was answered. One
// a look did not reach has not, and goes first in the next.
func (t *constantTurns) took(cluster, metric string, now time.Time, answered bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	turn := t.on[cluster][metric]
	if turn.asked = now; answered {
		turn.answered = now
	}
	t.on[cluster][metric] = turn
}

// round is how long the metrics of constant series take to be asked once
// each, so many of them, at a look every so often.
func round(metrics int, every time.Duration) time.Duration {
	return time.Duration((metrics+MaxConstantMetrics-1)/MaxConstantMetrics) * every
}

// reaching is the scrape interval whose firing window reaches back to the
// metric's last answer, where the store's own does not: at most two rounds.
func reaching(scrape, every, round time.Duration, last, now time.Time) time.Duration {
	if last.IsZero() {
		return scrape
	}
	back := min(now.Sub(last)+every, 2*round)
	if back <= firetest.Window(scrape) {
		return scrape
	}
	return back / 4
}

// constantMetric is a metric of constant series, and their profiles by
// object.
type constantMetric struct {
	name       string
	namespaces []string
	profiles   map[string]stats.Profile
}

// constantMetrics are a cluster's metrics of constant series watched.
func constantMetrics(list []stats.Profile) []constantMetric {
	var out []constantMetric
	at := map[string]int{}
	for _, p := range list {
		if p.WatchedFor != stats.WatchedNamespace || p.Kind != stats.ProfileConstant {
			continue
		}
		i, ok := at[p.Metric]
		if !ok {
			i = len(out)
			at[p.Metric] = i
			out = append(out, constantMetric{name: p.Metric, profiles: map[string]stats.Profile{}})
		}
		m := &out[i]
		if !slices.Contains(m.namespaces, p.Object.Namespace) {
			m.namespaces = append(m.namespaces, p.Object.Namespace)
		}
		m.profiles[objKey(p.Object)] = p
	}
	return out
}

// coverage is what a signature in pilot or live watches a metric on.
type coverage struct {
	version signatures.Version
	// spaces are the metric's own matchers of the namespace.
	spaces []*labels.Matcher
}

// coverages are the signatures' by their metric's name.
func coverages(watched []signatures.Watched) map[string][]coverage {
	out := map[string][]coverage{}
	for _, wt := range watched {
		ms, err := promParser.ParseMetricSelector(wt.Version.Metric)
		if err != nil {
			continue
		}
		name, cv := "", coverage{version: wt.Version}
		for _, m := range ms {
			switch {
			case m.Name == labels.MetricName && m.Type == labels.MatchEqual:
				name = m.Value
			case m.Name == "namespace":
				cv.spaces = append(cv.spaces, m)
			}
		}
		if name != "" {
			out[name] = append(out[name], cv)
		}
	}
	return out
}

// covers says whether one of a metric's signatures watches it on an
// object: its break is the signature's, not an anomaly. One that applies
// to a namespace, a kind or a label covers the metric there alone.
func (w *Watch) covers(cluster string, by []coverage, obj firetest.Object) bool {
	return slices.ContainsFunc(by, func(cv coverage) bool {
		v := cv.version
		return (v.AppliesNamespace == "" || v.AppliesNamespace == obj.Namespace) &&
			!slices.ContainsFunc(cv.spaces, func(m *labels.Matcher) bool { return !m.Matches(obj.Namespace) }) &&
			takesKind(v.AppliesKind, obj) && w.applies(cluster, v.AppliesSelector, obj)
	})
}

// constantBreaks looks for the breaks of the cluster's watched constant
// series, raises them, asks the judge, and ends those that held.
func (w *Watch) constantBreaks(ctx context.Context, c Cluster, watched []signatures.Watched, now time.Time) {
	if w.o.Profiles == nil || w.o.Anomalies == nil || w.o.Evaluate == nil {
		return
	}
	list, err := w.o.Profiles.Constants(ctx, c.ID)
	if err != nil {
		w.laneQuiet.Failed(w.o.Logger, "the profiles cannot be read: no constant series is watched until they are", err)
		return
	}
	by := coverages(watched)
	cms := constantMetrics(slices.DeleteFunc(slices.Clone(list), func(p stats.Profile) bool {
		return p.WatchedFor == stats.WatchedNamespace && p.Kind == stats.ProfileConstant && w.covers(c.ID, by[p.Metric], p.Object)
	}))
	if len(cms) == 0 {
		// Nothing is watched any more, and the breaks open still end.
		w.count(func(s *dayCounts) { s.constantsOn(c.ID, 0) })
		if o, ok := w.prepare(ctx, &laneLook{w: w, c: c, scrape: firetest.DefaultScrape, now: now, lane: LaneFast}); ok {
			w.restingBreaks(ctx, o, nil, breakHold)
		}
		return
	}
	q, scrape, err := w.querier(ctx, c.ID)
	if errors.Is(err, ErrNoSource) {
		return
	}
	if err != nil {
		w.failed(c.ID, "its store cannot be asked: "+err.Error())
		return
	}
	l := &laneLook{w: w, c: c, q: q, scrape: scrape, now: now, lane: LaneFast}
	o, ok := w.prepare(ctx, l)
	if !ok {
		return
	}
	turns := round(len(cms), w.o.Every)
	w.count(func(s *dayCounts) { s.constantsOn(c.ID, len(cms)) })
	cms, last := w.constants.next(c.ID, cms)
	seen := map[string]bool{}
	for _, cm := range cms {
		if ctx.Err() != nil {
			return
		}
		scrape := reaching(scrape, w.o.Every, turns, last[cm.name], now)
		spec := firetest.Spec{Check: profiles.CheckConstantBreak, Detector: firetest.DetectorInvariantBreak,
			Metric: cm.name + "{" + profiles.OneOf("namespace", cm.namespaces) + "}"}
		v, err := w.o.Evaluate(ctx, q, spec, now, scrape)
		if err != nil && ctx.Err() != nil {
			return
		}
		w.constants.took(c.ID, cm.name, now, err == nil)
		if err != nil {
			w.failed(cm.name+" on "+c.ID, err.Error())
			continue
		}
		if v.State != firetest.VerdictFired {
			continue
		}
		done := map[string]bool{}
		for _, h := range v.Hits {
			obj, prof, ok := constantObject(h.Object, cm)
			if !ok || done[objKey(obj)] {
				continue
			}
			done[objKey(obj)] = true
			obj.Cluster = c.ID
			if excepted(o.exc, c.ID, profiles.CheckConstantBreak, obj, now) != "" {
				w.count(func(s *dayCounts) { s.excepted++ })
				continue
			}
			base := 0.0
			if prof.Constant != nil {
				base = *prof.Constant
			}
			f := stats.Finding{Kind: stats.FindingConstantBreak, Check: profiles.CheckConstantBreak, Object: obj, Metric: cm.name, Query: prof.Query,
				Window: stats.Span{From: now.Add(-firetest.Window(scrape)), To: now}, Onset: now,
				Detail: fmt.Sprintf("%s went from %s to %s", cm.name, value(base), value(base+h.Value)),
				Basis:  fmt.Sprintf("constant at %s over %s of history (the nightly pass's profile)", value(base), span(prof.HistoryEnd.Sub(prof.HistoryStart))),
				Value:  base + h.Value, Baseline: base, Profile: prof.Kind}
			x := found{obj: obj, f: f, profile: &prof, subj: &subject{title: cm.name, metric: cm.name}}
			a := o.openOf(AlertKindAnomaly, profiles.CheckConstantBreak, obj)
			created := false
			if a != nil {
				// What it went to is this look's (MX-71).
				sentence := sightedSentence(*a, f, cm.name)
				if err := w.o.Anomalies.SawAnomaly(ctx, a.ID, now, a.Looks+1, f, sentence); err != nil {
					w.failed(c.ID, "an anomaly cannot be kept: "+err.Error())
					continue
				}
				a.Seen, a.Looks, a.Sentence = now, a.Looks+1, cmp.Or(sentence, a.Sentence)
				w.rate(ctx, a, &x, now)
			} else {
				n := newAnomaly(AlertKindAnomaly, x, w.riskOf(ctx, &x, now), now)
				n.Sentence = anomalySentence(n.Finding, cm.name)
				got, isNew, err := w.o.Anomalies.RaiseAnomaly(ctx, n)
				if err != nil {
					w.failed(c.ID, "an anomaly cannot be kept: "+err.Error())
					continue
				}
				created = isNew
				o.open = append(o.open, got)
				a = &o.open[len(o.open)-1]
				if created {
					w.count(func(s *dayCounts) { s.anomalies++ })
				}
			}
			seen[a.ID] = true
			// The judge is told of each new break: once a metric name, within
			// the day's cap, it asks whether such a break is a credible sign
			// of trouble (decision 22).
			if created && w.o.Verdicts != nil {
				typ, help := "", ""
				if w.o.Metadata != nil {
					if t, h, err := w.o.Metadata(ctx, c.ID, cm.name); err == nil {
						typ, help = t, h
					}
				}
				vd, err := w.o.Verdicts.Note(ctx, c.ID, cm.name, help, typ, now)
				if err != nil {
					w.o.Logger.Warn("the judge could not be told of a break", "metric", cm.name, "err", err)
				} else {
					w.verdictOf(ctx, a, vd)
				}
			}
			w.settle(ctx, o, a, &x)
		}
	}
	w.restingBreaks(ctx, o, seen, max(breakHold, 2*turns))
}

// restingBreaks are the cluster's open breaks with no new one in this
// look: one waiting for its verdict is confirmed when it comes credible,
// and one with no new break for hold ends.
func (w *Watch) restingBreaks(ctx context.Context, o *observeLook, seen map[string]bool, hold time.Duration) {
	now := o.l.now
	for i := range o.open {
		a := &o.open[i]
		if a.Kind != AlertKindAnomaly || a.Check != profiles.CheckConstantBreak || seen[a.ID] {
			continue
		}
		if now.Sub(a.Seen) >= hold {
			if _, err := w.o.Anomalies.EndAnomaly(ctx, a.ID, now, AnomalyReturned); err != nil {
				w.o.Logger.Warn("a constant break cannot be ended", "anomaly", a.ID, "err", err)
			}
			continue
		}
		if a.Confirmed || w.o.Verdicts == nil {
			continue
		}
		vd, ok, err := w.o.Verdicts.Of(ctx, a.Finding.Metric)
		if err != nil || !ok {
			continue
		}
		w.verdictOf(ctx, a, vd)
		if vd.State == verdicts.StateCredible {
			w.settle(ctx, o, a, &found{obj: a.Object, f: a.Finding, subj: &subject{title: a.Finding.Metric, metric: a.Finding.Metric}})
		}
	}
}

// verdictOf ties a break to its metric's verdict.
func (w *Watch) verdictOf(ctx context.Context, a *Anomaly, v verdicts.Verdict) {
	if v.ID != "" && v.ID != a.VerdictID {
		if err := w.o.Anomalies.SetAnomalyVerdict(ctx, a.ID, v.ID); err != nil {
			w.o.Logger.Warn("a break's verdict cannot be kept", "anomaly", a.ID, "err", err)
		}
		a.VerdictID = v.ID
	}
	a.Verdict = &v
}

// constantObject is the watched object a break's series is about: its
// workload, the node or the claim, with its constant profile; false when
// it has none (a series the pass did not find constant).
func constantObject(o firetest.Object, cm constantMetric) (firetest.Object, stats.Profile, bool) {
	cands := []firetest.Object{o}
	if o.WorkloadName != "" {
		cands = append([]firetest.Object{{Kind: o.WorkloadKind, Namespace: o.Namespace, Name: o.WorkloadName}}, cands...)
	}
	for _, c := range cands {
		if p, ok := cm.profiles[objKey(c)]; ok {
			return firetest.Object{Kind: p.Object.Kind, Namespace: p.Object.Namespace, Name: p.Object.Name, Node: o.Node}, p, true
		}
	}
	// A pod the store does not tie to its workload: its name is matched
	// against the workloads' patterns.
	if o.Kind == "Pod" {
		for _, p := range cm.profiles {
			if profiles.Concerns(p.Object, o, "") {
				return firetest.Object{Kind: p.Object.Kind, Namespace: p.Object.Namespace, Name: p.Object.Name, Node: o.Node}, p, true
			}
		}
	}
	return firetest.Object{}, stats.Profile{}, false
}

// value says a level as a sentence does, to six figures.
func value(v float64) string { return strconv.FormatFloat(v, 'g', 6, 64) }

// span says a duration as people do.
func span(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d days", int(d/(24*time.Hour)))
	case d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", int(d/time.Hour))
	}
	return fmt.Sprintf("%d minutes", max(int(d/time.Minute), 1))
}

// ConfirmVerdict hears a credible verdict on a metric (part E's judge,
// verdicts.Options.Confirm): on every cluster, the constant breaks of that
// metric that wait for it are confirmed by it (confirmed_by verdict) and
// start their diagnosis, or stay in the case they joined (decisions 18,
// 22).
func (w *Watch) ConfirmVerdict(ctx context.Context, v verdicts.Verdict) {
	if v.State != verdicts.StateCredible || w.o.Anomalies == nil || !w.leads() {
		return
	}
	now := w.o.Now().UTC()
	for _, c := range w.o.Clusters() {
		l := &laneLook{w: w, c: c, now: now, lane: LaneFast, scrape: firetest.DefaultScrape}
		o, ok := w.prepare(ctx, l)
		if !ok {
			continue
		}
		for i := range o.open {
			a := &o.open[i]
			if a.Kind != AlertKindAnomaly || a.Check != profiles.CheckConstantBreak || a.Confirmed || a.Finding.Metric != v.Metric {
				continue
			}
			w.verdictOf(ctx, a, v)
			w.settle(ctx, o, a, &found{obj: a.Object, f: a.Finding, subj: &subject{title: a.Finding.Metric, metric: a.Finding.Metric}})
		}
	}
}
