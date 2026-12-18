package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- An anomaly's chart with its usual range, and the early warnings
// beside it (Phase 14, MX-45; the owner, December 17, 2026) ---
//
//   - GET /api/v1/observability/anomalies/{alertHistoryId}/chart is the
//     anomaly's or the trend's own series from two hours before its onset
//     to now, past its end (MX-56: what the metric did after it is the
//     first thing asked of one that ended), at most seven days from that
//     start, read from the cluster's store as the person,
//     with the usual range its profile gives (series_profile_id): the 1st
//     to the 99th percentile and the median, the profile's kind and the
//     span of its history. It is apart from the anomaly's own answer, so
//     that the drawer opens with everything else when the store cannot be
//     reached; the usual range and the words are answered then too.
//
// The line and the range are one quantity, in one unit. A profile of a
// workload is of the median across its pods at each 5 minutes, so the line
// is that median. A profile's percentiles of a counter are of its running
// total, which only ever grows and has no usual range: its line is what it
// rose by in the hour before each point, and its range is from 0 to the
// most it rose by in an hour of its history, which is what the test of a
// counter compares (stats.RateAboveHistory). A constant profile's line is
// of the series as it is, the pod furthest from the constant, since the
// median of many pods would hide a break on one.

// The states of an anomaly's chart.
const (
	anomalyChartReady       = "ready"
	anomalyChartEmpty       = "empty"       // the store holds no points for it there
	anomalyChartOff         = "off"         // metrics are off, or no source
	anomalyChartRefused     = "refused"     // what the person may see does not allow it
	anomalyChartUnreachable = "unreachable" // the store could not be asked
)

// What an anomaly's line is of.
const (
	quantityLevel    = "level"
	quantityIncrease = "hourly-increase"
)

// anomalyChart is an anomaly's series over its window, with its usual
// range.
type anomalyChart struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	// Metric is the metric's name, Line what the line is of it in words,
	// Quantity level or hourly-increase, Unit its values' unit ("" when
	// the metric's name does not tell).
	Metric   string        `json:"metric"`
	Line     string        `json:"line"`
	Quantity string        `json:"quantity"`
	Unit     string        `json:"unit,omitempty"`
	Window   anomalyWindow `json:"window"`
	Onset    time.Time     `json:"onset"`
	// Points are [seconds, "value"], as Prometheus writes them.
	Points [][2]any `json:"points"`
	// Usual is the usual range; nil with NoUsual, which says why.
	Usual   *anomalyUsual `json:"usual,omitempty"`
	NoUsual string        `json:"noUsual,omitempty"`
	Limit   *anomalyLimit `json:"limit,omitempty"`
	// Ended is when it ended and EndedReason why (lestrade's reasons),
	// for the chart to mark; none while it holds (MX-56).
	Ended       *time.Time `json:"ended,omitempty"`
	EndedReason string     `json:"endedReason,omitempty"`
	// NoDataSince is the series' last point when the store has none in
	// the window's last lestrade.StaleAfter: the object was scaled to
	// zero, deleted or is no longer scraped (MX-55, MX-56).
	NoDataSince *time.Time `json:"noDataSince,omitempty"`
}

// chartWindow is what an anomaly's chart reads: from two hours before its
// onset to now, past its end (MX-56), at most MaxEvidenceWindow. Longer,
// one that holds keeps the last seven days to now, as before; one that
// ended keeps its start and runs on to seven days after it, or, ended
// later than that, the seven days to its end.
func chartWindow(onset time.Time, ended *time.Time, now time.Time) (time.Time, time.Time) {
	from, to := onset.Add(-casework.EvidenceBefore), now
	if onset.IsZero() || from.After(to) {
		from = to.Add(-casework.EvidenceBefore)
	}
	if to.Sub(from) <= casework.MaxEvidenceWindow {
		return from, to
	}
	switch {
	case ended == nil:
		return to.Add(-casework.MaxEvidenceWindow), to
	case ended.Sub(from) <= casework.MaxEvidenceWindow:
		return from, from.Add(casework.MaxEvidenceWindow)
	}
	return ended.Add(-casework.MaxEvidenceWindow), *ended
}

