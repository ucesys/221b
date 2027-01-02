package lestrade

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/jobs"
	"github.com/ucesys/221b/server/internal/lessons"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- What is raised (decisions 17 to 21 of the M3 contract, MX-24) ---
//
// An anomaly is listed unconfirmed and raises nothing until it lasts (3
// steady looks in a row, over 10 minutes at least) or a second sign on its
// object, its workload or its node agrees within 15 minutes: another
// metric's anomaly, an early warning, an open pod, node or claim alert, a
// Warning event, or for a constant break a credible verdict. On an object
// with an open case it joins the case at once and starts nothing more;
// confirmed with none, it starts the Anomaly triage job (after M3, the
// owner, December 16, 2026: it started the Alert diagnosis job). A trend arriving
// within a day is raised at once with a case (P2), and within the hour
// becomes an error: the case P1, the channels told once, the diagnosis
// started. Both end returned when their lane no longer finds them twice
// in a row; a trend also when it arrives.

// The figures of confirmation and of a trend's raising.
const (
	// lastedLooks and lastedFor: an anomaly found at this many steady
	// looks in a row, over at least this long, has lasted.
	lastedLooks = 3
	lastedFor   = 10 * time.Minute
	// secondSignWithin is how far from an anomaly a second sign counts.
	secondSignWithin = 15 * time.Minute
	// trendWithin: a trend arriving within this is raised; trendError
	// within this it is an error.
	trendWithin = 24 * time.Hour
	trendError  = time.Hour
	// breakHold is how long a constant break stays with no new break.
	breakHold = 30 * time.Minute
	// trendLooks: a trend, and a rising floor, is raised only when this
	// many slow looks in a row find it (decision 20 as the lead amended
	// it: Mann–Kendall still gives some false trends on autocorrelated
	// floors).
	trendLooks = 2
	// diagnosedWithin is how long after a diagnosis on an object and a
	// check no other starts there.
	diagnosedWithin = 24 * time.Hour
)

// observeLook is what an anomaly's settling reads once a look.
type observeLook struct {
	l    *laneLook
	exc  []lessons.Exception
	open []Anomaly
	// ended are the cluster's anomalies and trends ended lately, the
	// latest first: for the hold-off and the cluster events (MX-64).
	ended   []Anomaly
	firings []Firing
	alerts  []alerthistory.Alert
}

// prepare reads what the look's anomalies are judged against; false when
// the exceptions cannot be read, and nothing is raised in this look (as
// for the signatures).
func (w *Watch) prepare(ctx context.Context, l *laneLook) (*observeLook, bool) {
	o := &observeLook{l: l}
	if w.o.Exceptions != nil {
		exc, err := w.o.Exceptions(ctx)
		if err != nil {
			w.failed(l.c.ID, "the exceptions cannot be read: nothing is raised in this look")
			return nil, false
		}
		o.exc = exc
	}
	open, err := w.o.Anomalies.OpenAnomalies(ctx, l.c.ID)
	if err != nil {
		w.laneQuiet.Failed(w.o.Logger, "the anomalies cannot be read: nothing is raised until they are", err)
		return nil, false
	}
	o.open = open
	if w.o.Store != nil {
		if f, err := w.o.Store.Recent(ctx, l.c.ID, l.now.Add(-time.Hour)); err == nil {
			o.firings = f
		}
	}
	if w.o.History != nil {
		if a, err := w.o.History.Active(ctx, []string{l.c.ID}, l.now); err == nil {
			o.alerts = a
		}
	}
	return o, true
}

// openOf is the open anomaly of a kind, check and object; nil for none.
func (o *observeLook) openOf(kind, check string, obj firetest.Object) *Anomaly {
	for i := range o.open {
		a := &o.open[i]
		if a.Kind == kind && a.Check == check && sameObject(a.Object, obj) {
			return a
		}
	}
	return nil
}

// objectName is an object as a sentence names it.
func objectName(o firetest.Object) string { return o.Name }

