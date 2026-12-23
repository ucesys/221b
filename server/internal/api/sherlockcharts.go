package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/promql/parser"

	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// --- Sherlock answers with a chart (Phase 14, M1; MX-09, MX-15) ---
//
// An answer keeps a reference to the chart of each query_metrics call it
// made (sherlock.ChartRef): the query as it ran, narrowed to the asker,
// and its window; never the samples. The browser draws one by asking for
// its series here, by the answer's id and the chart's place in it, never
// with a query of its own:
//
//	GET /api/v1[/clusters/{cluster}]/sherlock/charts/{message}/{chart}
//	GET /api/v1/aiops/cases/{id}/sherlock/charts/{message}/{chart}
//	GET /api/v1/aiops/proposals/{id}/sherlock/charts/{message}/{chart}
//
// the first in the person's own conversation, the others in a case's and
// a proposed change's, which everyone who reads them shares (SR-19). The
// query is run again as the reader, never as the asker: through the
// reader's own Scoper (metricsScoper) and the client's limits, exactly as
// the drawers' charts are read, so that one who may see less gets less, or
// a refusal that says the right it needs. It answers in the drawers'
// shape, one chart with the store's reach, and changes and keeps nothing.

func (s *Server) sherlockChartRoutes() {
	const tail = "/charts/{message}/{chart}"
	for _, base := range []string{"/api/v1/", "/api/v1/clusters/{cluster}/"} {
		s.handle("GET "+base+"sherlock"+tail, "sherlock-chart", s.getSherlockChart)
	}
	if s.opts.Casework != nil {
		s.handle("GET "+casework.Prefix+"/{id}/sherlock"+tail, "case-sherlock-chart", s.getCaseSherlockChart)
	}
	if s.opts.Cards != nil {
		s.handle("GET /api/v1/aiops/proposals/{id}/sherlock"+tail, "cases-proposal-sherlock-chart", s.getProposalSherlockChart)
	}
}

// getSherlockChart draws a chart of an answer in the person's own
// conversation: only their session's conversation is looked in.
func (s *Server) getSherlockChart(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.lookup(w, r); !ok {
		return
	}
	s.drawAnswerChart(w, r, convKey(r))
}

// getCaseSherlockChart draws a chart of an answer in a case's
// conversation, for whoever may read it.
func (s *Server) getCaseSherlockChart(w http.ResponseWriter, r *http.Request) {
	_, _, key, _, ok := s.caseChat(w, r, false, false)
	if !ok {
		return
	}
	s.drawAnswerChart(w, r, key)
}

// getProposalSherlockChart draws a chart of an answer in a proposed
// change's conversation, for whoever may read it.
func (s *Server) getProposalSherlockChart(w http.ResponseWriter, r *http.Request) {
	_, key, _, _, ok := s.proposalChat(w, r, false, false)
	if !ok {
		return
	}
	s.drawAnswerChart(w, r, key)
}

// drawAnswerChart answers the chart an answer of key's conversation
// holds, read as the request's person.
func (s *Server) drawAnswerChart(w http.ResponseWriter, r *http.Request, key sherlock.Key) {
	msg, err1 := strconv.Atoi(r.PathValue("message"))
	index, err2 := strconv.Atoi(r.PathValue("chart"))
	if err1 != nil || err2 != nil {
		jsonError(w, http.StatusBadRequest, "name an answer and a chart by their numbers")
		return
	}
	ref, err := s.opts.Sherlock.Conversation(key).Chart(msg, index)
	if err != nil {
		jsonError(w, http.StatusNotFound, "answer "+strconv.Itoa(msg)+" of this conversation has no chart "+strconv.Itoa(index+1))
		return
	}
	cluster := key.Cluster
	v := metricChartsView{Cluster: cluster, ClusterName: s.metricClusterName(cluster), Kind: "answer", Name: ref.Title, Charts: []metrics.ChartAnswer{}}
	v.MaySetSource = s.isSuperAdmin(r)
	v.Window = &metricChartsWindow{Start: ref.Start, End: ref.End, StepSeconds: ref.StepSeconds}
	write := func() {
		b, _ := json.Marshal(v)
		writeJSON(w, r, b)
	}
	m := s.opts.Metrics
	if m == nil || !m.Enabled() {
		// Nothing is asked of any cluster.
		v.State, v.Message = MetricsOff, metrics.ErrDisabled.Error()
		if m == nil {
			v.Message = errNoMetrics.Error()
		}
		write()
		return
	}
	v.InFlight = m.Limits().InFlight
	src, _, err := m.Effective(r.Context(), cluster)
	if err != nil {
		jsonError(w, http.StatusBadGateway, "the cluster's metrics source cannot be read: "+err.Error())
		return
	}
	if src.Kind == metrics.KindNone || src.Kind == "" {
		v.State, v.Message = MetricsNoSource, metrics.ErrNoSource.Error()
		write()
		return
	}
	v.Source = &metricChartsSource{Kind: src.Kind}
	if src.Stack != "" {
		v.Source.StackName = platform.StackName(src.Stack)
	}
	if src.Test != nil {
		v.Source.ScrapeIntervalSeconds, v.Source.RetentionSeconds = src.Test.ScrapeIntervalSeconds, src.Test.RetentionSeconds
	}
	// The reader, never the asker: nothing leaves before the query is
	// narrowed to the one who asks to see it now.
	sc, err := s.metricsScoper(r, cluster)
	if err != nil {
		if mr, ok := metricsRefusalOf(err); ok {
			jsonError(w, mr.Status, mr.Message)
			return
		}
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	client, _, err := m.Client(r.Context(), cluster, s.running(cluster).cfg)
	if err != nil {
		v.State, v.Message = MetricsUnreachable, err.Error()
		write()
		return
	}
	step := time.Duration(ref.StepSeconds) * time.Second
	win := metrics.Window{Start: ref.Start, End: ref.End, Step: step}
	chart := metrics.Chart{Key: "answer", Title: ref.Title, Subtitle: ref.About, Unit: ref.Unit, Wide: true, Lines: []metrics.Line{
		{Key: "value", Name: "value", Role: metrics.RoleUse, Main: true, By: metrics.BySeries, Query: ref.Run},
	}}
	v.Charts = metrics.Charts(r.Context(), client, sc, []metrics.Chart{chart}, win, client.Reach(r.Context(), src.Test))
	// The query as it was asked, as the answer's steps show it: never the
	// asker's narrowed form, which names what they may see.
	for i := range v.Charts {
		v.Charts[i].Queries = []string{ref.Query}
		v.Charts[i].Metrics = metricNames(ref.Query)
	}
	v.State, v.Message = tabState(v.Charts)
	write()
}

// metricNames are the metrics a query names, in order: what a chart that
// matched nothing says it looked for.
func metricNames(query string) []string {
	out := []string{}
	expr, err := parser.NewParser(parser.Options{}).ParseExpr(query)
	if err != nil {
		return out
	}
	for _, sel := range parser.ExtractSelectors(expr) {
		for _, m := range sel {
			if m != nil && m.Name == labels.MetricName && m.Type == labels.MatchEqual && !slices.Contains(out, m.Value) {
				out = append(out, m.Value)
			}
		}
	}
	return out
}
