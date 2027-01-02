package sherlocktools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/scrub"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// review_cluster (Phase 6 review): how the cluster is set up, as counted
// findings with examples, for the home page's "Find deficiencies" and any
// question about best practices. It reads the same views as the tabs, as
// the person asking, in one call, and judges nothing a tab does not show.

//
// Where a finding is what one of the nightly audit's rules is about, it
// carries the rule's id, and On names the objects as the audit's findings
// name them (PT-13): a run's report covers all of them, not six examples.

type finding struct {
	Area     string `json:"area"`
	Severity string `json:"severity"`
	Rule     string `json:"rule,omitempty"`
	Title    string `json:"title"`
	Count    int    `json:"count"`
	// On are the objects, the largest count first, at most reviewObjects;
	// MoreObjects is how many were left out.
	On          []*foundOn `json:"on,omitempty"`
	MoreObjects int        `json:"moreObjects,omitempty"`
	Examples    []string   `json:"examples,omitempty"`
	Advice      string     `json:"advice"`
}

// foundOn is an object of a finding: how many it counts there, the
// workloads behind them, and what a name does not say.
type foundOn struct {
	Resource      string   `json:"resource"`
	Count         int      `json:"count,omitempty"`
	Workloads     []string `json:"workloads,omitempty"`
	MoreWorkloads int      `json:"moreWorkloads,omitempty"`
	Note          string   `json:"note,omitempty"`
}

const (
	reviewObjects   = 40
	reviewWorkloads = 10
	// reviewSize is how long the whole answer may be: less than what a
	// tool's answer is cut at (sherlock.Options.MaxResult), since what
	// would go is the end, with the findings of least severity.
	reviewSize = 22_000
)

// cut leaves of a finding at most so many objects, and workloads of each,
// and counts the rest.
func (f *finding) cut(objects, workloads int) {
	if n := len(f.On) - objects; n > 0 {
		f.On, f.MoreObjects = f.On[:objects], f.MoreObjects+n
	}
	for _, o := range f.On {
		if n := len(o.Workloads) - workloads; n > 0 {
			o.Workloads, o.MoreWorkloads = o.Workloads[:workloads], o.MoreWorkloads+n
		}
	}
}

// fitted is the answer with each finding cut alike until it is short
// enough: every finding stays, with its counts.
func fitted(res map[string]any, out []finding) []byte {
	b, _ := json.Marshal(res)
	for _, to := range [][2]int{{reviewObjects, 5}, {reviewObjects, 2}, {20, 2}, {20, 0}, {10, 0}, {5, 0}, {2, 0}} {
		if len(b) <= reviewSize {
			break
		}
		for i := range out {
			out[i].cut(to[0], to[1])
		}
		b, _ = json.Marshal(res)
	}
	return b
}

// hit counts one more on a resource, of a workload when there is one.
func (f *finding) hit(resource, workload string) *foundOn {
	f.Count++
	return f.on(resource, 1, workload)
}

// on adds to a resource without counting it in the finding.
func (f *finding) on(resource string, n int, workloads ...string) *foundOn {
	i := slices.IndexFunc(f.On, func(o *foundOn) bool { return o.Resource == resource })
	if i < 0 {
		i = len(f.On)
		f.On = append(f.On, &foundOn{Resource: resource})
	}
	o := f.On[i]
	o.Count += n
	for _, w := range workloads {
		if w != "" && !slices.Contains(o.Workloads, w) {
			o.Workloads = append(o.Workloads, w)
		}
	}
	return o
}

// trim orders what a finding is on and cuts it to size.
func (f *finding) trim() {
	sort.SliceStable(f.On, func(i, j int) bool {
		if f.On[i].Count != f.On[j].Count {
			return f.On[i].Count > f.On[j].Count
		}
		return f.On[i].Resource < f.On[j].Resource
	})
	for _, o := range f.On {
		sort.Strings(o.Workloads)
	}
	f.cut(reviewObjects, reviewWorkloads)
	if len(f.Examples) > 6 {
		f.Examples = f.Examples[:6]
	}
}

// workloadOf names what runs a pod of the Pods view, as Kind/name; a pod
// nothing runs, or its node does, is itself.
func workloadOf(p map[string]any) string {
	if k := sget(p, "ownerKind"); k != "" && k != "Node" {
		return k + "/" + sget(p, "ownerName")
	}
	return "Pod/" + sget(p, "name")
}

