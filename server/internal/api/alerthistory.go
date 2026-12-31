package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/clusteralerts"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/views"
)

// The alerts' API (MX-35, MX-27): a cluster's alerts, GET /api/v1/alerts and
// /api/v1/clusters/{cluster}/alerts, and those of every cluster the person
// may see, GET /api/v1/observability/alerts (Observability › Alerts, with
// its cluster filter: ?cluster=, once for each). Without asOf each answers
// what the Alerts tab has now, each alert with its row as the tab has it
// and, where the history has it open, when it began. With asOf, a moment
// in RFC 3339, each answers from the history what was active then.
// Either way a person sees only the alerts they see elsewhere: those of
// objects whose kind they may list in their namespace (nodes, cluster-
// wide), and of a claim's alert what its pods say only where they may
// list those pods (check-21).
//
// Beside Kubernetes' own alerts are the cluster's own (Phase 14 M3, MX-27,
// decision 26 of the M3 contract), kind prometheus: the alerting rules its
// Prometheus evaluates itself, firing now or at the asOf moment, read from
// the store's ALERTS series through the person's own scoper, so they see
// those of their namespaces alone, and their past is the store's: a moment
// before the store's reach says so, and nothing of 221B's history holds
// them. Each cluster says how they were read (own).

// AlertHistory is what the alerts' API reads of the history of alerts.
type AlertHistory interface {
	// Active lists the alerts that were active at a moment, of the
	// clusters named.
	Active(ctx context.Context, clusters []string, at time.Time) ([]alerthistory.Alert, error)
	// During, Watches and WatchedSince are what Home's bars are drawn from
	// (alerthistory.Bars).
	During(ctx context.Context, clusters []string, from, to time.Time) ([]alerthistory.Alert, error)
	Watches(ctx context.Context, clusters []string, from time.Time) ([]alerthistory.Watch, error)
	WatchedSince(ctx context.Context, clusters []string) (map[string]time.Time, error)
}

// asOfSkew is how far ahead of the console's clock an asOf may be, for a
// browser whose clock runs a little fast: it is then now.
const asOfSkew = time.Minute

// alertsAnswer is the answer of the alerts' API.
type alertsAnswer struct {
	// AsOf is the moment asked for; none for now. At is when the answer
	// was made.
	AsOf *time.Time `json:"asOf,omitempty"`
	At   time.Time  `json:"at"`
	// KeptDays is how many days the history keeps (DaysOption); none when
	// it cannot be read.
	KeptDays int `json:"keptDays,omitempty"`
	// Clusters are those the answer is of.
	Clusters []alertsCluster `json:"clusters"`
	Alerts   []alertEntry    `json:"alerts"`
	// ActiveNow is, with asOf, how many of the alerts the person may see
	// are active now: "6 alerts were active then. 12 are active now."
	ActiveNow *int `json:"activeNow,omitempty"`
}

// alertsCluster is a cluster of the answer.
type alertsCluster struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Error says why its alerts are not there, or not all of them: its
	// connection is not running, or Kubernetes could not be asked what the
	// person may see in it.
	Error string `json:"error,omitempty"`
	// Own says how its own alerts, those of its Prometheus' rules, were
	// read (Phase 14 M3, MX-27); none where the console reads no metrics.
	Own *ownAlertsState `json:"own,omitempty"`
}

