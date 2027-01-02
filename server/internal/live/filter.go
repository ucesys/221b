package live

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/nodes"
	"github.com/ucesys/221b/server/internal/views"
)

// Filter decides which rows a browser may see (P3-02): the access of the
// signed-in person, as Kubernetes answered it. nil sees everything, which
// is the console itself with sign-in off. Browsers with the same filter
// (compared by identity: a filter is a pointer) share one encoding of
// each change.
type Filter interface {
	// Allow says whether the row with the key in the view may be sent.
	Allow(view, key string) bool
	// AllowNamespace says whether the namespace is the person's: whether
	// they may list pods in it.
	AllowNamespace(namespace string) bool
	// AllowCluster says whether the person may list the cluster-scoped
	// resource.
	AllowCluster(resource string) bool
	// AllowOther says whether the person may list the resource in the
	// namespace, for what a row says of objects of another kind (Others).
	AllowOther(resource, namespace string) bool
}

// Other is a kind that the rows of a view name objects of, beside the kind
// they stand for. It matters only where the person may list Base, which
// such a row needs first.
type Other struct{ Resource, Base string }

// Others lists them for a view (check-30). They are asked about apart from
// Resources: across the cluster first, and only of someone who may not list
// them there in each namespace where Base is theirs.
func Others(view string) []Other {
	switch view {
	case ViewNamespaces:
		return []Other{{"secrets", "pods"}}
	case ViewServices:
		return []Other{{"ingresses", "services"}}
	case ViewPods, ViewAlerts:
		// Helm keeps its records in Secrets; the others own pods' owners.
		return []Other{{"secrets", "pods"}, {"replicasets", "pods"}, {"jobs", "pods"}, {"deployments", "pods"}, {"statefulsets", "pods"}, {"daemonsets", "pods"}, {"cronjobs", "pods"}}
	case ViewPolicies, ViewPoliciesBrief:
		// A namespace's row names the workloads of pods, as a pod's does; the
		// page asks for what its opened rows need.
		return []Other{{"replicasets", "pods"}, {"jobs", "pods"}}
	case ViewAccess:
		return []Other{{"secrets", "serviceaccounts"}}
	case ViewNetworks:
		return []Other{{"networkpolicies", "pods"}}
	case ViewStorage:
		return []Other{{"statefulsets", "persistentvolumeclaims"}}
	}
	return nil
}

// Scope says which resource, in which namespace, a row of a view stands
// for, so a filter can ask Kubernetes about it: a pod row is pods in its
// namespace, a namespace row is pods in that namespace (what makes a
// namespace someone's), a release row is secrets, where Helm keeps it, and
// a node row is nodes, cluster-wide.
func Scope(view, key string) (resource, namespace string, cluster bool) {
	switch view {
	case ViewNodes:
		return "nodes", "", true
	case ViewNamespaces:
		return "pods", key, false
	case ViewPods:
		ns, _, _ := strings.Cut(key, "/")
		return "pods", ns, false
	case ViewServices:
		ns, _, _ := strings.Cut(key, "/")
		return "services", ns, false
	case ViewHelm:
		ns, _, _ := strings.Cut(key, "/")
		return "secrets", ns, false
	case ViewFleets:
		return "nodes", "", true
	case ViewAccess:
		prefix, kind, ns, _, ok := views.SplitAccessKey(key)
		switch {
		case !ok:
			return "", "", false
		case prefix == views.AccessSA:
			return "serviceaccounts", ns, false
		case kind == "ClusterRole":
			return "clusterroles", "", true
		case kind == "ClusterRoleBinding":
			return "clusterrolebindings", "", true
		case kind == "Role":
			return "roles", ns, false
		}
		return "rolebindings", ns, false
	case ViewNetworks:
		prefix, rest, ok := views.SplitNetworkKey(key)
		if !ok {
			return "", "", false
		}
		if prefix == views.NetRoute {
			ns, _, _ := strings.Cut(rest, "/")
			return "ingresses", ns, false
		}
		return "nodes", "", true
	case ViewPolicies, ViewPoliciesBrief:
		prefix, rest, ok := views.SplitPolicyKey(key)
		if !ok {
			return "", "", false
		}
		ns, _, _ := strings.Cut(rest, "/")
		switch prefix {
		case views.PolCNI:
			return "pods", "kube-system", false
		case views.PolNoClass, views.PolDrain:
			return "pods", "", true
		case views.PolNamespace:
			return "pods", rest, false
		case views.PolNetPol:
			return "networkpolicies", ns, false
		case views.PolPDB:
			return "poddisruptionbudgets", ns, false
		case views.PolQuota:
			return "resourcequotas", ns, false
		case views.PolRollout:
			return "deployments", ns, false
		case views.PolLimits:
			return "limitranges", ns, false
		case views.PolHook:
			if strings.HasPrefix(rest, "Mutating/") {
				return "mutatingwebhookconfigurations", "", true
			}
			return "validatingwebhookconfigurations", "", true
		case views.PolPriority:
			return "priorityclasses", "", true
		}
		return "", "", false
	case ViewStorage:
		kind, ns, _, ok := views.SplitStorageKey(key)
		switch {
		case !ok:
			return "", "", false
		case kind == views.StClass:
			return "storageclasses", "", true
		case kind == views.StVolume:
			return "persistentvolumes", "", true
		case kind == views.StQuota:
			return "resourcequotas", ns, false
		}
		return "persistentvolumeclaims", ns, false
	case ViewAlerts:
		kind, ns, _, ok := views.SplitAlertKey(key)
		switch {
		case !ok:
			return "", "", false
		case kind == views.AlertNode:
			return "nodes", "", true
		case kind == views.AlertPVC:
			return "persistentvolumeclaims", ns, false
		}
		return "pods", ns, false
	}
	if ns, ok := strings.CutPrefix(view, NamespacePrefix); ok {
		kind, _, _ := strings.Cut(key, "/")
		for _, k := range kube.Kinds {
			if k.Kind == kind {
				return k.Resource, ns, false
			}
		}
		return "pods", ns, false
	}
	return "", "", false
}

