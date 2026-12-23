package lestrade

import (
	"context"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// --- The anomaly store (MX-24) ---
//
// An anomaly or a trend is a row of alert_history of its kind and its row
// of metric_anomalies. The watch keeps them through AnomalyKeeper, which
// PG and Memory implement beside the firings' Store; the other parts read
// them through AnomalyStore.

// AnomalyKeeper is the watch's own store of anomalies and trends: what
// the other parts read (AnomalyStore), and what the lanes add.
type AnomalyKeeper interface {
	AnomalyStore
	// OpenAnomalies are a cluster's anomalies and trends that have not
	// ended.
	OpenAnomalies(ctx context.Context, cluster string) ([]Anomaly, error)
	// RaiseAnomaly records a new one, its row of alert_history and of
	// metric_anomalies, unless one of its cluster, check, kind and object
	// is open already: then it returns that one, and false.
	RaiseAnomaly(ctx context.Context, a Anomaly) (Anomaly, bool, error)
	// SawAnomaly marks one found again at a look: when, how many looks
	// have found it in a row, the finding's figures now, and what it says
	// now ("" keeps what it said): its sentence follows what the last look
	// found (MX-71).
	SawAnomaly(ctx context.Context, id string, at time.Time, looks int, f stats.Finding, sentence string) error
	// ConfirmAnomaly confirms one, by what (a Confirmed constant).
	ConfirmAnomaly(ctx context.Context, id string, at time.Time, by string) error
	// SetAnomalyCase keeps the case it opened or joined.
	SetAnomalyCase(ctx context.Context, id, caseKey string, joined bool) error
	// AnomalyDiagnosed keeps when its diagnosis started.
	AnomalyDiagnosed(ctx context.Context, id string, at time.Time) error
	// DiagnosedSince says whether a diagnosis started at or after since on
	// an anomaly or a trend (kind) of the cluster's check on the object,
	// open or ended.
	DiagnosedSince(ctx context.Context, cluster, kind, check string, obj firetest.Object, since time.Time) (bool, error)
	// SetAnomalyRisk keeps how much it matters now, and why (MX-46).
	SetAnomalyRisk(ctx context.Context, id string, r Risk) error
	// KeepAnomalyPoints keeps its points in place of those it had, at most
	// MaxSketchPoints in time order, and the usual range they are drawn
	// against (nil for none; MX-52).
	KeepAnomalyPoints(ctx context.Context, id string, points []metrics.Point, usual *Usual) error
	// EscalateAnomaly raises its severity, and says it anew.
	EscalateAnomaly(ctx context.Context, id, severity, sentence string) error
	// AddAnomalyDeliveries keeps how a trend's channels were told.
	AddAnomalyDeliveries(ctx context.Context, id string, list []cards.Delivery) error
	// SetAnomalyVerdict ties a constant break to the verdict on its metric.
	SetAnomalyVerdict(ctx context.Context, id, verdictID string) error
	// EndedSince are a cluster's anomalies and trends that ended at or
	// after since, the latest end first: what a look's hold-off and its
	// cluster events are judged against (MX-64).
	EndedSince(ctx context.Context, cluster string, since time.Time) ([]Anomaly, error)
	// SetAnomalyEvent keeps the cluster event one is part of, the first
	// anomaly's ID (MX-64).
	SetAnomalyEvent(ctx context.Context, id, event string) error
	// Abnormal are the spans of a cluster the console's own records say
	// were abnormal (decision 14): its signatures' firings, and its
	// confirmed anomalies and trends, each on its object; not those a
	// person dismissed as normal for the workload, whose hours the
	// profile then learns from (MX-46).
	Abnormal(ctx context.Context, cluster string, from, to time.Time) ([]profiles.ObjectSpan, error)
}

var (
	_ AnomalyKeeper = (*Memory)(nil)
	_ AnomalyKeeper = (*PG)(nil)
)

// AnomalyKey is an anomaly's or a trend's key across clusters, the Alert
// diagnosis job's run's and its case's: anomaly:<cluster>/<id>,
// trend:<cluster>/<id>.
func AnomalyKey(kind, cluster, id string) string { return kind + ":" + cluster + "/" + id }

// DrawerPath is an anomaly's or a trend's place in the console: its drawer
// over Observability › Anomalies, which links to its Timeline (MX-46; a
// trend's message opened the Timeline before).
func DrawerPath(id string) string { return "#/observability/anomalies/anomaly/" + id }

// HeldForAPerson says whether an anomaly needs a person as of a moment
// whatever else it did (MX-70; the owner, December 21, 2026: "High risk
// anomaly should stay in Needs attention even after it's back to normal
// until 'Dismissed'"): one confirmed then, rated high at any look, that no
// person had dismissed. Its end does not clear it, nor Wiggins'
// dismissal: a person's does. A trend is not held: nobody dismisses one,
// and it has a case of its own.
func HeldForAPerson(a Anomaly, at time.Time) bool {
	if a.Kind != AlertKindAnomaly || a.PeakRisk != RiskHigh || a.Began.After(at) {
		return false
	}
	if !a.Confirmed || a.ConfirmedAt != nil && a.ConfirmedAt.After(at) {
		return false
	}
	d := a.Dismissed
	return d == nil || d.At.After(at) || d.ByKind == DismissedByWiggins
}

// keep says whether an anomaly belongs in a query's answer, as of its
// moment: one confirmed then (a trend once raised), or with Unconfirmed
// an anomaly that was not; active then, or with Ended one that ended in the Within
// before. One held for a person (HeldForAPerson) is in every answer, ended
// or dismissed by Wiggins, for as long as it is kept (MX-70).
func (q AnomalyQuery) keep(a Anomaly) bool {
	if a.Began.After(q.At) || len(q.Clusters) > 0 && !slices.Contains(q.Clusters, a.Cluster) {
		return false
	}
	confirmed := a.Confirmed && (a.ConfirmedAt == nil || !a.ConfirmedAt.After(q.At))
	// A trend found at one slow look only is no trend yet: it is listed
	// nowhere (decision 20, amended); an anomaly not confirmed is listed
	// behind Show unconfirmed.
	if !confirmed && (a.Kind == AlertKindTrend || !q.Unconfirmed) {
		return false
	}
	// A dismissed one is listed only behind Show dismissed (after M3), as
	// it stood at the moment.
	held := HeldForAPerson(a, q.At)
	if a.Dismissed != nil && !a.Dismissed.At.After(q.At) && !q.Dismissed && !held {
		return false
	}
	if a.Ended == nil || a.Ended.After(q.At) || held {
		return true
	}
	return q.Ended && a.Ended.After(q.At.Add(-Within))
}

// asOfAnomaly is an anomaly as it was at a moment: not yet ended or
// confirmed if that came later.
func asOfAnomaly(a Anomaly, at time.Time) Anomaly {
	if a.Dismissed != nil && a.Dismissed.At.After(at) {
		a.Dismissed = nil
	}
	if a.Ended != nil && a.Ended.After(at) {
		a.Ended, a.EndedReason = nil, ""
	}
	if a.ConfirmedAt != nil && a.ConfirmedAt.After(at) {
		a.Confirmed, a.ConfirmedAt, a.ConfirmedBy = false, nil, ""
	}
	return a
}

func newestAnomalyFirst(a, b Anomaly) int {
	if c := b.Began.Compare(a.Began); c != 0 {
		return c
	}
	return compareText(a.ID, b.ID)
}

// mostAnomalies is an answer in order, newest first, of at most maxWarnings.
// Those held for a person are all in it, then the active ones, so none is
// pushed out by newer ones that ended.
func mostAnomalies(list []Anomaly, at time.Time) []Anomaly {
	slices.SortFunc(list, newestAnomalyFirst)
	if len(list) <= maxWarnings {
		return list
	}
	rank := func(a Anomaly) int {
		switch {
		case HeldForAPerson(a, at):
			return 0
		case a.Ended == nil:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(list, func(a, b Anomaly) int { return rank(a) - rank(b) })
	n := maxWarnings
	for n < len(list) && rank(list[n]) == 0 {
		n++
	}
	list = list[:n]
	slices.SortFunc(list, newestAnomalyFirst)
	return list
}

// related says whether two objects are one, or one is the other's
// workload or node, or both run on one node: an anomaly on one is a
// second sign for, joins the case of, or is excepted with the other
// (decisions 18 and 19).
func related(a, b firetest.Object) bool {
	switch {
	case a.Kind == b.Kind && a.Namespace == b.Namespace && a.Name == b.Name:
		return true
	case a.Node != "" && a.Node == b.Node:
		return true
	case a.Kind == "Node" && b.Node == a.Name, b.Kind == "Node" && a.Node == b.Name:
		return true
	}
	return profiles.Concerns(a, b, "") || profiles.Concerns(b, a, "") || sameWorkload(a, b)
}

// workloadOf is an object's workload: itself for a workload, a pod's
// controller; nil for none.
func workloadOf(o firetest.Object) *firetest.Object {
	switch o.Kind {
	case "Deployment", "StatefulSet", "DaemonSet":
		return &o
	}
	if o.WorkloadName != "" {
		return &firetest.Object{Kind: o.WorkloadKind, Namespace: o.Namespace, Name: o.WorkloadName}
	}
	return nil
}

// --- In memory ---

// memAnomaly is an anomaly as Memory keeps it, with the verdict's id.
type memAnomaly struct {
	Anomaly
}

func cloneAnomaly(a Anomaly) Anomaly {
	for _, p := range []**time.Time{&a.Ended, &a.ConfirmedAt, &a.DiagnosisStarted} {
		if *p != nil {
			t := **p
			*p = &t
		}
	}
	a.Told = slices.Clone(a.Told)
	a.Points = slices.Clone(a.Points)
	if a.Usual != nil {
		u := *a.Usual
		a.Usual = &u
	}
	if a.Dismissed != nil {
		d := *a.Dismissed
		a.Dismissed = &d
	}
	if a.Verdict != nil {
		v := *a.Verdict
		a.Verdict = &v
	}
	f := a.Finding
	if f.Slope != nil {
		s := *f.Slope
		f.Slope = &s
	}
	if f.Limit != nil {
		l := *f.Limit
		f.Limit = &l
	}
	if f.Arrives != nil {
		s := *f.Arrives
		f.Arrives = &s
	}
	if f.Peers != nil {
		p := *f.Peers
		f.Peers = &p
	}
	if f.Leak != nil {
		l := *f.Leak
		f.Leak = &l
	}
	if f.Together != nil {
		t := *f.Together
		f.Together = &t
	}
	a.Finding = f
	return a
}

// SetVerdict keeps a verdict, as metric_verdicts would, for the tests: an
// anomaly tied to it shows it.
func (m *Memory) SetVerdict(v verdicts.Verdict) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.verdicts == nil {
		m.verdicts = map[string]verdicts.Verdict{}
	}
	m.verdicts[v.ID] = v
}

func (m *Memory) shown(a Anomaly) Anomaly {
	a = cloneAnomaly(a)
	if v, ok := m.verdicts[a.VerdictID]; ok && a.VerdictID != "" {
		a.Verdict = &v
	}
	for i := range a.Told {
		a.Told[i].Name = m.channels[a.Told[i].ChannelID]
	}
	return a
}

func (m *Memory) Anomalies(_ context.Context, q AnomalyQuery) ([]Anomaly, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Anomaly
	for _, a := range m.anomalies {
		if q.keep(a.Anomaly) {
			out = append(out, asOfAnomaly(m.shown(a.Anomaly), q.At))
		}
	}
	return mostAnomalies(out, q.At), nil
}

func (m *Memory) Anomaly(_ context.Context, id string) (Anomaly, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.anomalies {
		if a.ID == id {
			return m.shown(a.Anomaly), true, nil
		}
	}
	return Anomaly{}, false, nil
}

func (m *Memory) EndAnomaly(_ context.Context, id string, at time.Time, reason string) (bool, error) {
	if !endReason(reason) {
		return false, fmt.Errorf("%q is no reason an anomaly ends", reason)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.anomalies {
		a := &m.anomalies[i]
		if a.ID != id {
			continue
		}
		if a.Ended != nil {
			return false, nil
		}
		e := later(at.UTC(), a.Began)
		a.Ended, a.EndedReason = &e, reason
		if e.After(a.Seen) {
			a.Seen = e
		}
		return true, nil
	}
	return false, nil
}

// endReason says whether a reason is one an anomaly ends for.
func endReason(r string) bool {
	return r == AnomalyReturned || r == AnomalyNoData || r == AnomalyAcknowledged || r == AnomalyArrived
}

func (m *Memory) Between(_ context.Context, cluster string, objs []firetest.Object, from, to time.Time) ([]Anomaly, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Anomaly
	for _, a := range m.anomalies {
		if a.Cluster != cluster || a.Began.After(to) || a.Ended != nil && a.Ended.Before(from) {
			continue
		}
		if len(objs) > 0 && !slices.ContainsFunc(objs, func(o firetest.Object) bool { return related(o, a.Object) }) {
			continue
		}
		out = append(out, m.shown(a.Anomaly))
	}
	slices.SortFunc(out, func(a, b Anomaly) int { return a.Began.Compare(b.Began) })
	return out, nil
}

func (m *Memory) OpenAnomalies(_ context.Context, cluster string) ([]Anomaly, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Anomaly
	for _, a := range m.anomalies {
		if a.Cluster == cluster && a.Ended == nil {
			out = append(out, m.shown(a.Anomaly))
		}
	}
	slices.SortFunc(out, func(a, b Anomaly) int { return a.Began.Compare(b.Began) })
	return out, nil
}

func (m *Memory) RaiseAnomaly(_ context.Context, a Anomaly) (Anomaly, bool, error) {
	if a.Kind != AlertKindAnomaly && a.Kind != AlertKindTrend {
		return Anomaly{}, false, fmt.Errorf("%q is no kind of anomaly", a.Kind)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.anomalies {
		if x.Ended == nil && x.Cluster == a.Cluster && x.Kind == a.Kind && x.Check == a.Check && sameObject(x.Object, a.Object) {
			return m.shown(x.Anomaly), false, nil
		}
	}
	if a.ID == "" {
		a.ID = db.NewID()
	}
	a.Began, a.Seen = a.Began.UTC(), later(a.Seen, a.Began).UTC()
	a.Object.Cluster = a.Cluster
	a.PeakRisk = a.Risk.Level
	m.numbers++
	a.Number = m.numbers
	m.anomalies = append(m.anomalies, memAnomaly{cloneAnomaly(a)})
	return m.shown(a), true, nil
}

// update changes one anomaly in place.
func (m *Memory) update(id string, f func(a *Anomaly)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.anomalies {
		if m.anomalies[i].ID == id {
			f(&m.anomalies[i].Anomaly)
			return nil
		}
	}
	return nil
}

func (m *Memory) SawAnomaly(_ context.Context, id string, at time.Time, looks int, f stats.Finding, sentence string) error {
	return m.update(id, func(a *Anomaly) {
		if at.After(a.Seen) {
			a.Seen = at.UTC()
		}
		a.Looks = looks
		a.Finding = sighted(a.Finding, f)
		if sentence != "" {
			a.Sentence = sentence
		}
	})
}

// sighted is a finding as a later look found it: the figures now, the
// profile it was judged against now (an anomaly raised with too little
// history is judged against the profile the next pass makes), its onset,
// check and object as first found. Its kind is as first found too, but
// for a leak: what a later look finds to leak is the leak, and stays it
// (MX-63).
func sighted(was, now stats.Finding) stats.Finding {
	now.Kind, now.Check, now.Object, now.Onset = sightedKind(was.Kind, now.Kind), was.Check, was.Object, was.Onset
	if now.Window.From.IsZero() || was.Window.From.Before(now.Window.From) && !was.Window.From.IsZero() {
		now.Window.From = was.Window.From
	}
	if now.Severity == "" {
		now.Severity = was.Severity
	}
	if now.Profile == "" {
		now.Profile = was.Profile
	}
	return now
}

// sightedKind is an open anomaly's kind once a later look found it.
func sightedKind(was, now string) string {
	if now == stats.FindingLeak {
		return now
	}
	return was
}

func (m *Memory) ConfirmAnomaly(_ context.Context, id string, at time.Time, by string) error {
	return m.update(id, func(a *Anomaly) {
		if a.Confirmed {
			return
		}
		t := at.UTC()
		a.Confirmed, a.ConfirmedAt, a.ConfirmedBy = true, &t, by
	})
}

func (m *Memory) SetAnomalyCase(_ context.Context, id, caseKey string, joined bool) error {
	return m.update(id, func(a *Anomaly) { a.Case, a.CaseJoined = caseKey, joined })
}

func (m *Memory) AnomalyDiagnosed(_ context.Context, id string, at time.Time) error {
	return m.update(id, func(a *Anomaly) {
		if a.DiagnosisStarted == nil {
			t := at.UTC()
			a.DiagnosisStarted = &t
		}
	})
}

func (m *Memory) DiagnosedSince(_ context.Context, cluster, kind, check string, obj firetest.Object, since time.Time) (bool, error) {
	for _, a := range m.MemoryAnomalies() {
		if a.Cluster == cluster && a.Kind == kind && a.Check == check && sameObject(a.Object, obj) && a.DiagnosisStarted != nil && !a.DiagnosisStarted.Before(since) {
			return true, nil
		}
	}
	return false, nil
}

// peakOf is the higher of two risk levels (MX-70); "" is below low.
func peakOf(was, now string) string {
	if now == "" || was != "" && riskRank(was) >= riskRank(now) {
		return was
	}
	return now
}

func (m *Memory) SetAnomalyRisk(_ context.Context, id string, r Risk) error {
	return m.update(id, func(a *Anomaly) {
		a.Risk = r
		a.PeakRisk = peakOf(a.PeakRisk, r.Level)
	})
}

func (m *Memory) KeepAnomalyPoints(_ context.Context, id string, points []metrics.Point, usual *Usual) error {
	if len(points) > MaxSketchPoints {
		return fmt.Errorf("%d points: an anomaly keeps at most %d", len(points), MaxSketchPoints)
	}
	return m.update(id, func(a *Anomaly) {
		a.Points = slices.Clone(points)
		a.Usual = nil
		if usual != nil {
			u := *usual
			a.Usual = &u
		}
	})
}

func (m *Memory) EscalateAnomaly(_ context.Context, id, severity, sentence string) error {
	return m.update(id, func(a *Anomaly) {
		a.Severity, a.Finding.Severity = severity, severity
		if sentence != "" {
			a.Sentence = sentence
		}
	})
}

func (m *Memory) AddAnomalyDeliveries(_ context.Context, id string, list []cards.Delivery) error {
	return m.update(id, func(a *Anomaly) {
		for _, d := range list {
			a.Told = slices.DeleteFunc(a.Told, func(t Told) bool { return t.ChannelID == d.ChannelID })
			a.Told = append(a.Told, Told{ChannelID: d.ChannelID, At: d.At.UTC(), Error: d.Error})
		}
	})
}

func (m *Memory) SetAnomalyVerdict(_ context.Context, id, verdictID string) error {
	return m.update(id, func(a *Anomaly) { a.VerdictID = verdictID })
}

func (m *Memory) EndedSince(_ context.Context, cluster string, since time.Time) ([]Anomaly, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Anomaly
	for _, a := range m.anomalies {
		if a.Cluster == cluster && a.Ended != nil && !a.Ended.Before(since) {
			out = append(out, m.shown(a.Anomaly))
		}
	}
	slices.SortFunc(out, latestEndFirst)
	return out, nil
}

// latestEndFirst orders ended anomalies by their end, the latest first.
func latestEndFirst(a, b Anomaly) int {
	if c := b.Ended.Compare(*a.Ended); c != 0 {
		return c
	}
	return compareText(a.ID, b.ID)
}

// EventAnomalies are the anomalies of a cluster event, the first raised
// first (MX-64): those that keep its ID, the first among them.
func (m *Memory) EventAnomalies(_ context.Context, event string) ([]Anomaly, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Anomaly
	for _, a := range m.anomalies {
		if event != "" && a.Event == event {
			out = append(out, m.shown(a.Anomaly))
		}
	}
	slices.SortFunc(out, func(a, b Anomaly) int { return a.Began.Compare(b.Began) })
	return out, nil
}

func (m *Memory) SetAnomalyEvent(_ context.Context, id, event string) error {
	return m.update(id, func(a *Anomaly) { a.Event = event })
}

func (m *Memory) Abnormal(_ context.Context, cluster string, from, to time.Time) ([]profiles.ObjectSpan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []profiles.ObjectSpan
	for _, f := range m.firings {
		end := later(f.Seen, f.Began)
		if f.Ended != nil {
			end = *f.Ended
		} else if f.Raised && f.HoldsUntil.After(end) {
			end = f.HoldsUntil
		}
		if f.Cluster != cluster || f.Began.After(to) || end.Before(from) {
			continue
		}
		out = append(out, profiles.ObjectSpan{Object: f.Object, Span: stats.Span{From: f.Began, To: end, Reason: stats.SpanEarlyWarning, Ref: f.ID}})
	}
	for _, a := range m.anomalies {
		end := a.Seen
		if a.Ended != nil {
			end = *a.Ended
		}
		if a.Cluster != cluster || !a.Confirmed || a.Dismissed.teaches() || a.Began.After(to) || end.Before(from) {
			continue
		}
		out = append(out, profiles.ObjectSpan{Object: a.Object, Span: stats.Span{From: a.Began, To: later(end, a.Began), Reason: stats.SpanAnomaly, Ref: a.ID}})
	}
	return out, nil
}

// MemoryAnomalies are every anomaly and trend kept, for the tests.
func (m *Memory) MemoryAnomalies() []Anomaly {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Anomaly, len(m.anomalies))
	for i, a := range m.anomalies {
		out[i] = m.shown(a.Anomaly)
	}
	return out
}

// finite is a value a column takes: NaN and infinities are 0.
func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func (m *Memory) LatestExpected(_ context.Context, cluster, check string, obj firetest.Object, since time.Time, exclude string) (Anomaly, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Anomaly
	for i := range m.anomalies {
		a := &m.anomalies[i].Anomaly
		if a.ID == exclude || a.Kind != AlertKindAnomaly || a.Cluster != cluster || a.Check != check || !sameObject(a.Object, obj) ||
			!a.Dismissed.expected() || a.Dismissed.At.Before(since) {
			continue
		}
		if best == nil || a.Dismissed.At.After(best.Dismissed.At) || a.Dismissed.At.Equal(best.Dismissed.At) && a.ID > best.ID {
			best = a
		}
	}
	if best == nil {
		return Anomaly{}, false, nil
	}
	return m.shown(*best), true, nil
}