// anomalySentence is what an anomaly says.
func anomalySentence(f stats.Finding, title string) string {
	return objectName(f.Object) + ": " + strings.TrimSuffix(firstNonEmpty(f.Detail, strings.ToLower(title)+" left its profile"), ".") + "."
}

// sightedSentence is what an open anomaly says once a later look found it
// again: what this look found, not what the first did, so a leak raised at
// its ceiling that climbs again says so (MX-71). "" keeps what it said,
// where this look's finding says nothing, as the store keeps its detail.
func sightedSentence(a Anomaly, f stats.Finding, title string) string {
	if f.Detail == "" {
		return ""
	}
	return anomalySentence(sighted(a.Finding, f), title)
}

// newAnomaly is a finding as a row to raise, at its risk.
func newAnomaly(kind string, x found, risk Risk, now time.Time) Anomaly {
	obj := x.obj
	if wl := workloadOf(obj); wl != nil && obj.WorkloadName == "" {
		obj.WorkloadKind, obj.WorkloadName = wl.Kind, wl.Name
	}
	a := Anomaly{Kind: kind, Cluster: obj.Cluster, Check: x.f.Check, Severity: "warning", Object: obj, Finding: x.f, Began: now, Seen: now, Looks: 1}
	a.Finding.Object = obj
	if x.profile != nil {
		a.ProfileID = x.profile.ID
	}
	a.Risk = risk
	return a
}

// anomalies raises the steady lane's findings (decisions 17 to 19) and
// ends those back within their profile.
func (w *Watch) anomalies(ctx context.Context, l *laneLook, founds []found, evaluated map[string]bool) {
	o, ok := w.prepare(ctx, l)
	if !ok {
		return
	}
	seen := map[string]bool{}
	contiguous := w.o.Steady + w.o.Steady/2
	holdOff := w.thresholds(ctx).HoldOff
	w.readEnded(ctx, o, holdOff)
	for _, x := range founds {
		if ctx.Err() != nil {
			return
		}
		if excepted(o.exc, l.c.ID, x.f.Check, x.obj, l.now) != "" {
			w.count(func(s *dayCounts) { s.excepted++ })
			continue
		}
		a := o.openOf(AlertKindAnomaly, x.f.Check, x.obj)
		if a != nil {
			looks := 1
			if l.now.Sub(a.Seen) <= contiguous {
				looks = a.Looks + 1
			}
			sentence := sightedSentence(*a, x.f, x.subj.title)
			if err := w.o.Anomalies.SawAnomaly(ctx, a.ID, l.now, looks, x.f, sentence); err != nil {
				w.failed(l.c.ID, "an anomaly cannot be kept: "+err.Error())
				continue
			}
			a.Looks, a.Seen, a.Sentence = looks, l.now, cmp.Or(sentence, a.Sentence)
			a.Finding.Kind = sightedKind(a.Finding.Kind, x.f.Kind)
			w.rate(ctx, a, &x, l.now)
		} else {
			n := newAnomaly(AlertKindAnomaly, x, w.riskOf(ctx, &x, l.now), l.now)
			// Ended lately on the object and check, it is the same event,
			// unless it matters more now (MX-64).
			if e := o.heldOff(n, holdOff); e != nil {
				w.o.Logger.Debug("an anomaly is held off: the same ended lately", "check", n.Check, "object", n.Object.Name, "ended", e.Named())
				continue
			}
			w.joinEvent(ctx, &n, o.eventOf(n))
			n.Sentence = anomalySentence(n.Finding, x.subj.title)
			got, created, err := w.o.Anomalies.RaiseAnomaly(ctx, n)
			if err != nil {
				w.failed(l.c.ID, "an anomaly cannot be kept: "+err.Error())
				continue
			}
			if created {
				w.count(func(s *dayCounts) { s.anomalies++ })
			}
			o.open = append(o.open, got)
			a = &o.open[len(o.open)-1]
		}
		seen[a.ID] = true
		w.keepSketch(ctx, a, &x, l.now)
		w.settle(ctx, o, a, &x)
	}
	// The triages that wait for their provider are handed again (after M3).
	w.retryTriages(ctx, l.c.ID)
	// Back within its profile at two steady looks in a row: returned; its
	// series stopped meanwhile: no data (MX-55). A look in which no series
	// at all was current ends nothing: the store is behind, which says
	// nothing of the objects.
	if !l.fresh {
		return
	}
	for _, a := range o.open {
		if a.Kind != AlertKindAnomaly || seen[a.ID] || !evaluated[a.Check] || a.Finding.Kind == stats.FindingConstantBreak {
			continue
		}
		// A leak at its ceiling is not ended while it stays there (MX-63).
		if l.leakHolds(a) {
			continue
		}
		// One the look could not judge is not over for it.
		unjudged := l.unjudged(a)
		if unjudged && l.now.Sub(a.Seen) < unjudgedFor {
			continue
		}
		if l.now.Sub(a.Seen) >= 2*w.o.Steady-w.o.Steady/2 {
			reason := AnomalyReturned
			if unjudged || l.stopped(a) {
				reason = AnomalyNoData
			}
			if _, err := w.o.Anomalies.EndAnomaly(ctx, a.ID, l.now, reason); err != nil {
				w.o.Logger.Warn("an anomaly no longer found cannot be ended", "anomaly", a.ID, "reason", reason, "err", err)
			}
		}
	}
}

