package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/platform"
)

// --- The drawers' Metrics tabs (Phase 14, MX-09) ---
//
// One read for each kind of object a drawer shows, answering its charts
// over a window from the catalogue (metrics.Catalogue), every query
// narrowed to the person (metricsScoper) and held to the cluster's limits:
//
//	GET /api/v1[/clusters/{cluster}]/metrics/pods/{namespace}/{name}
//	GET /api/v1[/clusters/{cluster}]/metrics/workloads/{kind}/{namespace}/{name}
//	GET /api/v1[/clusters/{cluster}]/metrics/nodes/{name}
//	GET /api/v1[/clusters/{cluster}]/metrics/claims/{namespace}/{name}
//
// with ?window=1h|6h|24h|7d (6h as built in), or ?start=&end= in RFC 3339
// for a window narrowed on a chart, and for a pod ?by=container. It
// changes nothing and keeps nothing: the store is asked each time (within
// the client's 15-second cache). The tab's states are the drawing's
// (MetricsStates): metrics off, no source, the source cannot be reached,
// the person may not see these series, nothing for this object, and for
// each chart a query that matched nothing, failed, was cut off or cut.

func (s *Server) metricChartsRoutes() {
	s.data("metrics/pods/{namespace}/{name}", "metrics-pod", s.podMetrics)
	s.data("metrics/workloads/{kind}/{namespace}/{name}", "metrics-workload", s.workloadMetrics)
	s.data("metrics/nodes/{name}", "metrics-node", s.nodeMetrics)
	s.data("metrics/claims/{namespace}/{name}", "metrics-claim", s.claimMetrics)
}

// The states of a Metrics tab.
const (
	MetricsReady       = "ready"       // charts, each with its own state
	MetricsOff         = "off"         // the chart's metrics.enabled is false
	MetricsNoSource    = "none"        // the cluster has no source
	MetricsUnreachable = "unreachable" // the source could not be asked
	MetricsRefused     = "refused"     // the person may read none of these series
	MetricsEmpty       = "empty"       // the source has no series of this object
)

// metricChartsView is a Metrics tab.
type metricChartsView struct {
	Cluster     string `json:"cluster"`
	ClusterName string `json:"clusterName"`
	Kind        string `json:"kind"`
	Namespace   string `json:"namespace,omitempty"`
	Name        string `json:"name"`
	State       string `json:"state"`
	Message     string `json:"message,omitempty"`
	// MaySetSource: a SuperAdmin, who is offered to set the source.
	MaySetSource bool                  `json:"maySetSource,omitempty"`
	Source       *metricChartsSource   `json:"source,omitempty"`
	Window       *metricChartsWindow   `json:"window,omitempty"`
	Charts       []metrics.ChartAnswer `json:"charts"`
	// Started is when a pod started, a moment its charts mark.
	Started *time.Time `json:"started,omitempty"`
	// InFlight is how many queries a cluster takes at a time.
	InFlight int `json:"inFlight"`
}

// metricChartsSource says what the charts are read from.
type metricChartsSource struct {
	Kind      string `json:"kind"`
	StackName string `json:"stackName,omitempty"`
	// ScrapeIntervalSeconds and RetentionSeconds are the last test's; 0
	// when not known.
	ScrapeIntervalSeconds int   `json:"scrapeIntervalSeconds"`
	RetentionSeconds      int64 `json:"retentionSeconds"`
}

// metricChartsWindow is the window the charts cover.
type metricChartsWindow struct {
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	StepSeconds int       `json:"stepSeconds"`
	// RateSeconds is the range a counter's rate is read over.
	RateSeconds int `json:"rateSeconds"`
	// Span is the window button it is ("6h"), "" for a narrowed one.
	Span string `json:"span,omitempty"`
}

// metricWindows are the window buttons.
var metricWindows = map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}

// The shortest and the longest window a chart may be narrowed or widened to.
const (
	minMetricWindow = 5 * time.Minute
	maxMetricWindow = 31 * 24 * time.Hour
)

func (s *Server) podMetrics(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !s.mayList(w, r, cl, "pods", ns) {
		return
	}
	t := metrics.Target{Kind: metrics.ChartPod, Namespace: ns, Name: name, ByContainer: r.URL.Query().Get("by") == "container"}
	var started *time.Time
	if p, _ := cl.Object("pods", ns, name).(*corev1.Pod); p != nil && p.Status.StartTime != nil {
		at := p.Status.StartTime.UTC()
		started = &at
	}
	s.answerMetrics(w, r, t, started)
}

