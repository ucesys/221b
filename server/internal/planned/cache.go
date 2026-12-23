package planned

import (
	"fmt"
	"sort"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/platform"
)

// --- What the cluster's cache shows ---
//
// A look at the cache finds what is under way now (a rollout whose new pods
// are not all there, replicas not yet what they should be, a pod being
// deleted, a node cordoned or being drained) and, against the look before,
// what happened in between: a workload's spec or revision changed, its
// replicas changed, a pod went, a cordoned node lost pods. A Deployment's
// rollout often ends within one look, so what changed between two looks
// counts as a change that began at the first and ended at the second.

// memory is what is known of one cluster's changes.
type memory struct {
	cluster string
	scanned time.Time
	// prev is the look the next one is compared with; last the latest
	// look, which a question about an object reads, kept when the cluster
	// goes away (prev is not: what went in between is not known).
	prev, last *snapshot
	entries    map[string]*entry
}

// entry is a change seen in the cache.
type entry struct {
	Change
	place place
	open  bool
	// progress is the status a rollout or a change of replicas had when it
	// last moved, and progressAt when; stuck says it has not moved for its
	// deadline, and no longer counts.
	progress   string
	progressAt time.Time
	stuck      bool
}

// signal is a change one look found: under way now, or (event) one that
// happened since the look before and is over.
type signal struct {
	kind, words string
	place       place
	began       time.Time
	// ended is an event's end: the look that found it, or when the object
	// says it ended.
	ended time.Time
	event bool
	// progress and deadline judge a rollout or a change of replicas stuck;
	// stuckAt is when Kubernetes says it stopped progressing.
	progress string
	deadline time.Duration
	stuckAt  time.Time
}

// snapshot is one look at a cluster's cache, as much as the next look
// compares and a question about an object needs.
type snapshot struct {
	at        time.Time
	pods      map[types.UID]podRec
	podByName map[string]types.UID
	workloads map[string]wlRec
	nodes     map[string]bool // cordoned
	podsOn    map[string]int
}

type podRec struct {
	ns, name, node string
	owners         []ref
	release        string
	deleting       bool
}

type wlRec struct {
	kind, ns, name string
	gen            int64
	replicas       int32
	revision       string
	release        string
}

// completer is a cache that says whether it has listed everything.
type completer interface{ Complete() bool }

// scanLocked looks at a cluster's cache at now.
func (t *Tracker) scanLocked(cluster string, now time.Time) {
	m := t.memoryLocked(cluster)
	m.scanned = now
	if t.o.Objects == nil {
		return
	}
	src, ok := t.o.Objects(cluster)
	if !ok || src == nil {
		// Gone: what was under way is no longer seen.
		m.reconcile(nil, now)
		m.prev = nil
		return
	}
	if c, ok := src.(completer); ok && !c.Complete() {
		return
	}
	cur := read(src, now)
	m.reconcile(m.signals(cur, src, now), now)
	m.prev, m.last = cur, cur
}