// alertEntry is one alert: of the history with asOf, of the Alerts tab
// without.
type alertEntry struct {
	// ID is its row in the history, alert_history_id; none for an alert
	// the history does not have open (a recovered pod's).
	ID         string `json:"id,omitempty"`
	Cluster    string `json:"cluster"`
	Key        string `json:"key"`
	Kind       string `json:"kind"`
	ObjectKind string `json:"objectKind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
	UID        string `json:"uid,omitempty"`
	Severity   string `json:"severity"`
	Reason     string `json:"reason,omitempty"`
	Message    string `json:"message,omitempty"`
	// Began and Ended are the history's: Ended is set only with an asOf,
	// for an alert that has ended since.
	Began *time.Time `json:"began,omitempty"`
	Ended *time.Time `json:"ended,omitempty"`
	// Row is the alert as the Alerts tab has it now, without asOf.
	Row json.RawMessage `json:"row,omitempty"`
	// Own is a cluster's own alert (kind prometheus): its rule, labels
	// and words, as the store says them.
	Own *ownAlert `json:"own,omitempty"`
}

var objectKindOf = map[string]string{views.AlertPod: "Pod", views.AlertNode: "Node", views.AlertPVC: "PersistentVolumeClaim"}

// getAlerts answers for one cluster.
func (s *Server) getAlerts(w http.ResponseWriter, r *http.Request) {
	asOf, ok := s.asOf(w, r)
	if !ok {
		return
	}
	id := clusterID(r)
	if _, _, known := s.alertCluster(id); !known {
		jsonError(w, http.StatusNotFound, "no cluster "+strconv.Quote(id))
		return
	}
	s.answerAlerts(w, r, []string{id}, asOf)
}

// getAllAlerts answers for every cluster, or those of ?cluster=.
func (s *Server) getAllAlerts(w http.ResponseWriter, r *http.Request) {
	asOf, ok := s.asOf(w, r)
	if !ok {
		return
	}
	var ids []string
	if s.opts.Clusters == nil {
		ids = []string{clusters.LocalID}
	} else {
		for _, sum := range s.opts.Clusters.List() {
			ids = append(ids, sum.ID)
		}
	}
	if only := r.URL.Query()["cluster"]; len(only) > 0 {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(only, id) })
	}
	s.answerAlerts(w, r, ids, asOf)
}

// asOf reads ?asOf=; nil is now.
func (s *Server) asOf(w http.ResponseWriter, r *http.Request) (*time.Time, bool) {
	raw := r.URL.Query().Get("asOf")
	if raw == "" {
		return nil, true
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		jsonError(w, http.StatusBadRequest, "asOf is a moment in RFC 3339, such as 2026-12-01T14:00:00Z")
		return nil, false
	}
	now := s.opts.Now()
	if t.After(now.Add(asOfSkew)) {
		jsonError(w, http.StatusBadRequest, "asOf is later than now: the history says what was, not what will be")
		return nil, false
	}
	if s.opts.AlertHistory == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no history of alerts")
		return nil, false
	}
	if t.After(now) {
		t = now
	}
	t = t.UTC()
	return &t, true
}

// alertCluster finds a cluster's store and connection; known says the
// cluster is one, st and cl are nil when its connection is not running.
func (s *Server) alertCluster(id string) (st Store, cl Cluster, known bool) {
	if s.opts.Clusters == nil {
		if id != clusters.LocalID || s.opts.Store == nil {
			return nil, nil, false
		}
		return s.opts.Store, s.opts.Cluster, true
	}
	ls, client, ok := s.opts.Clusters.Lookup(id)
	if !ok {
		return nil, nil, false
	}
	c, _ := client.(Cluster)
	if ls == nil || c == nil {
		return nil, nil, true
	}
	return ls, c, true
}

// alertClusterName is what a cluster is called.
func (s *Server) alertClusterName(id string) string {
	if s.opts.Clusters == nil {
		return ""
	}
	sum, _ := s.opts.Clusters.Summary(id)
	return sum.Name
}

// alertsScope is what a person may see of a cluster's alerts.
type alertsScope struct {
	cluster alertsCluster
	st      Store
	// filter is nil for the console itself (sign-in off): everything.
	filter live.Filter
	// shown says the cluster's alerts may be shown at all.
	shown bool
}

// scopeOf asks Kubernetes what the person may see of a cluster's alerts:
// of the objects in its cache, and of the namespaces the history names
// (a namespace since deleted is asked about too).
func (s *Server) scopeOf(r *http.Request, id string, namespaces []string) alertsScope {
	sc := alertsScope{cluster: alertsCluster{ID: id, Name: s.alertClusterName(id)}}
	st, cl, _ := s.alertCluster(id)
	sc.st = st
	p := s.person(r)
	if p.Nobody() {
		sc.shown = true
		return sc
	}
	if cl == nil {
		sc.cluster.Error = "the connection to " + strconv.Quote(id) + " is not running, so what you may see there cannot be asked; see its cluster page"
		return sc
	}
	a := s.opts.Access.For(id, cl, p)
	pairs := access.Pairs([]string{live.ViewAlerts}, mergeNames(namespaceNames(cl), namespaces))
	if a.Stale(pairs) {
		ctx, cancel := context.WithTimeout(r.Context(), prepareTimeout)
		_, err := a.Prepare(ctx, pairs, 0)
		cancel()
		if err != nil {
			// What could not be asked is not shown; the rest is.
			s.opts.Logger.Warn("asking what a person may see failed", "cluster", id, "user", p.User, "err", err)
			sc.cluster.Error = accessState(err)["error"]
		}
	}
	sc.filter, sc.shown = filterOf(a), true
	return sc
}

func mergeNames(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// answerAlerts answers for the clusters, now or as of a moment.
func (s *Server) answerAlerts(w http.ResponseWriter, r *http.Request, ids []string, asOf *time.Time) {
	now := s.opts.Now().UTC()
	out := alertsAnswer{AsOf: asOf, At: now, Clusters: []alertsCluster{}, Alerts: []alertEntry{}}
	if s.opts.AlertHistoryDays != nil {
		if days, err := s.opts.AlertHistoryDays(r.Context()); err == nil {
			out.KeptDays = days
		}
	}
	// The history's alerts: active at the moment asked, and active now.
	var then, open map[string][]alerthistory.Alert
	if s.opts.AlertHistory != nil && len(ids) > 0 {
		var err error
		if asOf != nil {
			if then, err = s.historyAt(r.Context(), ids, *asOf); err != nil {
				jsonError(w, http.StatusServiceUnavailable, "the history of alerts cannot be read: "+err.Error())
				return
			}
		}
		if open, err = s.historyAt(r.Context(), ids, now); err != nil {
			if asOf != nil {
				jsonError(w, http.StatusServiceUnavailable, "the history of alerts cannot be read: "+err.Error())
				return
			}
			// Now, the alerts are the cluster's: only when they began is
			// not known.
			open = nil
		}
	}
	activeNow := 0
	for _, id := range ids {
		var names []string
		for _, a := range slices.Concat(then[id], open[id]) {
			if a.Namespace != "" {
				names = append(names, a.Namespace)
			}
		}
		sc := s.scopeOf(r, id, names)
		var own ownAlertsRead
		if sc.shown {
			// The cluster's own alerts, through the person's own scoper.
			own = s.ownAlerts(r, id, asOf)
			sc.cluster.Own = own.state
		}
		out.Clusters = append(out.Clusters, sc.cluster)
		if !sc.shown {
			continue
		}
		out.Alerts = append(out.Alerts, own.then...)
		if asOf != nil {
			out.Alerts = append(out.Alerts, sc.history(then[id], true)...)
			activeNow += len(sc.history(open[id], false)) + own.now
			continue
		}
		out.Alerts = append(out.Alerts, sc.current(open[id])...)
	}
	if asOf != nil {
		out.ActiveNow = &activeNow
	}
	slices.SortStableFunc(out.Alerts, func(a, b alertEntry) int {
		if a.Began == nil || b.Began == nil {
			if a.Began != nil {
				return -1
			}
			if b.Began != nil {
				return 1
			}
		} else if c := b.Began.Compare(*a.Began); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Key, b.Key))
	})
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

// historyAt is the history's alerts active at a moment, by cluster.
func (s *Server) historyAt(ctx context.Context, ids []string, at time.Time) (map[string][]alerthistory.Alert, error) {
	list, err := s.opts.AlertHistory.Active(ctx, ids, at)
	if err != nil {
		return nil, err
	}
	out := map[string][]alerthistory.Alert{}
	for _, a := range list {
		out[a.Cluster] = append(out[a.Cluster], a)
	}
	return out, nil
}

// history is what the person may see of the history's alerts: each of an
// object whose kind they may list there; of a claim's alert that its pods
// make, none where they may not list the pods, and of a lost claim's what
// they said (views.AlertRow.CutPods does the same now). withEnd keeps
// when each ended.
func (sc alertsScope) history(list []alerthistory.Alert, withEnd bool) []alertEntry {
	out := []alertEntry{}
	for _, a := range list {
		if sc.filter != nil && !sc.filter.Allow(live.ViewAlerts, a.Key()) {
			continue
		}
		e := alertEntry{ID: a.ID, Cluster: a.Cluster, Key: a.Key(), Kind: a.Kind, ObjectKind: a.ObjectKind, Namespace: a.Namespace, Name: a.Name, UID: a.UID,
			Severity: a.Severity, Reason: a.Reason, Message: a.Message}
		if a.FromPods && sc.filter != nil && !sc.filter.AllowNamespace(a.Namespace) {
			if a.Severity != views.SevError {
				continue
			}
			e.Reason, e.Message = "Lost", ""
		}
		began := a.Began
		e.Began = &began
		if withEnd && a.Ended != nil {
			end := *a.Ended
			e.Ended = &end
		}
		out = append(out, e)
	}
	return out
}

// current is the cluster's Alerts tab as the person sees it now, each
// alert with when it began where the history has it open.
func (sc alertsScope) current(open []alerthistory.Alert) []alertEntry {
	out := []alertEntry{}
	if sc.st == nil {
		return out
	}
	var snap struct {
		Views map[string]struct {
			Rows []json.RawMessage `json:"rows"`
		} `json:"views"`
	}
	if json.Unmarshal(sc.st.Snapshot([]string{live.ViewAlerts}, sc.filter), &snap) != nil {
		return out
	}
	for _, raw := range snap.Views[live.ViewAlerts].Rows {
		var row views.AlertRow
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		reason, message := views.AlertSummary(row)
		if reason == "" {
			reason = row.Status
		}
		e := alertEntry{Cluster: sc.cluster.ID, Key: row.Key, Kind: row.Kind, ObjectKind: objectKindOf[row.Kind], Namespace: row.Namespace, Name: row.Name, UID: row.UID,
			Severity: row.Severity, Reason: reason, Message: message, Row: raw}
		if views.AlertRank(row.Severity) > 0 {
			for _, a := range open {
				if a.Key() == row.Key && (a.UID == "" || row.UID == "" || a.UID == row.UID) {
					began := a.Began
					e.ID, e.Began = a.ID, &began
					break
				}
			}
		}
		out = append(out, e)
	}
	return out
}

// --- The cluster's own alerts (Phase 14 M3, MX-27) ---

// The states of a cluster's own alerts, as read for one answer.
const (
	OwnRead     = "read"      // read: Alerts says which fire
	OwnOff      = "off"       // the console reads no metrics, or none of this cluster's
	OwnRefused  = "refused"   // what the person may see of the store cannot be asked
	OwnFailed   = "failed"    // the store did not answer
	OwnTooEarly = "too-early" // the moment asked is before the store's reach
)

// ownAlertsState says how a cluster's own alerts were read.
type ownAlertsState struct {
	State string `json:"state"`
	// Message says why none are shown, or what could not be read of them.
	Message string `json:"message,omitempty"`
	// Since is how far back the store's ALERTS reach, as far as its last
	// test says how long it keeps data; none when not known.
	Since *time.Time `json:"since,omitempty"`
}

// ownAlert is what a row of kind prometheus adds: the rule and the store's
// words, and the labels the person's scoper let through.
type ownAlert struct {
	Rule          string            `json:"rule"`
	StoreSeverity string            `json:"storeSeverity,omitempty"`
	Labels        map[string]string `json:"labels"`
	Summary       string            `json:"summary,omitempty"`
	Description   string            `json:"description,omitempty"`
	Runbook       string            `json:"runbookUrl,omitempty"`
	Value         string            `json:"value,omitempty"`
}

// ownAlertsRead is what one answer read of a cluster's own alerts: those
// of the moment asked, how many fire now (with asOf), and its state.
type ownAlertsRead struct {
	then  []alertEntry
	now   int
	state *ownAlertsState
}

// ownAlerts reads a cluster's own alerts for the request's person, at the
// asOf moment or now. With asOf it also counts those firing now.
func (s *Server) ownAlerts(r *http.Request, cluster string, asOf *time.Time) ownAlertsRead {
	m := s.opts.Metrics
	if m == nil {
		return ownAlertsRead{}
	}
	ctx := r.Context()
	off := func(msg string) ownAlertsRead {
		return ownAlertsRead{state: &ownAlertsState{State: OwnOff, Message: msg}}
	}
	if !m.Enabled() {
		return off(metrics.ErrDisabled.Error())
	}
	src, _, err := m.Effective(ctx, cluster)
	if err != nil {
		return ownAlertsRead{state: &ownAlertsState{State: OwnFailed, Message: "the cluster's metrics source cannot be read: " + err.Error()}}
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		return off(metrics.ErrNoSource.Error())
	}
	now := s.opts.Now().UTC()
	state := &ownAlertsState{State: OwnRead}
	// The retention the last test found, before anything is asked; the
	// store's own reach (part R's Reach) once the asker's scoper is built.
	if t := src.Test; t != nil && t.RetentionSeconds > 0 {
		since := now.Add(-time.Duration(t.RetentionSeconds) * time.Second).Truncate(time.Second)
		state.Since = &since
		if asOf != nil && asOf.Before(since) {
			state.State = OwnTooEarly
			state.Message = fmt.Sprintf("the cluster's store keeps %s of data, so Prometheus' alerts of that moment are gone: they are read from its ALERTS series, which 221B does not keep", keptWords(time.Duration(t.RetentionSeconds)*time.Second))
			return ownAlertsRead{state: state}
		}
	}
	sc, err := s.metricsScoper(r, cluster)
	if err != nil {
		msg := err.Error()
		if mr, ok := metricsRefusalOf(err); ok {
			msg = mr.Message
		}
		return ownAlertsRead{state: &ownAlertsState{State: OwnRefused, Message: msg, Since: state.Since}}
	}
	conn := s.running(cluster)
	client, err := m.ClientFor(ctx, src, conn.cfg)
	if err != nil {
		return ownAlertsRead{state: &ownAlertsState{State: OwnFailed, Message: err.Error(), Since: state.Since}}
	}
	if reach := client.Reach(ctx, src.Test); reach != nil && !reach.From.IsZero() {
		from := reach.From.UTC()
		state.Since = &from
		if asOf != nil && asOf.Before(from) {
			state.State = OwnTooEarly
			state.Message = "the cluster's store holds data from " + from.Format(time.RFC3339) + " on, so Prometheus' alerts of that moment are gone: they are read from its ALERTS series, which 221B does not keep"
			return ownAlertsRead{state: state}
		}
	}
	q := firetest.Bind(client, sc)
	o := clusteralerts.ReadOptions{Cluster: cluster, Alerts: client.Alerts, Store: clusteralerts.Store{ClusterLabel: src.ClusterLabel, ClusterValue: src.ClusterValue}}
	if conn.cl != nil {
		res := metrics.NewResolver(conn.cl)
		o.Resolve = func(l map[string]string) metrics.Object { return res.Resolve(l, nil) }
	}
	out := ownAlertsRead{state: state}
	if asOf != nil {
		o.At = *asOf
	}
	list, cut, err := clusteralerts.Read(ctx, q, o)
	if err != nil {
		state.State, state.Message = OwnFailed, "Prometheus' alerts cannot be read from the cluster's store: "+err.Error()
		return out
	}
	if len(cut) > 0 {
		state.Message = strings.Join(cut, "; ")
	}
	for _, a := range list {
		out.then = append(out.then, ownEntry(a))
	}
	if asOf != nil {
		o.At = time.Time{}
		if nowList, _, err := clusteralerts.Read(ctx, q, o); err == nil {
			out.now = len(nowList)
		}
	}
	return out
}

// ownEntry is a cluster's own alert as a row of the answer.
func ownEntry(a clusteralerts.Alert) alertEntry {
	e := alertEntry{Cluster: a.Cluster, Key: a.Key, Kind: clusteralerts.Kind, ObjectKind: a.Object.Kind, Namespace: a.Object.Namespace, Name: a.Object.Name,
		Severity: a.Severity, Reason: a.Name, Message: firstNonEmpty(a.Summary, a.Description),
		Own: &ownAlert{Rule: a.Name, StoreSeverity: a.StoreSeverity, Labels: a.Labels, Summary: a.Summary, Description: a.Description, Runbook: a.Runbook, Value: a.Value}}
	if a.Since != nil {
		b := *a.Since
		e.Began = &b
	}
	return e
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

// keptWords says how long a store keeps data: "15 days", "36 hours".
func keptWords(d time.Duration) string {
	if d >= 48*time.Hour && d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + " days"
	}
	if d >= time.Hour {
		return strconv.Itoa(int(d.Round(time.Hour)/time.Hour)) + " hours"
	}
	return d.Round(time.Minute).String()
}
