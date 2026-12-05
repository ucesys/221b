package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/acks"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/views"
)

// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): what the
// watch, Lestrade, raised, in one table for every cluster the person may
// see, filtered by what they may see there, as Observability › Alerts is:
//
//   - GET /api/v1/observability/anomalies?cluster=&asOf=&all=&duringChange=
//     lists the early warnings active at the moment (now unless asOf), with
//     all=1 also those that ended in the day before it, and with
//     duringChange=1 the firings recorded during a planned change, which
//     raised nothing. A pilot's firings are not listed: they show on the
//     signature's page (decision 5).
//   - GET /api/v1/observability/early-warnings/{alertHistoryId} is one
//     warning, by the key of any of its firings.
//   - POST …/{alertHistoryId}/ack acknowledges it: through the
//     acknowledgments (acks), key early-warning:<id>, as an alert's is,
//     and the warning ends at once (MX-22). It changes nothing in a
//     cluster.
//
// A warning is shown with the objects the person may list and nothing of
// the others: its sentence is said again of those alone, and one of which
// they may list none is not shown.

// Anomalies is what the API reads of the early warnings, and how one is
// ended; lestrade.Store implements it.
type Anomalies interface {
	Warnings(ctx context.Context, q lestrade.Query) ([]lestrade.Warning, error)
	Warning(ctx context.Context, id string) (lestrade.Warning, bool, error)
	End(ctx context.Context, group string, at time.Time, reason string) (bool, error)
}

func (s *Server) anomaliesRoutes() {
	s.handle("GET /api/v1/observability/anomalies", "anomalies", s.getAnomalies)
	s.handle("GET /api/v1/observability/early-warnings/{alertHistoryId}", "early-warning", s.getEarlyWarning)
	s.handle("POST /api/v1/observability/early-warnings/{alertHistoryId}/ack", "early-warning-ack", s.postEarlyWarningAck)
}

// anomaliesAnswer is Observability › Anomalies.
type anomaliesAnswer struct {
	AsOf      *time.Time      `json:"asOf,omitempty"`
	At        time.Time       `json:"at"`
	KeptDays  int             `json:"keptDays,omitempty"`
	Clusters  []alertsCluster `json:"clusters"`
	Anomalies []anomalyRow    `json:"anomalies"`
}

// anomalyRow is one row: an early warning, or the firings of one recorded
// during a planned change.
type anomalyRow struct {
	EarlyWarningID string `json:"earlyWarningId"`
	// Type is early-warning, or recorded-during-change.
	Type        string `json:"type"`
	Cluster     string `json:"cluster"`
	SignatureID string `json:"signatureId"`
	Check       string `json:"check"`
	Title       string `json:"title"`
	Metric      string `json:"metric"`
	// Sentence says what happened, with no time of day; Basis what it has
	// meant before.
	Sentence       string           `json:"sentence"`
	Basis          string           `json:"basis"`
	Severity       string           `json:"severity"`
	Objects        []anomalyObject  `json:"objects"`
	Workload       *anomalyWorkload `json:"workload,omitempty"`
	Began          time.Time        `json:"began"`
	HoldsUntil     time.Time        `json:"holdsUntil"`
	OutcomeDueAt   time.Time        `json:"outcomeDueAt"`
	Ended          *time.Time       `json:"ended,omitempty"`
	State          string           `json:"state"`
	NeedsAttention bool             `json:"needsAttention"`
	Change         *anomalyChange   `json:"change,omitempty"`
	Told           []anomalyTold    `json:"told"`
	Case           *anomalyCase     `json:"case,omitempty"`
}

type anomalyObject struct {
	Kind      string          `json:"kind"`
	Namespace string          `json:"namespace,omitempty"`
	Name      string          `json:"name"`
	Node      string          `json:"node,omitempty"`
	Value     float64         `json:"value"`
	FirstAt   time.Time       `json:"firstAt"`
	Result    string          `json:"result,omitempty"`
	Outcome   *anomalyOutcome `json:"outcome,omitempty"`
}

type anomalyOutcome struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
}

type anomalyWorkload struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

type anomalyChange struct {
	Kind  string `json:"kind"`
	Words string `json:"words"`
	Ref   string `json:"ref,omitempty"`
}

type anomalyTold struct {
	Channel string    `json:"channel"`
	Name    string    `json:"name,omitempty"`
	At      time.Time `json:"at"`
	Error   string    `json:"error,omitempty"`
}

type anomalyCase struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
}

// earlyWarningView is one early warning, as its page shows it.
type earlyWarningView struct {
	anomalyRow
	earlyWarningExtra
}