// Resources lists the resources a view's rows stand for: those listed in
// namespaces, and those listed cluster-wide.
func Resources(view string) (namespaced, cluster []string) {
	switch view {
	case ViewNodes, ViewFleets:
		return nil, []string{"nodes"}
	case ViewNamespaces, ViewPods:
		return []string{"pods"}, nil
	case ViewServices:
		return []string{"services"}, nil
	case ViewHelm:
		return []string{"secrets"}, nil
	case ViewAlerts:
		return []string{"pods", "persistentvolumeclaims"}, []string{"nodes"}
	case ViewAccess:
		return []string{"roles", "rolebindings", "serviceaccounts"}, []string{"clusterroles", "clusterrolebindings"}
	case ViewNetworks:
		return []string{"ingresses"}, []string{"nodes"}
	case ViewStorage:
		return []string{"persistentvolumeclaims", "resourcequotas"}, []string{"storageclasses", "persistentvolumes", "volumeattachments"}
	case ViewPolicies, ViewPoliciesBrief:
		return []string{"pods", "networkpolicies", "poddisruptionbudgets", "resourcequotas", "deployments", "limitranges"}, []string{"pods", "validatingwebhookconfigurations", "mutatingwebhookconfigurations", "priorityclasses"}
	}
	if strings.HasPrefix(view, NamespacePrefix) {
		for _, k := range kube.Kinds {
			if k.Namespaced {
				namespaced = append(namespaced, k.Resource)
			}
		}
		// Whether a binding's ClusterRole exists (views.Linked).
		return namespaced, []string{"clusterroles"}
	}
	return nil, nil
}

// NamespaceOf is the namespace of a one-namespace view ("ns:web" → "web").
func NamespaceOf(view string) (string, bool) {
	return strings.CutPrefix(view, NamespacePrefix)
}

// Redact leaves of a row what a person may see who may see the row: what
// it says of other objects needs the right to list those (P3-02,
// owner-47, check-21). It is nil when the row is not theirs to see after
// all: what it says, and that it is there, comes from what they may not
// list. A row that stands for a cluster-scoped object can name the pods,
// workloads and Services behind it, each of which needs its namespace;
// those counts stay, as totals do (RB-09).
func Redact(view string, row []byte, f Filter) []byte {
	if f == nil {
		return row
	}
	switch view {
	case ViewNamespaces:
		return redactNamespace(row, f)
	case ViewServices:
		return redactService(row, f)
	case ViewPods:
		return redactPod(row, f)
	case ViewNodes:
		return redactNode(row, f)
	case ViewStorage:
		return redactStorage(row, f)
	case ViewHelm:
		ns, _, _ := strings.Cut(rowKey(row), "/")
		return cutPods(row, f, ns, &views.ReleaseRow{})
	case ViewAccess:
		if prefix, _, ns, _, ok := views.SplitAccessKey(rowKey(row)); ok && prefix == views.AccessSA {
			return redactSA(row, f, ns)
		}
	case ViewAlerts:
		if rowOf(row, views.AlertNode) {
			return redactNodeAlert(row, f)
		}
		if rowOf(row, views.AlertPVC) {
			return redactClaimAlert(row, f)
		}
		return redactPodAlert(row, f)
	case ViewPolicies:
		return redactPolicy(row, f, &views.NetPolRow{}, &views.PDBRow{}, &views.DrainRow{}, &views.PolicyNSRow{})
	case ViewPoliciesBrief:
		return redactPolicy(row, f, &views.NetPolBrief{}, &views.PDBBrief{}, &views.DrainBrief{}, &views.PolicyNSBrief{})
	case ViewNetworks:
		if rowOf(row, views.NetFacts) {
			return redactNetFacts(row, f)
		}
		if rowOf(row, views.NetRoute) {
			return redactRoute(row, f)
		}
	}
	if strings.HasPrefix(view, NamespacePrefix) {
		return redactObject(view, row, f)
	}
	return row
}