// rate keeps an open anomaly's or trend's risk as this look finds it, with
// the harm on its object, when it changed (MX-46, MX-60): one rated by an
// earlier release is rated again at the first look that finds it. One a
// person marked Expected for this workload stays low with their reason
// until a sign of harm is seen on it: then its mark is lifted, as Restore
// does, and it is rated as usual (MX-68).
func (w *Watch) rate(ctx context.Context, a *Anomaly, x *found, now time.Time) {
	r, h := w.assess(ctx, x, now, a.ID)
	if a.Dismissed.expected() {
		if !h.Harmed() || !w.lift(ctx, a, h) {
			r = MarkedRisk(*a.Dismissed)
		}
	}
	if r == a.Risk {
		return
	}
	if err := w.o.Anomalies.SetAnomalyRisk(ctx, a.ID, r); err != nil {
		w.o.Logger.Warn("an anomaly's risk cannot be kept: the next look tries again", "anomaly", a.ID, "err", err)
		return
	}
	a.Risk = r
}

// observation is an anomaly or a trend as the cases take it. A case's
// detail is given to the agents that work on it, so it has no figures that
// are hidden from them; the anomaly, which the case links to, has them.
func (w *Watch) observation(ctx context.Context, a *Anomaly, title string, checks []string, severity string) casework.ObservationInput {
	sentence, basis := a.Sentence, a.Finding.Basis
	if w.hidesFigures(ctx, a.Check) {
		sentence, basis = fmt.Sprintf("%s: %s.", firstNonEmpty(title, a.Check), FindingWords(a.Finding.Kind)), "Its figures are left out, as this console hides the applications' own metrics from AI: they are on the anomaly's page."
	}
	return casework.ObservationInput{Cluster: a.Cluster, Key: AnomalyKey(a.Kind, a.Cluster, a.ID), Number: NumberText(a.Number), Check: a.Check, Title: title, Kind: a.Kind,
		Severity: severity, Sentence: sentence, Basis: basis, Checks: checks, Objects: []firetest.Object{a.Object}, Began: a.Began}
}

