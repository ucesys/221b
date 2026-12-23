package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/credentials"
	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
)

// --- Administration › Observability › Metrics sources (Phase 14, MX-01, MX-03) ---
//
// A SuperAdmin sees every cluster's metrics source, what detection found,
// the last test, and the Role a proxy source needs; confirms what was
// found, edits, tests and removes a source. None of it changes a cluster:
// a source is 221B's own record (own), and its test reads (reads): an
// access review and GET requests to the store. The screens are
// AdminObservability and SourceDialog (docs/design/observability/).

// The audit log's actions of the metrics sources.
const (
	ActionMetricSourceSave   = "metrics.source.save"
	ActionMetricSourceRemove = "metrics.source.remove"
	ActionMetricSourceTest   = "metrics.source.test"
)

func (s *Server) metricSourcesRoutes() {
	s.handle("GET /api/v1/admin/metrics/sources", "metric-sources", s.getMetricSources)
	s.handle("GET /api/v1/admin/metrics/sources/{cluster}", "metric-source", s.getMetricSource)
	s.handle("PUT /api/v1/admin/metrics/sources/{cluster}", "metric-source-save", s.putMetricSource)
	s.handle("POST /api/v1/admin/metrics/sources/{cluster}/confirm", "metric-source-confirm", s.postMetricSourceConfirm)
	s.handle("POST /api/v1/admin/metrics/sources/{cluster}/test", "metric-source-test", s.postMetricSourceTest)
	s.handle("DELETE /api/v1/admin/metrics/sources/{cluster}", "metric-source-remove", s.deleteMetricSource)
	// The Role a proxy source needs, applied through Watson (metricsrole.go).
	s.handle("POST /api/v1/admin/metrics/sources/{cluster}/role", "metric-source-role", s.postMetricSourceRole)
	// What History's option sets (observabilityhistory.go).
	s.handle("GET /api/v1/admin/observability/history", "observability-history", s.getObservabilityHistory)
	// The review of the profiles (observabilityprofiles.go).
	s.handle("GET /api/v1/admin/observability/profiles", "observability-profiles", s.getObservabilityProfiles)
	s.handle("GET /api/v1/admin/observability/profiles/{cluster}", "observability-profiles-list", s.getObservabilityProfileList)
}

// metricSourcesView is the page: whether the chart lets the console ask
// for metrics at all, and a row a cluster.
type metricSourcesView struct {
	// Enabled is the chart's metrics.enabled.
	Enabled  bool              `json:"enabled"`
	Clusters []metricSourceRow `json:"clusters"`
}

// metricSourceRow is one cluster's row and dialog.
type metricSourceRow struct {
	Cluster     string `json:"cluster"`
	Name        string `json:"name"`
	Environment string `json:"environment,omitempty"`
	Local       bool   `json:"local,omitempty"`
	// Running says the connection's watches run: without them nothing
	// is detected and a proxy source cannot be tested.
	Running bool `json:"running"`
	// Source is what the cluster's metrics are read from, and From where
	// it comes: saved by a SuperAdmin, the chart's (metrics.source), or
	// none.
	Source metrics.Source `json:"source"`
	From   string         `json:"from"`
	// CredentialName names a direct source's credential.
	CredentialName string `json:"credentialName,omitempty"`
	// Found says how the source was found, in words: "Found: Prometheus
	// Operator", "Set by hand", "From the chart's values", "Nothing found".
	Found string `json:"found"`
	// Proposed is what detection would read from, first of Candidates,
	// each with its stack's name; nil when nothing was found.
	Proposed   *metricCandidate  `json:"proposed,omitempty"`
	Candidates []metricCandidate `json:"candidates"`
	// State sums the row up: off, none, proposed, untested, ready,
	// permission-missing or failing; StateText says it in words.
	State     string `json:"state"`
	StateText string `json:"stateText"`
	// Manifest is the Role (and its binding) a proxy source needs, the
	// saved one's or else the proposed one's, to apply by hand where the
	// chart does not.
	Manifest string `json:"manifest,omitempty"`
	// Monitors are the Prometheus Operator's monitors of the cluster that
	// honour their targets' labels, the namespace among them (the trap
	// "The scoping trusts the namespace label"); MonitorsState says whether
	// they could be listed (kube.Monitors…) and MonitorsText why not.
	Monitors      []platform.LabelMonitor `json:"monitors"`
	MonitorsState string                  `json:"monitorsState"`
	MonitorsText  string                  `json:"monitorsText,omitempty"`
	// MayApply says the dialog may offer Apply through Watson for the
	// Role, where a Prometheus is there and only the permission is
	// missing; ApplyRefused says why not, where the chart's values or the
	// connection allow no change, and the manifest is shown to copy.
	MayApply     bool   `json:"mayApply"`
	ApplyRefused string `json:"applyRefused,omitempty"`
	// InstallByHand says Install monitoring would only show the values to
	// apply by hand, since the console may not change the cluster (a
	// read-only connection): the row offers Show the values (MX-38).
	InstallByHand bool `json:"installByHand,omitempty"`
}