// cutPods takes out of a row what it says of a namespace's pods, when the
// filter hides them; r is an empty row of its kind.
func cutPods(row []byte, f Filter, namespace string, r podsRow) []byte {
	if f.AllowNamespace(namespace) {
		return row
	}
	if err := json.Unmarshal(row, r); err != nil {
		return nil
	}
	r.CutPods()
	return encoded(r)
}

// redactNamespace cuts the names of a namespace's Helm releases.
func redactNamespace(row []byte, f Filter) []byte {
	name, _, _ := bytes.Cut(bytes.TrimPrefix(row, []byte(`{"name":"`)), []byte{'"'})
	if f.AllowOther("secrets", string(name)) {
		return row
	}
	var r views.NamespaceRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	r.CutReleases()
	return encoded(r)
}

// redactService cuts the host names of a Service's Ingresses.
func redactService(row []byte, f Filter) []byte {
	ns, _, _ := strings.Cut(rowKey(row), "/")
	if f.AllowOther("ingresses", ns) {
		return row
	}
	var r views.ServiceRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	r.CutHosts()
	return encoded(r)
}

// knowsRelease says whether the person may know the release a pod's row or
// alert names, from what the row says that takes (views.KnowsRelease).
func knowsRelease(row []byte, f Filter, ns string) bool {
	_, rest, ok := bytes.Cut(row, []byte(`"releaseNeeds":"`))
	if !ok {
		return true
	}
	needs, _, _ := bytes.Cut(rest, []byte{'"'})
	return views.KnowsRelease(string(needs), func(resource string) bool { return f.AllowOther(resource, ns) })
}

// redactPod cuts a pod's owners and its release. A page can hold every pod
// of a cluster, so only a row that may change is decoded.
func redactPod(row []byte, f Filter) []byte {
	ns, _, _ := strings.Cut(rowKey(row), "/")
	release := knowsRelease(row, f, ns)
	owners := bytes.Contains(row, []byte(`"via":[`)) ||
		!f.AllowOther("replicasets", ns) && bytes.Contains(row, []byte(`"ownerKind":"Deployment"`)) ||
		!f.AllowOther("jobs", ns) && bytes.Contains(row, []byte(`"ownerKind":"CronJob"`))
	if release && !owners {
		return row
	}
	var r views.PodRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	cut := r.CutOwners(func(resource string) bool { return f.AllowOther(resource, ns) })
	if !release {
		r.CutRelease()
	} else if !cut {
		return row
	}
	return encoded(r)
}

// redactPodAlert cuts the release of a pod's alert.
func redactPodAlert(row []byte, f Filter) []byte {
	_, ns, _, ok := views.SplitAlertKey(rowKey(row))
	if ok && knowsRelease(row, f, ns) {
		return row
	}
	var r views.AlertRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	r.CutRelease()
	return encoded(r)
}

// redactSA cuts a ServiceAccount's pods and the names of its tokens.
func redactSA(row []byte, f Filter, ns string) []byte {
	pods, secrets := f.AllowNamespace(ns), f.AllowOther("secrets", ns)
	if pods && secrets {
		return row
	}
	var r views.SARow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	if !pods {
		r.CutPods()
	}
	if !secrets {
		r.CutTokens()
	}
	return encoded(r)
}

// podsRow is a row that says something of pods.
type podsRow interface{ CutPods() }

