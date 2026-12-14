// Package clusteralerts reads the cluster's own alerts (Phase 14 M3,
// MX-27; decision 26 of the M3 contract; docs/observability.md, "Alerts
// the cluster already has"): the alerting rules a cluster's Prometheus
// evaluates itself, shown under Observability › Alerts as the cluster's
// own, on the Timeline, and starting the same diagnosis as Kubernetes'
// alerts.
//
// What fires is read from the store's ALERTS series through the asker's
// own Querier, now or at a past moment, so the scoping of every query
// (promscope) narrows it to what the person may see, and their past is the
// store's: as far back as it keeps ALERTS, nothing kept by 221B. What each
// alert says (its summary, description and runbook) is the store's
// /api/v1/alerts, read as the console and joined only to the series the
// asker got. On a store several clusters share, only the alerts that carry
// this cluster's label are joined.
//
// critical is shown as an error and warning as a warning; info and none,
// and kube-prometheus-stack's Watchdog and InfoInhibitor, are left out: they
// say nothing is wrong. A severity the rule names otherwise, or none, is a
// warning: someone wrote the rule to be told.
package clusteralerts

import (
	"context"
	"fmt"
	"hash/fnv"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
)

// Kind is the kind of the cluster's own alerts, as Observability › Alerts
// and the Alert diagnosis job name it.
const Kind = "prometheus"

// The console's severities of the cluster's own alerts.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// LeftOut are the alerts that say nothing is wrong, by name.
var LeftOut = []string{"Watchdog", "InfoInhibitor"}

// leftOutSeverities are the severities that say nothing is wrong.
var leftOutSeverities = []string{"info", "none"}

// Severity is the console's severity of a rule's severity label, and false
// for an alert that is left out.
func Severity(name, severity string) (string, bool) {
	if slices.Contains(LeftOut, name) {
		return "", false
	}
	s := strings.ToLower(strings.TrimSpace(severity))
	switch {
	case slices.Contains(leftOutSeverities, s):
		return "", false
	case s == "critical" || s == "error":
		return SeverityError, true
	}
	return SeverityWarning, true
}

// Alert is one of the cluster's own alerts, firing at the moment asked.
type Alert struct {
	Cluster string `json:"cluster"`
	// Key tells it apart in its cluster, from its name and labels:
	// "prometheus:ExecutorRestarting:9f3c2a1b".
	Key string `json:"key"`
	// Name is its alertname; Severity the console's (error or warning),
	// StoreSeverity the rule's own label.
	Name          string `json:"name"`
	Severity      string `json:"severity"`
	StoreSeverity string `json:"storeSeverity,omitempty"`
	// Object is what it is about, from its labels: a pod, a workload, a
	// claim, a node, a namespace (Kind "Namespace"), or the whole cluster
	// (Kind "Cluster").
	Object firetest.Object `json:"-"`
	// Labels are its labels, without __name__ and alertstate.
	Labels map[string]string `json:"labels"`
	// Summary, Description and Runbook are the rule's annotations, where
	// the store's alerts gave them for this series.
	Summary     string `json:"summary,omitempty"`
	Description string `json:"description,omitempty"`
	Runbook     string `json:"runbookUrl,omitempty"`
	// Since is when it became active (pending, then firing), from
	// ALERTS_FOR_STATE, else the store's alerts; nil where neither says.
	Since *time.Time `json:"since,omitempty"`
	// Value is the value that fired it, where the store's alerts gave it.
	Value string `json:"value,omitempty"`
}

// Store is how the cluster's series are told apart on a store several
// clusters share: its label and value; both "" for a cluster's own store.
type Store struct {
	ClusterLabel, ClusterValue string
}

// Resolve says what an alert's labels are about, as metrics.Resolver
// does against the cluster's cache.
type Resolve func(labels map[string]string) metrics.Object

// ReadOptions are what Read needs beyond the Querier.
type ReadOptions struct {
	Cluster string
	// At is the moment; zero is now.
	At time.Time
	// Alerts are the store's alerts now, read as the console
	// (metrics.Client.Alerts); nil leaves the alerts without their words.
	Alerts func(ctx context.Context) ([]metrics.StoreAlert, error)
	// Store is the shared store's label, where it is one.
	Store Store
	// Resolve names each alert's object; nil reads its labels alone.
	Resolve Resolve
}

// The series Read asks for. Their names are not narrowed by anything but
// the asker's scoper.
const (
	firingQuery = `ALERTS{alertstate="firing"}`
	sinceQuery  = `ALERTS_FOR_STATE`
)