type metricCandidate struct {
	metrics.Source
	StackName string `json:"stackName"`
	// Instances is how many Prometheus objects an operator's Service
	// serves together.
	Instances int `json:"instances,omitempty"`
}

// metricSourceInput is what the dialog saves or tests.
type metricSourceInput struct {
	metrics.Source
	// Version is the source's version the edit was made over: 0 for none.
	Version int `json:"version"`
}

func (s *Server) mayEditMetricSources(w http.ResponseWriter, r *http.Request) bool {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin sees and changes the metrics sources.")
		return false
	}
	return true
}

// metricClusters are the connections, the local cluster's alone without
// a manager.
func (s *Server) metricClusters() []clusters.Summary {
	if s.opts.Clusters == nil {
		return []clusters.Summary{{Spec: clusters.Spec{ID: clusters.LocalID, Name: clusters.LocalID, Local: true}}}
	}
	return s.opts.Clusters.List()
}

func (s *Server) metricCluster(id string) (clusters.Summary, bool) {
	for _, c := range s.metricClusters() {
		if c.ID == id {
			return c, true
		}
	}
	return clusters.Summary{}, false
}

func (s *Server) getMetricSources(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	list := s.metricClusters()
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	v := metricSourcesView{Enabled: s.opts.Metrics.Enabled(), Clusters: []metricSourceRow{}}
	for _, c := range list {
		row, err := s.requestRow(r, c)
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		v.Clusters = append(v.Clusters, row)
	}
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

func (s *Server) getMetricSource(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	c, ok := s.metricCluster(r.PathValue("cluster"))
	if !ok {
		jsonError(w, http.StatusNotFound, "no cluster "+fmt.Sprintf("%q", r.PathValue("cluster")))
		return
	}
	row, err := s.requestRow(r, c)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	b, _ := json.Marshal(row)
	writeJSON(w, r, b)
}

// detected is what the cluster's cache shows of metrics stores; nil when
// its connection is not running.
func (s *Server) detected(cluster string) ([]platform.MetricsStore, bool) {
	cl := s.clusterOf(cluster)
	if cl == nil {
		return nil, false
	}
	return platform.DetectMetrics(cl), true
}

func (s *Server) metricSourceRow(ctx context.Context, c clusters.Summary) (metricSourceRow, error) {
	m := s.opts.Metrics
	src, from, err := m.Effective(ctx, c.ID)
	if err != nil {
		return metricSourceRow{}, err
	}
	row := metricSourceRow{Cluster: c.ID, Name: c.Name, Environment: c.Env, Local: c.Local, Source: src, From: from, Candidates: []metricCandidate{}}
	found, running := s.detected(c.ID)
	row.Running = running
	for _, f := range found {
		row.Candidates = append(row.Candidates, metricCandidate{Source: metrics.FromStore(c.ID, f), StackName: platform.StackName(f.Stack), Instances: f.Instances})
	}
	if len(row.Candidates) > 0 {
		p := row.Candidates[0]
		row.Proposed = &p
	}
	if src.Credential != "" && s.opts.Credentials != nil {
		if cr, err := s.opts.Credentials.Get(ctx, src.Credential); err == nil {
			row.CredentialName = cr.Name
		}
	}
	switch {
	case from == metrics.FromChart:
		row.Found = "From the chart's values (metrics.source)"
	case from == metrics.FromSaved && src.Stack != "":
		row.Found = "Found: " + platform.StackName(src.Stack)
	case from == metrics.FromSaved:
		row.Found = "Set by hand"
	case row.Proposed != nil:
		row.Found = "Found: " + row.Proposed.StackName
	case !running:
		row.Found = "Not looked for: the connection is not running"
	default:
		row.Found = "Nothing found"
	}
	row.State, row.StateText = metricState(m.Enabled(), src, from, row.Proposed)
	who := accountOf(c)
	switch {
	case src.Kind == metrics.KindProxy:
		row.Manifest = metrics.Manifest(src, who)
	case from == metrics.FromNone && row.Proposed != nil:
		row.Manifest = metrics.Manifest(row.Proposed.Source, who)
	}
	row.Monitors, row.MonitorsState, row.MonitorsText = s.labelMonitors(c.ID, src, row.Proposed)
	return row, nil
}

// labelMonitors lists a cluster's monitors that honour their targets'
// labels, from its cache: kube-state-metrics and the kubelet are expected
// there in the exporters' namespaces, which the scoping trusts with the
// node and volume families too: the source's (or, before one is saved,
// the proposed store's) and kube-system.
func (s *Server) labelMonitors(cluster string, src metrics.Source, proposed *metricCandidate) ([]platform.LabelMonitor, string, string) {
	cl := s.clusterOf(cluster)
	if cl == nil {
		return []platform.LabelMonitor{}, "not-running", "The connection to this cluster is not running, so its monitors cannot be listed."
	}
	state, text := kube.MonitorsListed, ""
	if m, ok := cl.(interface{ MonitorsState() (string, string) }); ok {
		state, text = m.MonitorsState()
	}
	exporters := []string{"kube-system"}
	switch {
	case src.Kind == metrics.KindProxy:
		exporters = append(exporters, src.Namespace)
	case proposed != nil:
		exporters = append(exporters, proposed.Namespace)
	}
	return platform.HonouringMonitors(cl, exporters), state, text
}

// requestRow is a cluster's row for the request's person: with whether
// the Role may be applied through Watson.
func (s *Server) requestRow(r *http.Request, c clusters.Summary) (metricSourceRow, error) {
	row, err := s.metricSourceRow(r.Context(), c)
	if err != nil {
		return row, err
	}
	row.ApplyRefused = s.applyRefusal(r, c)
	row.MayApply = row.ApplyRefused == ""
	if s.opts.Apps == nil || s.opts.Watson == nil {
		row.InstallByHand = true
	} else if why, _ := s.writeRefusal(r, c.ID, s.running(c.ID)); why != "" {
		row.InstallByHand = true
	}
	return row, nil
}

// metricState sums a cluster's source up.
func metricState(enabled bool, src metrics.Source, from string, proposed *metricCandidate) (string, string) {
	switch {
	case !enabled:
		return "off", "Metrics are off: the chart's metrics.enabled is false."
	case from == metrics.FromNone && proposed != nil:
		return "proposed", "Found " + proposed.StackName + ": confirm it, or set the source by hand."
	case src.Kind == metrics.KindNone:
		return "none", "No source: charts and early warnings are off for this cluster."
	case src.Test == nil:
		return "untested", "Not tested yet."
	case src.Test.OK:
		return "ready", "Ready."
	case src.Test.FailedStep == metrics.StepAccess:
		return "permission-missing", "Permission missing: " + src.Test.Error
	}
	return "failing", src.Test.Error
}

// readMetricSource reads the dialog's source for a cluster. An empty body
// is no source (ok, false) where empty is allowed.
func (s *Server) readMetricSource(w http.ResponseWriter, r *http.Request, cluster string, emptyOK bool) (metricSourceInput, bool, bool) {
	var in metricSourceInput
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	if err != nil {
		jsonError(w, http.StatusRequestEntityTooLarge, "the source is too large")
		return in, false, false
	}
	if strings.TrimSpace(string(body)) == "" && emptyOK {
		return in, false, true
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the source as application/json")
		return in, false, false
	}
	if err := json.Unmarshal(body, &in); err != nil {
		jsonError(w, http.StatusBadRequest, "the source is not valid: "+err.Error())
		return in, false, false
	}
	// What the dialog may not set: the server keeps these.
	in.Source.ID, in.Source.ConfirmedBy, in.Source.Test, in.Source.Version = "", "", nil, 0
	in.Source.Cluster = cluster
	if err := in.Source.Check(); err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return in, false, false
	}
	// A direct source's credential must serve a web address and cover it.
	if in.Source.Kind == metrics.KindDirect && in.Source.Credential != "" {
		if s.opts.Credentials == nil {
			jsonError(w, http.StatusBadRequest, "this console keeps no credentials")
			return in, false, false
		}
		if _, err := s.opts.Credentials.CheckChoice(r.Context(), in.Source.Credential, credentials.UseHTTP, in.Source.Address); err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return in, false, false
		}
	}
	// Found is what detection finds now, and no claim of the dialog's.
	in.Source.Stack = s.foundStack(cluster, in.Source)
	return in, true, true
}