// settle joins an anomaly to the case open on its object, confirms it,
// and starts its diagnosis once confirmed with no case (decisions 18, 19).
func (w *Watch) settle(ctx context.Context, o *observeLook, a *Anomaly, x *found) {
	l := o.l
	title, checks := x.subj.title, []string(nil)
	if x.subj.item != nil {
		checks = x.subj.item.Checks
	}
	if a.Case == "" && a.DiagnosisStarted == nil && w.o.ObservationCases != nil {
		key, joined, err := w.o.ObservationCases.JoinOpen(ctx, w.observation(ctx, a, title, checks, a.Severity))
		switch {
		case err != nil:
			w.o.Logger.Warn("an anomaly could not join its case: the next look tries again", "anomaly", a.ID, "err", err)
		case joined && key != "":
			if err := w.o.Anomalies.SetAnomalyCase(ctx, a.ID, key, true); err != nil {
				w.o.Logger.Warn("an anomaly's case cannot be kept", "anomaly", a.ID, "err", err)
			}
			a.Case, a.CaseJoined = key, true
			w.snapshot(ctx, a.Cluster, key, findingCharts(a, x, casework.EvidenceAnomaly, l.scrape, l.now))
		}
	}
	if !a.Confirmed {
		by := w.confirmedBy(ctx, o, a)
		if by == "" {
			return
		}
		if err := w.o.Anomalies.ConfirmAnomaly(ctx, a.ID, l.now, by); err != nil {
			w.o.Logger.Warn("an anomaly cannot be confirmed: the next look tries again", "anomaly", a.ID, "err", err)
			return
		}
		at := l.now
		a.Confirmed, a.ConfirmedAt, a.ConfirmedBy = true, &at, by
		w.compare(a)
		w.count(func(s *dayCounts) { s.confirmed++ })
		if w.o.Audit != nil {
			w.o.Audit.Record(audit.Event{Action: ActionAnomalyRaise, Who: Who, Cluster: a.Cluster, Target: a.Check, Outcome: audit.OutcomeOK,
				Detail: fmt.Sprintf("anomaly %s confirmed (%s) by Lestrade (no AI): %s%s", a.Named(), by, a.Sentence, prefixedText(" Case ", a.Case))})
		}
	}
	// On an object with an open case it starts nothing more; with none,
	// the Anomaly triage job (after M3: no longer the Alert diagnosis job,
	// whose severity switch covers the cluster's alerts, early warnings
	// and trends), when a profile judged it: one judged against its own
	// window alone (too little history) is listed, and not triaged. One a
	// person dismissed, or asked a diagnosis of, is not triaged either,
	// nor is one of low risk (MX-46): it is when a later look rates it
	// higher.
	if a.Case == "" && a.DiagnosisStarted == nil && a.Dismissed == nil && a.Risk.Level != RiskLow && profiled(x.f) {
		w.triage(ctx, a)
	}
}

// profiled says a profile judged the finding: one of its kinds, not too
// little history.
func profiled(f stats.Finding) bool {
	return f.Profile != "" && f.Profile != stats.ProfileTooLittleHistory
}

// diagnose starts the Alert diagnosis job on an anomaly or a trend, at
// most once a day on its object and check: an anomaly that ends and comes
// back is the same thing to diagnose.
func (w *Watch) diagnose(ctx context.Context, a *Anomaly, severity, status, title string) {
	done, err := w.o.Anomalies.DiagnosedSince(ctx, a.Cluster, a.Kind, a.Check, a.Object, w.o.Now().UTC().Add(-diagnosedWithin))
	if err != nil {
		w.o.Logger.Warn("whether its object was diagnosed today cannot be read: the next look tries again", "anomaly", a.ID, "err", err)
		return
	}
	if done {
		return
	}
	key := AnomalyKey(a.Kind, a.Cluster, a.ID)
	w.o.Diagnose(jobs.Event{Kind: jobs.EventAlert, Cluster: a.Cluster, Key: key, Ref: key, Severity: severity,
		Label: fmt.Sprintf("%s %s on %s at %s", status, title, a.Object.Name, stamp(a.Began)),
		Data: jobs.Alert{Cluster: a.Cluster, Key: a.Kind + ":" + a.ID, Kind: a.Kind, ObjectKind: a.Object.Kind, Severity: severity, Name: a.Object.Name,
			Namespace: a.Object.Namespace, Node: a.Object.Node, Status: status, Reason: a.Check, Message: w.messageOf(ctx, a), Began: a.Began}})
	now := w.o.Now().UTC()
	if err := w.o.Anomalies.AnomalyDiagnosed(ctx, a.ID, now); err != nil {
		w.o.Logger.Warn("when an anomaly's diagnosis started cannot be kept", "anomaly", a.ID, "err", err)
	}
	a.DiagnosisStarted = &now
}