// Read is the cluster's own alerts firing at the moment, as q may see
// them, the newest first. An error is the store's or the scoper's: nothing
// is known then. The store's alerts are joined where they can be read; a
// failure to read them leaves the alerts without their words, and Cut says
// so.
func Read(ctx context.Context, q firetest.Querier, o ReadOptions) (alerts []Alert, cut []string, err error) {
	res, err := q.Query(ctx, firingQuery, o.At)
	if err != nil {
		return nil, nil, err
	}
	cut = append(cut, res.Cut...)
	since := map[string]time.Time{}
	if s, err := q.Query(ctx, sinceQuery, o.At); err == nil {
		for _, ser := range s.Series {
			if len(ser.Points) > 0 {
				since[labelKey(ser.Labels, o.Store, "alertstate")] = time.Unix(int64(ser.Points[len(ser.Points)-1].V), 0).UTC()
			}
		}
	} else {
		cut = append(cut, "when each began cannot be read: "+err.Error())
	}
	words := map[string]metrics.StoreAlert{}
	if o.Alerts != nil {
		list, err := o.Alerts(ctx)
		if err != nil {
			cut = append(cut, "what each says cannot be read: "+err.Error())
		}
		for _, a := range list {
			if o.Store.ClusterLabel != "" && a.Labels[o.Store.ClusterLabel] != o.Store.ClusterValue {
				// Another cluster's, or one that cannot be told apart.
				continue
			}
			words[labelKey(a.Labels, o.Store, "alertstate")] = a
		}
	}
	for _, ser := range res.Series {
		lbl := map[string]string{}
		for k, v := range ser.Labels {
			if k != "__name__" && k != "alertstate" {
				lbl[k] = v
			}
		}
		name := lbl["alertname"]
		sev, ok := Severity(name, lbl["severity"])
		if !ok || name == "" {
			continue
		}
		k := labelKey(lbl, o.Store)
		a := Alert{Cluster: o.Cluster, Key: AlertKey(name, k), Name: name, Severity: sev, StoreSeverity: lbl["severity"], Labels: lbl, Object: objectOf(o.Cluster, lbl, o.Resolve)}
		if w, ok := words[k]; ok {
			a.Summary, a.Description, a.Runbook, a.Value = w.Annotations["summary"], w.Annotations["description"], w.Annotations["runbook_url"], w.Value
			if !w.ActiveAt.IsZero() {
				at := w.ActiveAt.UTC()
				a.Since = &at
			}
		}
		if t, ok := since[k]; ok {
			a.Since = &t
		}
		alerts = append(alerts, a)
	}
	sort.SliceStable(alerts, func(i, j int) bool {
		a, b := alerts[i], alerts[j]
		if (a.Since == nil) != (b.Since == nil) {
			return a.Since != nil
		}
		if a.Since != nil && !a.Since.Equal(*b.Since) {
			return a.Since.After(*b.Since)
		}
		return a.Key < b.Key
	})
	return alerts, cut, nil
}

// labelKey is a label set as one string, sorted, without the shared
// store's label and the names left out.
func labelKey(labels map[string]string, st Store, without ...string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		if k == "__name__" || (st.ClusterLabel != "" && k == st.ClusterLabel) || slices.Contains(without, k) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%q,", k, labels[k])
	}
	return b.String()
}

// AlertKey is an alert's key in its cluster: its name and a fingerprint of
// its labels.
func AlertKey(name, labels string) string {
	h := fnv.New64a()
	h.Write([]byte(labels))
	return fmt.Sprintf("%s:%s:%016x", Kind, name, h.Sum64())
}

// objectOf is what an alert is about.
func objectOf(cluster string, lbl map[string]string, resolve Resolve) firetest.Object {
	var m metrics.Object
	if resolve != nil {
		m = resolve(lbl)
	} else {
		m = byLabels(lbl)
	}
	o := firetest.Object{Cluster: cluster, Kind: m.Kind, Namespace: m.Namespace, Name: m.Name, Node: lbl["node"]}
	if m.Workload != nil {
		o.WorkloadKind, o.WorkloadName = m.Workload.Kind, m.Workload.Name
	}
	if o.Kind == metrics.ObjectNode {
		o.Namespace, o.Node = "", o.Name
	}
	// A namespace's alert with nothing more particular is the namespace's.
	if o.Kind == metrics.ObjectCluster && lbl["namespace"] != "" && !exporterJob(lbl["job"]) {
		o.Kind, o.Namespace, o.Name = "Namespace", lbl["namespace"], lbl["namespace"]
	}
	if o.Kind == "" {
		o.Kind = metrics.ObjectCluster
	}
	return o
}

// exporterJob says a job is an exporter of other objects than its pod,
// whose own namespace and pod labels are not what an alert is about.
func exporterJob(job string) bool {
	return job == "kube-state-metrics" || strings.Contains(job, "node-exporter")
}