// workloadKinds are the workloads whose pods the catalogue charts.
var workloadKinds = []string{"deployments", "statefulsets", "daemonsets", "replicasets", "jobs", "cronjobs"}

func (s *Server) workloadMetrics(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	kind, ns, name := r.PathValue("kind"), r.PathValue("namespace"), r.PathValue("name")
	if !slices.Contains(workloadKinds, kind) {
		jsonError(w, http.StatusNotFound, "no charts for "+strconv.Quote(kind)+": the workloads charted are "+joinList(workloadKinds))
		return
	}
	if !s.mayList(w, r, cl, kind, ns) {
		return
	}
	t := metrics.Target{Kind: metrics.ChartWorkload, WorkloadKind: kind, Namespace: ns, Name: name, Pods: workloadPods(cl, kind, ns, name)}
	s.answerMetrics(w, r, t, nil)
}

// nodeMetrics charts a node for anyone who may see it in a drawer: the
// scoping, not this read, decides whether its series may be read, so that
// one who may not list nodes is told so.
func (s *Server) nodeMetrics(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	n, _ := cl.Object("nodes", "", r.PathValue("name")).(*corev1.Node)
	if n == nil {
		jsonError(w, http.StatusNotFound, "no node named "+strconv.Quote(r.PathValue("name")))
		return
	}
	s.answerMetrics(w, r, metrics.Target{Kind: metrics.ChartNode, Name: n.Name, Address: nodeAddress(n)}, nil)
}

