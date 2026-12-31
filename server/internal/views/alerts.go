package views

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"

	"github.com/ucesys/221b/server/internal/kube"
	"github.com/ucesys/221b/server/internal/nodes"
)

// The Alerts tab (P4-07): pods failing to start, pending and recently
// recovered, node problems and warning events, grouped by the object they
// concern. One row per object; a row exists only while the object has
// something to show.

// Alert kinds, the first part of a row's key: "pod:web/api-0".
const (
	AlertPod  = "pod"
	AlertNode = "node"
	AlertPVC  = "pvc"
)

// Severities.
const (
	SevFailed  = "failed"  // a pod that fails to start now
	SevPending = "pending" // a pod not running yet, or running but not ready
	// SevRecovered is resolved: a pod that runs and is ready now after
	// warnings, a node
	// that is ready with only past warnings, a claim that is bound and
	// whose pods run (6.5: a green object's alert is resolved).
	SevRecovered = "recovered"
	SevError     = "error"   // a node or volume with errors
	SevWarning   = "warning" // a node or volume with warnings
)

// RecoveredWindow is how long a pod that ran out of memory and runs again
// is listed as recovered. Warning events need no window of their own:
// Kubernetes keeps them for an hour.
const RecoveredWindow = time.Hour

// AlertEntry is one row of an alert's table: an event, or a condition or
// state of a node.
type AlertEntry struct {
	// Source is "event", "condition" or "state".
	Source string `json:"source"`
	// Type is an event's type, as Kubernetes gives it; empty for a
	// condition or a state, which have none (owner-49).
	Type    string     `json:"type,omitempty"`
	Reason  string     `json:"reason"`
	Message string     `json:"message"`
	Tone    string     `json:"tone"`
	Count   int32      `json:"count"`
	First   *time.Time `json:"first,omitempty"`
	Last    *time.Time `json:"last,omitempty"`
	// ReportedBy is the component that reported it: kubelet,
	// default-scheduler, "Node status".
	ReportedBy string `json:"reportedBy,omitempty"`
	// Pod is a related pod, "namespace/name": the pod a volume's event
	// was reported for, or the pod a node's event names.
	Pod string `json:"pod,omitempty"`
}

