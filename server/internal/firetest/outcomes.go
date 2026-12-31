package firetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/views"
)

// Cache is what a cluster's cache holds now: *kube.Cluster has it.
type Cache interface {
	// Complete says every kind is listed: before that, a pod missing from
	// the cache may only not be listed yet.
	Complete() bool
	Pod(namespace, name string) *corev1.Pod
	Node(name string) *corev1.Node
}

// AlertHistory is the history of alerts (alert_history) as far as it
// reaches: the outcomes of the past the console saw itself.
type AlertHistory interface {
	// Between lists the alerts of a cluster that began after from and no
	// later than to, of the kinds the history keeps of Kubernetes (pod,
	// node, pvc).
	Between(ctx context.Context, cluster string, from, to time.Time) ([]alerthistory.Alert, error)
}

// Finder looks for a signature's outcomes on an object (docs/observability.md,
// "The outcome"): in the store, from kube-state-metrics' history and the
// outcome's own query; in the history of alerts; and, for what is still
// there, in the cluster's cache, whose objects say when they last
// restarted, stopped being ready or were made again. The first outcome
// seen by any of them is the answer. Each part is optional.
type Finder struct {
	// Store reaches a cluster's store as the console itself (Bind) and
	// says how often it scrapes; nil, or an answer of metrics.ErrNoSource
	// or metrics.ErrDisabled, when there is none.
	Store func(ctx context.Context, cluster string) (Querier, time.Duration, error)
	// Cache is a cluster's cache; nil, or a nil answer, when it has none.
	Cache func(cluster string) Cache
	// History is the history of alerts; nil when none is kept.
	History AlertHistory
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

var _ Outcomes = (*Finder)(nil)

// StoreOutcomes are the outcomes one store's history shows, whatever the
// cluster asked about: what a backtest of that cluster looks for.
func StoreOutcomes(q Querier, scrape time.Duration) *Finder {
	return &Finder{Store: func(context.Context, string) (Querier, time.Duration, error) { return q, scrape, nil }}
}

// Seen is the first of specs seen on obj, or its node for
// OutcomeNodeNotReady, after from and no later than to.
func (f *Finder) Seen(ctx context.Context, cluster string, obj Object, specs []OutcomeSpec, from, to time.Time) (Seen, bool, error) {
	var best Seen
	found := false
	keep := func(s Seen, ok bool) {
		if ok && (!found || s.At.Before(best.At)) {
			best, found = s, true
		}
	}
	var errs []error
	// A workload's outcome is one of its pods', as they were when the
	// warning began: a profile test judges the workload, and what is
	// killed or restarts is a pod.
	objs := []Object{obj}
	if f.Store != nil {
		q, scrape, err := f.Store(ctx, cluster)
		if err == nil && slices.Contains(workloadKinds, obj.Kind) {
			var pods []Object
			if pods, err = podsOf(ctx, q, obj, from); err == nil && len(pods) > 0 {
				objs = pods
			}
		}
		switch {
		case errors.Is(err, metrics.ErrNoSource) || errors.Is(err, metrics.ErrDisabled):
		case err != nil:
			errs = append(errs, err)
		default:
			s, ok, err := storeSeen(ctx, q, scrapeOr(scrape), objs, specs, from, to)
			if err != nil {
				errs = append(errs, err)
			}
			keep(s, ok)
		}
	}
	if f.History != nil {
		alerts, err := f.History.Between(ctx, cluster, from, to)
		if err != nil {
			errs = append(errs, err)
		}
		for _, o := range objs {
			keep(historySeen(alerts, o, specs))
		}
	}
	if f.Cache != nil {
		if c := f.Cache(cluster); c != nil && c.Complete() {
			now := time.Now
			if f.Now != nil {
				now = f.Now
			}
			for _, o := range objs {
				keep(cacheSeen(c, now(), o, specs, from, to))
			}
		}
	}
	if found {
		return best, true, nil
	}
	return Seen{}, false, errors.Join(errs...)
}

// within says t is after from and no later than to.
func within(t, from, to time.Time) bool { return t.After(from) && !t.After(to) }

// ---- The store: kube-state-metrics' history and the outcome's query.

// storeSeen looks for the outcomes in the store, over from to to at the
// scrape interval.
func storeSeen(ctx context.Context, q Querier, scrape time.Duration, objs []Object, specs []OutcomeSpec, from, to time.Time) (Seen, bool, error) {
	var best Seen
	found := false
	for _, sp := range specs {
		var s Seen
		ok := false
		for _, some := range chunked(objs, batch) {
			x, seen, err := storeOne(ctx, q, scrape, some, sp, from, to)
			if err != nil {
				return Seen{}, false, err
			}
			if seen && (!ok || x.At.Before(s.At)) {
				s, ok = x, true
			}
		}
		if ok && (!found || s.At.Before(best.At)) {
			best, found = s, true
		}
	}
	return best, found, nil
}

// podsOf are a workload's pods at a moment, from kube-state-metrics, each
// with its node: a Deployment's through its ReplicaSets, a CronJob's
// through its Jobs.
func podsOf(ctx context.Context, q Querier, obj Object, at time.Time) ([]Object, error) {
	kind, names := obj.Kind, []string{obj.Name}
	through := func(metric, label, of string) error {
		res, err := q.Query(ctx, metric+"{"+oneOf("namespace", []string{obj.Namespace})+", "+oneOf("owner_kind", []string{obj.Kind})+", "+oneOf("owner_name", []string{obj.Name})+"}", at)
		if err != nil {
			return err
		}
		kind, names = of, nil
		for _, s := range res.Series {
			names = append(names, s.Labels[label])
		}
		return nil
	}
	var err error
	switch obj.Kind {
	case "Deployment":
		err = through("kube_replicaset_owner", "replicaset", "ReplicaSet")
	case "CronJob":
		err = through("kube_job_owner", "job_name", "Job")
	}
	if err != nil {
		return nil, err
	}
	var out []Object
	seen := map[string]bool{}
	for _, some := range chunked(names, batch) {
		res, err := q.Query(ctx, "kube_pod_info{"+oneOf("namespace", []string{obj.Namespace})+", "+oneOf("created_by_kind", []string{kind})+", "+oneOf("created_by_name", some)+"}", at)
		if err != nil {
			return nil, err
		}
		for _, s := range res.Series {
			if n := s.Labels["pod"]; n != "" && !seen[n] {
				seen[n] = true
				out = append(out, Object{Cluster: obj.Cluster, Kind: "Pod", Namespace: obj.Namespace, Name: n, Node: s.Labels["node"], WorkloadKind: obj.Kind, WorkloadName: obj.Name})
			}
		}
	}
	return out, nil
}

// storeOne looks for one outcome on an object, or on a workload's pods,
// which are all of its namespace.
func storeOne(ctx context.Context, q Querier, scrape time.Duration, objs []Object, sp OutcomeSpec, from, to time.Time) (Seen, bool, error) {
	obj := objs[0]
	pod := obj.Kind == "Pod" && obj.Namespace != "" && obj.Name != ""
	names := make([]string, len(objs))
	for i, o := range objs {
		names[i] = o.Name
	}
	podSel := func(metric, extra string) string {
		s := metric + "{" + oneOf("namespace", []string{obj.Namespace}) + ", " + oneOf("pod", names)
		if extra != "" {
			s += ", " + extra
		}
		return s + "}"
	}
	get := func(query string) ([]*metrics.Series, error) {
		return rangeSeries(ctx, q, query, from, to, scrape)
	}
	switch sp.Kind {
	case OutcomeRestarted, OutcomeOOMKilled:
		if !pod {
			return Seen{}, false, nil
		}
		restarts, err := get(podSel("kube_pod_container_status_restarts_total", ""))
		if err != nil {
			return Seen{}, false, err
		}
		if sp.Kind == OutcomeRestarted {
			at, container, ok := firstRise(restarts, from)
			return Seen{Kind: OutcomeRestarted, At: at, Detail: "container " + container + " restarted"}, ok, nil
		}
		last, err := get(podSel("kube_pod_container_status_last_terminated_reason", `reason="OOMKilled"`))
		if err != nil {
			return Seen{}, false, err
		}
		now, err := get(podSel("kube_pod_container_status_terminated_reason", `reason="OOMKilled"`))
		if err != nil {
			return Seen{}, false, err
		}
		return oomSeen(restarts, last, now, from)
	case OutcomeNotReady:
		if obj.Kind == "Node" {
			return nodeNotReady(ctx, q, scrape, obj.Name, OutcomeNotReady, from, to)
		}
		if !pod {
			return Seen{}, false, nil
		}
		ready, err := get(podSel("kube_pod_status_ready", `condition="true"`))
		if err != nil {
			return Seen{}, false, err
		}
		if at, ok := firstDrop(ready, from); ok {
			return Seen{Kind: OutcomeNotReady, At: at, Detail: "stopped being ready"}, true, nil
		}
		return Seen{}, false, nil
	case OutcomeGone:
		if !pod {
			return Seen{}, false, nil
		}
		info, err := get(podSel("kube_pod_info", ""))
		if err != nil {
			return Seen{}, false, err
		}
		if at, ok := ended(info, from, to, scrape); ok {
			return Seen{Kind: OutcomeGone, At: at, Detail: "deleted"}, true, nil
		}
		return Seen{}, false, nil
	case OutcomeNodeNotReady:
		node := obj.Node
		if obj.Kind == "Node" && node == "" {
			node = obj.Name
		}
		if node == "" && pod {
			info, err := podInfo(ctx, q, []podRef{{obj.Namespace, obj.Name}}, from)
			if err != nil {
				return Seen{}, false, err
			}
			node = info[podRef{obj.Namespace, obj.Name}].node
		}
		best, found := Seen{}, false
		nodes := []string{node}
		for _, o := range objs[1:] {
			if o.Node != "" && !slices.Contains(nodes, o.Node) {
				nodes = append(nodes, o.Node)
			}
		}
		for _, n := range nodes {
			s, ok, err := nodeNotReady(ctx, q, scrape, n, OutcomeNodeNotReady, from, to)
			if err != nil {
				return Seen{}, false, err
			}
			if ok && (!found || s.At.Before(best.At)) {
				best, found = s, true
			}
		}
		return best, found, nil
	case OutcomeQuery:
		if sp.Query == "" {
			return Seen{}, false, nil
		}
		ss, err := get(sp.Query)
		if err != nil {
			return Seen{}, false, err
		}
		var best time.Time
		for _, s := range ss {
			if !slices.ContainsFunc(objs, func(o Object) bool { return about(s.Labels, o) }) {
				continue
			}
			for _, p := range s.Points {
				if p.T.After(from) {
					if best.IsZero() || p.T.Before(best) {
						best = p.T
					}
					break
				}
			}
		}
		if !best.IsZero() {
			return Seen{Kind: OutcomeQuery, At: best, Detail: "its query matched"}, true, nil
		}
		return Seen{}, false, nil
	}
	return Seen{}, false, nil
}

// nodeNotReady is the first moment a node's Ready condition stopped being
// true.
func nodeNotReady(ctx context.Context, q Querier, scrape time.Duration, node, kind string, from, to time.Time) (Seen, bool, error) {
	if node == "" {
		return Seen{}, false, nil
	}
	ss, err := rangeSeries(ctx, q, "kube_node_status_condition{"+oneOf("node", []string{node})+`, condition="Ready", status="true"}`, from, to, scrape)
	if err != nil {
		return Seen{}, false, err
	}
	if at, ok := firstDrop(ss, from); ok {
		return Seen{Kind: kind, At: at, Detail: "node " + node + " stopped being ready"}, true, nil
	}
	return Seen{}, false, nil
}

// about says a series of an outcome's query is about obj: its namespace
// and pod are the object's, or its node the object's node, or it names
// neither, and then it is about the whole of what was asked. A node's
// series is judged by its node first: kube-state-metrics' and node
// exporter's series of a node carry the exporter's own namespace and pod,
// which are not the node's.
func about(ls map[string]string, obj Object) bool {
	if obj.Kind == "Node" && ls["node"] != "" {
		node := obj.Node
		if node == "" {
			node = obj.Name
		}
		return ls["node"] == node
	}
	switch {
	case ls["pod"] != "" && ls["namespace"] != "":
		return obj.Kind == "Pod" && ls["namespace"] == obj.Namespace && ls["pod"] == obj.Name
	case ls["node"] != "":
		node := obj.Node
		if obj.Kind == "Node" && node == "" {
			node = obj.Name
		}
		return ls["node"] == node
	}
	return true
}

// firstRise is the first moment after from a counter of the series stood
// above where it stood at from (a series that begins later, above where
// it began), and the series' container.
func firstRise(ss []*metrics.Series, from time.Time) (time.Time, string, bool) {
	var best time.Time
	container := ""
	for _, s := range ss {
		if len(s.Points) == 0 {
			continue
		}
		base := s.Points[0].V
		for _, p := range s.Points[1:] {
			if p.V < base {
				base = p.V // reset: a pod made again
				continue
			}
			if p.V > base && p.T.After(from) {
				if best.IsZero() || p.T.Before(best) {
					best, container = p.T, s.Labels["container"]
				}
				break
			}
		}
	}
	return best, container, !best.IsZero()
}

// firstDrop is the first moment after from a 0/1 series that was 1 is 0.
func firstDrop(ss []*metrics.Series, from time.Time) (time.Time, bool) {
	var best time.Time
	for _, s := range ss {
		was := false
		for _, p := range s.Points {
			if p.V == 1 {
				was = true
				continue
			}
			if was && p.V == 0 && p.T.After(from) {
				if best.IsZero() || p.T.Before(best) {
					best = p.T
				}
				break
			}
		}
	}
	return best, !best.IsZero()
}

// ended is the first moment after from a pod's kube_pod_info, as it was at
// from (by its uid), had ended: the step after its last point, where that
// is before to.
func ended(ss []*metrics.Series, from, to time.Time, step time.Duration) (time.Time, bool) {
	var uids = map[string]time.Time{} // the last point of each uid there at from
	present := map[string]bool{}
	for _, s := range ss {
		uid := s.Labels["uid"]
		if len(s.Points) == 0 || uid == "" {
			continue
		}
		if !s.Points[0].T.After(from.Add(step)) {
			present[uid] = true
		}
		if last := s.Points[len(s.Points)-1].T; last.After(uids[uid]) {
			uids[uid] = last
		}
	}
	var best time.Time
	for uid := range present {
		last := uids[uid]
		if gone := last.Add(step); !gone.After(to) && gone.After(from) {
			if best.IsZero() || gone.Before(best) {
				best = gone
			}
		}
	}
	return best, !best.IsZero()
}

// oomSeen is the first moment after from a container of the pod was killed
// for memory: it restarted and its last state says OOMKilled, or it stands
// terminated as OOMKilled where it did not at from.
func oomSeen(restarts, last, now []*metrics.Series, from time.Time) (Seen, bool, error) {
	var best time.Time
	for _, r := range restarts {
		at, _, ok := firstRise([]*metrics.Series{r}, from)
		if !ok {
			continue
		}
		for _, l := range last {
			if l.Labels["pod"] != r.Labels["pod"] || l.Labels["container"] != r.Labels["container"] || l.Labels["uid"] != r.Labels["uid"] {
				continue
			}
			for _, p := range l.Points {
				if !p.T.Before(at) && p.V == 1 {
					if best.IsZero() || at.Before(best) {
						best = at
					}
					break
				}
			}
		}
	}
	for _, s := range now {
		was := false
		for i, p := range s.Points {
			if i == 0 && !p.T.After(from) {
				was = p.V == 1
				continue
			}
			if !was && p.V == 1 && p.T.After(from) {
				if best.IsZero() || p.T.Before(best) {
					best = p.T
				}
				break
			}
			was = p.V == 1
		}
	}
	if best.IsZero() {
		return Seen{}, false, nil
	}
	return Seen{Kind: OutcomeOOMKilled, At: best, Detail: "killed for memory (OOMKilled)"}, true, nil
}

// ---- The history of alerts.

// historySeen reads the outcomes from the alerts that began on the object
// or its node: a pod's alert says it stopped being ready, and, by its
// reason, that a container restarted or was killed for memory; a node's
// that it stopped being ready.
func historySeen(alerts []alerthistory.Alert, obj Object, specs []OutcomeSpec) (Seen, bool) {
	want := map[string]bool{}
	for _, sp := range specs {
		want[sp.Kind] = true
	}
	node := obj.Node
	if obj.Kind == "Node" && node == "" {
		node = obj.Name
	}
	var best Seen
	found := false
	keep := func(kind string, at time.Time, detail string) {
		if want[kind] && (!found || at.Before(best.At)) {
			best, found = Seen{Kind: kind, At: at, Detail: detail}, true
		}
	}
	for _, a := range alerts {
		switch {
		case a.Kind == views.AlertPod && obj.Kind == "Pod" && a.Namespace == obj.Namespace && a.Name == obj.Name:
			detail := "an alert: " + a.Reason
			switch a.Reason {
			case "OOMKilled":
				keep(OutcomeOOMKilled, a.Began, detail)
				keep(OutcomeRestarted, a.Began, detail)
			case "CrashLoopBackOff", "Error", "Completed":
				keep(OutcomeRestarted, a.Began, detail)
			}
			keep(OutcomeNotReady, a.Began, detail)
		case a.Kind == views.AlertNode && node != "" && a.Name == node && (a.Reason == "Not ready" || a.Reason == "Kubelet stopped reporting"):
			detail := fmt.Sprintf("an alert on node %s: %s", node, a.Reason)
			keep(OutcomeNodeNotReady, a.Began, detail)
			if obj.Kind == "Node" {
				keep(OutcomeNotReady, a.Began, detail)
			}
		}
	}
	return best, found
}

// ---- The cluster's cache, for what is still there.

// cacheSeen reads the outcomes from the objects as the cache has them now:
// a container's last termination, a pod's or node's Ready condition and
// when it changed, a pod made again under its name, or one that is gone
// while the window is still open.
func cacheSeen(c Cache, now time.Time, obj Object, specs []OutcomeSpec, from, to time.Time) (Seen, bool) {
	want := map[string]bool{}
	for _, sp := range specs {
		want[sp.Kind] = true
	}
	var best Seen
	found := false
	keep := func(kind string, at time.Time, detail string) {
		if want[kind] && within(at, from, to) && (!found || at.Before(best.At)) {
			best, found = Seen{Kind: kind, At: at, Detail: detail}, true
		}
	}
	node := obj.Node
	switch obj.Kind {
	case "Pod":
		p := c.Pod(obj.Namespace, obj.Name)
		if p == nil {
			if !now.After(to) {
				keep(OutcomeGone, now, "deleted")
			}
			break
		}
		if node == "" {
			node = p.Spec.NodeName
		}
		if t := p.CreationTimestamp.Time; !t.IsZero() {
			keep(OutcomeGone, t, "deleted, and made again")
		}
		if p.DeletionTimestamp != nil {
			keep(OutcomeGone, earlier(p.DeletionTimestamp.Time, now), "being deleted")
		}
		for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
			if t := cs.LastTerminationState.Terminated; t != nil && cs.RestartCount > 0 {
				keep(OutcomeRestarted, t.FinishedAt.Time, "container "+cs.Name+" restarted ("+t.Reason+")")
				if t.Reason == "OOMKilled" {
					keep(OutcomeOOMKilled, t.FinishedAt.Time, "container "+cs.Name+" killed for memory (OOMKilled)")
				}
			}
			if t := cs.State.Terminated; t != nil && t.Reason == "OOMKilled" {
				keep(OutcomeOOMKilled, t.FinishedAt.Time, "container "+cs.Name+" killed for memory (OOMKilled)")
			}
		}
		for _, cond := range p.Status.Conditions {
			if cond.Type == corev1.PodReady && cond.Status != corev1.ConditionTrue {
				keep(OutcomeNotReady, cond.LastTransitionTime.Time, "stopped being ready")
			}
		}
	case "Node":
		if node == "" {
			node = obj.Name
		}
	}
	if node != "" {
		if n := c.Node(node); n != nil {
			for _, cond := range n.Status.Conditions {
				if cond.Type == corev1.NodeReady && cond.Status != corev1.ConditionTrue {
					keep(OutcomeNodeNotReady, cond.LastTransitionTime.Time, "node "+node+" stopped being ready")
					if obj.Kind == "Node" {
						keep(OutcomeNotReady, cond.LastTransitionTime.Time, "node "+node+" stopped being ready")
					}
				}
			}
		}
	}
	return best, found
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
