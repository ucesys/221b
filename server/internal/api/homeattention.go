package api

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/timeline"
	"github.com/ucesys/221b/server/internal/views"
)

// The home page's dashboard (MX-59, the owner, December 18, 2026): what
// needs attention across the clusters, for the person looking, in the one
// answer of GET /api/v1/home?attention=1. Each section is read from its
// own domain as its page reads it, with the same rights, and counted here:
//
//   - alerts: what Observability › Alerts has firing now, Kubernetes' not
//     acknowledged and the clusters' own, the errors first;
//   - anomalies: the anomalies and trends that need attention, by risk;
//     warnings, the early warnings that do;
//   - cases: the cases pending, as the Inbox counts them, with how many are
//     the person's own; proposals, the proposed changes they may approve
//     now;
//   - changes: what the Timeline calls changes, on every cluster, over its
//     own default window (the last 6 hours);
//   - spend: what the agents and the jobs spent today.
//
// A section the person may not see is left out. One whose source is not
// part of the console, or not set up, says so (state off) instead of
// counting nothing, and one that could not be read says why (state
// failed). Each has its count and at most homeTop items. The sections are
// read at once, each cluster's at once within them, so the answer takes
// about as long as its slowest source: the alerts of the clusters' own
// Prometheus and the changes kube-state-metrics shows, one query each per
// cluster with a metrics source.

// homeTop is how many items a section lists; its count says how many there
// are, and its page lists them all.
const homeTop = 5

// homeChangesWindow is how far back the changes go: the Timeline's own
// window, so that its link shows the same lines.
const homeChangesWindow = 6 * time.Hour

// The states of a section.
const (
	homeReady  = "ready"
	homeOff    = "off"
	homeFailed = "failed"
)

// homeAttention is the dashboard's answer; a section left out is one the
// person may not see.
type homeAttention struct {
	Alerts    homeSection  `json:"alerts"`
	Anomalies homeSection  `json:"anomalies"`
	Warnings  homeSection  `json:"warnings"`
	Cases     *homeSection `json:"cases,omitempty"`
	Proposals *homeSection `json:"proposals,omitempty"`
	Changes   homeSection  `json:"changes"`
	Spend     *homeSpend   `json:"spend,omitempty"`
}

// homeSection is one section: its count, the count by tone, risk or whose
// (By), and its first items.
type homeSection struct {
	State string `json:"state"`
	// Message says why a section is off, or what could not be read.
	Message string         `json:"message,omitempty"`
	Count   int            `json:"count"`
	By      map[string]int `json:"by,omitempty"`
	Items   []homeItem     `json:"items"`
	// Cut are the clusters, or the parts of them, that could not be read:
	// what they would add is not known, and is not none.
	Cut []string `json:"cut,omitempty"`
}

// homeItem is one line of a section.
type homeItem struct {
	Cluster     string `json:"cluster"`
	ClusterName string `json:"clusterName,omitempty"`
	// ID is what opens it: an anomaly's or a warning's alert_history_id, a
	// proposed change's id, an alert's key.
	ID string `json:"id,omitempty"`
	// Ref is what people call it: A-12, C-7, PC-3.
	Ref string `json:"ref,omitempty"`
	// Number is a case's.
	Number int `json:"number,omitempty"`
	// Type is an anomaly's (anomaly, trend, early-warning) or an alert's
	// source (kubernetes, prometheus).
	Type string `json:"type,omitempty"`
	// Tone is err or warn; Level a risk (high, medium, low) or a case's
	// priority (P1).
	Tone   string `json:"tone,omitempty"`
	Level  string `json:"level,omitempty"`
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
	// Object is what it is about, which opens over the page; Objects how
	// many it is about, where more than one.
	Object  *homeObject `json:"object,omitempty"`
	Objects int         `json:"objects,omitempty"`
	At      *time.Time  `json:"at,omitempty"`
	// Link is where its record opens, where it has one of its own (a
	// change's).
	Link string `json:"link,omitempty"`
	// Mine is a case assigned to the person.
	Mine bool `json:"mine,omitempty"`
	// Past is an anomaly that ended and still needs attention, rated high,
	// until a person dismisses it (MX-70); an anomaly's or a warning's
	// item that is not past holds now.
	Past bool `json:"past,omitempty"`
}