// read takes what a look needs of the cache.
func read(src platform.Source, now time.Time) *snapshot {
	s := &snapshot{at: now, pods: map[types.UID]podRec{}, podByName: map[string]types.UID{}, workloads: map[string]wlRec{}, nodes: map[string]bool{}, podsOn: map[string]int{}}
	rsOwner, jobOwner := map[string]string{}, map[string]string{}
	for _, o := range src.Objects("replicasets", "") {
		if rs, ok := o.(*appsv1.ReplicaSet); ok {
			if c := metav1.GetControllerOf(rs); c != nil && c.Kind == "Deployment" {
				rsOwner[rs.Namespace+"/"+rs.Name] = c.Name
			}
		}
	}
	for _, o := range src.Objects("jobs", "") {
		if j, ok := o.(*batchv1.Job); ok {
			if c := metav1.GetControllerOf(j); c != nil && c.Kind == "CronJob" {
				jobOwner[j.Namespace+"/"+j.Name] = c.Name
			}
		}
	}
	for _, o := range src.Objects("pods", "") {
		p, ok := o.(*corev1.Pod)
		if !ok {
			continue
		}
		r := podRec{ns: p.Namespace, name: p.Name, node: p.Spec.NodeName, release: releaseOf(p.ObjectMeta), deleting: p.DeletionTimestamp != nil}
		if c := metav1.GetControllerOf(p); c != nil {
			r.owners = append(r.owners, ref{c.Kind, c.Name})
			switch c.Kind {
			case "ReplicaSet":
				if d := rsOwner[p.Namespace+"/"+c.Name]; d != "" {
					r.owners = append(r.owners, ref{"Deployment", d})
				}
			case "Job":
				if cj := jobOwner[p.Namespace+"/"+c.Name]; cj != "" {
					r.owners = append(r.owners, ref{"CronJob", cj})
				}
			}
		}
		s.pods[p.UID] = r
		s.podByName[p.Namespace+"/"+p.Name] = p.UID
		if r.node != "" {
			s.podsOn[r.node]++
		}
	}
	for _, kind := range []string{"deployments", "statefulsets", "daemonsets"} {
		for _, o := range src.Objects(kind, "") {
			if w, ok := workloadRec(o); ok {
				s.workloads[w.kind+"/"+w.ns+"/"+w.name] = w
			}
		}
	}
	for _, o := range src.Objects("nodes", "") {
		if n, ok := o.(*corev1.Node); ok {
			s.nodes[n.Name] = n.Spec.Unschedulable
		}
	}
	return s
}

func workloadRec(o any) (wlRec, bool) {
	switch w := o.(type) {
	case *appsv1.Deployment:
		return wlRec{kind: "Deployment", ns: w.Namespace, name: w.Name, gen: w.Generation, replicas: replicasOf(w.Spec.Replicas),
			revision: w.Annotations["deployment.kubernetes.io/revision"], release: releaseOf(w.ObjectMeta)}, true
	case *appsv1.StatefulSet:
		return wlRec{kind: "StatefulSet", ns: w.Namespace, name: w.Name, gen: w.Generation, replicas: replicasOf(w.Spec.Replicas),
			revision: w.Status.UpdateRevision, release: releaseOf(w.ObjectMeta)}, true
	case *appsv1.DaemonSet:
		return wlRec{kind: "DaemonSet", ns: w.Namespace, name: w.Name, gen: w.Generation, release: releaseOf(w.ObjectMeta)}, true
	}
	return wlRec{}, false
}

func replicasOf(p *int32) int32 {
	if p == nil {
		return 1
	}
	return *p
}

// releaseOf is the Helm release an object belongs to, as the cache tells
// it (kube's podRelease): Helm's labels, else its annotation.
func releaseOf(m metav1.ObjectMeta) string {
	if m.Labels["app.kubernetes.io/managed-by"] == "Helm" {
		if r := m.Labels["app.kubernetes.io/instance"]; r != "" {
			return r
		}
	}
	return m.Annotations["meta.helm.sh/release-name"]
}