// redactPolicy cuts a row of Policies, given an empty row of each kind of
// the view whose names may go. What each needs is asked about for the view
// already.
func redactPolicy(row []byte, f Filter, netpol, pdb podsRow, drain interface {
	CutBudgets(func(namespace string) bool) bool
}, namespace interface {
	Cut(func(resource string) bool) bool
}) []byte {
	prefix, rest, _ := views.SplitPolicyKey(rowKey(row))
	ns, _, _ := strings.Cut(rest, "/")
	may := func(prefix string) bool { return f.Allow(ViewPolicies, prefix+":"+ns+"/") }
	switch prefix {
	case views.PolHook:
		return redactHook(row, f)
	case views.PolPriority:
		return redactPriority(row, f)
	case views.PolDrain:
		if bytes.Contains(row, []byte(`"budgets":[]`)) {
			return row
		}
		if err := json.Unmarshal(row, drain); err != nil {
			return nil
		}
		if !drain.CutBudgets(func(ns string) bool { return f.Allow(ViewPolicies, views.PolPDB+":"+ns+"/") }) {
			return row
		}
		return encoded(drain)
	case views.PolNetPol:
		return cutPods(row, f, ns, netpol)
	case views.PolPDB:
		return cutPods(row, f, ns, pdb)
	case views.PolLimits:
		return cutPods(row, f, ns, &views.LimitsRow{})
	case views.PolRollout:
		// A Deployment has a row only where there is a quota, and it says
		// what that leaves.
		if !may(views.PolQuota) {
			return nil
		}
	case views.PolNamespace:
		needs := map[string]string{"networkpolicies": views.PolNetPol, "poddisruptionbudgets": views.PolPDB, "resourcequotas": views.PolQuota, "limitranges": views.PolLimits}
		owners := (bytes.Contains(row, []byte(`"noProbes":{`)) || bytes.Contains(row, []byte(`"looseTags":{`))) &&
			(!f.AllowOther("replicasets", ns) && bytes.Contains(row, []byte(`"Deployment/`)) || !f.AllowOther("jobs", ns) && bytes.Contains(row, []byte(`"CronJob/`)))
		if may(views.PolNetPol) && may(views.PolPDB) && may(views.PolQuota) && may(views.PolLimits) && !owners {
			return row
		}
		if err := json.Unmarshal(row, namespace); err != nil {
			return nil
		}
		namespace.Cut(func(resource string) bool {
			if prefix, ok := needs[resource]; ok {
				return may(prefix)
			}
			return f.AllowOther(resource, ns)
		})
		return encoded(namespace)
	}
	return row
}

// redactClaimAlert cuts a claim's alert to what the claim says itself for
// someone who may not list its pods. One that only they make is hidden.
func redactClaimAlert(row []byte, f Filter) []byte {
	_, ns, _, ok := views.SplitAlertKey(rowKey(row))
	if ok && f.AllowNamespace(ns) {
		return row
	}
	var r views.AlertRow
	if err := json.Unmarshal(row, &r); err != nil || !r.CutPods() {
		return nil
	}
	return encoded(r)
}

// redactObject drops from an object's row what it says of objects the
// filter hides (views.Linked). Only the kinds with such a part are
// decoded, so a namespace of thousands of leases costs nothing.
func redactObject(view string, row []byte, f Filter) []byte {
	kind, _, ok := strings.Cut(rowKey(row), "/")
	if !ok {
		return nil
	}
	if !views.Links(kind) {
		return row
	}
	var r views.ObjectRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	may := func(resource string, cluster bool) bool {
		if cluster {
			return f.AllowCluster(resource)
		}
		for _, k := range kube.Kinds {
			if k.Resource == resource && k.Namespaced {
				return f.Allow(view, k.Kind+"/")
			}
		}
		return false
	}
	if !r.Unlink(may) {
		return row
	}
	return encoded(r)
}

// rowOf says whether a row's key has the prefix, without decoding it:
// every row of these views writes its key first.
func rowOf(row []byte, prefix string) bool {
	return bytes.HasPrefix(row, []byte(`{"key":"`+prefix+`:`))
}

// rowKey reads a row's key as rowOf does; names of Kubernetes objects need
// no escaping.
func rowKey(row []byte) string {
	rest, ok := bytes.CutPrefix(row, []byte(`{"key":"`))
	if !ok {
		return ""
	}
	key, _, _ := bytes.Cut(rest, []byte{'"'})
	return string(key)
}

// redactNode drops a node's problems that name a pod the filter hides.
// Only a row that names one is decoded, for every node's row changes with
// its usage, and a change compares it with the one before.
func redactNode(row []byte, f Filter) []byte {
	if !bytes.Contains(row, []byte(`"object":"pod `)) {
		return row
	}
	var r nodes.Row
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	changed := false
	for i := range r.Problems {
		kept := r.Problems[i].Entries[:0:0]
		for _, e := range r.Problems[i].Entries {
			if ns, ok := podNamespace(e.Object); ok && !f.AllowNamespace(ns) {
				changed = true
				continue
			}
			kept = append(kept, e)
		}
		if kept == nil {
			kept = []nodes.Entry{}
		}
		r.Problems[i].Entries = kept
	}
	if !changed {
		return row
	}
	return encoded(r)
}