// AlertProblem is one problem of a node, with its title and summary.
type AlertProblem struct {
	Title    string `json:"title"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

// CutPods takes out of a claim's alert what its pods say, for someone who
// may not list them: the pods, their nodes and their events, and what
// those make of it (check-21). It says whether there is still an alert. An
// acknowledgement of the alert as the pods make it goes with them.
func (a *AlertRow) CutPods() bool {
	a.Users, a.Hidden = nil, []string{"pods"}
	a.Events = slices.DeleteFunc(slices.Clone(a.Events), func(e AlertEntry) bool { return e.Pod != "" })
	lost := a.Severity == SevError
	if len(a.Events) == 0 && !lost {
		return false
	}
	if before := a.Severity; !lost {
		a.Severity = claimSeverity(a.StatusTone, false)
		if a.Severity != before {
			a.Ack = nil
		}
	}
	return true
}

// CutRelease is PodRow's, for a pod's alert.
func (a *AlertRow) CutRelease() { a.Release, a.ReleaseNeeds, a.Hidden = "", "", []string{"secrets"} }

// claimSeverity is how bad the alert of a claim that is not lost is.
func claimSeverity(tone string, usersUnwell bool) string {
	if tone == "ok" && !usersUnwell {
		return SevRecovered
	}
	return SevWarning
}

// AlertUser is a pod that mounts a volume.
type AlertUser struct {
	Pod    string `json:"pod"`
	Status string `json:"status"`
	Node   string `json:"node,omitempty"`
}

// AlertRow is one object with alerts.
type AlertRow struct {
	Key       string `json:"key"`
	Kind      string `json:"kind"`
	Severity  string `json:"severity"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	// UID is the object's, so that the history of alerts tells an object
	// from another of the same name made after it (MX-35).
	UID        string `json:"uid,omitempty"`
	Status     string `json:"status"`
	StatusTone string `json:"statusTone"`

	// A pod's.
	Node    string `json:"node,omitempty"`
	Release string `json:"release,omitempty"`
	// ReleaseNeeds is PodRow's.
	ReleaseNeeds string     `json:"releaseNeeds,omitempty"`
	Ready        int        `json:"ready,omitempty"`
	Total        int        `json:"total,omitempty"`
	Restarts     int32      `json:"restarts,omitempty"`
	Started      *time.Time `json:"started,omitempty"`
	// LastReason, LastExit and LastMessage describe how a container last
	// stopped; LastAt when.
	LastReason  string     `json:"lastReason,omitempty"`
	LastExit    *int32     `json:"lastExit,omitempty"`
	LastMessage string     `json:"lastMessage,omitempty"`
	LastAt      *time.Time `json:"lastAt,omitempty"`
	// Waiting is why a container does not start (ImagePullBackOff) and
	// WaitingMessage what the kubelet says about it.
	Waiting        string `json:"waiting,omitempty"`
	WaitingMessage string `json:"waitingMessage,omitempty"`
	// Why says why a pending pod waits: the scheduler's message, or the
	// latest warning about it.
	Why string `json:"why,omitempty"`
	// OOM is true when a container was killed for running out of memory
	// in the last hour.
	OOM bool `json:"oom,omitempty"`

	// A node's.
	Role     string         `json:"role,omitempty"`
	IP       string         `json:"ip,omitempty"`
	Zone     string         `json:"zone,omitempty"`
	Pool     string         `json:"pool,omitempty"`
	Problems []AlertProblem `json:"problems,omitempty"`

	// A volume claim's.
	Volume       string      `json:"volume,omitempty"`
	StorageClass string      `json:"storageClass,omitempty"`
	Capacity     int64       `json:"capacity,omitempty"`
	Requested    int64       `json:"requested,omitempty"`
	Resizing     bool        `json:"resizing,omitempty"`
	AccessModes  []string    `json:"accessModes,omitempty"`
	Users        []AlertUser `json:"users,omitempty"`

	Events []AlertEntry `json:"events"`
	// Hidden says "pods" of a claim's alert to someone who may not list
	// them.
	Hidden []string `json:"hidden,omitempty"`

	// Ack says who acknowledged the alert as it is now, if anyone did.
	Ack *AlertAck `json:"ack,omitempty"`
}

// AlertAck is an acknowledgement of an alert: a person's, or a job's,
// with its run and the case its findings went to (CF-79); since CF-82,
// or the exception that covers them, or that it diagnosed the alert as
// expected, with why.
type AlertAck struct {
	By        string    `json:"by"`
	At        time.Time `json:"at"`
	Run       string    `json:"run,omitempty"`
	Case      string    `json:"case,omitempty"`
	Exception string    `json:"exception,omitempty"`
	Expected  bool      `json:"expected,omitempty"`
	Why       string    `json:"why,omitempty"`
}

// AlertFingerprint is what an alert is, for acknowledgements: an
// acknowledgement lapses when it changes. It is the severity, the status
// and, for a node, its problems; not counts or times, which move while the
// alert stays the same.
func AlertFingerprint(r AlertRow) string {
	parts := []string{r.Severity, r.Status}
	titles := make([]string, 0, len(r.Problems))
	for _, p := range r.Problems {
		titles = append(titles, p.Severity+" "+p.Title)
	}
	sort.Strings(titles)
	return strings.Join(append(parts, titles...), "|")
}

// MaxAlertMessage is how long what an alert says in one line may be, in
// bytes: what the alert jobs start on and the history keeps.
const MaxAlertMessage = 500

