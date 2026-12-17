package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/planned"
	"github.com/ucesys/221b/server/internal/timeline"
)

// Observability › Timeline (Phase 14 M3, MX-16; decisions 27 to 30):
//
//   - GET /api/v1/observability/timeline?cluster=&object=Kind/ns/name&from=&to=&show=
//     is the timeline of a cluster, or one of its objects, over a window
//     (at most 7 days; the last 6 hours as built in), as the person may
//     see it: the store through their own scoper, the console's records
//     through what Kubernetes lets them list. ?anomaly=<alertHistoryId>
//     opens on an anomaly's or a trend's object and window (decision 30).
//   - POST /api/v1/observability/timeline/case (*Add to case*) adds the
//     ordered list to a case as an internal note, as the cases' rights
//     allow, and keeps the timeline's chart as the case's evidence through
//     the person's own scoper (part E's Evidence.Snapshot). It changes
//     nothing in a cluster; it is audited as timeline.add-to-case.

// TimelineOptions are what the Timeline's API needs (Options.Timeline).
type TimelineOptions struct {
	// Builder builds the timelines (timeline.Service).
	Builder timeline.Builder
	// Anomalies find the anomaly or trend ?anomaly= names (part B's
	// store); nil refuses it.
	Anomalies lestrade.AnomalyStore
	// Evidence keeps a chart as a case's evidence (part E's); nil keeps
	// the note alone, and says so.
	Evidence lestrade.Evidence
}

// timelineDefault is the window with none asked for.
const timelineDefault = 6 * time.Hour

func (s *Server) timelineRoutes() {
	if s.opts.Timeline == nil || s.opts.Timeline.Builder == nil {
		return
	}
	s.handle("GET /api/v1/observability/timeline", "timeline", s.getTimeline)
	s.handle("POST /api/v1/observability/timeline/case", "timeline-case", s.postTimelineCase)
}