// confirmedBy is what confirms an anomaly now (decision 18); "" for none.
func (w *Watch) confirmedBy(ctx context.Context, o *observeLook, a *Anomaly) string {
	l := o.l
	// A rising floor is believed only once found over two slow looks'
	// span, its looks in a row (decision 20, amended): before, no sign
	// confirms it.
	if a.Finding.Kind == stats.FindingRisingFloor && l.now.Sub(a.Began) < w.o.Slow {
		return ""
	}
	if a.Looks >= lastedLooks && l.now.Sub(a.Began) >= lastedFor {
		return ConfirmedLasted
	}
	near := func(t time.Time) bool { return math.Abs(float64(t.Sub(a.Began))) <= float64(secondSignWithin) }
	for _, b := range o.open {
		if b.ID == a.ID || b.Kind != AlertKindAnomaly || b.Finding.Metric == a.Finding.Metric && b.Check == a.Check {
			continue
		}
		if b.Finding.Metric != a.Finding.Metric && related(a.Object, b.Object) && (near(b.Began) || b.Began.Before(a.Began)) {
			return ConfirmedSecondMetric
		}
	}
	for _, f := range o.firings {
		if f.Raised && related(a.Object, f.Object) && (near(f.Began) || f.Ended == nil && f.Began.Before(a.Began)) {
			return ConfirmedEarlyWarning
		}
	}
	for _, al := range o.alerts {
		obj := firetest.Object{Kind: al.ObjectKind, Namespace: al.Namespace, Name: al.Name}
		if obj.Kind == "Node" {
			obj.Node = obj.Name
		}
		if al.ActiveAt(l.now) && related(a.Object, obj) {
			return ConfirmedAlert
		}
	}
	if w.warningEvent(a, l) {
		return ConfirmedEvent
	}
	if a.Finding.Kind == stats.FindingConstantBreak && a.Verdict != nil && a.Verdict.State == "credible" {
		return ConfirmedVerdict
	}
	return ""
}

// warningEvent says whether the cluster's cache has a Warning event on
// the anomaly's object, one of its pods or its node within 15 minutes.
func (w *Watch) warningEvent(a *Anomaly, l *laneLook) bool {
	if w.o.Cache == nil {
		return false
	}
	src := w.o.Cache(a.Cluster)
	if src == nil {
		return false
	}
	ns := a.Object.Namespace
	if a.Object.Kind == "Node" {
		ns = ""
	}
	for _, obj := range src.Objects("events", ns) {
		ev, ok := obj.(*corev1.Event)
		if !ok || ev.Type != corev1.EventTypeWarning {
			continue
		}
		at := ev.LastTimestamp.Time
		if !ev.EventTime.IsZero() && ev.EventTime.After(at) {
			at = ev.EventTime.Time
		}
		if at.IsZero() || at.Before(a.Began.Add(-secondSignWithin)) || at.After(l.now.Add(time.Minute)) {
			continue
		}
		io := ev.InvolvedObject
		on := firetest.Object{Kind: io.Kind, Namespace: io.Namespace, Name: io.Name}
		if on.Kind == "Node" {
			on.Node = on.Name
		}
		if related(a.Object, on) {
			return true
		}
	}
	return false
}

// --- Trends (decision 20) ---