func (s *Server) claimMetrics(w http.ResponseWriter, r *http.Request) {
	_, cl, ok := s.lookup(w, r)
	if !ok {
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	if !s.mayList(w, r, cl, "persistentvolumeclaims", ns) {
		return
	}
	s.answerMetrics(w, r, metrics.Target{Kind: metrics.ChartClaim, Namespace: ns, Name: name}, nil)
}

// nodeAddress is the address node exporter's instance carries: the node's
// InternalIP, else its first address.
func nodeAddress(n *corev1.Node) string {
	for _, a := range n.Status.Addresses {
		if a.Type == corev1.NodeInternalIP {
			return a.Address
		}
	}
	if len(n.Status.Addresses) > 0 {
		return n.Status.Addresses[0].Address
	}
	return ""
}

// workloadPods are the pods of a workload in the cache, by their owners.
func workloadPods(cl Cluster, kind, ns, name string) []string {
	var out []string
	for _, o := range cl.Objects("pods", ns) {
		p, ok := o.(*corev1.Pod)
		if ok && ownedBy(cl, ns, p.OwnerReferences, kind, name, 0) {
			out = append(out, p.Name)
		}
	}
	slices.Sort(out)
	return out
}

// ownedBy says whether owner references lead to the workload, through a
// ReplicaSet to its Deployment and a Job to its CronJob.
func ownedBy(cl Cluster, ns string, refs []metav1.OwnerReference, kind, name string, depth int) bool {
	if depth > 3 {
		return false
	}
	for _, ref := range refs {
		if ref.Controller != nil && !*ref.Controller {
			continue
		}
		res := resourceOfKind(ref.Kind)
		if res == kind && ref.Name == name {
			return true
		}
		switch res {
		case "replicasets":
			if rs, _ := cl.Object("replicasets", ns, ref.Name).(*appsv1.ReplicaSet); rs != nil && ownedBy(cl, ns, rs.OwnerReferences, kind, name, depth+1) {
				return true
			}
		case "jobs":
			if j, _ := cl.Object("jobs", ns, ref.Name).(*batchv1.Job); j != nil && ownedBy(cl, ns, j.OwnerReferences, kind, name, depth+1) {
				return true
			}
		}
	}
	return false
}

func resourceOfKind(kind string) string {
	switch kind {
	case "Deployment":
		return "deployments"
	case "StatefulSet":
		return "statefulsets"
	case "DaemonSet":
		return "daemonsets"
	case "ReplicaSet":
		return "replicasets"
	case "Job":
		return "jobs"
	case "CronJob":
		return "cronjobs"
	}
	return ""
}

// metricWindow reads the window a request asks for, given the store's
// scrape interval.
func (s *Server) metricWindow(r *http.Request, scrape time.Duration) (metrics.Window, string, error) {
	now := s.opts.Now().UTC().Truncate(time.Second)
	qs := r.URL.Query()
	if qs.Get("start") != "" || qs.Get("end") != "" {
		start, err1 := time.Parse(time.RFC3339, qs.Get("start"))
		end, err2 := time.Parse(time.RFC3339, qs.Get("end"))
		if err1 != nil || err2 != nil {
			return metrics.Window{}, "", errors.New("start and end are moments in RFC 3339, such as 2026-12-01T14:00:00Z")
		}
		if end.After(now) {
			end = now
		}
		span := end.Sub(start)
		if span < minMetricWindow || span > maxMetricWindow {
			return metrics.Window{}, "", errors.New("a window is from 5 minutes to 31 days long, and ends no later than now")
		}
		return metrics.WindowOf(end.UTC(), span, scrape), "", nil
	}
	name := qs.Get("window")
	if name == "" {
		name = "6h"
	}
	span, ok := metricWindows[name]
	if !ok {
		return metrics.Window{}, "", errors.New("the window is 1h, 6h, 24h or 7d")
	}
	return metrics.WindowOf(now, span, scrape), name, nil
}

// answerMetrics answers a Metrics tab: its state, and its charts when the
// source can be asked.
func (s *Server) answerMetrics(w http.ResponseWriter, r *http.Request, t metrics.Target, started *time.Time) {
	cluster := clusterID(r)
	v := metricChartsView{Cluster: cluster, ClusterName: s.metricClusterName(cluster), Kind: t.Kind, Namespace: t.Namespace, Name: t.Name, Charts: []metrics.ChartAnswer{}, Started: started}
	m := s.opts.Metrics
	v.InFlight = m.Limits().InFlight
	v.MaySetSource = s.isSuperAdmin(r)
	write := func() {
		b, _ := json.Marshal(v)
		writeJSON(w, r, b)
	}
	if !m.Enabled() {
		v.State, v.Message = MetricsOff, metrics.ErrDisabled.Error()
		write()
		return
	}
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
	scrape := 30 * time.Second
	v.Source = &metricChartsSource{Kind: src.Kind}
	if src.Stack != "" {
		v.Source.StackName = platform.StackName(src.Stack)
	}
	if src.Test != nil {
		v.Source.ScrapeIntervalSeconds, v.Source.RetentionSeconds = src.Test.ScrapeIntervalSeconds, src.Test.RetentionSeconds
		if src.Test.ScrapeIntervalSeconds > 0 {
			scrape = time.Duration(src.Test.ScrapeIntervalSeconds) * time.Second
		}
	}
	win, span, err := s.metricWindow(r, scrape)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	v.Window = &metricChartsWindow{Start: win.Start, End: win.End, StepSeconds: int(win.Step / time.Second), RateSeconds: int(win.Rate / time.Second), Span: span}
	charts, err := metrics.Catalogue(t, win)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Who asks first: nothing leaves before the query is narrowed to them.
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
	v.Charts = metrics.Charts(r.Context(), client, sc, charts, win)
	v.State, v.Message = tabState(v.Charts)
	write()
}

// tabState sums a tab's charts up: refused or unreachable when every
// chart is, empty when none has a series.
func tabState(charts []metrics.ChartAnswer) (string, string) {
	count := map[string]int{}
	first := map[string]string{}
	for i := range charts {
		c := &charts[i]
		if c.State == metrics.ChartRefused {
			// What a refused query would have read is not the person's.
			c.Queries = nil
		}
		st := c.State
		if st == metrics.ChartTimeout || st == metrics.ChartBusy {
			st = metrics.ChartFailed
		}
		count[st]++
		if _, ok := first[st]; !ok {
			first[st] = c.Message
		}
	}
	switch n := len(charts); {
	case n == 0:
		return MetricsEmpty, ""
	case count[metrics.ChartRefused] == n:
		return MetricsRefused, first[metrics.ChartRefused]
	case count[metrics.ChartFailed] == n:
		return MetricsUnreachable, first[metrics.ChartFailed]
	case count[metrics.ChartEmpty] == n:
		return MetricsEmpty, ""
	}
	return MetricsReady, ""
}

// metricClusterName is what a cluster is called.
func (s *Server) metricClusterName(id string) string {
	if c, ok := s.metricCluster(id); ok && c.Name != "" {
		return c.Name
	}
	return id
}

func joinList(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	out := ""
	for i, x := range xs {
		switch {
		case i == 0:
			out = x
		case i == len(xs)-1:
			out += " and " + x
		default:
			out += ", " + x
		}
	}
	return out
}