// timelineQuery is what a timeline is asked for, in the address or a body.
type timelineQuery struct {
	Cluster string `json:"cluster"`
	// Object is Kind/namespace/name, or Kind/name for one of no
	// namespace; "" for the whole cluster.
	Object  string `json:"object,omitempty"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Show    string `json:"show,omitempty"`
	Anomaly string `json:"anomaly,omitempty"`
	// Case is the case the timeline is added to (POST): C-51 or 51.
	Case string `json:"case,omitempty"`
}

// timelineObject is an object of the answer.
type timelineObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// timelineEvent is a line of the answer, or a mark.
type timelineEvent struct {
	At     time.Time       `json:"at"`
	About  bool            `json:"about,omitempty"`
	Kind   string          `json:"kind"`
	Text   string          `json:"text"`
	Source string          `json:"source"`
	Link   string          `json:"link,omitempty"`
	Object *timelineObject `json:"object,omitempty"`
}

// timelineAnswer is the contract's answer.
type timelineAnswer struct {
	Cluster string               `json:"cluster"`
	Object  *timelineObject      `json:"object,omitempty"`
	From    time.Time            `json:"from"`
	To      time.Time            `json:"to"`
	Show    string               `json:"show"`
	Chart   *metrics.ChartAnswer `json:"chart,omitempty"`
	// More are the charts below it, and ChartWords what they show, where
	// the window holds no metric finding; NoChart why there is none (MX-44).
	More       []metrics.ChartAnswer `json:"more,omitempty"`
	ChartWords string                `json:"chartWords,omitempty"`
	NoChart    string                `json:"noChart,omitempty"`
	// Already is what was already wrong when the window starts (MX-47);
	// none where nothing was.
	Already *timelineAlready `json:"already,omitempty"`
	Shaded  *struct {
		From time.Time `json:"from"`
		To   time.Time `json:"to"`
	} `json:"shaded,omitempty"`
	Marks  []timelineEvent `json:"marks"`
	Events []timelineEvent `json:"events"`
	Cut    []string        `json:"cut"`
	Reach  *metrics.Reach  `json:"reach,omitempty"`
}

// timelineAlready is the line at the top: how many alerts were active when
// the window starts, in words, and where Observability › Alerts lists them;
// and the sources that could not say, which is not none.
type timelineAlready struct {
	Count  int    `json:"count"`
	Words  string `json:"words,omitempty"`
	Link   string `json:"link,omitempty"`
	Unread string `json:"unread,omitempty"`
}

func objectOfAnswer(o firetest.Object) *timelineObject {
	if o.Kind == "" {
		return nil
	}
	return &timelineObject{Kind: o.Kind, Namespace: o.Namespace, Name: o.Name}
}

func answerOf(a timeline.Answer) timelineAnswer {
	out := timelineAnswer{Cluster: a.Cluster, Object: objectOfAnswer(a.Object), From: a.From, To: a.To, Show: a.Show, Chart: a.Chart, More: a.More, ChartWords: a.ChartWords, NoChart: a.NoChart, Cut: a.Cut, Reach: a.Reach,
		Marks: []timelineEvent{}, Events: []timelineEvent{}}
	if out.Cut == nil {
		out.Cut = []string{}
	}
	if a.Shaded != nil {
		out.Shaded = &struct {
			From time.Time `json:"from"`
			To   time.Time `json:"to"`
		}{a.Shaded.From, a.Shaded.To}
	}
	if w := a.Already; w != nil {
		out.Already = &timelineAlready{Count: w.Count, Words: w.Words(), Link: w.Link, Unread: w.UnreadWords()}
	}
	conv := func(e timeline.Event) timelineEvent {
		return timelineEvent{At: e.At, About: e.About, Kind: e.Kind, Text: e.Text, Source: e.Source, Link: e.Link, Object: objectOfAnswer(e.Object)}
	}
	for _, e := range a.Marks {
		out.Marks = append(out.Marks, conv(e))
	}
	for _, e := range a.Events {
		out.Events = append(out.Events, conv(e))
	}
	return out
}

// parseObject reads Kind/namespace/name or Kind/name.
func parseObject(s string) (firetest.Object, error) {
	if s == "" {
		return firetest.Object{}, nil
	}
	parts := strings.Split(s, "/")
	bad := fmt.Errorf("object is Kind/namespace/name, or Kind/name for one of no namespace: %q", s)
	for _, p := range parts {
		if p == "" {
			return firetest.Object{}, bad
		}
	}
	switch {
	case len(parts) == 2 && (parts[0] == "Node" || parts[0] == "Namespace"):
		return firetest.Object{Kind: parts[0], Name: parts[1]}, nil
	case len(parts) == 3:
		return firetest.Object{Kind: parts[0], Namespace: parts[1], Name: parts[2]}, nil
	}
	return firetest.Object{}, bad
}

// parseMoment reads RFC 3339 or milliseconds.
func parseMoment(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMilli(ms).UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%q is not a moment: write RFC 3339, such as 2026-12-04T09:00:00Z, or milliseconds", s)
}

// timelineRequest turns a query into the Builder's request, the
// anomaly's object and window where one is named.
func (s *Server) timelineRequest(ctx context.Context, q timelineQuery) (timeline.Request, int, error) {
	now := s.opts.Now().UTC().Truncate(time.Second)
	req := timeline.Request{Cluster: q.Cluster, Show: q.Show}
	if q.Anomaly != "" {
		st := s.opts.Timeline.Anomalies
		if st == nil {
			return req, http.StatusNotFound, errors.New("this console keeps no anomalies")
		}
		a, ok, err := st.Anomaly(ctx, q.Anomaly)
		if err != nil {
			return req, http.StatusServiceUnavailable, fmt.Errorf("the anomalies cannot be read: %w", err)
		}
		if !ok {
			return req, http.StatusNotFound, errors.New("no anomaly or trend " + strconv.Quote(q.Anomaly))
		}
		req.Cluster, req.Object = a.Cluster, a.Object
		from := a.Began
		if !a.Finding.Onset.IsZero() && a.Finding.Onset.Before(from) {
			from = a.Finding.Onset
		}
		req.From, req.To = from.Add(-2*time.Hour), now
		if a.Ended != nil {
			req.To = a.Ended.Add(time.Hour)
		}
		if req.To.After(now) {
			req.To = now
		}
		if req.To.Sub(req.From) > timeline.MaxWindow {
			req.From = req.To.Add(-timeline.MaxWindow)
		}
	} else {
		o, err := parseObject(q.Object)
		if err != nil {
			return req, http.StatusBadRequest, err
		}
		req.Object = o
		req.To = now
		if q.To != "" {
			if req.To, err = parseMoment(q.To); err != nil {
				return req, http.StatusBadRequest, err
			}
		}
		if req.To.After(now) {
			req.To = now
		}
		req.From = req.To.Add(-timelineDefault)
		if q.From != "" {
			if req.From, err = parseMoment(q.From); err != nil {
				return req, http.StatusBadRequest, err
			}
		}
	}
	if req.Cluster == "" {
		return req, http.StatusBadRequest, errors.New("name the cluster: ?cluster=")
	}
	if _, _, known := s.alertCluster(req.Cluster); !known {
		return req, http.StatusNotFound, errors.New("no cluster " + strconv.Quote(req.Cluster))
	}
	return req, 0, nil
}

// timelineViewer is the request's person as a timeline's Viewer: their
// own Querier of the cluster's store (none with metrics off or no
// source, said in why), and what Kubernetes lets them list for the
// console's records.
func (s *Server) timelineViewer(r *http.Request, cluster string) (timeline.Viewer, string, int, error) {
	var v timeline.Viewer
	v.MayRecord = func(kind string) bool { return s.mayActRecord(r, kind) }
	p := s.person(r)
	cl := s.clusterOf(cluster)
	if p.Nobody() {
		v.May = func(firetest.Object) bool { return true }
	} else {
		if cl == nil {
			return v, "", http.StatusServiceUnavailable, errors.New("the connection to " + strconv.Quote(cluster) + " is not running, so what you may see there cannot be asked; see its cluster page")
		}
		a := s.opts.Access.For(cluster, cl, p)
		pairs := access.Pairs([]string{live.ViewPods, live.ViewNodes, live.ViewHelm}, namespaceNames(cl))
		if a.Stale(pairs) {
			ctx, cancel := context.WithTimeout(r.Context(), prepareTimeout)
			_, err := a.Prepare(ctx, pairs, 0)
			cancel()
			if err != nil {
				return v, "", http.StatusBadGateway, errors.New(accessState(err)["error"])
			}
		}
		v.May = func(o firetest.Object) bool { return mayTimeline(a, o) }
	}
	why := ""
	m := s.opts.Metrics
	switch {
	case m == nil:
		why = "this console reads no metrics"
	case !m.Enabled():
		why = metrics.ErrDisabled.Error()
	default:
		src, _, err := m.Effective(r.Context(), cluster)
		switch {
		case err != nil:
			why = "the cluster's metrics source cannot be read: " + err.Error()
		case src.Kind == metrics.KindNone || src.Kind == "":
			why = metrics.ErrNoSource.Error()
		default:
			sc, err := s.metricsScoper(r, cluster)
			if err != nil {
				if mr, ok := metricsRefusalOf(err); ok {
					why = mr.Message
				} else {
					why = err.Error()
				}
				break
			}
			client, err := m.ClientFor(r.Context(), src, s.running(cluster).cfg)
			if err != nil {
				why = err.Error()
				break
			}
			v.Querier = firetest.Bind(client, sc)
		}
	}
	return v, why, 0, nil
}

// mayActRecord says the person may see the console's own record of a change
// made through it, where the console keeps it: Watson's commands are the
// audit log's, a SuperAdmin's (Observability › Activity), as Automation's
// runs are; proposed changes are of who may approve them and a SuperViewer;
// fixes of who reads the cases.
func (s *Server) mayActRecord(r *http.Request, kind string) bool {
	switch kind {
	case planned.KindWatsonCommand, planned.KindConsoleDelete, planned.KindAutomationRun:
		return s.isSuperAdmin(r)
	case planned.KindApprovedChange:
		return s.maySeeCards(r)
	case planned.KindCaseFix:
		c, ok := s.fixesCaller(r)
		return ok && (c.Read || c.Change)
	}
	return false
}

// mayTimeline says the person may see a record about o: a node's when
// they may list nodes, a release's when they may read where Helm keeps
// it, a namespaced object's when the namespace is theirs; one of the
// whole cluster when every namespace is.
func mayTimeline(a *access.Access, o firetest.Object) bool {
	switch o.Kind {
	case "Node":
		return a.AllowCluster("nodes")
	case "HelmRelease":
		return a.Allow(live.ViewHelm, o.Namespace+"/"+o.Name)
	case "Namespace":
		return a.AllowNamespace(o.Name)
	case "", metrics.ObjectCluster:
		return a.AllowNamespace("")
	}
	return o.Namespace != "" && a.AllowNamespace(o.Namespace)
}

// buildTimeline answers a query as the request's person.
func (s *Server) buildTimeline(r *http.Request, q timelineQuery) (timeline.Answer, timeline.Viewer, int, error) {
	req, code, err := s.timelineRequest(r.Context(), q)
	if err != nil {
		return timeline.Answer{}, timeline.Viewer{}, code, err
	}
	v, why, code, err := s.timelineViewer(r, req.Cluster)
	if err != nil {
		return timeline.Answer{}, v, code, err
	}
	a, err := s.opts.Timeline.Builder.Build(r.Context(), v, req)
	switch {
	case errors.Is(err, timeline.ErrNotYours):
		return a, v, http.StatusForbidden, err
	case errors.Is(err, timeline.ErrWindow), errors.Is(err, timeline.ErrShow):
		return a, v, http.StatusBadRequest, err
	case err != nil:
		return a, v, http.StatusServiceUnavailable, err
	}
	if why != "" {
		// Why the store was not asked, in place of the Builder's own words.
		a.Cut = append([]string{"the cluster's store: " + why}, slices.DeleteFunc(a.Cut, func(c string) bool { return c == timeline.CutNoStore })...)
		if a.NoChart == timeline.NoChartStore {
			a.NoChart = "No chart: " + strings.TrimSuffix(why, ".") + "."
		}
		if a.Already != nil {
			for i := range a.Already.Unread {
				if a.Already.Unread[i].Why == timeline.CutNoStore {
					a.Already.Unread[i].Why = why
				}
			}
		}
	}
	return a, v, 0, nil
}

func (s *Server) getTimeline(w http.ResponseWriter, r *http.Request) {
	qs := r.URL.Query()
	a, _, code, err := s.buildTimeline(r, timelineQuery{Cluster: qs.Get("cluster"), Object: qs.Get("object"), From: qs.Get("from"), To: qs.Get("to"), Show: qs.Get("show"), Anomaly: qs.Get("anomaly")})
	if err != nil {
		jsonError(w, code, err.Error())
		return
	}
	b, _ := json.Marshal(answerOf(a))
	writeJSON(w, r, b)
}

// timelineNote is the ordered list as a case's note says it.
func timelineNote(a timeline.Answer) string {
	var b strings.Builder
	what := "the whole cluster " + a.Cluster
	if o := a.Object; o.Kind != "" {
		what = o.Kind + " " + o.Name
		if o.Namespace != "" {
			what = o.Kind + " " + o.Namespace + "/" + o.Name
		}
		what += " on " + a.Cluster
	}
	fmt.Fprintf(&b, "Timeline of %s, %s to %s UTC:\n", what, a.From.UTC().Format("Jan 2 15:04"), a.To.UTC().Format("Jan 2 15:04"))
	if w := a.Already.Words(); w != "" {
		b.WriteString(w + ".\n")
	}
	if w := a.Already.UnreadWords(); w != "" {
		b.WriteString(w + "\n")
	}
	for _, e := range a.Events {
		about := ""
		if e.About {
			about = "~"
		}
		fmt.Fprintf(&b, "- %s%s %s (%s)\n", about, e.At.UTC().Format("Jan 2 15:04"), e.Text, e.Source)
	}
	if len(a.Events) == 0 {
		b.WriteString("- nothing in the window\n")
	}
	for _, c := range a.Cut {
		fmt.Fprintf(&b, "Not read: %s\n", c)
	}
	return strings.TrimSpace(b.String())
}

// postTimelineCase is *Add to case*: the list as an internal note, as the
// cases' rights allow, then the chart as the case's evidence, through the
// person's own scoper.
func (s *Server) postTimelineCase(w http.ResponseWriter, r *http.Request) {
	sess, signedIn := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && !signedIn {
		jsonError(w, http.StatusUnauthorized, "sign in to add a timeline to a case")
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the timeline as application/json")
		return
	}
	var q timelineQuery
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, http.StatusBadRequest, "send {cluster, object, from, to, show, case} or {anomaly, case}")
		return
	}
	caseKey := strings.ToUpper(strings.TrimSpace(q.Case))
	if n, err := strconv.Atoi(strings.TrimPrefix(caseKey, "C-")); err != nil || n <= 0 {
		jsonError(w, http.StatusBadRequest, "name the case: C-51")
		return
	} else {
		caseKey = "C-" + strconv.Itoa(n)
	}
	if s.opts.Casework == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no cases")
		return
	}
	caller, ok := s.caseworkCaller(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "sign in to add a timeline to a case")
		return
	}
	record := func(cluster, outcome, detail string) {
		if s.opts.Audit == nil {
			return
		}
		ev := audit.Event{Action: timeline.ActionAddToCase, Cluster: cluster, Target: caseKey, Outcome: outcome, From: fromAddr(r), Detail: detail}
		if signedIn {
			ev.Who = audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}
		}
		s.opts.Audit.Record(ev)
	}
	// The cases' rights, as their own routes hold them (a message is a
	// change to a case): only those who work the cases add to one.
	if !caller.Approver {
		record(q.Cluster, audit.OutcomeDenied, "not added: the person does not work the cases")
		jsonError(w, http.StatusForbidden, "Only the people who work the cases (who may approve proposed changes, cases.approverRoles, or triage reports, issues.operatorRoles) add to a case.")
		return
	}
	a, v, code, err := s.buildTimeline(r, q)
	if err != nil {
		jsonError(w, code, err.Error())
		return
	}
	// The note first: the cases' rights decide whether anything is kept.
	if _, err := s.opts.Casework.Say(r.Context(), caseKey, casework.Message{Text: timelineNote(a), Internal: true}, caller); err != nil {
		outcome := audit.OutcomeFailed
		if errors.Is(err, casework.ErrDenied) {
			outcome = audit.OutcomeDenied
		}
		record(a.Cluster, outcome, "not added: "+err.Error())
		jsonError(w, caseworkStatus(err), err.Error())
		return
	}
	out := struct {
		Case    string `json:"case"`
		Lines   int    `json:"lines"`
		Charts  int    `json:"charts"`
		Message string `json:"message,omitempty"`
	}{Case: caseKey, Lines: len(a.Events)}
	switch {
	case a.Chart == nil || v.Querier == nil:
		out.Message = "the timeline has no chart to keep"
	case s.opts.Timeline.Evidence == nil:
		out.Message = "this console keeps no evidence charts; the list is on the case"
	default:
		by := caller.Email
		if by == "" {
			by = caller.Name
		}
		in := casework.EvidenceChartInput{Cluster: a.Cluster, Chart: a.Chart.Chart, Object: a.Object, From: a.From, To: a.To,
			Step: metrics.WindowOf(a.To, a.To.Sub(a.From), 30*time.Second).Step, Reason: casework.EvidenceTimeline, By: by}
		if a.Shaded != nil && a.Shaded.Ref != "" {
			in.AlertHistoryID = a.Shaded.Ref
		}
		charts := []casework.EvidenceChartInput{in}
		// The object's other figures, where no finding picked one: those with something to keep.
		for _, m := range a.More {
			if m.State == metrics.ChartReady {
				also := in
				also.Chart = m.Chart
				charts = append(charts, also)
			}
		}
		if err := s.opts.Timeline.Evidence.Snapshot(r.Context(), v.Querier, caseKey, charts); err != nil {
			out.Message = "the list is on the case; its chart could not be kept: " + err.Error()
		} else {
			out.Charts = len(charts)
		}
	}
	record(a.Cluster, audit.OutcomeOK, fmt.Sprintf("timeline of %s added: %d lines, %d charts%s", a.Cluster, out.Lines, out.Charts, prefixed("; ", out.Message)))
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}

// caseworkStatus is the HTTP status of a case's refusal.
func caseworkStatus(err error) int {
	switch {
	case errors.Is(err, casework.ErrDenied):
		return http.StatusForbidden
	case errors.Is(err, casework.ErrState):
		return http.StatusConflict
	case errors.Is(err, casework.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, casework.ErrInvalid):
		return http.StatusBadRequest
	}
	return http.StatusServiceUnavailable
}