// anomalyUsual is a profile's usual range, and the history it is from.
type anomalyUsual struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
	// Median is nil for a counter's hourly increase, whose profile keeps
	// none.
	Median *float64 `json:"median,omitempty"`
	// Kind is the profile's (oscillating), Words the kind in words and the
	// span of its history ("oscillating, from 14 days").
	Kind         string    `json:"kind"`
	Words        string    `json:"words"`
	HistoryStart time.Time `json:"historyStart"`
	HistoryEnd   time.Time `json:"historyEnd"`
}

// getAnomalyChart answers an anomaly's or a trend's chart to whoever may
// see it.
func (s *Server) getAnomalyChart(w http.ResponseWriter, r *http.Request) {
	a, _, ok := s.observedRow(w, r)
	if !ok {
		return
	}
	writeAnswer(w, r, s.anomalyChart(r, a))
}

// anomalyChart builds the chart: what is kept first (the profile, the
// limit, the words), then the series, as the person.
func (s *Server) anomalyChart(r *http.Request, a lestrade.Anomaly) anomalyChart {
	f := a.Finding
	onset := f.Onset
	if onset.IsZero() {
		onset = a.Began
	}
	now := s.opts.Now().UTC().Truncate(time.Second)
	var ended *time.Time
	if a.Ended != nil && !a.Ended.After(now) {
		e := a.Ended.UTC()
		ended = &e
	}
	from, to := chartWindow(onset, ended, now)
	out := anomalyChart{State: anomalyChartEmpty, Metric: f.Metric, Unit: unitOfMetric(f.Metric), Quantity: quantityLevel, Window: anomalyWindow{From: from, To: to}, Onset: onset, Points: [][2]any{}}
	if ended != nil {
		out.Ended, out.EndedReason = ended, firstOf(a.EndedReason, lestrade.AnomalyReturned)
	}
	check := firstOf(a.Check, f.Check)
	item, known := profiles.ItemOf(check)
	if known {
		out.Unit = item.Unit
	}
	if f.Limit != nil {
		out.Limit = &anomalyLimit{Value: f.Limit.Value, Text: firstOf(f.Limit.Text, item.LimitText)}
	}
	p, err := s.profileOf(r.Context(), a)
	counter := known && item.Counter || !known && strings.HasSuffix(f.Metric, "_total")
	constant := f.Kind == stats.FindingConstantBreak
	if p != nil {
		counter, constant = p.Counter, p.Constant != nil
	}
	if counter && !constant {
		out.Quantity = quantityIncrease
	}
	out.Usual, out.NoUsual = usualRange(p, err)
	// The limit of a counter's total says nothing of its hourly increase.
	if out.Quantity == quantityIncrease {
		out.Limit = nil
	}
	query, line, err := chartQuery(a, counter, constant)
	out.Line = line
	if err != nil {
		out.Message = err.Error()
		return out
	}
	q, state, why := s.personQuerier(r, a.Cluster)
	if q == nil {
		out.State, out.Message = state, why
		return out
	}
	read := metrics.Range{Start: from, End: to, Step: profiles.Step}
	if out.Quantity == quantityIncrease {
		// An hour more, so that the first point has its hour.
		read.Start = from.Add(-time.Hour)
	}
	res, err := q.QueryRange(r.Context(), query, read)
	if err != nil {
		out.State, out.Message = anomalyChartUnreachable, "The cluster's metrics could not be read: "+err.Error()
		return out
	}
	var points []metrics.Point
	if len(res.Series) > 0 {
		points = res.Series[0].Points
	}
	if out.Quantity == quantityIncrease {
		points = stats.HourlyIncrease(points, profiles.Step)
	}
	for _, pt := range points {
		if !pt.T.Before(from) {
			out.Points = append(out.Points, [2]any{pt.T.Unix(), strconv.FormatFloat(pt.V, 'g', -1, 64)})
		}
	}
	if len(out.Points) == 0 {
		out.Message = "The store holds no points of it in this window, or none you may see."
		return out
	}
	// The window runs to now: a line that stops well before it is of an
	// object that sends nothing now (MX-55), which the chart says.
	if last := points[len(points)-1].T; to.Equal(now) && now.Sub(last) > lestrade.StaleAfter {
		l := last.UTC()
		out.NoDataSince = &l
	}
	out.State = anomalyChartReady
	return out
}

