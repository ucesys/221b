package firetest

import (
	"context"
	"sort"
	"strings"
	"time"
)

// The planned changes of the past, as kube-state-metrics' history in the
// store shows them, for the backtest (docs/observability.md, "Planned
// changes"; the present is the planned package's, from the cluster's
// cache). Each arm answers, at a moment, the objects a change is under way
// on, with no label but the object's: kube-state-metrics' own namespace
// and pod are on every series it exports about something else, and are
// aggregated away.
var changeArms = []string{
	// A StatefulSet rolling out (its generation not yet observed, its
	// current revision not its update revision, replicas not yet updated)
	// or changing its replicas.
	`group by (namespace, statefulset) (` +
		`(max by (namespace, statefulset) (kube_statefulset_metadata_generation) != max by (namespace, statefulset) (kube_statefulset_status_observed_generation))` +
		` or (count by (namespace, statefulset) (kube_statefulset_status_current_revision unless on (namespace, statefulset, revision) kube_statefulset_status_update_revision) and on (namespace, statefulset) count by (namespace, statefulset) (kube_statefulset_status_update_revision))` +
		` or (max by (namespace, statefulset) (kube_statefulset_status_replicas_updated) < max by (namespace, statefulset) (kube_statefulset_replicas))` +
		` or (max by (namespace, statefulset) (kube_statefulset_status_replicas) != max by (namespace, statefulset) (kube_statefulset_replicas)))`,
	// A Deployment rolling out or changing its replicas.
	`group by (namespace, deployment) (` +
		`(max by (namespace, deployment) (kube_deployment_metadata_generation) != max by (namespace, deployment) (kube_deployment_status_observed_generation))` +
		` or (max by (namespace, deployment) (kube_deployment_status_replicas_updated) < max by (namespace, deployment) (kube_deployment_spec_replicas))` +
		` or (max by (namespace, deployment) (kube_deployment_status_replicas) != max by (namespace, deployment) (kube_deployment_spec_replicas)))`,
	// A DaemonSet rolling out.
	`group by (namespace, daemonset) (` +
		`(max by (namespace, daemonset) (kube_daemonset_metadata_generation) != max by (namespace, daemonset) (kube_daemonset_status_observed_generation))` +
		` or (max by (namespace, daemonset) (kube_daemonset_status_updated_number_scheduled) < max by (namespace, daemonset) (kube_daemonset_status_desired_number_scheduled)))`,
	// A pod being deleted.
	`group by (namespace, pod) (kube_pod_deletion_timestamp)`,
	// A node cordoned, or draining.
	`group by (node) (kube_node_spec_unschedulable == 1)`,
}

// changesExpr is every arm in one query.
func changesExpr() string {
	parts := make([]string, len(changeArms))
	for i, a := range changeArms {
		parts[i] = "(" + a + ")"
	}
	return strings.Join(parts, " or ")
}

// changeIndex holds, for each object a change was under way on, the
// moments it was.
type changeIndex map[string][]time.Time

func changeKey(kind, namespace, name string) string { return kind + "/" + namespace + "/" + name }

// pastChanges reads the changes under way between from and to.
func pastChanges(ctx context.Context, q Querier, from, to time.Time, step time.Duration) (changeIndex, error) {
	ss, err := rangeSeries(ctx, q, changesExpr(), alignUp(from, step), to, step)
	if err != nil {
		return nil, err
	}
	ix := changeIndex{}
	for _, s := range ss {
		ls := s.Labels
		var k string
		switch {
		case ls["statefulset"] != "":
			k = changeKey("StatefulSet", ls["namespace"], ls["statefulset"])
		case ls["deployment"] != "":
			k = changeKey("Deployment", ls["namespace"], ls["deployment"])
		case ls["daemonset"] != "":
			k = changeKey("DaemonSet", ls["namespace"], ls["daemonset"])
		case ls["pod"] != "":
			k = changeKey("Pod", ls["namespace"], ls["pod"])
		case ls["node"] != "":
			k = changeKey("Node", "", ls["node"])
		default:
			continue
		}
		for _, p := range s.Points {
			ix[k] = append(ix[k], p.T)
		}
	}
	for k := range ix {
		ts := ix[k]
		sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	}
	return ix, nil
}

// underWay says a change was under way on one of the firing's objects, its
// workload or its node, at the firing or less than settle before it.
func (ix changeIndex) underWay(g []Hit) bool {
	at := g[0].At
	for _, h := range g {
		o := h.Object
		var ks []string
		switch o.Kind {
		case "Pod":
			ks = append(ks, changeKey("Pod", o.Namespace, o.Name))
		case "Node":
			ks = append(ks, changeKey("Node", "", o.Name))
		default:
			// A workload itself, as a profile test judges it.
			ks = append(ks, changeKey(o.Kind, o.Namespace, o.Name))
		}
		if o.WorkloadKind != "" {
			ks = append(ks, changeKey(o.WorkloadKind, o.Namespace, o.WorkloadName))
		}
		if o.Node != "" {
			ks = append(ks, changeKey("Node", "", o.Node))
		}
		for _, k := range ks {
			if ix.at(k, at.Add(-settle), at) {
				return true
			}
		}
	}
	return false
}

// at says the object of k had a change under way between from and to.
func (ix changeIndex) at(k string, from, to time.Time) bool {
	ts := ix[k]
	i := sort.Search(len(ts), func(i int) bool { return !ts[i].Before(from) })
	return i < len(ts) && !ts[i].After(to)
}