// earlyWarningExtra is what a warning's page says beyond its row.
type earlyWarningExtra struct {
	Predicts      string         `json:"predicts"`
	Outcomes      []string       `json:"outcomes"`
	WithinSeconds int            `json:"withinSeconds"`
	Likelihood    *int           `json:"likelihood,omitempty"`
	LeadTime      string         `json:"leadTime,omitempty"`
	Score         earlyWarnScore `json:"score"`
	Checks        []string       `json:"checks"`
	KnownIssue    string         `json:"knownIssue,omitempty"`
	RaisedBy      string         `json:"raisedBy"`
	MayAck        bool           `json:"mayAck"`
	Acknowledged  *anomalyAck    `json:"acknowledged,omitempty"`
}

type earlyWarnScore struct {
	Followed     int  `json:"followed"`
	Prevented    int  `json:"prevented"`
	NotFollowed  int  `json:"notFollowed"`
	DuringChange int  `json:"duringChange"`
	Estimate     *int `json:"estimate,omitempty"`
}

type anomalyAck struct {
	By string    `json:"by,omitempty"`
	At time.Time `json:"at"`
}

// The types of row.
const (
	anomalyEarlyWarning = "early-warning"
	anomalyRecorded     = "recorded-during-change"
)

// anomaliesOff answers a console that keeps no early warnings.
func (s *Server) anomaliesOff(w http.ResponseWriter) bool {
	if s.opts.Anomalies == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no early warnings")
		return true
	}
	return false
}

// getAnomalies answers Observability › Anomalies.
func (s *Server) getAnomalies(w http.ResponseWriter, r *http.Request) {
	if s.anomaliesOff(w) {
		return
	}
	asOf, ok := s.asOf(w, r)
	if !ok {
		return
	}
	now := s.opts.Now().UTC()
	at := now
	if asOf != nil {
		at = *asOf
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
	out := anomaliesAnswer{AsOf: asOf, At: now, Clusters: []alertsCluster{}, Anomalies: []anomalyRow{}}
	if s.opts.AlertHistoryDays != nil {
		if days, err := s.opts.AlertHistoryDays(r.Context()); err == nil {
			out.KeptDays = days
		}
	}
	if len(ids) == 0 {
		writeAnswer(w, r, out)
		return
	}
	q := lestrade.Query{Clusters: ids, At: at, Ended: yes(r, "all"), DuringChange: yes(r, "duringChange")}
	list, err := s.opts.Anomalies.Warnings(r.Context(), q)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the early warnings cannot be read: "+err.Error())
		return
	}
	byCluster := map[string][]lestrade.Warning{}
	for _, wn := range list {
		byCluster[wn.Head().Cluster] = append(byCluster[wn.Head().Cluster], wn)
	}
	for _, id := range ids {
		sc := s.scopeOf(r, id, namespacesOf(byCluster[id]))
		out.Clusters = append(out.Clusters, sc.cluster)
		if !sc.shown {
			continue
		}
		for _, wn := range byCluster[id] {
			if row, ok := sc.anomaly(wn, at); ok {
				out.Anomalies = append(out.Anomalies, row)
			}
		}
	}
	slices.SortStableFunc(out.Anomalies, func(a, b anomalyRow) int { return b.Began.Compare(a.Began) })
	writeAnswer(w, r, out)
}