// signals are the changes a look finds, against the look before.
func (m *memory) signals(cur *snapshot, src platform.Source, now time.Time) map[string]signal {
	out := map[string]signal{}
	since := now
	if m.prev != nil {
		since = m.prev.at
	}
	add := func(key string, s signal) {
		if s.event && s.ended.IsZero() {
			s.ended = now
		}
		if old, ok := out[key]; ok && !old.event {
			// What is under way wins over what happened in between.
			return
		}
		out[key] = s
	}
	open := func(key string) bool { e := m.entries[key]; return e != nil && e.open }
	for _, kind := range []string{"deployments", "statefulsets", "daemonsets"} {
		for _, o := range src.Objects(kind, "") {
			w, ok := workloadRec(o)
			if !ok {
				continue
			}
			key := w.kind + "/" + w.ns + "/" + w.name
			pl := place{kind: w.kind, ns: w.ns, name: w.name}
			rollout, replicas := "rollout:"+key, "replicas:"+key
			st := rolloutState(o, open(rollout), open(replicas))
			if st.rollout {
				began := since
				if !st.began.IsZero() && st.began.Before(began) {
					began = st.began
				}
				add(rollout, signal{kind: KindRollout, words: "rollout of " + w.kind + " " + w.name, place: pl, began: began, progress: st.progress, deadline: st.deadline, stuckAt: st.stuckAt})
			}
			if st.replicas {
				add(replicas, signal{kind: KindReplicas, words: fmt.Sprintf("replicas of %s %s changing to %d", w.kind, w.name, w.replicas), place: pl, began: since, progress: st.progress, deadline: st.deadline})
			}
			if !st.completedAt.IsZero() && now.Sub(st.completedAt) < Settle && m.entries[rollout] == nil {
				// A rollout that ended before this replica looked: Kubernetes
				// says when.
				add(rollout, signal{kind: KindRollout, words: "rollout of " + w.kind + " " + w.name, place: pl, began: st.began, ended: st.completedAt, event: true})
			}
			if m.prev == nil {
				continue
			}
			was, ok := m.prev.workloads[key]
			if !ok {
				continue
			}
			switch {
			case was.replicas != w.replicas:
				add(replicas, signal{kind: KindReplicas, words: fmt.Sprintf("replicas of %s %s changed from %d to %d", w.kind, w.name, was.replicas, w.replicas), place: pl, began: since, event: true})
			case was.gen != w.gen || was.revision != w.revision:
				add(rollout, signal{kind: KindRollout, words: "rollout of " + w.kind + " " + w.name, place: pl, began: since, event: true})
			}
		}
	}
	// Pods being deleted, and pods gone since the look before.
	leaving := map[string]bool{}
	for uid, p := range cur.pods {
		if !p.deleting {
			continue
		}
		pl := place{kind: "Pod", ns: p.ns, name: p.name, node: p.node, owners: p.owners}
		// A pod held by a finalizer can stay Terminating for days: past the
		// deadline it is stuck, not a change under way.
		add("pod:"+string(uid), signal{kind: KindPodDeleting, words: "pod " + p.ns + "/" + p.name + " being deleted", place: pl, began: since, deadline: ProgressDeadline})
		if p.node != "" {
			leaving[p.node] = true
		}
	}
	if m.prev != nil {
		for uid, p := range m.prev.pods {
			if _, ok := cur.pods[uid]; ok {
				continue
			}
			pl := place{kind: "Pod", ns: p.ns, name: p.name, node: p.node, owners: p.owners}
			began := since
			if e := m.entries["pod:"+string(uid)]; e != nil && !e.Began.IsZero() {
				began = e.Began
			}
			add("pod:"+string(uid), signal{kind: KindPodDeleting, words: "pod " + p.ns + "/" + p.name + " deleted", place: pl, began: began, event: true})
			if p.node != "" {
				leaving[p.node] = true
			}
		}
	}
	// A cordon is a change from the look that first finds it until Settle
	// after, not for as long as the node stays cordoned (nodes stay so for
	// a day); losing pods while cordoned is draining, under way while they
	// leave.
	for name, cordoned := range cur.nodes {
		if !cordoned {
			continue
		}
		pl := place{kind: "Node", name: name}
		if m.prev == nil || !m.prev.nodes[name] {
			add("cordoned:"+name, signal{kind: KindNodeCordoned, words: "node " + name + " cordoned", place: pl, began: now, event: true})
		}
		if leaving[name] {
			// Draining while pods leave it; one that no longer loses any
			// for the deadline is stuck (a pod that will not go).
			add("draining:"+name, signal{kind: KindNodeDraining, words: "node " + name + " draining", place: pl, began: since,
				progress: fmt.Sprint(cur.podsOn[name]), deadline: ProgressDeadline})
		}
	}
	if m.prev != nil {
		for name, was := range m.prev.nodes {
			if cordoned, ok := cur.nodes[name]; was && ok && !cordoned && leaving[name] {
				// Drained and uncordoned between two looks.
				add("draining:"+name, signal{kind: KindNodeDraining, words: "node " + name + " drained", place: place{kind: "Node", name: name}, began: since, event: true})
			}
		}
	}
	return out
}