// arrival is when a trend's finding reaches its limit by its central
// slope from now, and whether it may be raised at all: one whose slope's
// range reaches zero is unbounded and never raised (decision 2). Arrived
// says the limit is reached already.
func arrival(f stats.Finding) (in time.Duration, ok, arrived bool) {
	if f.Slope == nil || f.Limit == nil {
		return 0, false, false
	}
	gap, slope := f.Limit.Value-f.Value, f.Slope.PerHour
	bounded := f.Slope.Low > 0
	if f.Limit.Below {
		gap, slope = f.Value-f.Limit.Value, -f.Slope.PerHour
		bounded = f.Slope.High < 0
	}
	if gap <= 0 {
		return 0, true, true
	}
	if !bounded || slope <= 0 {
		return 0, false, false
	}
	hours := gap / slope
	if hours > 24*365 {
		return 0, false, false
	}
	return time.Duration(hours * float64(time.Hour)), true, false
}

// arrivalWords say a trend's arrival as a range from now: "in 5 to 7
// hours", "in 40 to 55 minutes", "within the hour".
func arrivalWords(f stats.Finding, central time.Duration, now time.Time) string {
	from, to := central, central
	if f.Arrives != nil {
		from, to = f.Arrives.From.Sub(now), f.Arrives.To.Sub(now)
	}
	from, to = max(from, 0), max(to, from)
	switch {
	case to <= time.Hour && from < 15*time.Minute:
		return "within the hour"
	case to < 2*time.Hour:
		return fmt.Sprintf("in %d to %d minutes", int(from.Minutes()), int(math.Ceil(to.Minutes())))
	}
	a, b := int(from.Hours()), int(math.Ceil(to.Hours()))
	if a == b {
		return fmt.Sprintf("in about %d hours", a)
	}
	return fmt.Sprintf("in %d to %d hours", a, b)
}

// trendSentence is what a trend says.
func trendSentence(f stats.Finding, title string, central time.Duration, now time.Time) string {
	limit := "its limit"
	if f.Limit != nil && f.Limit.Text != "" {
		limit = f.Limit.Text
	}
	// The statistics' words say the arrival already (part A's detail).
	if f.Detail != "" {
		return objectName(f.Object) + ": " + strings.TrimSuffix(f.Detail, ".") + "."
	}
	return fmt.Sprintf("%s: %s on course to %s; reaches it %s.", objectName(f.Object), strings.ToLower(title), limit, arrivalWords(f, central, now))
}

