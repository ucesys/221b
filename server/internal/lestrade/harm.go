package lestrade

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- The signs of harm (MX-60; after M3, the owner, December 21, 2026) ---
//
// In the first week of Pilot every anomaly was rated medium, and none was
// a real problem: medium meant only "away from its usual range". A
// workload's vCPU went from a few millicores to 0.7 cores and nothing
// suffered. An anomaly is now rated above low only when something was
// harmed, or is about to be: its limit near or on course, its vCPU
// throttled, a restart or an out-of-memory kill, its node under pressure,
// an alert open on it, or a leak's stage. The signs are read once a look
// for a cluster, in five questions that cover every pod at once and
// answer only with those harmed, never one question an anomaly.

// The figures of the harm.
const (
	// harmThrottled is the share of a container's vCPU periods throttled
	// over harmThrottleOver that harms it (the threshold of the built-in
	// signature workload.cpu-throttling-high).
	harmThrottled    = 0.25
	harmThrottleOver = 15 * time.Minute
	// harmRestartsOver is how far back a restart or an out-of-memory kill
	// harms.
	harmRestartsOver = time.Hour
)

// harmPressures are the conditions of a node that harm what runs there.
var harmPressures = []string{"MemoryPressure", "DiskPressure", "PIDPressure"}

// The questions of the harm, over every pod of the cluster at once; each
// answers only with what is harmed, so the answers stay small.
var (
	harmThrottleQuery = fmt.Sprintf(`sum by (namespace, pod) (increase(container_cpu_cfs_throttled_periods_total{container!=""}[%s])) / sum by (namespace, pod) (increase(container_cpu_cfs_periods_total{container!=""}[%s])) > %g`,
		promDuration(harmThrottleOver), promDuration(harmThrottleOver), harmThrottled)
	harmRestartQuery = fmt.Sprintf(`sum by (namespace, pod) (increase(kube_pod_container_status_restarts_total[%s])) > 0`, promDuration(harmRestartsOver))
	// An out-of-memory kill in the last hour: the container's last
	// termination was for memory, and it restarted meanwhile.
	harmOOMQuery = fmt.Sprintf(`max by (namespace, pod) (kube_pod_container_status_last_terminated_reason{reason="OOMKilled"} == 1 and on (namespace, pod, container) increase(kube_pod_container_status_restarts_total[%s]) > 0)`,
		promDuration(harmRestartsOver))
	// kube-state-metrics says a node's conditions with its own namespace
	// and pod: they are left out.
	harmPressureQuery = fmt.Sprintf(`max by (node, condition) (kube_node_status_condition{condition=~%q, status="true"}) == 1`, strings.Join(harmPressures, "|"))
)

// promDuration is a duration as PromQL writes it, in whole minutes.
func promDuration(d time.Duration) string { return fmt.Sprintf("%dm", int(d/time.Minute)) }

// Harm is what harmed an anomaly's object, as a look read it (MX-60).
type Harm struct {
	// Read says the signs were read; Unread says what could not be, in
	// words ("the store cannot be asked"), "" when all of it was.
	Read   bool
	Unread string
	// Throttled is the share of vCPU periods throttled over the last 15
	// minutes of its most throttled pod, ThrottledPod, when more than 25%;
	// 0 for none.
	Throttled    float64
	ThrottledPod string
	// Restarts is how many times its pods restarted in the last hour, and
	// RestartedPods which; OOMKilled are the pods killed for memory
	// meanwhile.
	Restarts      int
	RestartedPods []string
	OOMKilled     []string
	// Pressure are the node conditions true on it, or on the nodes its
	// pods run on: "MemoryPressure on node w-07".
	Pressure []string
	// Alerts are the console's alerts open on it or its pods, in words.
	Alerts []string
}

// Harmed says some sign of harm was found.
func (h Harm) Harmed() bool {
	return h.Throttled > 0 || h.Restarts > 0 || len(h.OOMKilled) > 0 || len(h.Pressure) > 0 || len(h.Alerts) > 0
}

// signs are the signs found, each a sentence: the high one (an
// out-of-memory kill) in high, the others in medium.
func (h Harm) signs() (high, medium []string) {
	if len(h.OOMKilled) > 0 {
		high = append(high, fmt.Sprintf("Killed for running out of memory in the last hour: %s.", podsWords(h.OOMKilled)))
	}
	if h.Throttled > 0 {
		medium = append(medium, fmt.Sprintf("Its vCPU was throttled in %.0f%% of its periods over the last 15 minutes (pod %s).", h.Throttled*100, h.ThrottledPod))
	}
	// A pod killed for memory restarted: it is said once.
	var others []string
	for _, p := range h.RestartedPods {
		if !slices.Contains(h.OOMKilled, p) {
			others = append(others, p)
		}
	}
	if len(others) > 0 {
		medium = append(medium, fmt.Sprintf("Restarted in the last hour: %s.", podsWords(others)))
	}
	for _, p := range h.Pressure {
		medium = append(medium, p+".")
	}
	for _, a := range h.Alerts {
		medium = append(medium, "An alert is open on it: "+a+".")
	}
	return high, medium
}