// chartQuery is the series an anomaly's chart draws, as its profile was
// worked out: each raw series over 5 minutes (its average, a counter's
// highest), then the median across the pods; for a constant's break, the
// pod furthest from the constant. Line says which, in words.
func chartQuery(a lestrade.Anomaly, counter, constant bool) (query, line string, err error) {
	if a.Finding.Query == "" {
		return "", "", errors.New("the finding names no series to draw")
	}
	fn := "avg_over_time"
	if counter {
		fn = "max_over_time"
	}
	q, err := profiles.Over(a.Finding.Query, fn, profiles.Step)
	if err != nil {
		return "", "", err
	}
	pods := false
	switch a.Object.Kind {
	case "Deployment", "StatefulSet", "DaemonSet":
		pods = true
	}
	switch {
	case constant && a.Finding.Value < a.Finding.Baseline:
		query, line = "min("+q+")", "the lowest of its pods"
	case constant:
		query, line = "max("+q+")", "the highest of its pods"
	default:
		query, line = "quantile(0.5, "+q+")", "the median across its pods"
	}
	if !pods {
		line = a.Object.Name
	}
	if counter && !constant {
		line = "increase in an hour, " + line
	}
	return query, line, nil
}

// usualRange is what a profile says is usual, or why there is no range.
func usualRange(p *stats.Profile, err error) (*anomalyUsual, string) {
	switch {
	case err != nil:
		return nil, "Its profile could not be read: " + err.Error() + "."
	case p == nil:
		return nil, "Its profile is no longer kept, so there is no usual range to show."
	case p.Kind == stats.ProfileTooLittleHistory:
		return nil, fmt.Sprintf("Too little history for a usual range: %s.", historySpan(*p))
	}
	u := &anomalyUsual{Kind: p.Kind, Words: profileWords(p.Kind) + ", from " + historySpan(*p), HistoryStart: p.HistoryStart, HistoryEnd: p.HistoryEnd}
	switch {
	case p.Constant != nil:
		c := *p.Constant
		u.Low, u.High, u.Median = c, c, &c
	case p.Counter:
		u.Low, u.High = 0, p.MaxHourlyIncrease
	default:
		m := p.Median
		u.Low, u.High, u.Median = p.Low, p.High, &m
	}
	return u, ""
}

// unitOfMetric is the unit a metric's name tells, for one the catalogue
// does not have; "" when it tells none.
func unitOfMetric(metric string) string {
	name, total := strings.CutSuffix(metric, "_total")
	switch {
	case strings.HasSuffix(name, "_bytes"):
		return metrics.UnitBytes
	case strings.HasSuffix(name, "_seconds"):
		return metrics.UnitSeconds
	case strings.HasSuffix(name, "_ratio"):
		return metrics.UnitRatio
	case total:
		return metrics.UnitCount
	}
	return ""
}

// historySpan is the span of a profile's history, what was left out of it
// counted out: "14 days", "5 hours".
func historySpan(p stats.Profile) string {
	d := max(0, p.HistoryEnd.Sub(p.HistoryStart)-p.Excluded)
	switch h := int(d.Round(time.Hour) / time.Hour); {
	case h >= 48:
		return fmt.Sprintf("%d days", (h+12)/24)
	case h == 1:
		return "1 hour"
	case h >= 1:
		return fmt.Sprintf("%d hours", h)
	}
	return fmt.Sprintf("%d minutes", int(d/time.Minute))
}

// profileWords are a profile's kind in words.
func profileWords(kind string) string { return strings.ReplaceAll(kind, "-", " ") }