// trends raises the slow lane's findings (decision 20) and ends those no
// longer found twice in a row.
func (w *Watch) trends(ctx context.Context, l *laneLook, founds []found, evaluated map[string]bool) {
	o, ok := w.prepare(ctx, l)
	if !ok {
		return
	}
	seen := map[string]bool{}
	for _, x := range founds {
		if ctx.Err() != nil {
			return
		}
		in, raisable, arrived := arrival(x.f)
		a := o.openOf(AlertKindTrend, x.f.Check, x.obj)
		if arrived {
			if a != nil {
				seen[a.ID] = true
				if _, err := w.o.Anomalies.EndAnomaly(ctx, a.ID, l.now, AnomalyArrived); err != nil {
					w.o.Logger.Warn("a trend that arrived cannot be ended", "trend", a.ID, "err", err)
				}
			}
			continue
		}
		// A trend the statistics fired on is raised (its central arrival
		// within a day); one they gave no severity is judged here as they
		// would judge it.
		if x.f.Severity == "" && (!raisable || in > trendWithin) {
			// Beyond a day it is the Capacity review's, not raised (M4).
			continue
		}
		if excepted(o.exc, l.c.ID, x.f.Check, x.obj, l.now) != "" {
			w.count(func(s *dayCounts) { s.excepted++ })
			continue
		}
		severity := x.f.Severity
		if severity == "" {
			severity = "warning"
			if in <= trendError {
				severity = "error"
			}
		}
		x.f.Severity = severity
		sentence := trendSentence(x.f, x.subj.title, in, l.now)
		checks := []string(nil)
		if x.subj.item != nil {
			checks = x.subj.item.Checks
		}
		if a == nil {
			// Its first look is recorded and raises nothing: a trend is
			// raised when two slow looks in a row find it (decision 20, as
			// the lead amended it).
			n := newAnomaly(AlertKindTrend, x, w.riskOf(ctx, &x, l.now), l.now)
			n.Severity, n.Sentence = severity, sentence
			got, _, err := w.o.Anomalies.RaiseAnomaly(ctx, n)
			if err != nil {
				w.failed(l.c.ID, "a trend cannot be kept: "+err.Error())
				continue
			}
			seen[got.ID] = true
			w.keepSketch(ctx, &got, &x, l.now)
			continue
		}
		seen[a.ID] = true
		looks := 1
		if l.now.Sub(a.Seen) <= w.o.Slow+w.o.Slow/2 {
			looks = a.Looks + 1
		}
		// A trend's sentence changes when it is raised or escalated, as
		// before: its arrival is said as of then.
		if err := w.o.Anomalies.SawAnomaly(ctx, a.ID, l.now, looks, x.f, ""); err != nil {
			w.failed(l.c.ID, "a trend cannot be kept: "+err.Error())
			continue
		}
		a.Looks, a.Seen = looks, l.now
		w.rate(ctx, a, &x, l.now)
		w.keepSketch(ctx, a, &x, l.now)
		if a.Confirmed {
			if severity == "error" && a.Severity != "error" {
				w.escalate(ctx, a, x, sentence, checks)
			}
			continue
		}
		if looks < trendLooks {
			continue
		}
		if err := w.o.Anomalies.ConfirmAnomaly(ctx, a.ID, l.now, ConfirmedLasted); err != nil {
			w.o.Logger.Warn("a trend cannot be raised: the next look tries again", "trend", a.ID, "err", err)
			continue
		}
		at := l.now
		a.Confirmed, a.ConfirmedAt, a.ConfirmedBy = true, &at, ConfirmedLasted
		if a.Severity != severity || a.Sentence != sentence {
			if err := w.o.Anomalies.EscalateAnomaly(ctx, a.ID, severity, sentence); err == nil {
				a.Severity, a.Sentence = severity, sentence
			}
		}
		w.compare(a)
		w.raiseTrend(ctx, a, x, checks, l.scrape)
	}
	// As for an anomaly: not found at two slow looks, returned or, its
	// series stopped, no data; nothing ends in a look with nothing current.
	if !l.fresh {
		return
	}
	for _, a := range o.open {
		if a.Kind != AlertKindTrend || seen[a.ID] || !evaluated[a.Check] {
			continue
		}
		unjudged := l.unjudged(a)
		if unjudged && l.now.Sub(a.Seen) < unjudgedFor {
			continue
		}
		if l.now.Sub(a.Seen) >= 2*w.o.Slow-w.o.Slow/2 {
			reason := AnomalyReturned
			if unjudged || l.stopped(a) {
				reason = AnomalyNoData
			}
			if _, err := w.o.Anomalies.EndAnomaly(ctx, a.ID, l.now, reason); err != nil {
				w.o.Logger.Warn("a trend no longer found cannot be ended", "trend", a.ID, "reason", reason, "err", err)
			}
		}
	}
}

// raiseTrend raises a trend found at two slow looks in a row: its case
// opened or joined at once (P2, P1 for an error) with its snapshot, the
// audit record, and for an error the channels and the diagnosis
// (decision 20).
func (w *Watch) raiseTrend(ctx context.Context, a *Anomaly, x found, checks []string, scrape time.Duration) {
	w.count(func(s *dayCounts) { s.trends++ })
	now := w.o.Now().UTC()
	if w.o.ObservationCases != nil {
		key, _, joined, err := w.o.ObservationCases.OpenForObservation(ctx, w.observation(ctx, a, x.subj.title, checks, a.Severity))
		if err != nil {
			w.o.Logger.Warn("a trend could not open its case", "trend", a.ID, "err", err)
		} else if key != "" {
			if err := w.o.Anomalies.SetAnomalyCase(ctx, a.ID, key, joined); err != nil {
				w.o.Logger.Warn("a trend's case cannot be kept", "trend", a.ID, "err", err)
			}
			a.Case, a.CaseJoined = key, joined
			w.snapshot(ctx, a.Cluster, key, findingCharts(a, &x, casework.EvidenceTrend, scrape, now))
		}
	}
	if w.o.Audit != nil {
		w.o.Audit.Record(audit.Event{Action: ActionTrendRaise, Who: Who, Cluster: a.Cluster, Target: a.Check, Outcome: audit.OutcomeOK,
			Detail: fmt.Sprintf("trend %s raised by Lestrade (no AI): %s%s", a.Named(), a.Sentence, prefixedText(" Case ", a.Case))})
	}
	if a.Severity == "error" {
		w.tellAndDiagnose(ctx, a, x.subj.title, checks)
	}
}