// state is what a workload's own status says of a change under way.
type state struct {
	rollout, replicas bool
	// began is when a rollout began, where the object says: its newest
	// ReplicaSet's creation is not read, so only a completed rollout's
	// condition says anything.
	began time.Time
	// completedAt is when a Deployment's rollout completed, by its
	// Progressing condition (NewReplicaSetAvailable); stuckAt when it
	// stopped progressing (ProgressDeadlineExceeded).
	completedAt, stuckAt time.Time
	progress             string
	deadline             time.Duration
}

// rolloutState reads a workload's status as kubectl rollout status does:
// a generation not yet observed, revisions that differ, replicas not yet
// updated or ready. A count of ready replicas short of the spec alone is
// no change (a pod that crashes is not one); it keeps one open that a look
// already found, until the deadline says it is stuck.
func rolloutState(o any, rolloutOpen, replicasOpen bool) state {
	var s state
	s.deadline = ProgressDeadline
	switch w := o.(type) {
	case *appsv1.Deployment:
		spec, st := replicasOf(w.Spec.Replicas), w.Status
		s.progress = fmt.Sprintf("%d/%d/%d/%d/%d", st.ObservedGeneration, st.Replicas, st.UpdatedReplicas, st.ReadyReplicas, st.AvailableReplicas)
		if w.Spec.ProgressDeadlineSeconds != nil && *w.Spec.ProgressDeadlineSeconds > 0 {
			s.deadline = time.Duration(*w.Spec.ProgressDeadlineSeconds) * time.Second
		}
		for _, c := range st.Conditions {
			if c.Type != appsv1.DeploymentProgressing {
				continue
			}
			switch c.Reason {
			case "NewReplicaSetAvailable":
				s.completedAt = c.LastUpdateTime.Time
			case "ProgressDeadlineExceeded":
				s.stuckAt = c.LastUpdateTime.Time
			}
		}
		scaling := spec != st.Replicas && st.Replicas == st.UpdatedReplicas
		s.replicas = scaling || (replicasOpen && (st.ReadyReplicas < spec || st.Replicas != spec))
		s.rollout = !scaling && (w.Generation > st.ObservedGeneration || st.UpdatedReplicas < spec || st.Replicas > st.UpdatedReplicas ||
			(rolloutOpen && st.AvailableReplicas < st.UpdatedReplicas))
	case *appsv1.StatefulSet:
		spec, st := replicasOf(w.Spec.Replicas), w.Status
		s.progress = fmt.Sprintf("%d/%d/%d/%d/%s/%s", st.ObservedGeneration, st.Replicas, st.UpdatedReplicas, st.ReadyReplicas, st.CurrentRevision, st.UpdateRevision)
		rolling := w.Spec.UpdateStrategy.Type != appsv1.OnDeleteStatefulSetStrategyType
		revisions := rolling && st.UpdateRevision != "" && st.CurrentRevision != "" && st.CurrentRevision != st.UpdateRevision
		scaling := spec != st.Replicas
		s.replicas = scaling || (replicasOpen && st.ReadyReplicas < spec)
		s.rollout = w.Generation > st.ObservedGeneration && !scaling || revisions ||
			(rolling && st.UpdateRevision != "" && st.UpdatedReplicas < spec && !scaling) ||
			(rolloutOpen && st.ReadyReplicas < spec && !scaling)
	case *appsv1.DaemonSet:
		st := w.Status
		s.progress = fmt.Sprintf("%d/%d/%d/%d", st.ObservedGeneration, st.UpdatedNumberScheduled, st.NumberAvailable, st.DesiredNumberScheduled)
		s.rollout = w.Generation > st.ObservedGeneration || st.UpdatedNumberScheduled < st.DesiredNumberScheduled ||
			(rolloutOpen && st.NumberAvailable < st.DesiredNumberScheduled)
	}
	return s
}