// homeObject is an object an item is about.
type homeObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// homeSpend is today's spend: the agents' for a SuperAdmin, who sees it on
// Administration › AI › Limits, and the jobs' for who sees AIOps › Jobs.
type homeSpend struct {
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
	// Day is the day counted, in UTC, as the ledger counts it.
	Day     string   `json:"day"`
	AIUSD   *float64 `json:"aiUSD,omitempty"`
	AIAsked int      `json:"aiAsked,omitempty"`
	JobsUSD *float64 `json:"jobsUSD,omitempty"`
	// Jobs is how many jobs spent anything today.
	Jobs int `json:"jobs,omitempty"`
}

func readySection() homeSection { return homeSection{State: homeReady, Items: []homeItem{}} }

func offSection(why string) homeSection {
	return homeSection{State: homeOff, Message: why, Items: []homeItem{}}
}

// top keeps a section's first items, its count all of them.
func (h *homeSection) top(items []homeItem) {
	h.Count = len(items)
	// An empty list, not null: the page reads its length.
	h.Items = append([]homeItem{}, items[:min(len(items), homeTop)]...)
}

func (h *homeSection) add(by string) {
	if h.By == nil {
		h.By = map[string]int{}
	}
	h.By[by]++
}

// attention reads every section at once.
func (s *Server) attention(r *http.Request) homeAttention {
	ids := s.clusterIDs()
	names := map[string]string{}
	for _, id := range ids {
		names[id] = s.alertClusterName(id)
	}
	var out homeAttention
	var wg sync.WaitGroup
	run := func(f func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f()
		}()
	}
	run(func() { out.Alerts = s.homeAlerts(r, ids) })
	run(func() { out.Anomalies, out.Warnings = s.homeAnomalies(r, ids) })
	run(func() { out.Cases = s.homeCases(r) })
	run(func() { out.Proposals = s.homeProposals(r) })
	run(func() { out.Changes = s.homeChanges(r, ids) })
	run(func() { out.Spend = s.homeSpend(r) })
	wg.Wait()
	for _, sec := range []*homeSection{&out.Alerts, &out.Anomalies, &out.Warnings, out.Cases, out.Proposals, &out.Changes} {
		if sec == nil {
			continue
		}
		// The name the cluster has now, as the strip says it: a case
		// keeps the one it was opened with, or its id.
		for i := range sec.Items {
			if it := &sec.Items[i]; it.Cluster != "" {
				it.ClusterName = cmp.Or(names[it.Cluster], it.ClusterName, it.Cluster)
			}
		}
	}
	return out
}

// homeAlerts is what Observability › Alerts has firing now on every
// cluster, as the person sees it there: Kubernetes' alerts that are on and
// not acknowledged, and the alerting rules of the clusters' own Prometheus
// that fire, the errors first, then the newest.
func (s *Server) homeAlerts(r *http.Request, ids []string) homeSection {
	out := readySection()
	now := s.opts.Now().UTC()
	var open map[string][]alerthistory.Alert
	if s.opts.AlertHistory != nil && len(ids) > 0 {
		// When each began; the alerts themselves are the clusters'.
		open, _ = s.historyAt(r.Context(), ids, now)
	}
	parts := make([][]homeItem, len(ids))
	cut := make([]string, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var names []string
			for _, a := range open[id] {
				if a.Namespace != "" {
					names = append(names, a.Namespace)
				}
			}
			sc := s.scopeOf(r, id, names)
			if sc.cluster.Error != "" {
				cut[i] = sc.cluster.ID + ": " + sc.cluster.Error
			}
			if !sc.shown {
				return
			}
			own := s.ownAlerts(r, id, nil)
			if st := own.state; st != nil && (st.State == OwnFailed || st.State == OwnRefused) && cut[i] == "" {
				cut[i] = id + ": " + st.Message
			}
			for _, e := range slices.Concat(own.then, sc.current(open[id])) {
				if it, ok := firingItem(e); ok {
					parts[i] = append(parts[i], it)
				}
			}
		}()
	}
	wg.Wait()
	items := slices.Concat(parts...)
	out.Cut = slices.DeleteFunc(cut, func(c string) bool { return c == "" })
	for _, it := range items {
		out.add(it.Tone)
	}
	slices.SortStableFunc(items, func(a, b homeItem) int {
		if a.Tone != b.Tone {
			if a.Tone == "err" {
				return -1
			}
			return 1
		}
		return newestFirst(a.At, b.At)
	})
	out.top(items)
	return out
}