func f64(r map[string]any, k string) float64  { v, _ := r[k].(float64); return v }
func flagOf(r map[string]any, k string) bool  { v, _ := r[k].(bool); return v }
func listOf(r map[string]any, k string) []any { v, _ := r[k].([]any); return v }
func mapOf(r map[string]any, k string) map[string]any {
	v, _ := r[k].(map[string]any)
	return v
}

// systemNamespace is one Kubernetes and its add-ons own.
func systemNamespace(ns string) bool {
	return strings.HasPrefix(ns, "kube-") || ns == "kube-system"
}

func (tb *Toolbox) viewRows(ctx context.Context, views ...string) (map[string][]map[string]any, error) {
	code, b := tb.get(ctx, "snapshot", url.Values{"views": {strings.Join(views, ",")}})
	if code != http.StatusOK {
		return nil, fmt.Errorf("%s", failure(code, b).Text)
	}
	var snap struct {
		Views map[string]struct {
			Rows []map[string]any `json:"rows"`
		} `json:"views"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, err
	}
	out := map[string][]map[string]any{}
	for v, x := range snap.Views {
		out[v] = x.Rows
	}
	return out, nil
}

func (tb *Toolbox) review(ctx context.Context, in map[string]any) sherlock.ToolResult {
	rows, err := tb.viewRows(ctx, live.ViewPods, live.ViewNodes, live.ViewPolicies, live.ViewNamespaces, live.ViewServices, live.ViewHelm)
	if err != nil {
		return sherlock.ToolResult{Text: err.Error(), Error: true}
	}
	// Access and networks are read separately: a person may not see them.
	extra, _ := tb.viewRows(ctx, live.ViewAccess, live.ViewNetworks)
	onlyNS := str(in, "namespace")
	keepNS := func(ns string) bool {
		if onlyNS != "" {
			return ns == onlyNS
		}
		return !systemNamespace(ns)
	}

	var out []finding
	var refs []sherlock.Ref
	add := func(f finding) {
		if f.Count == 0 {
			return
		}
		f.trim()
		out = append(out, f)
	}
	pods := rows[live.ViewPods]
	pol := rows[live.ViewPolicies]
	byPrefix := map[string][]map[string]any{}
	for _, r := range pol {
		p, _, _ := strings.Cut(sget(r, "key"), ":")
		byPrefix[p] = append(byPrefix[p], r)
	}

	// ---- reliability ----
	single := finding{Area: "reliability", Severity: "medium", Rule: "workload.single-replica", Title: "Deployments that run a single replica", Advice: "Run at least two replicas of anything that serves traffic, so a node drain or a crash does not take it down."}
	// Only a namespace with a quota has rows that say how many replicas a
	// Deployment wants; elsewhere its pods are counted, below.
	wants := map[string]float64{}
	for _, r := range byPrefix["rollout"] {
		wants[sget(r, "namespace")+"/Deployment/"+sget(r, "name")] = f64(r, "replicas")
	}

	covered := map[string]bool{}
	for _, r := range byPrefix["pdb"] {
		for _, p := range listOf(r, "pods") {
			if pm, ok := p.(map[string]any); ok {
				covered[sget(r, "namespace")+"/"+sget(pm, "name")] = true
			}
		}
	}
	type wl struct{ pods, covered int }
	workloads := map[string]*wl{}
	bare := finding{Area: "reliability", Severity: "low", Title: "Pods no controller manages", Advice: "Run pods through a Deployment, StatefulSet, DaemonSet or Job, so they come back when they or their node fail."}
	failing := finding{Area: "reliability", Severity: "high", Title: "Pods failing now", Advice: "Open each on the Alerts tab and use Troubleshoot."}
	restarting := finding{Area: "reliability", Severity: "medium", Title: "Pods that restarted five times or more", Advice: "Read the previous run's log; set memory limits and probes that match what the application needs."}
	pending := finding{Area: "reliability", Severity: "medium", Title: "Pods waiting to be scheduled", Advice: "Check the scheduler's reason: room on nodes, taints, affinity or volume claims."}
	noReq := finding{Area: "resources", Severity: "medium", Rule: "pod.no-requests", Title: "Pods without vCPU or memory requests", Advice: "Set requests, so the scheduler places pods where they fit and they are not the first evicted under pressure."}
	noLim := finding{Area: "resources", Severity: "low", Rule: "pod.no-limits", Title: "Pods without a memory limit", Advice: "Set a memory limit, so one leaking container cannot starve its node."}
	runs := map[string]string{}
	for _, p := range pods {
		ns := sget(p, "namespace")
		runs[ns+"/"+sget(p, "name")] = workloadOf(p)
		if !keepNS(ns) || flagOf(p, "done") {
			continue
		}
		key := ns + "/" + sget(p, "name")
		owner := sget(p, "ownerKind")
		if owner == "Deployment" || owner == "StatefulSet" {
			k := ns + "/" + owner + "/" + sget(p, "ownerName")
			w := workloads[k]
			if w == nil {
				w = &wl{}
				workloads[k] = w
			}
			w.pods++
			if covered[key] {
				w.covered++
			}
		}
		if owner == "" {
			bare.Count++
			bare.Examples = append(bare.Examples, key)
		}
		switch {
		case sget(p, "tone") == "err":
			failing.Count++
			failing.Examples = append(failing.Examples, key+" ("+sget(p, "status")+")")
			refs = append(refs, ref("Pod", ns, sget(p, "name")))
		case sget(p, "phase") == "Pending":
			pending.Count++
			pending.Examples = append(pending.Examples, key)
		}
		if f64(p, "restarts") >= 5 {
			restarting.Count++
			restarting.Examples = append(restarting.Examples, fmt.Sprintf("%s (%d restarts)", key, int(f64(p, "restarts"))))
		}
		if f64(p, "cpuRequest") == 0 || f64(p, "memoryRequest") == 0 {
			noReq.hit("Namespace/"+ns, workloadOf(p))
		}
		if f64(p, "memoryLimit") == 0 {
			noLim.hit("Namespace/"+ns, workloadOf(p))
		}
	}
	noPDB := finding{Area: "reliability", Severity: "medium", Rule: "pdb.missing", Title: "Replicated workloads without a disruption budget", Advice: "Give each a PodDisruptionBudget, so a node drain keeps enough of it running."}
	var keys []string
	for k := range workloads {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		w := workloads[k]
		if w.pods >= 2 && w.covered == 0 {
			noPDB.hit(k, "")
		}
		if n, known := wants[k]; strings.Contains(k, "/Deployment/") && (n == 1 || !known && w.pods == 1) {
			single.hit(k, "")
		}
	}
	add(single)
	add(failing)
	add(noPDB)
	tight := finding{Area: "reliability", Severity: "medium", Rule: "pdb.blocks-drain", Title: "Disruption budgets that block a node's drain now", Advice: "See Policies → Disruption budgets: a budget that allows no disruption stalls upgrades and repairs; the count is the pods it holds."}
	blocked := finding{Area: "reliability", Severity: "medium", Title: "Nodes a drain stops at for another reason", Advice: "See Policies → Drain: a pod no controller manages, or one two budgets select, stops kubectl drain."}
	for _, r := range byPrefix["drain"] {
		if sget(r, "verdict") != "blocked" {
			continue
		}
		other := false
		for _, b := range listOf(r, "blockers") {
			bm, _ := b.(map[string]any)
			if sget(bm, "budget") == "" {
				other = true
				continue
			}
			// Of another namespace than the one asked about it is not said; a
			// system one's is, as a drain stops there all the same.
			if onlyNS != "" && sget(bm, "namespace") != onlyNS {
				continue
			}
			tight.hit(sget(bm, "namespace")+"/PodDisruptionBudget/"+sget(bm, "budget"), "")
		}
		if other {
			blocked.Count++
			blocked.Examples = append(blocked.Examples, sget(r, "node")+": "+sget(r, "why"))
		}
	}
	add(tight)
	add(blocked)
	add(restarting)
	add(pending)
	add(bare)

	// ---- resources ----
	add(noReq)
	add(noLim)
	noQuota := finding{Area: "resources", Severity: "low", Rule: "quota.missing", Title: "Namespaces without a ResourceQuota", Advice: "Quotas keep one team or runaway job from taking the cluster."}
	noLR := finding{Area: "resources", Severity: "low", Title: "Namespaces without a LimitRange", Advice: "A LimitRange gives containers default requests and limits when their manifests have none."}
	for _, n := range rows[live.ViewNamespaces] {
		name := sget(n, "name")
		if !keepNS(name) || name == "default" && onlyNS == "" {
			continue
		}
		c := mapOf(n, "counts")
		if f64(c, "pods") == 0 {
			continue
		}
		if f64(c, "resourcequotas") == 0 {
			noQuota.hit("Namespace/"+name, "").Count = int(f64(c, "pods"))
		}
		if f64(c, "limitranges") == 0 {
			noLR.Count++
			noLR.Examples = append(noLR.Examples, name)
		}
	}
	add(noQuota)
	add(noLR)
	full := finding{Area: "resources", Severity: "medium", Rule: "quota.nearly-full", Title: "Quotas at 90% or more", Advice: "New pods or rollouts there will be refused soon; raise the quota or trim requests."}
	for _, r := range byPrefix["quota"] {
		if !keepNS(sget(r, "namespace")) {
			continue
		}
		for _, it := range listOf(r, "items") {
			if im, ok := it.(map[string]any); ok && f64(im, "pct") >= 90 {
				o := full.hit(sget(r, "namespace")+"/ResourceQuota/"+sget(r, "name"), "")
				o.Note = strings.TrimPrefix(o.Note+fmt.Sprintf(", %s at %.0f%%", sget(im, "resource"), f64(im, "pct")), ", ")
			}
		}
	}
	add(full)
	stalls := finding{Area: "resources", Severity: "medium", Title: "Rollouts a quota would stall", Advice: "The surge pods of the next rollout do not fit in the namespace's quota."}
	for _, r := range byPrefix["rollout"] {
		if flagOf(r, "stalls") && keepNS(sget(r, "namespace")) {
			stalls.Count++
			stalls.Examples = append(stalls.Examples, sget(r, "namespace")+"/"+sget(r, "name"))
		}
	}
	add(stalls)

	// ---- security ----
	enforces := true
	for _, r := range byPrefix["cni"] {
		if sget(r, "enforces") == "no" {
			enforces = false
			add(finding{Area: "security", Severity: "high", Title: "The network plugin does not enforce NetworkPolicies", Count: 1, Examples: []string{sget(r, "name")}, Advice: "Policies there have no effect; use a plugin that enforces them (Calico, Cilium, …)."})
		}
	}
	noNP := finding{Area: "security", Severity: "medium", Rule: "netpol.missing", Title: "Namespaces with pods and no NetworkPolicy", Advice: "Every pod there accepts traffic from anywhere in the cluster; add a default-deny policy and allow what is needed."}
	noPSA := finding{Area: "security", Severity: "medium", Rule: "psa.level-missing", Title: "Namespaces without Pod Security enforcement", Advice: "Label them pod-security.kubernetes.io/enforce=baseline (or restricted) once their pods pass."}
	noProbe := finding{Area: "reliability", Severity: "low", Rule: "pod.no-probes", Title: "Pods with a container that has no readiness or liveness probe", Advice: "Give each a readiness probe, so it gets no traffic before it can serve it, and a liveness probe where a restart helps."}
	loose := finding{Area: "security", Severity: "low", Rule: "image.latest-tag", Title: "Pods with an image that has no tag, or latest", Advice: "Name a version or a digest, so a restart runs what was tested and a rollback is possible."}
	// What breaks the baseline level, by the rule that is about it.
	privileged := finding{Area: "security", Severity: "high", Rule: "pod.privileged", Title: "Workloads that run privileged or with the host's namespaces", Advice: "They can act on their node, and with its network they bypass NetworkPolicies; fix them or isolate them."}
	hostPath := finding{Area: "security", Severity: "high", Rule: "pod.host-path", Title: "Workloads that mount a path of the host", Advice: "Use a volume claim, or mount the one path read-only where an agent needs it."}
	caps := finding{Area: "security", Severity: "high", Rule: "pod.privilege-escalation", Title: "Workloads that add capabilities beyond the baseline level", Advice: "Drop them, or keep only the one the program needs."}
	failBase := finding{Area: "security", Severity: "high", Title: "Workloads that break the baseline Pod Security level otherwise", Advice: "See list_policies psa for what in the pod breaks it."}
	byReason := map[string]*finding{"privileged": &privileged, "host namespaces": &privileged, "hostProcess": &privileged, "hostPath volumes": &hostPath, "non-default capabilities": &caps}
	for _, r := range byPrefix["ns"] {
		name := sget(r, "name")
		if !keepNS(name) || f64(r, "pods") == 0 {
			continue
		}
		if f64(r, "policies") == 0 && enforces && !slices.Contains(listOf(r, "hidden"), any("network policies")) {
			noNP.hit("Namespace/"+name, "").Count = int(f64(r, "pods"))
		}
		if sget(r, "enforce") == "" || sget(r, "enforce") == "privileged" {
			noPSA.hit("Namespace/"+name, "").Count = int(f64(r, "pods"))
		}
		for _, g := range []struct {
			f   *finding
			gap map[string]any
		}{{&noProbe, mapOf(r, "noProbes")}, {&loose, mapOf(r, "looseTags")}} {
			n := int(f64(g.gap, "pods"))
			if n == 0 {
				continue
			}
			g.f.Count += n
			var ws []string
			for _, w := range listOf(g.gap, "workloads") {
				if t, ok := w.(string); ok {
					ws = append(ws, t)
				}
			}
			g.f.on("Namespace/"+name, n, ws...)
		}
		for _, f := range listOf(mapOf(r, "baseline"), "fail") {
			fm, ok := f.(map[string]any)
			if !ok {
				continue
			}
			w := runs[name+"/"+sget(fm, "name")]
			if w == "" {
				w = "Pod/" + sget(fm, "name")
			}
			// A pod counts once for a rule, however many reasons name it.
			seen := map[*finding]*foundOn{}
			for _, x := range listOf(fm, "reasons") {
				reason, _ := x.(string)
				to := byReason[reason]
				if to == nil {
					to = &failBase
				}
				if seen[to] == nil {
					seen[to] = to.hit(name+"/"+w, "")
				}
				if o := seen[to]; !strings.Contains(o.Note, reason) {
					o.Note = strings.TrimPrefix(o.Note+", "+reason, ", ")
				}
			}
		}
	}
	add(noProbe)
	add(privileged)
	add(hostPath)
	add(caps)
	add(failBase)
	add(noNP)
	add(noPSA)
	add(loose)
	rbac := map[string]*finding{}
	for _, r := range extra[live.ViewAccess] {
		for _, f := range listOf(r, "findings") {
			fm, ok := f.(map[string]any)
			if !ok {
				continue
			}
			sev := sget(fm, "severity")
			if sev != "high" && sev != "medium" {
				continue
			}
			fd := rbac[sev]
			if fd == nil {
				fd = &finding{Area: "security", Severity: sev, Title: "RBAC grants to review (" + sev + ")", Advice: "See the Access tab: narrow the role or bind it in one namespace."}
				rbac[sev] = fd
			}
			at := sget(r, "kind") + "/" + sget(r, "name")
			if ns := sget(r, "namespace"); ns != "" {
				at = ns + "/" + at
			}
			o := fd.hit(at, "")
			o.Note = strings.TrimPrefix(o.Note+"; "+sget(fm, "title"), "; ")
		}
	}
	for _, sev := range []string{"high", "medium"} {
		if fd := rbac[sev]; fd != nil {
			add(*fd)
		}
	}

	// ---- platform ----
	nodes := rows[live.ViewNodes]
	notReady := finding{Area: "platform", Severity: "high", Rule: "node.not-ready", Title: "Nodes that are not ready", Advice: "Open them on the Nodes tab: the kubelet reports a fault, or reports nothing."}
	down := finding{Area: "platform", Severity: "high", Title: "Nodes with errors", Advice: "Open them on the Nodes tab."}
	warn := finding{Area: "platform", Severity: "medium", Title: "Nodes with warnings", Advice: "Pressure, cordons or kubelet trouble; open them on the Nodes tab."}
	versions := map[string]int{}
	cp := 0
	for _, n := range nodes {
		name := sget(n, "name")
		if st := sget(n, "status"); st == "Not ready" || st == "Unknown" {
			notReady.hit("Node/"+name, "").Note = st
			refs = append(refs, ref("Node", "", name))
		} else if f64(n, "errors") > 0 {
			down.Count++
			down.Examples = append(down.Examples, name+" ("+sget(n, "status")+")")
			refs = append(refs, ref("Node", "", name))
		} else if f64(n, "warnings") > 0 {
			warn.Count++
			warn.Examples = append(warn.Examples, name)
		}
		versions[sget(n, "kubelet")]++
		if sget(n, "role") == "control-plane" {
			cp++
		}
	}
	add(notReady)
	add(down)
	add(warn)
	if len(versions) > 1 {
		var vs []string
		for v, n := range versions {
			vs = append(vs, fmt.Sprintf("%s on %d", v, n))
		}
		sort.Strings(vs)
		add(finding{Area: "platform", Severity: "low", Title: "Nodes run different kubelet versions", Count: len(versions), Examples: vs, Advice: "Finish the upgrade; keep kubelets within the skew the control plane supports."})
	}
	if cp == 1 && len(nodes) > 1 {
		add(finding{Area: "platform", Severity: "low", Title: "A single control-plane node", Count: 1, Advice: "One control-plane node is a single point of failure; three survive the loss of one."})
	}
	hooks := finding{Area: "platform", Severity: "high", Rule: "webhook.unreachable", Title: "Admission webhooks that fail closed and cannot be reached", Advice: "With failurePolicy Fail and no ready endpoint, the requests they match are refused."}
	slow := finding{Area: "platform", Severity: "low", Title: "Admission webhooks with timeouts over 10 seconds", Advice: "A slow webhook slows every request it matches."}
	for _, r := range byPrefix["hook"] {
		reach := sget(mapOf(r, "reach"), "state")
		// A webhook behind a URL cannot be told, and a partial one answers.
		if sget(r, "failurePolicy") == "Fail" && slices.Contains([]string{"missing", "port", "noEndpoints", "noneReady"}, reach) {
			o := hooks.hit(sget(r, "kind")+"WebhookConfiguration/"+sget(r, "config"), "")
			o.Note = strings.TrimPrefix(o.Note+", "+sget(r, "webhook")+" ("+reach+")", ", ")
		}
		if f64(r, "timeout") > 10 {
			slow.Count++
			slow.Examples = append(slow.Examples, sget(r, "webhook"))
		}
	}
	add(hooks)
	add(slow)
	lb := finding{Area: "platform", Severity: "medium", Title: "LoadBalancer Services without an address", Advice: "No load-balancer controller answered; see the Service's events."}
	noPods := finding{Area: "platform", Severity: "medium", Rule: "service.no-pods", Title: "Services that select no pods", Advice: "The selector matches nothing: fix it, start what it is for, or delete the Service."}
	noEP := finding{Area: "platform", Severity: "medium", Title: "Services with no ready endpoint", Advice: "Their pods are not ready, so requests to them fail."}
	for _, s := range rows[live.ViewServices] {
		ns := sget(s, "namespace")
		if !keepNS(ns) {
			continue
		}
		key := ns + "/" + sget(s, "name")
		if flagOf(s, "pending") {
			lb.Count++
			lb.Examples = append(lb.Examples, key)
		}
		if flagOf(s, "selector") && f64(s, "ready") == 0 {
			if f64(s, "total") == 0 {
				noPods.hit(ns+"/Service/"+sget(s, "name"), "")
				continue
			}
			noEP.Count++
			noEP.Examples = append(noEP.Examples, key)
		}
	}
	add(noPods)
	add(noEP)
	add(lb)
	rel := finding{Area: "platform", Severity: "medium", Rule: "helm.release-failed", Title: "Helm releases not deployed", Advice: "A failed or pending release leaves its resources half changed; see the Helm tab's history."}
	for _, h := range rows[live.ViewHelm] {
		if st := sget(h, "status"); st != "deployed" && keepNS(sget(h, "namespace")) {
			rel.hit(sget(h, "namespace")+"/HelmRelease/"+sget(h, "name"), "").Note = st
		}
	}
	add(rel)
	for _, r := range extra[live.ViewNetworks] {
		if dns := mapOf(r, "dns"); dns != nil && f64(dns, "total") > 0 && f64(dns, "ready") < 2 {
			add(finding{Area: "platform", Severity: "medium", Title: "Cluster DNS has fewer than two ready pods", Count: 1, Examples: []string{sget(dns, "service")}, Advice: "Every name lookup depends on it; run at least two replicas on different nodes."})
		}
	}

	rank := map[string]int{"high": 0, "medium": 1, "low": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Severity] < rank[out[j].Severity] })
	counts := map[string]int{}
	for _, f := range out {
		counts[f.Severity]++
	}
	scope := "every namespace but the system ones"
	if onlyNS != "" {
		scope = "namespace " + onlyNS
	}
	note := "rule is the validation rule a finding is about; on names its objects as a finding's resource, the most first."
	res := map[string]any{"scope": scope, "nodes": len(nodes), "pods": len(pods), "findings": out, "bySeverity": counts, "note": note}
	if len(out) == 0 {
		res["note"] = "No finding: nothing these checks look for, in what the person may see."
	}
	b := fitted(res, out)
	if len(refs) > 20 {
		refs = refs[:20]
	}
	return sherlock.ToolResult{Text: string(scrub.JSON(b)), Refs: refs}
}