// workloadLabels are kube-state-metrics' labels of a workload, in the
// order they are looked at.
var workloadLabels = []struct{ label, kind string }{
	{"deployment", "Deployment"}, {"statefulset", "StatefulSet"}, {"daemonset", "DaemonSet"},
	{"replicaset", "ReplicaSet"}, {"job_name", "Job"}, {"cronjob", "CronJob"},
}

// byLabels is what an alert is about from its labels alone, as the
// Resolver's order has it without a cache: a pod (unless the series is an
// exporter's with a workload or node of its own), a workload, a claim, a
// node, else the cluster.
func byLabels(lbl map[string]string) metrics.Object {
	ns, pod := lbl["namespace"], lbl["pod"]
	exporter := exporterJob(lbl["job"])
	workload := func() (metrics.Object, bool) {
		for _, w := range workloadLabels {
			if name := lbl[w.label]; name != "" && ns != "" {
				return metrics.Object{Kind: w.kind, Namespace: ns, Name: name, By: metrics.ByWorkload}, true
			}
		}
		return metrics.Object{}, false
	}
	if exporter {
		// kube-state-metrics' series of a workload or a node carry its own
		// pod: the workload or the node is the subject.
		if o, ok := workload(); ok {
			return o
		}
		if node := lbl["node"]; node != "" {
			return metrics.Object{Kind: metrics.ObjectNode, Name: node, By: metrics.ByNode}
		}
		if strings.Contains(lbl["job"], "node-exporter") {
			return metrics.Object{Kind: metrics.ObjectCluster, By: metrics.ByCluster}
		}
	}
	if ns != "" && pod != "" {
		return metrics.Object{Kind: metrics.ObjectPod, Namespace: ns, Name: pod, By: metrics.ByPod}
	}
	if o, ok := workload(); ok {
		return o
	}
	if claim := lbl["persistentvolumeclaim"]; ns != "" && claim != "" {
		return metrics.Object{Kind: metrics.ObjectClaim, Namespace: ns, Name: claim, By: metrics.ByClaim}
	}
	if node := lbl["node"]; node != "" {
		return metrics.Object{Kind: metrics.ObjectNode, Name: node, By: metrics.ByNode}
	}
	return metrics.Object{Kind: metrics.ObjectCluster, By: metrics.ByCluster}
}

// Firing is one run of a cluster's own alert firing within a window, for
// the Timeline: from its first firing evaluation to its last.
type Firing struct {
	Alert
	// From is the first evaluation that found it firing in the window,
	// To the last; Began says From is the start of the firing, not the
	// start of the window.
	From, To time.Time
	Began    bool
}

// Firings are the cluster's own alerts that fired between from and to, as
// q may see them, a run each, in time order: the history the store keeps
// in ALERTS, at the step given (at most 11,000 points a series).
func Firings(ctx context.Context, q firetest.Querier, cluster string, from, to time.Time, step time.Duration, st Store, resolve Resolve) ([]Firing, []string, error) {
	if step <= 0 {
		step = time.Minute
	}
	if n := int(to.Sub(from)/step) + 1; n > firetest.MaxPoints {
		step = to.Sub(from) / time.Duration(firetest.MaxPoints-1)
	}
	res, err := q.QueryRange(ctx, firingQuery, metrics.Range{Start: from, End: to, Step: step})
	if err != nil {
		return nil, nil, err
	}
	var out []Firing
	for _, ser := range res.Series {
		lbl := map[string]string{}
		for k, v := range ser.Labels {
			if k != "__name__" && k != "alertstate" {
				lbl[k] = v
			}
		}
		name := lbl["alertname"]
		sev, ok := Severity(name, lbl["severity"])
		if !ok || name == "" || len(ser.Points) == 0 {
			continue
		}
		k := labelKey(lbl, st)
		base := Alert{Cluster: cluster, Key: AlertKey(name, k), Name: name, Severity: sev, StoreSeverity: lbl["severity"], Labels: lbl, Object: objectOf(cluster, lbl, resolve)}
		start := 0
		for i := 1; i <= len(ser.Points); i++ {
			if i < len(ser.Points) && ser.Points[i].T.Sub(ser.Points[i-1].T) <= step {
				continue
			}
			f := Firing{Alert: base, From: ser.Points[start].T, To: ser.Points[i-1].T, Began: ser.Points[start].T.Sub(from) >= step}
			out = append(out, f)
			start = i
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].From.Equal(out[j].From) {
			return out[i].From.Before(out[j].From)
		}
		return out[i].Key < out[j].Key
	})
	return out, res.Cut, nil
}