// redactNodeAlert drops a node's events that name a pod the filter hides.
func redactNodeAlert(row []byte, f Filter) []byte {
	var r views.AlertRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	kept := make([]views.AlertEntry, 0, len(r.Events))
	for _, e := range r.Events {
		ns, _, named := strings.Cut(e.Pod, "/")
		if !named {
			ns, named = views.PodNamespaceIn(e.Message)
		}
		if !named || f.AllowNamespace(ns) {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(r.Events) {
		return row
	}
	r.Events = kept
	return encoded(r)
}

// redactHook drops a webhook's backend pods when the filter hides their
// namespace. The webhook's own object names its Service, so that stays.
func redactHook(row []byte, f Filter) []byte {
	var r views.HookRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	if len(r.Reach.Pods) == 0 || f.AllowNamespace(r.ServiceNamespace) {
		return row
	}
	r.Reach.Pods = []views.HookPod{}
	return encoded(r)
}

// redactPriority keeps a class's workloads to the namespaces the filter
// allows.
func redactPriority(row []byte, f Filter) []byte {
	var r views.PriorityRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	kept := make([]string, 0, len(r.Workloads))
	for _, w := range r.Workloads {
		if ns, _, _ := strings.Cut(w, "/"); f.AllowNamespace(ns) {
			kept = append(kept, w)
		}
	}
	if len(kept) == len(r.Workloads) {
		return row
	}
	r.Workloads = kept
	return encoded(r)
}

// redactRoute gives someone who may not see nodes a route's steps with no
// sleeping node or its mark named (owner-55), and cuts the pods and the
// policies the filter hides (TraceRow.Cut); the verdict is the same.
func redactRoute(row []byte, f Filter) []byte {
	var r views.TraceRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	changed := !f.AllowCluster("nodes") && views.PlainTrace(&r)
	if r.Cut(views.TraceCan{Pods: f.AllowNamespace, Policies: func(ns string) bool { return f.AllowOther("networkpolicies", ns) }}) {
		changed = true
	}
	if !changed {
		return row
	}
	return encoded(r)
}

// redactNetFacts keeps the Services and namespaces the row lists to those
// the filter allows.
func redactNetFacts(row []byte, f Filter) []byte {
	var r views.NetFactsRow
	if err := json.Unmarshal(row, &r); err != nil {
		return nil
	}
	services := make([]string, 0, len(r.PendingLBs))
	for _, s := range r.PendingLBs {
		if f.Allow(ViewServices, s) {
			services = append(services, s)
		}
	}
	namespaces := make([]string, 0, len(r.PolicyNS))
	for _, ns := range r.PolicyNS {
		if f.AllowNamespace(ns) {
			namespaces = append(namespaces, ns)
		}
	}
	if len(services) == len(r.PendingLBs) && len(namespaces) == len(r.PolicyNS) {
		return row
	}
	r.PendingLBs, r.PolicyNS = services, namespaces
	return encoded(r)
}

// encoded is a redacted row as JSON. Nothing the views build fails to
// encode; if a row did, nothing is better than the row unredacted.
func encoded(r any) []byte {
	out, err := json.Marshal(r)
	if err != nil {
		return nil
	}
	return out
}

// redactStorage cuts a claim's or a volume's row (StoragePair.Cut).
func redactStorage(row []byte, f Filter) []byte {
	kind, ns, _, ok := views.SplitStorageKey(rowKey(row))
	if ok && kind != views.StClaim && kind != views.StVolume {
		return row
	}
	pods := kind == views.StVolume || f.AllowNamespace(ns)
	volumes, attachments := f.AllowCluster("persistentvolumes"), f.AllowCluster("volumeattachments")
	owner := !bytes.Contains(row, []byte(`"found":true`)) || f.AllowOther("statefulsets", ns)
	if ok && pods && volumes && attachments && owner && !bytes.Contains(row, []byte(`"cuts":[`)) {
		return row
	}
	var r views.StorageRow
	if err := json.Unmarshal(row, &r); err != nil || r.Pair == nil {
		return nil
	}
	r.Pair.Cut(pods, volumes, attachments)
	if !owner {
		r.Pair.CutOwner()
	}
	return encoded(r)
}

// podNamespace reads the namespace of a problem entry's "pod ns/name".
func podNamespace(object string) (string, bool) {
	rest, ok := strings.CutPrefix(object, "pod ")
	if !ok {
		return "", false
	}
	ns, _, ok := strings.Cut(rest, "/")
	return ns, ok
}