// firingItem is an alert as the home page lists it; false for one that is
// not on (recovered) or that someone acknowledged.
func firingItem(e alertEntry) (homeItem, bool) {
	it := homeItem{Cluster: e.Cluster, ID: e.Key, Text: e.Reason, Detail: clipText(e.Message, 160), At: e.Began}
	if e.Name != "" && e.ObjectKind != "" {
		it.Object = &homeObject{Kind: e.ObjectKind, Namespace: e.Namespace, Name: e.Name}
	}
	if e.Kind == clusteralerts.Kind {
		it.Type, it.Tone = "prometheus", "warn"
		if e.Severity == clusteralerts.SeverityError {
			it.Tone = "err"
		}
		return it, true
	}
	rank := views.AlertRank(e.Severity)
	if rank == 0 {
		return it, false
	}
	var row struct {
		Ack json.RawMessage `json:"ack"`
	}
	if json.Unmarshal(e.Row, &row) == nil && len(row.Ack) > 0 && string(row.Ack) != "null" {
		return it, false
	}
	it.Type, it.Tone = "kubernetes", "warn"
	if rank > 1 {
		it.Tone = "err"
	}
	return it, true
}

// newestFirst orders two moments, newest first and none last.
func newestFirst(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return b.Compare(*a)
}

// homeAnomalies are the anomalies and trends that need attention, those
// that hold first and then by risk, and the early warnings that do, as
// Observability › Anomalies lists them by default (confirmed, not
// dismissed, and the past ones rated high that no person dismissed).
func (s *Server) homeAnomalies(r *http.Request, ids []string) (homeSection, homeSection) {
	if s.opts.Anomalies == nil && s.opts.Observations.Anomalies == nil {
		off := offSection("This console keeps no anomalies.")
		return off, off
	}
	anomalies, warnings := readySection(), readySection()
	read, err := s.anomalyRows(r, ids, anomalyAsk{At: s.opts.Now().UTC()})
	if err != nil {
		failed := homeSection{State: homeFailed, Message: "The early warnings cannot be read: " + err.Error(), Items: []homeItem{}}
		return failed, failed
	}
	if read.unread != "" {
		anomalies.State, anomalies.Message = homeFailed, read.unread
	}
	var cut []string
	for _, c := range read.clusters {
		if c.Error != "" {
			cut = append(cut, c.ID+": "+c.Error)
		}
	}
	anomalies.Cut, warnings.Cut = cut, cut
	var found, warned []homeItem
	for _, row := range read.rows {
		if !row.NeedsAttention {
			continue
		}
		it := anomalyItem(row)
		switch row.Type {
		case lestrade.AlertKindAnomaly, lestrade.AlertKindTrend:
			found = append(found, it)
			anomalies.add(cmp.Or(it.Level, "none"))
		case anomalyEarlyWarning:
			warned = append(warned, it)
			warnings.add(it.Tone)
		}
	}
	// Those that hold first, then those past that wait for a person's
	// dismissal, as the page's Needs attention lists them (MX-70); within
	// each the highest risk first, then the newest, as the page sorts by
	// Risk.
	slices.SortStableFunc(found, func(a, b homeItem) int {
		if a.Past != b.Past {
			if a.Past {
				return 1
			}
			return -1
		}
		if c := cmp.Compare(riskOrder(b.Level), riskOrder(a.Level)); c != 0 {
			return c
		}
		return newestFirst(a.At, b.At)
	})
	anomalies.top(found)
	warnings.top(warned)
	// Nothing found where nothing is watched is not "nothing needs
	// attention": the section says what is not set up.
	if len(found)+len(warned) == 0 && anomalies.State == homeReady && len(cut) == 0 {
		if why := s.noMetrics(r.Context(), ids); why != "" {
			off := offSection(why)
			return off, off
		}
	}
	return anomalies, warnings
}

func riskOrder(level string) int {
	switch level {
	case lestrade.RiskHigh:
		return 3
	case lestrade.RiskMedium:
		return 2
	case lestrade.RiskLow:
		return 1
	}
	return 0
}