// profileOf is the profile an anomaly left, by its series_profile_id; nil
// when it is gone or none is kept.
func (s *Server) profileOf(ctx context.Context, a lestrade.Anomaly) (*stats.Profile, error) {
	reader := s.opts.Observations.Profiles
	if reader == nil || a.ProfileID == "" {
		return nil, nil
	}
	objs := []firetest.Object{a.Object}
	if a.Object.WorkloadName != "" && a.Object.WorkloadKind != "" {
		objs = append(objs, firetest.Object{Cluster: a.Cluster, Kind: a.Object.WorkloadKind, Namespace: a.Object.Namespace, Name: a.Object.WorkloadName})
	}
	for _, o := range objs {
		list, err := reader.Of(ctx, a.Cluster, o)
		if err != nil {
			return nil, err
		}
		if i := slices.IndexFunc(list, func(p stats.Profile) bool { return p.ID == a.ProfileID }); i >= 0 {
			return &list[i], nil
		}
	}
	return nil, nil
}

// personQuerier asks a cluster's store as the request's person, every
// query narrowed to what they may see; nil with the chart's state and why
// when it cannot.
func (s *Server) personQuerier(r *http.Request, cluster string) (firetest.Querier, string, string) {
	m := s.opts.Metrics
	if m == nil {
		return nil, anomalyChartOff, "This console reads no metrics."
	}
	if !m.Enabled() {
		return nil, anomalyChartOff, metrics.ErrDisabled.Error()
	}
	src, _, err := m.Effective(r.Context(), cluster)
	if err != nil {
		return nil, anomalyChartUnreachable, "The cluster's metrics source cannot be read: " + err.Error()
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		return nil, anomalyChartOff, metrics.ErrNoSource.Error()
	}
	sc, err := s.metricsScoper(r, cluster)
	if err != nil {
		if mr, ok := metricsRefusalOf(err); ok {
			return nil, anomalyChartRefused, mr.Message
		}
		return nil, anomalyChartRefused, err.Error()
	}
	client, err := m.ClientFor(r.Context(), src, s.running(cluster).cfg)
	if err != nil {
		return nil, anomalyChartUnreachable, err.Error()
	}
	return firetest.Bind(client, sc), "", ""
}

// besideWarning is an early warning beside an anomaly, as its drawer lists
// it: its page has the rest.
type besideWarning struct {
	Number         int64      `json:"number,omitempty"`
	EarlyWarningID string     `json:"earlyWarningId"`
	Title          string     `json:"title"`
	Check          string     `json:"check"`
	Sentence       string     `json:"sentence"`
	Severity       string     `json:"severity"`
	Object         string     `json:"object"`
	Objects        int        `json:"objects"`
	Began          time.Time  `json:"began"`
	Ended          *time.Time `json:"ended,omitempty"`
	State          string     `json:"state"`
}

// maxBeside bounds the list; the newest are kept.
const maxBeside = 20

// warningsBeside are the early warnings raised on an anomaly's object, its
// workload or its node around it (lestrade.Beside): only those the person
// may see, by an object they may see.
func (s *Server) warningsBeside(r *http.Request, a lestrade.Anomaly, now time.Time) ([]besideWarning, error) {
	out := []besideWarning{}
	if s.opts.Anomalies == nil {
		return out, nil
	}
	list, err := s.opts.Anomalies.Warnings(r.Context(), lestrade.Beside(a, now))
	if err != nil || len(list) == 0 {
		return out, err
	}
	sc := s.scopeOf(r, a.Cluster, namespacesOf(list))
	for _, wn := range list {
		row, ok := sc.anomaly(wn, now)
		if !ok {
			continue
		}
		on := slices.DeleteFunc(wn.On(a.Object), func(f lestrade.Firing) bool { return !sc.seesObject(f.Object) })
		if len(on) == 0 {
			continue
		}
		o := on[0].Object
		name := o.Kind + " " + o.Name
		if o.Namespace != "" && o.Kind != "Node" {
			name = o.Kind + " " + o.Namespace + "/" + o.Name
		}
		out = append(out, besideWarning{Number: row.Number, EarlyWarningID: row.EarlyWarningID, Title: row.Title, Check: row.Check, Sentence: row.Sentence, Severity: row.Severity,
			Object: name, Objects: len(row.Objects), Began: row.Began, Ended: row.Ended, State: row.State})
		if len(out) == maxBeside {
			break
		}
	}
	return out, nil
}