// AlertSummary is what an alert says in one line: its reason and its
// message, from what the row has. The alert jobs start on it (JB-11) and
// the history of alerts keeps it (MX-35), so both say the same.
func AlertSummary(r AlertRow) (reason, message string) {
	reason = firstSaid(r.Waiting, r.LastReason)
	message = firstSaid(r.WaitingMessage, r.Why, r.LastMessage)
	if r.Kind == AlertNode && len(r.Problems) > 0 {
		reason, message = firstSaid(reason, r.Problems[0].Title), firstSaid(message, r.Problems[0].Summary)
	}
	if reason == "" && len(r.Events) > 0 {
		reason, message = r.Events[0].Reason, firstSaid(message, r.Events[0].Message)
	}
	return reason, cutText(message, MaxAlertMessage)
}

// AlertFromPods says whether a claim's alert, or what it says, comes from
// the pods that mount the claim: someone who may not list them would not
// see the alert, or would not see that (check-21). Only a claim's alert
// can.
func AlertFromPods(r AlertRow) bool {
	if r.Kind != AlertPVC {
		return false
	}
	cut := r
	if !cut.CutPods() || cut.Severity == SevRecovered {
		return true
	}
	// A claim's alert says what its newest event says (AlertSummary).
	return len(r.Events) > 0 && r.Events[0].Pod != ""
}

// AlertRank orders severities: a failed pod and an error 2, a pending pod
// and a warning 1, anything else 0.
func AlertRank(severity string) int {
	switch severity {
	case SevFailed, SevError:
		return 2
	case SevPending, SevWarning:
		return 1
	}
	return 0
}