// anomalyItem is a row of Anomalies as the home page lists it: its
// object, or its workload where its objects share one.
func anomalyItem(row anomalyRow) homeItem {
	began := row.Began
	// The id the Anomalies page opens the row at, as its rowId says it.
	it := homeItem{Cluster: row.Cluster, ID: cmp.Or(row.EarlyWarningID, row.AnomalyID), Type: row.Type, Text: row.Sentence, At: &began, Tone: "warn", Past: !row.Active}
	if row.Number > 0 {
		it.Ref = "A-" + strconv.FormatInt(row.Number, 10)
	}
	if row.Severity == "error" {
		it.Tone = "err"
	}
	if row.Risk != nil {
		it.Level = row.Risk.Level
	}
	switch {
	case len(row.Objects) == 1:
		o := row.Objects[0]
		it.Object = &homeObject{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}
	case row.Workload != nil:
		it.Object = &homeObject{Kind: row.Workload.Kind, Namespace: row.Workload.Namespace, Name: row.Workload.Name}
		it.Objects = len(row.Objects)
	default:
		it.Objects = len(row.Objects)
	}
	// The whole cluster is no object that opens.
	if it.Object != nil && (it.Object.Kind == "Cluster" || it.Object.Name == "") {
		it.Object = nil
	}
	return it
}

// noMetrics says why nothing watches for anomalies: the console reads no
// metrics, or no cluster has a metrics source; "" when one has.
func (s *Server) noMetrics(ctx context.Context, ids []string) string {
	m := s.opts.Metrics
	switch {
	case m == nil:
		return "This console reads no metrics, so nothing watches for anomalies."
	case !m.Enabled():
		return "Metrics are off, so nothing watches for anomalies: " + metrics.ErrDisabled.Error() + "."
	}
	for _, id := range ids {
		if src, _, err := m.Effective(ctx, id); err != nil || src.Kind != metrics.KindNone && src.Kind != "" {
			return ""
		}
	}
	return "No cluster has a metrics source yet, so nothing watches for anomalies: set one on Administration › Observability."
}

// homeCases are the cases pending, as the Inbox counts them for the
// person, in its order (the highest priority first, then the longest
// waiting), with how many are assigned to them; nil for whoever does not
// read the cases.
func (s *Server) homeCases(r *http.Request) *homeSection {
	c, ok := s.caseworkCaller(r)
	if !ok || !c.MayRead() {
		return nil
	}
	if s.opts.Casework == nil {
		off := offSection("Cases are not part of this console.")
		return &off
	}
	out := readySection()
	list, err := s.opts.Casework.List(r.Context(), c, casework.Filter{Pending: true})
	if err != nil {
		out.State, out.Message = homeFailed, "The cases cannot be read: "+err.Error()
		return &out
	}
	me := c.Key()
	items := make([]homeItem, 0, len(list))
	for _, b := range list {
		since := b.Since
		if b.WaitingSince != nil {
			since = *b.WaitingSince
		}
		it := homeItem{Cluster: b.Cluster, ClusterName: b.ClusterName, Number: b.Number, Ref: b.ID, Text: b.Title, Level: "P" + strconv.Itoa(b.Priority), At: &since,
			Mine: b.Assignee != nil && b.Assignee.ID == me}
		if b.Object != nil && b.Object.Name != "" {
			it.Object = &homeObject{Kind: b.Object.Kind, Namespace: b.Object.Namespace, Name: b.Object.Name}
		}
		if it.Mine {
			out.add("mine")
		}
		items = append(items, it)
	}
	out.top(items)
	return &out
}

// homeProposals are the proposed changes waiting that the person may
// approve now, newest first; nil for whoever may not approve them.
func (s *Server) homeProposals(r *http.Request) *homeSection {
	if !s.mayApproveCards(r) {
		return nil
	}
	if s.opts.Cards == nil {
		off := offSection("Proposed changes are not part of this console.")
		return &off
	}
	out := readySection()
	list, err := s.opts.Cards.List(r.Context(), cards.Filter{State: cards.Queued})
	if err != nil {
		out.State, out.Message = homeFailed, "The proposed changes cannot be read: "+err.Error()
		return &out
	}
	var items []homeItem
	for _, c := range list {
		v := s.viewProposalWith(r, c, nil)
		if !v.CanApprove {
			continue
		}
		created := c.Created
		items = append(items, homeItem{Cluster: c.Cluster, ClusterName: v.ClusterName, ID: c.ID, Ref: c.ID, Text: c.Title, Detail: v.AgentName, At: &created})
	}
	slices.SortStableFunc(items, func(a, b homeItem) int { return newestFirst(a.At, b.At) })
	out.top(items)
	return &out
}

