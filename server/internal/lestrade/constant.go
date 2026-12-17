package lestrade

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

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
// a cluster. A break no signature covers is an anomaly, unconfirmed, of
// check metric.constant-break; the judge is told of it (Verdicts.Note),
// and a credible verdict on its metric confirms it.

// MaxConstantMetrics is how many metric names of constant series the fast
// lane watches on a cluster (decision 15): the namespaces listed first
// first, then by name.
const MaxConstantMetrics = 100

// constantMetric is a metric of constant series, and their profiles by
// object.
type constantMetric struct {
	name       string
	namespaces []string
	profiles   map[string]stats.Profile
}

// constantMetrics are a cluster's metrics of constant series watched, at
// most MaxConstantMetrics, in the cap's order.
func constantMetrics(list []stats.Profile) []constantMetric {
	var out []constantMetric
	at := map[string]int{}
	for _, p := range list {
		if p.WatchedFor != stats.WatchedNamespace || p.Kind != stats.ProfileConstant {
			continue
		}
		i, ok := at[p.Metric]
		if !ok {
			if len(out) >= MaxConstantMetrics {
				continue
			}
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

// covers says whether a signature in pilot or live watches a metric: its
// break is the signature's, not an anomaly.
func covers(watched []signatures.Watched, metric string) bool {
	for _, wt := range watched {
		if _, name, err := metricSelector(wt.Version.Metric, ""); err == nil && name == metric {
			return true
		}
	}
	return false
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
	cms := constantMetrics(list)
	if len(cms) == 0 {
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
	seen := map[string]bool{}
	for _, cm := range cms {
		if ctx.Err() != nil {
			return
		}
		if covers(watched, cm.name) {
			continue
		}
		spec := firetest.Spec{Check: profiles.CheckConstantBreak, Detector: firetest.DetectorInvariantBreak,
			Metric: cm.name + "{" + profiles.OneOf("namespace", cm.namespaces) + "}"}
		v, err := w.o.Evaluate(ctx, q, spec, now, scrape)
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
				if err := w.o.Anomalies.SawAnomaly(ctx, a.ID, now, a.Looks+1, f); err != nil {
					w.failed(c.ID, "an anomaly cannot be kept: "+err.Error())
					continue
				}
				a.Seen, a.Looks = now, a.Looks+1
				w.rate(ctx, a, &x, now)
			} else {
				n := newAnomaly(AlertKindAnomaly, x, now)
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
	// A break waiting for its verdict is confirmed when it comes credible;
	// one with no new break for breakHold ends.
	for i := range o.open {
		a := &o.open[i]
		if a.Kind != AlertKindAnomaly || a.Check != profiles.CheckConstantBreak || seen[a.ID] {
			continue
		}
		if now.Sub(a.Seen) >= breakHold {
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