// Words say the signs found, or that none was, in one line for Wiggins.
func (h Harm) Words() string {
	high, medium := h.signs()
	list := append(high, medium...)
	if len(list) == 0 {
		s := "none found: no vCPU throttled over 25% of periods in 15 minutes, no restart or out-of-memory kill in the last hour, no node pressure, no alert open on it."
		if h.Unread != "" {
			s = "none found, but " + h.Unread + "."
		}
		return s
	}
	s := strings.Join(list, " ")
	if h.Unread != "" {
		s += " (" + h.Unread + ".)"
	}
	return s
}

// podsWords names pods, the first three of them.
func podsWords(pods []string) string {
	if len(pods) <= 3 {
		return joinAnd(pods)
	}
	return fmt.Sprintf("%s and %d more", strings.Join(pods[:3], ", "), len(pods)-3)
}

// harmPod is a pod in the harm's maps.
type harmPod struct{ namespace, name string }

// harmLook is what one look read of a cluster's harm.
type harmLook struct {
	throttled map[harmPod]float64
	restarts  map[harmPod]int
	oom       map[harmPod]bool
	// pressure are the conditions true on each node under pressure, and
	// podNodes the pods that run on those nodes.
	pressure map[string][]string
	podNodes map[harmPod]string
	alerts   []alerthistory.Alert
	// unread is what could not be read, in words.
	unread []string
	read   bool
}

// harmCache keeps the harm a look read of each cluster, so that the
// look's anomalies share one read; and the thresholds read with it.
type harmCache struct {
	mu sync.Mutex
	by map[string]*harmEntry
}

type harmEntry struct {
	at   time.Time
	once sync.Once
	look *harmLook
	th   stats.Thresholds
}

// harmAt is the harm of a cluster at a look, read at its first anomaly
// and shared by the others; and the detection's thresholds, read with it.
func (w *Watch) harmAt(ctx context.Context, cluster string, at time.Time) (*harmLook, stats.Thresholds) {
	w.harm.mu.Lock()
	if w.harm.by == nil {
		w.harm.by = map[string]*harmEntry{}
	}
	e := w.harm.by[cluster]
	if e == nil || !e.at.Equal(at) {
		e = &harmEntry{at: at}
		w.harm.by[cluster] = e
	}
	w.harm.mu.Unlock()
	e.once.Do(func() {
		e.look = w.readHarm(ctx, cluster, at)
		e.th = w.thresholds(ctx)
	})
	return e.look, e.th
}

// riskOf rates a look's finding with the harm on its object (MX-60).
func (w *Watch) riskOf(ctx context.Context, x *found, now time.Time) Risk {
	cluster := firstNonEmpty(x.obj.Cluster, x.f.Object.Cluster)
	look, th := w.harmAt(ctx, cluster, now)
	return RateRisk(x.f, x.profile, look.of(x.obj), th, now)
}

