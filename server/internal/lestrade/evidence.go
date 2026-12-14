package lestrade

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/prometheus/prometheus/model/labels"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- The case's snapshot (MX-28, decisions 24 and 25) ---
//
// When Lestrade opens or joins a case for an early warning, a trend or an
// anomaly, the case keeps a snapshot of what fired, taken as the console:
// from 2 hours before the onset (20 minutes for an early warning) to the
// moment taken. Part E keeps it (Evidence.Snapshot); this says what to
// draw, as the catalogue or the finding writes it, never narrowed.

// The snapshot's windows before the onset, and its longest window.
const (
	snapshotBefore        = 2 * time.Hour
	snapshotBeforeWarning = 20 * time.Minute
	snapshotLongest       = 7 * 24 * time.Hour
	snapshotPoints        = 299
)

// snapshot takes charts into a case as the console; nothing without the
// evidence's keeper or a store.
func (w *Watch) snapshot(ctx context.Context, cluster, caseKey string, charts []casework.EvidenceChartInput) {
	if w.o.Evidence == nil || caseKey == "" || len(charts) == 0 {
		return
	}
	q, _, err := w.querier(ctx, cluster)
	if err != nil {
		w.o.Logger.Debug("a case's snapshot cannot be taken: its store cannot be asked", "case", caseKey, "err", err)
		return
	}
	if err := w.o.Evidence.Snapshot(ctx, q, caseKey, charts); err != nil {
		w.o.Logger.Warn("a case's snapshot could not be taken", "case", caseKey, "err", err)
	}
}

// snapshotWindow is a snapshot's window and step for a store that scrapes
// every scrape: from before the onset to now, at most a week, at most 300
// points a line.
func snapshotWindow(onset, now time.Time, before, scrape time.Duration) (time.Time, time.Time, time.Duration) {
	from := onset.Add(-before)
	if now.Sub(from) > snapshotLongest {
		from = now.Add(-snapshotLongest)
	}
	if !now.After(from) {
		from = now.Add(-before)
	}
	step := max(scrape, (now.Sub(from) / snapshotPoints).Round(time.Second), time.Second)
	return from, now, step
}

// findingCharts are an anomaly's or a trend's chart: its series as the
// finding writes it, one line for each of its pods, and its limit.
func findingCharts(a *Anomaly, x *found, reason string, scrape time.Duration, now time.Time) []casework.EvidenceChartInput {
	f := a.Finding
	if f.Query == "" {
		return nil
	}
	by := ""
	if x != nil && x.subj != nil && x.subj.by == profiles.ByPod {
		by = "pod"
	}
	title, unit := f.Metric, metrics.UnitCount
	if x != nil && x.subj != nil {
		title = firstNonEmpty(x.subj.title, title)
		unit = firstNonEmpty(x.subj.unit, unit)
	}
	chart := metrics.Chart{Key: f.Check, Title: title, Subtitle: f.Detail, Unit: unit,
		Lines: []metrics.Line{{Key: "use", Name: firstNonEmpty(f.Metric, title), Role: metrics.RoleUse, Query: f.Query, By: by, Main: true}}}
	if x != nil && x.subj != nil && x.subj.item != nil && x.subj.item.LimitQuery != "" {
		it := *x.subj.item
		lq := profiles.ObjectQuery(profiles.Item{Query: it.LimitQuery, By: it.By}, a.Object, "")
		chart.Lines = append(chart.Lines, metrics.Line{Key: "limit", Name: firstNonEmpty(it.LimitText, "limit"), Role: metrics.RoleLimit, Query: "max(" + lq + ")"})
	}
	onset := f.Onset
	if onset.IsZero() {
		onset = a.Began
	}
	from, to, step := snapshotWindow(onset, now, snapshotBefore, scrape)
	return []casework.EvidenceChartInput{{Cluster: a.Cluster, Chart: chart, Object: a.Object, From: from, To: to, Step: step, Reason: reason,
		AlertHistoryID: a.ID, By: RaisedBy}}
}

// warningCharts are an early warning's chart: the signature's metric on
// the warning's objects, or its condition, from 20 minutes before its
// first firing.
func warningCharts(cluster string, ver signatures.Version, members []Firing, began, now time.Time) []casework.EvidenceChartInput {
	if len(members) == 0 {
		return nil
	}
	query, by := ver.Condition, ""
	if ver.Metric != "" {
		sel, _, err := metricSelector(ver.Metric, "")
		if err != nil {
			return nil
		}
		query, by = withObjects(sel, members)
	}
	if strings.TrimSpace(query) == "" {
		return nil
	}
	title := firstNonEmpty(ver.Title, ver.Check, ver.Metric)
	chart := metrics.Chart{Key: ver.Check, Title: title, Unit: metrics.UnitCount,
		Lines: []metrics.Line{{Key: "use", Name: firstNonEmpty(ver.Metric, "condition"), Role: metrics.RoleUse, Query: query, By: by, Main: true}}}
	from, to, step := snapshotWindow(began, now, snapshotBeforeWarning, 30*time.Second)
	return []casework.EvidenceChartInput{{Cluster: cluster, Chart: chart, Object: members[0].Object, From: from, To: to, Step: step,
		Reason: casework.EvidenceEarlyWarning, AlertHistoryID: members[0].ID, By: RaisedBy}}
}

// withObjects narrows a selector to a warning's pods, by name, one line a
// pod; a warning on nodes keeps the selector.
func withObjects(sel string, members []Firing) (string, string) {
	var pods []string
	ns := ""
	for _, f := range members {
		if f.Object.Kind != "Pod" {
			return sel, ""
		}
		if ns != "" && f.Object.Namespace != ns {
			return sel, "pod"
		}
		ns = f.Object.Namespace
		pods = append(pods, f.Object.Name)
	}
	ms := []string{labels.MustNewMatcher(labels.MatchEqual, "namespace", ns).String(), profiles.OneOf("pod", pods)}
	if i := strings.IndexByte(sel, '{'); i >= 0 {
		return fmt.Sprintf("%s, %s}", strings.TrimSuffix(sel, "}"), strings.Join(ms, ", ")), "pod"
	}
	return fmt.Sprintf("%s{%s}", sel, strings.Join(ms, ", ")), "pod"
}