// reconcile brings the remembered changes up to what a look found: one
// found now is opened, or kept open; one under way that was not found has
// ended now; one that happened in between is a change that ended now. A
// change found again within Settle of its end goes on as the same change.
func (m *memory) reconcile(found map[string]signal, now time.Time) {
	for key, s := range found {
		e := m.entries[key]
		if e == nil || (!e.open && !e.stuck && now.Sub(e.Ended) >= Settle) {
			e = &entry{Change: Change{Kind: s.kind, Began: s.began}, progress: s.progress, progressAt: now}
			m.entries[key] = e
		}
		e.Words, e.place = s.words, s.place
		e.On = placeObject(m.cluster, s.place)
		if s.event {
			// Over by this look: it ends when it ended, or now for one
			// that was under way at the look before.
			e.open, e.stuck = false, false
			if e.Ended.IsZero() || s.ended.After(e.Ended) {
				e.Ended = s.ended
			}
			if e.Ended.After(now) {
				e.Ended = now
			}
			continue
		}
		if s.progress != e.progress {
			e.progress, e.progressAt = s.progress, now
			e.stuck = false
		}
		switch {
		case !s.stuckAt.IsZero():
			e.stuck, e.Ended = true, s.stuckAt
		case s.deadline > 0 && now.Sub(e.progressAt) >= s.deadline:
			e.stuck, e.Ended = true, e.progressAt
		}
		e.open = !e.stuck
		if e.open {
			e.Ended = time.Time{}
		}
	}
	for key, e := range m.entries {
		if _, ok := found[key]; !ok {
			if e.open {
				e.open, e.Ended = false, now
			}
			e.stuck = false
		}
		if !e.open && !e.Ended.IsZero() && now.Sub(e.Ended) > keep {
			delete(m.entries, key)
		}
	}
	if len(m.entries) > maxEntries {
		var closed []string
		for key, e := range m.entries {
			if !e.open {
				closed = append(closed, key)
			}
		}
		sort.Slice(closed, func(i, j int) bool { return m.entries[closed[i]].Ended.Before(m.entries[closed[j]].Ended) })
		for _, key := range closed[:min(len(closed), len(m.entries)-maxEntries)] {
			delete(m.entries, key)
		}
	}
}

func placeObject(cluster string, p place) firetest.Object {
	switch p.kind {
	case "Node":
		return nodeObject(cluster, p.name)
	case "Pod":
		o := firetest.Object{Cluster: cluster, Kind: "Pod", Namespace: p.ns, Name: p.name, Node: p.node}
		if r, ok := p.top(); ok {
			o.WorkloadKind, o.WorkloadName = r.kind, r.name
		}
		return o
	}
	return firetest.Object{Cluster: cluster, Kind: p.kind, Namespace: p.ns, Name: p.name}
}

// subject completes obj from the last look at its cluster: a pod's node,
// controllers and release; a workload's release. What the cache does not
// have (a pod known only from kube-state-metrics) keeps what obj says.
func (m *memory) subject(obj firetest.Object) subject {
	s := subject{obj: obj, kind: obj.Kind, ns: obj.Namespace, name: obj.Name, node: obj.Node}
	if s.kind == "Node" && s.node == "" {
		s.node = s.name
	}
	var snap *snapshot
	if m != nil {
		snap = m.last
	}
	if s.kind == "Pod" && snap != nil {
		if uid, ok := snap.podByName[s.ns+"/"+s.name]; ok {
			p := snap.pods[uid]
			if s.node == "" {
				s.node = p.node
			}
			s.owners, s.release = p.owners, p.release
		}
	}
	if len(s.owners) == 0 && obj.WorkloadKind != "" && obj.WorkloadName != "" && s.kind == "Pod" {
		s.owners = []ref{{obj.WorkloadKind, obj.WorkloadName}}
	}
	if snap != nil {
		if r, ok := s.top(); ok && s.release == "" {
			s.release = snap.workloads[r.kind+"/"+s.ns+"/"+r.name].release
		}
		if w, ok := snap.workloads[s.kind+"/"+s.ns+"/"+s.name]; ok && s.release == "" {
			s.release = w.release
		}
	}
	return s
}

// podPlace is a pod as the last look knows it, with its node and
// controllers, for a record that names it.
func (m *memory) podPlace(ns, name string) place {
	p := place{kind: "Pod", ns: ns, name: name}
	if m == nil || m.last == nil || name == "" {
		return p
	}
	if uid, ok := m.last.podByName[ns+"/"+name]; ok {
		r := m.last.pods[uid]
		p.node, p.owners = r.node, r.owners
	}
	return p
}