// readHarm reads the signs of harm of a cluster at a moment: what could
// not be read is said, and the rest is used.
func (w *Watch) readHarm(ctx context.Context, cluster string, at time.Time) *harmLook {
	h := &harmLook{throttled: map[harmPod]float64{}, restarts: map[harmPod]int{}, oom: map[harmPod]bool{}, pressure: map[string][]string{}, podNodes: map[harmPod]string{}}
	if w.o.History != nil {
		list, err := w.o.History.Active(ctx, []string{cluster}, at)
		if err != nil {
			h.unread = append(h.unread, "the alerts cannot be read")
		}
		for _, a := range list {
			// An early warning is Lestrade's own prediction, not a harm.
			if a.Kind != signatures.AlertKind && a.ActiveAt(at) {
				h.alerts = append(h.alerts, a)
			}
		}
	}
	q, _, err := w.querier(ctx, cluster)
	if err != nil {
		h.unread = append(h.unread, "its store cannot be asked")
		return h
	}
	h.read = true
	ask := func(what, query string, each func(ls map[string]string, v float64)) {
		res, err := q.Query(ctx, query, at)
		if err != nil {
			h.unread = append(h.unread, what+" cannot be read")
			w.o.Logger.Debug("a sign of harm cannot be read: the risk goes without it", "cluster", cluster, "sign", what, "err", err)
			return
		}
		for _, s := range res.Series {
			if len(s.Points) == 0 {
				continue
			}
			v := s.Points[len(s.Points)-1].V
			if math.IsNaN(v) || math.IsInf(v, 0) {
				continue
			}
			each(s.Labels, v)
		}
	}
	pod := func(ls map[string]string) harmPod { return harmPod{ls["namespace"], ls["pod"]} }
	ask("the vCPU throttling", harmThrottleQuery, func(ls map[string]string, v float64) { h.throttled[pod(ls)] = v })
	ask("the restarts", harmRestartQuery, func(ls map[string]string, v float64) {
		// An increase is extrapolated over its window: 1.03 is one restart.
		h.restarts[pod(ls)] = max(1, int(math.Round(v)))
	})
	ask("the out-of-memory kills", harmOOMQuery, func(ls map[string]string, _ float64) { h.oom[pod(ls)] = true })
	ask("the nodes' pressure", harmPressureQuery, func(ls map[string]string, _ float64) {
		if n, c := ls["node"], ls["condition"]; n != "" && c != "" && !slices.Contains(h.pressure[n], c) {
			h.pressure[n] = append(h.pressure[n], c)
		}
	})
	if len(h.pressure) > 0 {
		// The pods on those nodes only, cheap since few nodes are under
		// pressure at once.
		nodes := make([]string, 0, len(h.pressure))
		for n := range h.pressure {
			nodes = append(nodes, regexp.QuoteMeta(n))
			sort.Strings(h.pressure[n])
		}
		sort.Strings(nodes)
		ask("the pods on the nodes under pressure", fmt.Sprintf(`max by (namespace, pod, node) (kube_pod_info{node=~%q})`, strings.Join(nodes, "|")),
			func(ls map[string]string, _ float64) { h.podNodes[pod(ls)] = ls["node"] })
	}
	return h
}

// of is the harm on an object: on a workload, on its pods and the nodes
// they run on; on a pod, on it and its node; on a node, its own pressure;
// on a claim, the alerts on it.
func (h *harmLook) of(obj firetest.Object) Harm {
	out := Harm{Read: h.read, Unread: joinAnd(h.unread)}
	podObject := obj.Kind == "Pod" || workloadKind(obj.Kind)
	mine := func(p harmPod) bool {
		if !podObject {
			return false
		}
		return profiles.Concerns(obj, firetest.Object{Kind: "Pod", Namespace: p.namespace, Name: p.name}, stats.SpanAlert)
	}
	if podObject {
		pods := func(m map[harmPod]bool) []string {
			var list []string
			for p := range m {
				if mine(p) {
					list = append(list, p.name)
				}
			}
			sort.Strings(list)
			return list
		}
		for p, v := range h.throttled {
			if mine(p) && (v > out.Throttled || v == out.Throttled && p.name < out.ThrottledPod) {
				out.Throttled, out.ThrottledPod = v, p.name
			}
		}
		restarted := map[harmPod]bool{}
		for p, n := range h.restarts {
			if mine(p) {
				out.Restarts += n
				restarted[p] = true
			}
		}
		out.RestartedPods = pods(restarted)
		out.OOMKilled = pods(h.oom)
		on := map[string][]string{}
		for p, node := range h.podNodes {
			if mine(p) {
				on[node] = append(on[node], p.name)
			}
		}
		for node, list := range on {
			sort.Strings(list)
			for _, c := range h.pressure[node] {
				out.Pressure = append(out.Pressure, fmt.Sprintf("%s on node %s, where %s runs", c, node, podsWords(list)))
			}
		}
		sort.Strings(out.Pressure)
	}
	if obj.Kind == "Node" {
		for _, c := range h.pressure[obj.Name] {
			out.Pressure = append(out.Pressure, c+" on the node")
		}
	}
	for _, a := range h.alerts {
		on := firetest.Object{Kind: a.ObjectKind, Namespace: a.Namespace, Name: a.Name}
		if !sameObject(obj, on) && !(podObject && on.Kind == "Pod" && mine(harmPod{a.Namespace, a.Name})) {
			continue
		}
		text := fmt.Sprintf("%s alert on %s, %s", a.Kind, a.Name, a.Severity)
		if r := strings.TrimSpace(a.Reason); r != "" {
			text += ": " + clipText(r, 80)
		}
		if !slices.Contains(out.Alerts, text) {
			out.Alerts = append(out.Alerts, text)
		}
	}
	sort.Strings(out.Alerts)
	return out
}

// workloadKind says a kind is a workload's the profiles keep.
func workloadKind(k string) bool { return k == "Deployment" || k == "StatefulSet" || k == "DaemonSet" }