// homeChanger is what reads a cluster's changes alone (timeline.Service).
type homeChanger interface {
	Changes(ctx context.Context, v timeline.Viewer, cluster string, from, to time.Time) ([]timeline.Event, []string, error)
}

// homeChanges are the changes of every cluster in the Timeline's window,
// as the person sees each cluster's Timeline with Show changes, newest
// first.
func (s *Server) homeChanges(r *http.Request, ids []string) homeSection {
	var ch homeChanger
	if s.opts.Timeline != nil {
		ch, _ = s.opts.Timeline.Builder.(homeChanger)
	}
	if ch == nil {
		return offSection("This console builds no timeline.")
	}
	out := readySection()
	now := s.opts.Now().UTC().Truncate(time.Second)
	parts := make([][]homeItem, len(ids))
	cut := make([][]string, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, why, _, err := s.timelineViewer(r, id)
			if err != nil {
				cut[i] = []string{id + ": " + err.Error()}
				return
			}
			events, missed, err := ch.Changes(r.Context(), v, id, now.Add(-homeChangesWindow), now)
			if err != nil {
				cut[i] = []string{id + ": " + err.Error()}
				return
			}
			for _, m := range missed {
				// No store is said once, with why, below.
				if m != timeline.CutNoStore {
					cut[i] = append(cut[i], id+": "+m)
				}
			}
			if why != "" {
				cut[i] = append(cut[i], id+": what kube-state-metrics shows is not read: "+why)
			}
			for _, e := range events {
				at := e.At
				it := homeItem{Cluster: id, Text: e.Text, Detail: e.Source, At: &at, Link: e.Link}
				if o := e.Object; o.Kind != "" && o.Name != "" {
					it.Object = &homeObject{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}
				}
				parts[i] = append(parts[i], it)
			}
		}()
	}
	wg.Wait()
	items := slices.Concat(parts...)
	out.Cut = slices.Concat(cut...)
	slices.SortStableFunc(items, func(a, b homeItem) int { return newestFirst(a.At, b.At) })
	out.top(items)
	return out
}

// homeSpend is today's spend, as far as the person sees it: the agents'
// for a SuperAdmin, the jobs' for who sees AIOps › Jobs; nil for whoever
// sees neither.
func (s *Server) homeSpend(r *http.Request) *homeSpend {
	ctx := r.Context()
	out := &homeSpend{State: homeReady, Day: s.opts.Now().UTC().Format(time.DateOnly)}
	seesAI := s.opts.AI != nil && s.isSuperAdmin(r)
	seesJobs := false
	if s.opts.Jobs != nil {
		if c, ok := s.jobsCaller(r); ok {
			seesJobs = s.opts.Jobs.MayRead(ctx, c)
		}
	}
	if !seesAI && !seesJobs {
		if s.opts.AI == nil && s.opts.Jobs == nil && s.isSuperAdmin(r) {
			return &homeSpend{State: homeOff, Day: out.Day, Message: "No AI provider is part of this console, so nothing is spent."}
		}
		return nil
	}
	if seesAI {
		if sp, ok := s.opts.AI.Spend(ctx); ok {
			usd := sp.DayUSD
			if sp.Day != out.Day {
				usd = 0
			} else {
				out.AIAsked = sp.DayAsked
			}
			out.AIUSD = &usd
		}
	}
	if seesJobs {
		usd, n, err := s.opts.Jobs.SpentToday(ctx)
		if err != nil {
			out.Message = "What the jobs spent cannot be read: " + err.Error()
		} else {
			out.JobsUSD, out.Jobs = &usd, n
		}
	}
	if out.AIUSD == nil && out.JobsUSD == nil {
		if out.Message == "" {
			out.State, out.Message = homeOff, "No AI provider is set up, so nothing is spent."
		} else {
			out.State = homeFailed
		}
	}
	return out
}