// foundStack is the stack detection finds at exactly the source's place,
// or "": a source changed by hand says it was set by hand.
func (s *Server) foundStack(cluster string, src metrics.Source) string {
	if src.Kind != metrics.KindProxy {
		return ""
	}
	found, _ := s.detected(cluster)
	for _, f := range found {
		if metrics.SameReach(metrics.FromStore(cluster, f), src) {
			return f.Stack
		}
	}
	return ""
}

func (s *Server) saveMetricSource(w http.ResponseWriter, r *http.Request, src metrics.Source, version int) {
	src.ConfirmedBy, src.ConfirmedAt = repoBy(r), s.opts.Now().UTC()
	saved, err := s.opts.Metrics.Repo().Save(r.Context(), src, version)
	switch {
	case errors.Is(err, metrics.ErrConflict):
		jsonError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.writeAudit(r, saved.Cluster, audit.OutcomeOK, ActionMetricSourceSave, saved.Cluster, metricAudit(saved))
	c, _ := s.metricCluster(saved.Cluster)
	row, err := s.requestRow(r, c)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	b, _ := json.Marshal(row)
	writeJSON(w, r, b)
}

// metricAudit says what a source reads from: never a secret, which no
// source holds.
func metricAudit(src metrics.Source) string {
	var d string
	switch src.Kind {
	case metrics.KindProxy:
		d = fmt.Sprintf("through the API server: %s/%s:%d%s", src.Namespace, src.Service, src.Port, src.PathPrefix)
	case metrics.KindDirect:
		d = "at " + src.Address
		if src.Credential != "" {
			d += ", with the credential " + src.Credential
		}
	default:
		d = "none"
	}
	if src.ClusterLabel != "" {
		d += fmt.Sprintf(", cluster label %s=%s", src.ClusterLabel, src.ClusterValue)
	}
	if src.Stack != "" {
		d += ", found as " + platform.StackName(src.Stack)
	}
	return d
}

func (s *Server) putMetricSource(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	cluster := r.PathValue("cluster")
	if _, ok := s.metricCluster(cluster); !ok {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no cluster %q", cluster))
		return
	}
	in, _, ok := s.readMetricSource(w, r, cluster, false)
	if !ok {
		return
	}
	s.saveMetricSource(w, r, in.Source, in.Version)
}

// postMetricSourceConfirm saves what detection found: its first store, or
// the candidate the body names by namespace, Service and port.
func (s *Server) postMetricSourceConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	cluster := r.PathValue("cluster")
	if _, ok := s.metricCluster(cluster); !ok {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no cluster %q", cluster))
		return
	}
	var in struct {
		Namespace string `json:"namespace"`
		Service   string `json:"service"`
		Port      int    `json:"port"`
		Version   int    `json:"version"`
	}
	if b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10)); err != nil || (len(strings.TrimSpace(string(b))) > 0 && json.Unmarshal(b, &in) != nil) {
		jsonError(w, http.StatusBadRequest, "name the store to confirm by its namespace, service and port")
		return
	}
	found, running := s.detected(cluster)
	if !running {
		jsonError(w, http.StatusServiceUnavailable, "the connection to this cluster is not running, so nothing was found to confirm")
		return
	}
	for _, f := range found {
		if in.Service != "" && (f.Namespace != in.Namespace || f.Service != in.Service || (in.Port != 0 && f.Port != in.Port)) {
			continue
		}
		s.saveMetricSource(w, r, metrics.FromStore(cluster, f), in.Version)
		return
	}
	jsonError(w, http.StatusNotFound, "detection found no such metrics store in this cluster: set the source by hand")
}