// escalate makes a trend an error within the hour: the case P1, the
// channels told once, the diagnosis started (decision 20).
func (w *Watch) escalate(ctx context.Context, a *Anomaly, x found, sentence string, checks []string) {
	if err := w.o.Anomalies.EscalateAnomaly(ctx, a.ID, "error", sentence); err != nil {
		w.o.Logger.Warn("a trend cannot become an error: the next look tries again", "trend", a.ID, "err", err)
		return
	}
	a.Severity, a.Sentence = "error", sentence
	if w.o.ObservationCases != nil {
		key, _, joined, err := w.o.ObservationCases.OpenForObservation(ctx, w.observation(ctx, a, x.subj.title, checks, "error"))
		if err != nil {
			w.o.Logger.Warn("a trend's case could not be made P1", "trend", a.ID, "err", err)
		} else if key != "" && key != a.Case {
			if err := w.o.Anomalies.SetAnomalyCase(ctx, a.ID, key, joined); err == nil {
				a.Case, a.CaseJoined = key, joined
			}
		}
	}
	w.tellAndDiagnose(ctx, a, x.subj.title, checks)
}

// tellAndDiagnose tells the channels switched on for early warnings of a
// trend that became an error, once, and starts its diagnosis.
func (w *Watch) tellAndDiagnose(ctx context.Context, a *Anomaly, title string, checks []string) {
	if w.o.Notifier != nil && len(a.Told) == 0 {
		msg := cards.EarlyWarningMessage{Cluster: a.Cluster, ClusterName: w.clusterName(a.Cluster), Number: NumberText(a.Number), Check: a.Check, Title: title, Severity: "error",
			Sentence: a.Sentence, Basis: a.Finding.Basis, Checks: slices.Clone(checks),
			Objects: []cards.EarlyWarningObject{{Kind: a.Object.Kind, Namespace: a.Object.Namespace, Name: a.Object.Name, Node: a.Object.Node}},
			Change:  a.Finding.CoincidesWith, Began: a.Began, Path: DrawerPath(a.ID)}
		list := w.o.Notifier.EarlyWarning(ctx, msg, nil)
		if len(list) > 0 {
			if err := w.o.Anomalies.AddAnomalyDeliveries(ctx, a.ID, list); err != nil {
				w.o.Logger.Warn("what a trend told cannot be kept", "trend", a.ID, "err", err)
			}
			for _, d := range list {
				a.Told = append(a.Told, Told{ChannelID: d.ChannelID, At: d.At, Error: d.Error})
			}
		}
	}
	if a.DiagnosisStarted == nil && w.o.Diagnose != nil {
		w.diagnose(ctx, a, jobs.SeverityError, "Trend", title)
	}
}

// clusterName is a cluster's name; its id when not known.
func (w *Watch) clusterName(id string) string {
	for _, c := range w.o.Clusters() {
		if c.ID == id {
			return c.Name
		}
	}
	return id
}

// compare hands a confirmed anomaly or trend to whoever names the past
// cases it resembles (MX-30).
func (w *Watch) compare(a *Anomaly) {
	if w.o.Compare != nil {
		w.o.Compare(*a)
	}
}