// firstSaid is the first of the texts that says something, trimmed.
func firstSaid(texts ...string) string {
	for _, s := range texts {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// cutText cuts a text to at most max bytes, at a character's edge.
func cutText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// AlertKey is a row's key.
func AlertKey(kind, namespace, name string) string {
	if namespace == "" {
		return kind + ":" + name
	}
	return kind + ":" + namespace + "/" + name
}

// SplitAlertKey reads a row's key back: kind, namespace and name.
func SplitAlertKey(key string) (kind, namespace, name string, ok bool) {
	kind, rest, ok := strings.Cut(key, ":")
	if !ok || rest == "" {
		return "", "", "", false
	}
	if kind == AlertNode {
		return kind, "", rest, true
	}
	namespace, name, ok = strings.Cut(rest, "/")
	return kind, namespace, name, ok && namespace != "" && name != ""
}

// AlertKeys lists every object that could have alerts: each pod, node and
// volume claim.
func AlertKeys(src Source) []string {
	var out []string
	for _, o := range src.Objects("pods", "") {
		if p, ok := o.(*corev1.Pod); ok {
			out = append(out, AlertKey(AlertPod, p.Namespace, p.Name))
		}
	}
	for _, o := range src.Objects("nodes", "") {
		if n, ok := o.(*corev1.Node); ok {
			out = append(out, AlertKey(AlertNode, "", n.Name))
		}
	}
	for _, o := range src.Objects("persistentvolumeclaims", "") {
		if c, ok := o.(*corev1.PersistentVolumeClaim); ok {
			out = append(out, AlertKey(AlertPVC, c.Namespace, c.Name))
		}
	}
	return out
}

// BuildAlert computes an object's alert; ok is false when it has none.
// grace is how long a pod may wait, pending or running but not ready,
// before that is an alert.
func BuildAlert(src Source, key string, now time.Time, grace time.Duration) (AlertRow, bool) {
	kind, ns, name, ok := SplitAlertKey(key)
	if !ok {
		return AlertRow{}, false
	}
	switch kind {
	case AlertPod:
		p, _ := src.Object("pods", ns, name).(*corev1.Pod)
		if p == nil {
			return AlertRow{}, false
		}
		return podAlert(src, p, now, grace)
	case AlertNode:
		n, _ := src.Object("nodes", "", name).(*corev1.Node)
		if n == nil {
			return AlertRow{}, false
		}
		return nodeAlert(src, n, now)
	case AlertPVC:
		c, _ := src.Object("persistentvolumeclaims", ns, name).(*corev1.PersistentVolumeClaim)
		if c == nil {
			return AlertRow{}, false
		}
		return claimAlert(src, c, now)
	}
	return AlertRow{}, false
}

// warnings lists the warning events about an object, newest first. Events
// about nodes may name the node by its name rather than its UID, as the
// kubelet does.
func warnings(src Source, uids ...string) []AlertEntry {
	out := []AlertEntry{}
	seen := map[string]bool{}
	for _, uid := range uids {
		if uid == "" || seen[uid] {
			continue
		}
		seen[uid] = true
		for _, o := range src.ByIndex("events", kube.IndexEventObject, uid) {
			e, ok := o.(*corev1.Event)
			if !ok || e.Type != corev1.EventTypeWarning {
				continue
			}
			out = append(out, eventEntry(e))
		}
	}
	sortEntries(out)
	return out
}

func eventEntry(e *corev1.Event) AlertEntry {
	ev := eventOf(e)
	return AlertEntry{Source: "event", Type: ev.Type, Reason: ev.Reason, Message: ev.Message, Tone: "warn", Count: ev.Count, First: ev.First, Last: ev.Last, ReportedBy: ev.Source}
}

// sortEntries orders entries newest first.
func sortEntries(es []AlertEntry) {
	at := func(e AlertEntry) time.Time {
		if e.Last != nil {
			return *e.Last
		}
		if e.First != nil {
			return *e.First
		}
		return time.Time{}
	}
	sort.SliceStable(es, func(i, j int) bool { return at(es[i]).After(at(es[j])) })
}

func podAlert(src Source, p *corev1.Pod, now time.Time, grace time.Duration) (AlertRow, bool) {
	row := BuildPodRow(src, p, now)
	if (row.Done && !failedWhole(p)) || p.DeletionTimestamp != nil {
		return AlertRow{}, false
	}
	events := warnings(src, string(p.UID))
	sev := ""
	switch {
	case row.Tone == "err":
		sev = SevFailed
	case p.Status.Phase == corev1.PodPending:
		sev = SevPending
	}
	a := AlertRow{
		Key: AlertKey(AlertPod, p.Namespace, p.Name), Kind: AlertPod, Name: p.Name, Namespace: p.Namespace, UID: string(p.UID),
		Status: row.Status, StatusTone: row.Tone, Node: p.Spec.NodeName, Release: row.Release, ReleaseNeeds: row.ReleaseNeeds,
		Ready: row.Ready, Total: row.Total, Restarts: row.Restarts, Started: row.Started, Events: events,
	}
	if a.Started == nil {
		t := p.CreationTimestamp.Time.UTC()
		a.Started = &t
	}
	lastTermination(p, &a)
	if a.LastReason == "OOMKilled" && a.LastAt != nil && now.Sub(*a.LastAt) < RecoveredWindow {
		a.OOM = true
	}
	for _, cs := range append(append([]corev1.ContainerStatus{}, p.Status.InitContainerStatuses...), p.Status.ContainerStatuses...) {
		if w := cs.State.Waiting; w != nil && w.Reason != "" && w.Reason != "ContainerCreating" && w.Reason != "PodInitializing" {
			a.Waiting, a.WaitingMessage = w.Reason, strings.TrimSpace(w.Message)
			break
		}
	}
	if sev == "" && (len(events) > 0 || a.OOM) {
		// Warnings on a pod that runs and is ready are past. One that runs
		// but is not ready, failing its readiness check, say, still has
		// the problem they describe.
		sev = SevPending
		if row.Tone == "ok" {
			sev = SevRecovered
		}
	}
	if sev == "" || (sev == SevPending && now.Sub(waitingSince(p)) < grace) {
		return AlertRow{}, false
	}
	a.Severity = sev
	if sev == SevPending {
		a.Why = pendingWhy(p, events)
	}
	if failedWhole(p) && a.LastMessage == "" {
		a.LastMessage = row.StatusTip
	}
	return a, true
}

// waitingSince is when a pod began to wait: when it was made while it is
// pending, when it last stopped being ready once it runs.
func waitingSince(p *corev1.Pod) time.Time {
	if p.Status.Phase != corev1.PodPending {
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status != corev1.ConditionTrue && !c.LastTransitionTime.IsZero() {
				return c.LastTransitionTime.Time
			}
		}
	}
	return p.CreationTimestamp.Time
}

// lastTermination finds how a container of the pod last stopped. An init
// container that finished its work did not fail, so it does not count.
func lastTermination(p *corev1.Pod, a *AlertRow) {
	var best *corev1.ContainerStateTerminated
	for _, cs := range restartStatuses(p) {
		for _, t := range []*corev1.ContainerStateTerminated{cs.State.Terminated, cs.LastTerminationState.Terminated} {
			if t == nil || (t == cs.State.Terminated && t.ExitCode == 0 && initContainer(p, cs.Name) != nil) {
				continue
			}
			if best == nil || t.FinishedAt.After(best.FinishedAt.Time) {
				best = t
			}
		}
	}
	if best == nil {
		return
	}
	a.LastReason = best.Reason
	if a.LastReason == "" {
		a.LastReason = "Error"
		if best.ExitCode == 0 {
			a.LastReason = "Completed"
		}
	}
	code := best.ExitCode
	a.LastExit = &code
	a.LastMessage = strings.TrimSpace(best.Message)
	if len(a.LastMessage) > 2048 {
		a.LastMessage = a.LastMessage[len(a.LastMessage)-2048:]
	}
	if !best.FinishedAt.IsZero() {
		t := best.FinishedAt.Time.UTC()
		a.LastAt = &t
	}
}

// pendingWhy says why a pending pod waits: the scheduler's verdict for one
// with no node, otherwise the latest warning, otherwise what its
// containers wait for.
func pendingWhy(p *corev1.Pod, events []AlertEntry) string {
	if p.Spec.NodeName == "" {
		if c := podCondition(p, corev1.PodScheduled); c != nil && c.Status != corev1.ConditionTrue && c.Message != "" {
			return c.Message
		}
	}
	if len(events) > 0 {
		return events[0].Message
	}
	for _, cs := range p.Status.ContainerStatuses {
		if w := cs.State.Waiting; w != nil && strings.TrimSpace(w.Message) != "" {
			return strings.TrimSpace(w.Message)
		}
	}
	if p.Spec.NodeName == "" {
		return "The scheduler has not placed it yet."
	}
	return "Its containers are being created on " + p.Spec.NodeName + "."
}

// poolKeys are labels that name a node's pool, in order of preference.
var poolKeys = []string{
	"eks.amazonaws.com/nodegroup", "alpha.eksctl.io/nodegroup-name", "cloud.google.com/gke-nodepool",
	"kubernetes.azure.com/agentpool", "agentpool", "karpenter.sh/nodepool", "node.kubernetes.io/pool",
	"nodepool", "node-pool", "pool", "workload",
}

// NodePool names a node's pool from its labels, or "".
func NodePool(labels map[string]string) string {
	for _, k := range poolKeys {
		if v := labels[k]; v != "" {
			return v
		}
	}
	return ""
}

// IsControlPlane says whether a node is a control-plane node.
func IsControlPlane(labels map[string]string) bool {
	_, cp := labels["node-role.kubernetes.io/control-plane"]
	_, master := labels["node-role.kubernetes.io/master"]
	return cp || master
}

func nodeAlert(src Source, n *corev1.Node, now time.Time) (AlertRow, bool) {
	var pods []*corev1.Pod
	for _, o := range src.ByIndex("pods", kube.IndexPodNode, n.Name) {
		if p, ok := o.(*corev1.Pod); ok {
			pods = append(pods, p)
		}
	}
	nr := nodes.BuildRow(n, pods, nil, nil, now)
	events := warnings(src, string(n.UID), n.Name)
	a := AlertRow{
		Key: AlertKey(AlertNode, "", n.Name), Kind: AlertNode, Name: n.Name, UID: string(n.UID),
		Status: nr.Status, StatusTone: nr.Tone, IP: nr.InternalIP, Zone: nr.Zone, Pool: NodePool(n.Labels), Role: "worker",
	}
	if IsControlPlane(n.Labels) {
		a.Role = "control-plane"
	}
	sev := ""
	// current is a problem the node has now: a condition or a cordon, not
	// only warnings it reported.
	current := false
	for _, p := range nr.Problems {
		if p.Pods {
			continue
		}
		current = true
		a.Problems = append(a.Problems, AlertProblem{Title: p.Title, Severity: p.Severity, Summary: p.Summary})
		if p.Severity == nodes.SeverityError {
			sev = SevError
		} else if sev == "" {
			sev = SevWarning
		}
		tone := "warn"
		if p.Severity == nodes.SeverityError {
			tone = "err"
		}
		for _, e := range p.Entries {
			a.Events = append(a.Events, AlertEntry{Source: "condition", Reason: e.Reason, Message: e.Message, Tone: tone, Count: 1, First: e.Since, Last: e.Since, ReportedBy: "Node status"})
		}
		if p.Title == "Cordoned" {
			a.Events = append(a.Events, AlertEntry{Source: "state", Reason: "Unschedulable", Message: "The node is cordoned: new pods are not scheduled here.", Tone: tone, Count: 1, ReportedBy: "Node spec", First: cordonedAt(n), Last: cordonedAt(n)})
		}
	}
	if len(events) > 0 && sev == "" {
		sev = SevWarning
		a.Problems = append(a.Problems, AlertProblem{Title: countText(len(events), "warning event", "warning events"), Severity: nodes.SeverityWarning, Summary: "Kubernetes reported " + strings.ToLower(events[0].Reason) + " and other warnings about this node in the last hour."})
	}
	if sev == "" {
		return AlertRow{}, false
	}
	// A kernel or kubelet event that names a pod links to it.
	for i := range events {
		events[i].Pod = podNamed(src, events[i].Message)
	}
	a.Events = append(a.Events, events...)
	sortEntries(a.Events)
	if a.StatusTone == "ok" && !current {
		sev = SevRecovered
	}
	a.Severity = sev
	return a, true
}

// cordonedAt is when a node was cordoned, if its taint says.
func cordonedAt(n *corev1.Node) *time.Time {
	for _, t := range n.Spec.Taints {
		if t.Key == corev1.TaintNodeUnschedulable && t.TimeAdded != nil {
			at := t.TimeAdded.Time.UTC()
			return &at
		}
	}
	return nil
}

var podRef = regexp.MustCompile(`(?:pod|Pod) "?([a-z0-9][a-z0-9.-]*)/([a-z0-9][a-z0-9.-]*)"?`)

// PodNamespaceIn reads the namespace of a "pod ns/name" in a message.
func PodNamespaceIn(msg string) (string, bool) {
	m := podRef.FindStringSubmatch(msg)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// podNamed finds "pod ns/name" in a message and returns it when the pod
// exists.
func podNamed(src Source, msg string) string {
	m := podRef.FindStringSubmatch(msg)
	if m == nil {
		return ""
	}
	if src.Object("pods", m[1], m[2]) == nil {
		return ""
	}
	return m[1] + "/" + m[2]
}

func countText(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// attachMount matches the reasons of events about attaching and mounting
// volumes, which the kubelet and the attach-detach controller report for
// the pod rather than the claim.
var attachMount = regexp.MustCompile(`Attach|Mount`)

// ClaimsOf names the volume claims a pod mounts, generic ephemeral
// volumes' too (kube#11).
func ClaimsOf(p *corev1.Pod) []string { return kube.PodClaims(p) }

// volumeList is a list of volumes in a message, as in
// `unmounted volumes=[data logs]`.
var volumeList = regexp.MustCompile(`\[([^\]]*)\]`)

// namesVolume says whether an attach or mount message names a volume whole:
// quoted, or in a list. A name inside another, or a word of the text, is not
// the volume.
func namesVolume(message, name string) bool {
	if strings.Contains(message, `"`+name+`"`) {
		return true
	}
	for _, m := range volumeList.FindAllStringSubmatch(message, -1) {
		if slices.Contains(strings.FieldsFunc(m[1], func(r rune) bool { return r == ' ' || r == ',' }), name) {
			return true
		}
	}
	return false
}

func claimAlert(src Source, c *corev1.PersistentVolumeClaim, now time.Time) (AlertRow, bool) {
	events := warnings(src, string(c.UID))
	pv := c.Spec.VolumeName
	a := AlertRow{Key: AlertKey(AlertPVC, c.Namespace, c.Name), Kind: AlertPVC, Name: c.Name, Namespace: c.Namespace, UID: string(c.UID), Volume: pv, Release: objectRelease(c)}
	if c.Spec.StorageClassName != nil {
		a.StorageClass = *c.Spec.StorageClassName
	}
	if q, ok := c.Status.Capacity[corev1.ResourceStorage]; ok {
		a.Capacity = q.Value()
	}
	if q, ok := c.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
		a.Requested = q.Value()
	}
	for _, m := range c.Spec.AccessModes {
		a.AccessModes = append(a.AccessModes, string(m))
	}
	for _, cond := range c.Status.Conditions {
		if (cond.Type == corev1.PersistentVolumeClaimResizing || cond.Type == corev1.PersistentVolumeClaimFileSystemResizePending) && cond.Status == corev1.ConditionTrue {
			a.Resizing = true
		}
	}
	if a.Capacity > 0 && a.Requested > a.Capacity && c.Status.Phase == corev1.ClaimBound {
		a.Resizing = true
	}
	a.Status, a.StatusTone = string(c.Status.Phase), "ok"
	switch {
	case a.Resizing:
		a.Status, a.StatusTone = "Resizing", "warn"
	case c.Status.Phase == corev1.ClaimPending:
		a.StatusTone = "warn"
	case c.Status.Phase == corev1.ClaimLost:
		a.StatusTone = "err"
	}
	usersUnwell := false
	// The pods that mount it, and what was reported for them about
	// attaching or mounting this volume.
	for _, o := range src.Objects("pods", c.Namespace) {
		p, ok := o.(*corev1.Pod)
		if !ok {
			continue
		}
		// Kubernetes names a volume as the pod does, or by the claim.
		names := []string{c.Name}
		for _, v := range p.Spec.Volumes {
			if claim, ok := kube.VolumeClaim(p, v); ok && claim == c.Name {
				names = append(names, v.Name)
			}
		}
		if len(names) == 1 {
			continue
		}
		status, tone, _ := podStatus(p, now)
		if tone != "ok" {
			usersUnwell = true
		}
		a.Users = append(a.Users, AlertUser{Pod: p.Name, Status: status, Node: p.Spec.NodeName})
		for _, e := range warnings(src, string(p.UID)) {
			if !attachMount.MatchString(e.Reason) {
				continue
			}
			if (pv != "" && strings.Contains(e.Message, pv)) || slices.ContainsFunc(names, func(n string) bool { return namesVolume(e.Message, n) }) {
				e.Pod = p.Namespace + "/" + p.Name
				events = append(events, e)
			}
		}
	}
	sort.Slice(a.Users, func(i, j int) bool { return a.Users[i].Pod < a.Users[j].Pod })
	if len(events) == 0 && c.Status.Phase != corev1.ClaimLost {
		return AlertRow{}, false
	}
	sortEntries(events)
	a.Events = events
	a.Severity = claimSeverity(a.StatusTone, usersUnwell)
	if c.Status.Phase == corev1.ClaimLost {
		a.Severity = SevError
	}
	return a, true
}