func (s *Server) deleteMetricSource(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	cluster := r.PathValue("cluster")
	if err := s.opts.Metrics.Repo().Remove(r.Context(), cluster); err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.writeAudit(r, cluster, audit.OutcomeOK, ActionMetricSourceRemove, cluster, "the cluster's metrics source removed")
	w.WriteHeader(http.StatusNoContent)
}

// metricTestView is a test's outcome, with the Role the source needs.
type metricTestView struct {
	metrics.TestResult
	Manifest string `json:"manifest,omitempty"`
	// Recorded says the outcome was kept with the saved source.
	Recorded bool `json:"recorded"`
}

// postMetricSourceTest tests the source in the body (the dialog's, before
// it is saved), or the cluster's own without one. A test of the saved
// source, or of one that reads from the same place, is kept with it.
func (s *Server) postMetricSourceTest(w http.ResponseWriter, r *http.Request) {
	if !s.mayEditMetricSources(w, r) {
		return
	}
	cluster := r.PathValue("cluster")
	c, ok := s.metricCluster(cluster)
	if !ok {
		jsonError(w, http.StatusNotFound, fmt.Sprintf("no cluster %q", cluster))
		return
	}
	in, given, ok := s.readMetricSource(w, r, cluster, true)
	if !ok {
		return
	}
	m := s.opts.Metrics
	saved, from, err := m.Effective(r.Context(), cluster)
	if err != nil {
		jsonError(w, http.StatusBadGateway, err.Error())
		return
	}
	src := saved
	if given {
		src = in.Source
	}
	conn := s.running(cluster)
	env := metrics.TestEnv{}
	if conn.cl != nil {
		env.Objects = conn.cl
	}
	// The test's queries are narrowed as a person's are, for the source
	// tested: its cluster label holds before it is saved.
	if sc, err := s.metricsScoperOf(r, cluster, src); err == nil {
		env.Scoper = sc
	}
	res := m.TestSource(r.Context(), src, conn.cfg, env)
	v := metricTestView{TestResult: res}
	v.Manifest = metrics.Manifest(src, accountOf(c))
	if from == metrics.FromSaved && metrics.SameReach(saved, src) && src.Kind != metrics.KindNone && m.Enabled() {
		if err := m.Repo().NoteTest(r.Context(), cluster, saved.Version, res.LastTest(s.opts.Now(), repoBy(r))); err == nil {
			v.Recorded = true
		}
	}
	if from == metrics.FromChart && m.Enabled() && m.NoteChartTest(cluster, src, res.LastTest(s.opts.Now(), repoBy(r))) {
		v.Recorded = true
	}
	outcome := "passed"
	if !res.OK {
		outcome = "failed at " + res.FailedStep
	}
	s.writeAudit(r, cluster, audit.OutcomeOK, ActionMetricSourceTest, cluster, metricAudit(src)+": "+outcome)
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

// chartTestAge is how long the console's own test of the chart's source
// stands before Getting started asks it again.
const chartTestAge = 10 * time.Minute

// testChartSource tests the chart's source of a cluster as the console
// itself, when it was not tested lately: Getting started's step Metrics
// counts a source whose test passes, and the chart's source is set by the
// chart, never saved by a person who would test it (MX-39). It reads only:
// the Service, a review of the console's own right, and the store's GETs.
func (s *Server) testChartSource(ctx context.Context, cluster string, src metrics.Source) metrics.Source {
	if src.Test != nil && s.opts.Now().Sub(src.Test.At) < chartTestAge {
		return src
	}
	conn := s.running(cluster)
	if conn.cl == nil {
		return src
	}
	env := metrics.TestEnv{Objects: conn.cl}
	if sc, err := s.MetricsScoperFor(ctx, cluster, kube.Person{}, src); err == nil {
		env.Scoper = sc
	}
	res := s.opts.Metrics.TestSource(ctx, src, conn.cfg, env)
	lt := res.LastTest(s.opts.Now(), "the console")
	if s.opts.Metrics.NoteChartTest(cluster, src, lt) {
		src.Test = &lt
	}
	return src
}

// metricCredentialUses are the credentials the metrics sources name, for
// Administration › Credentials' Used by (CR-06).
func (s *Server) metricCredentialUses(ctx context.Context) ([]credentials.Ref, error) {
	list, err := s.opts.Metrics.Repo().List(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, c := range s.metricClusters() {
		names[c.ID] = c.Name
	}
	var out []credentials.Ref
	for _, src := range list {
		if src.Kind == metrics.KindDirect && src.Credential != "" {
			name := names[src.Cluster]
			if name == "" {
				name = src.Cluster
			}
			out = append(out, credentials.Ref{Credential: src.Credential, What: "Metrics source of " + name, Where: "Administration › Observability › Metrics sources"})
		}
	}
	return out, nil
}