func writeAnswer(w http.ResponseWriter, r *http.Request, v any) {
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

// yes reads a flag of the query: 1 or true.
func yes(r *http.Request, name string) bool {
	v := strings.ToLower(r.URL.Query().Get(name))
	return v == "1" || v == "true" || v == "yes"
}

// namespacesOf are the namespaces warnings' objects are in, for asking
// what a person may see there.
func namespacesOf(list []lestrade.Warning) []string {
	var out []string
	for _, wn := range list {
		for _, f := range wn.Firings {
			if f.Object.Namespace != "" {
				out = append(out, f.Object.Namespace)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// seesObject says whether the person may see an object a warning fired on:
// a pod, a node or a claim as its alert is filtered on the Alerts tab, a
// workload's own series by its namespace.
func (sc alertsScope) seesObject(o firetest.Object) bool {
	if sc.filter == nil {
		return true
	}
	switch o.Kind {
	case "Pod":
		return sc.filter.Allow(live.ViewAlerts, views.AlertKey(views.AlertPod, o.Namespace, o.Name))
	case "Node":
		return sc.filter.Allow(live.ViewAlerts, views.AlertKey(views.AlertNode, "", o.Name))
	case "PersistentVolumeClaim":
		return sc.filter.Allow(live.ViewAlerts, views.AlertKey(views.AlertPVC, o.Namespace, o.Name))
	}
	return o.Namespace != "" && sc.filter.AllowNamespace(o.Namespace)
}

// anomaly is a warning as the person sees it as of a moment; false when
// they may see none of its objects.
func (sc alertsScope) anomaly(wn lestrade.Warning, at time.Time) (anomalyRow, bool) {
	var seen []lestrade.Firing
	for _, f := range wn.Firings {
		if sc.seesObject(f.Object) {
			seen = append(seen, f)
		}
	}
	if len(seen) == 0 {
		return anomalyRow{}, false
	}
	h, v := wn.Head(), wn.Version
	row := anomalyRow{EarlyWarningID: h.ID, Type: anomalyEarlyWarning, Cluster: h.Cluster, SignatureID: h.SignatureID, Check: h.Check,
		Title: v.Title, Metric: v.Metric, Sentence: lestrade.Sentence(seen, v), Basis: lestrade.Basis(v), Severity: h.Severity,
		Objects: []anomalyObject{}, Began: h.Began, HoldsUntil: wn.HoldsUntil(), OutcomeDueAt: h.OutcomeDue, Ended: wn.Ended(at),
		State: wn.State(at), NeedsAttention: wn.Active(at), Told: []anomalyTold{}}
	if !h.Raised {
		row.Type = anomalyRecorded
	}
	if row.Check == "" {
		row.Check = wn.Signature.Check
	}
	for _, f := range seen {
		o := anomalyObject{Kind: f.Object.Kind, Namespace: f.Object.Namespace, Name: f.Object.Name, Node: f.Object.Node, Value: f.Value, FirstAt: f.Began}
		if f.Object.Kind == "Node" {
			o.Node = ""
		}
		if f.ResultAt != nil && !f.ResultAt.After(at) {
			o.Result = f.Result
			if f.OutcomeSeenAt != nil {
				o.Outcome = &anomalyOutcome{Kind: f.OutcomeSeenKind, At: *f.OutcomeSeenAt}
			}
		}
		row.Objects = append(row.Objects, o)
	}
	if wk := sharedWorkload(seen); wk != nil {
		row.Workload = wk
	}
	if h.DuringChange {
		row.Change = &anomalyChange{Kind: h.ChangeKind, Words: h.ChangeWords, Ref: h.ChangeRef}
		if row.Change.Words == "" {
			row.Change.Words = lestrade.ChangeWords(h.ChangeKind, h.Object)
		}
	}
	for _, t := range wn.Told {
		if t.At.After(at) {
			continue
		}
		row.Told = append(row.Told, anomalyTold{Channel: t.ChannelID, Name: t.Name, At: t.At, Error: t.Error})
	}
	if n, ok := caseNumber(h.Case); ok {
		row.Case = &anomalyCase{ID: h.Case, Number: n}
	}
	return row, true
}

// sharedWorkload is the workload every object shares; nil when they do
// not share one.
func sharedWorkload(list []lestrade.Firing) *anomalyWorkload {
	first := list[0].Object
	if first.WorkloadName == "" {
		return nil
	}
	for _, f := range list[1:] {
		if f.Object.WorkloadKind != first.WorkloadKind || f.Object.WorkloadName != first.WorkloadName || f.Object.Namespace != first.Namespace {
			return nil
		}
	}
	return &anomalyWorkload{Kind: first.WorkloadKind, Namespace: first.Namespace, Name: first.WorkloadName}
}

// caseNumber reads a case's id, C-12.
func caseNumber(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "C-")
	if !ok || rest == "" {
		return 0, false
	}
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// earlyWarning is a warning by the key of one of its firings, as the
// person sees it now; false (answered) when there is none they may see.
func (s *Server) earlyWarning(w http.ResponseWriter, r *http.Request) (lestrade.Warning, earlyWarningView, alertsScope, bool) {
	if s.anomaliesOff(w) {
		return lestrade.Warning{}, earlyWarningView{}, alertsScope{}, false
	}
	id := r.PathValue("alertHistoryId")
	wn, found, err := s.opts.Anomalies.Warning(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the early warning cannot be read: "+err.Error())
		return wn, earlyWarningView{}, alertsScope{}, false
	}
	const none = "no early warning has this id, or none you may see"
	if !found || len(wn.Firings) == 0 || wn.Head().Pilot || s.opts.Clusters != nil && !s.knownCluster(wn.Head().Cluster) {
		jsonError(w, http.StatusNotFound, none)
		return wn, earlyWarningView{}, alertsScope{}, false
	}
	sc := s.scopeOf(r, wn.Head().Cluster, namespacesOf([]lestrade.Warning{wn}))
	now := s.opts.Now().UTC()
	row, ok := sc.anomaly(wn, now)
	if !sc.shown || !ok {
		jsonError(w, http.StatusNotFound, none)
		return wn, earlyWarningView{}, alertsScope{}, false
	}
	v := wn.Version
	ext := earlyWarningExtra{Predicts: v.Predicts, Outcomes: []string{}, WithinSeconds: int(v.Within / time.Second), Likelihood: v.Likelihood,
		LeadTime: v.LeadTime, Checks: append([]string{}, v.Checks...), KnownIssue: v.KnownIssue, RaisedBy: lestrade.RaisedBy,
		Score: earlyWarnScore{Followed: v.Counts.Followed, Prevented: v.Counts.Prevented, NotFollowed: v.Counts.NotFollowed, DuringChange: v.Counts.DuringChange, Estimate: lestrade.Estimate(v)}}
	for _, o := range v.Outcomes {
		ext.Outcomes = append(ext.Outcomes, o.Kind)
	}
	_, signedIn := auth.SessionFrom(r.Context())
	ext.MayAck = row.State == lestrade.StateWaiting && (s.opts.Auth == nil || signedIn)
	if row.State == lestrade.StateAcknowledged && row.Ended != nil {
		ext.Acknowledged = &anomalyAck{At: *row.Ended}
		if s.opts.Settings != nil {
			for _, a := range s.opts.Settings.Current().Acks[wn.Head().Cluster] {
				if a.Key == lestrade.Key(wn.Head().ID) {
					ext.Acknowledged.By = a.By
				}
			}
		}
	}
	return wn, earlyWarningView{anomalyRow: row, earlyWarningExtra: ext}, sc, true
}

// knownCluster says whether a cluster is one of the console's.
func (s *Server) knownCluster(id string) bool {
	_, ok := s.opts.Clusters.Summary(id)
	return ok
}

// getEarlyWarning answers one warning's page.
func (s *Server) getEarlyWarning(w http.ResponseWriter, r *http.Request) {
	if _, view, _, ok := s.earlyWarning(w, r); ok {
		writeAnswer(w, r, view)
	}
}

// postEarlyWarningAck acknowledges an early warning for everyone (MX-22):
// anyone signed in who may see one of its objects may, as an alert's
// acknowledgment; it is kept with the acknowledgments under the
// warning's key, the warning ends at once, and it is audited. A warning
// that has ended has nothing to acknowledge.
func (s *Server) postEarlyWarningAck(w http.ResponseWriter, r *http.Request) {
	sess, signedIn := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && !signedIn {
		jsonError(w, http.StatusUnauthorized, "sign in to acknowledge early warnings")
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the acknowledgment as application/json")
		return
	}
	var in struct{}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, http.StatusBadRequest, "send {} to acknowledge the early warning")
		return
	}
	wn, view, _, ok := s.earlyWarning(w, r)
	if !ok {
		return
	}
	if view.State != lestrade.StateWaiting {
		jsonError(w, http.StatusConflict, "this early warning has ended: there is nothing to acknowledge")
		return
	}
	who := "anonymous"
	if signedIn {
		for _, v := range []string{sess.User.Email, sess.User.Name, sess.User.Username, sess.User.Subject} {
			if v != "" {
				who = v
				break
			}
		}
	}
	h := wn.Head()
	now := s.opts.Now().UTC()
	if s.opts.Settings != nil {
		if _, err := s.opts.Settings.UpdateAcks(r.Context(), h.Cluster, func(list []acks.Ack) []acks.Ack {
			return acks.Set(list, acks.Ack{Key: lestrade.Key(h.ID), Fingerprint: h.ID, By: who, At: now})
		}); err != nil {
			jsonError(w, settingsStatus(err, http.StatusBadRequest), "The acknowledgment was not saved: "+err.Error())
			return
		}
	}
	ended, err := s.opts.Anomalies.End(r.Context(), h.ID, now, lestrade.EndedAcknowledged)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the early warning could not be ended: "+err.Error())
		return
	}
	if !ended {
		jsonError(w, http.StatusConflict, "this early warning has ended: there is nothing to acknowledge")
		return
	}
	s.opts.Logger.Info("early warning acknowledged", "cluster", h.Cluster, "warning", h.ID, "user", who)
	if s.opts.Audit != nil {
		ev := audit.Event{Action: lestrade.ActionAck, Cluster: h.Cluster, Target: lestrade.Key(h.ID), Outcome: audit.OutcomeOK, From: fromAddr(r),
			Detail: "early warning " + h.Check + " acknowledged: " + view.Sentence}
		if signedIn {
			ev.Who = audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}
		}
		s.opts.Audit.Record(ev)
	}
	if _, view, _, ok := s.earlyWarning(w, r); ok {
		writeAnswer(w, r, view)
	}
}
