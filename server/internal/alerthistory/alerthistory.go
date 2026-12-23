// Package alerthistory keeps the history of alerts (MX-35, decision 19 of
// docs/observability.md): one row for each alert raised, from when it
// began to when it ended, so that Observability › Alerts can show what was
// active as of a past moment.
//
// Until 0.15.0 an alert was a view of a cluster's state, computed again at
// every change (views.BuildAlert), and only its acknowledgement was kept.
// The Recorder, on the replica that reads the clusters, looks at every
// cluster's alerts as the Alerts tab has them and writes a row when an
// alert appears, and completes it when the alert clears. The rows are
// swept once they are older than the option DaysOption.
//
// The alerts kept now are Kubernetes' own: a pod's, a node's and a volume
// claim's (views.AlertPod, AlertNode, AlertPVC). A firing of a signature
// (M2) will be a row of its own kind, with what it adds in a table keyed
// by the row's key (signature_firings.alert_history_id).
package alerthistory

import (
	"time"

	"github.com/ucesys/221b/server/internal/views"
)

// Alert is one alert raised, from when it began to when it ended: a row
// of alert_history.
type Alert struct {
	// ID is the row's key, alert_history_id.
	ID      string `json:"id"`
	Cluster string `json:"cluster"`
	// Kind is the alert's: pod, node or pvc, as views.AlertRow has it.
	Kind string `json:"kind"`
	// ObjectKind is the Kubernetes kind of the object it is about: Pod,
	// Node, PersistentVolumeClaim.
	ObjectKind string `json:"objectKind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
	// UID is the object's, where it has one.
	UID string `json:"uid,omitempty"`
	// Severity is the worst the alert reached while it was active, as the
	// Alerts tab says it: failed or pending for a pod, error or warning
	// for a node or a claim.
	Severity string `json:"severity"`
	// Reason and Message are what it said when it began, or when it last
	// grew more severe (views.AlertSummary).
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
	// FromPods says that a claim's alert, or what it said, came from the
	// pods that mount the claim (views.AlertFromPods): someone who may not
	// list them does not see it, or does not see what it said.
	FromPods bool `json:"-"`
	// Began is the look that first found it; Ended the first look that no
	// longer did (none while it is active); Seen the last look that found
	// it. Between Seen and Ended the console was not looking.
	Began time.Time  `json:"began"`
	Ended *time.Time `json:"ended,omitempty"`
	Seen  time.Time  `json:"seen"`
}

// Key is the alert's key as the Alerts tab and the acknowledgements have
// it: "pod:web/api-0".
func (a Alert) Key() string { return views.AlertKey(a.Kind, a.Namespace, a.Name) }

// ActiveAt says whether the alert was active at t: it had begun, and had
// not yet ended.
func (a Alert) ActiveAt(t time.Time) bool {
	return !a.Began.After(t) && (a.Ended == nil || a.Ended.After(t))
}

// Kinds are the kinds of alert the Recorder keeps.
var Kinds = []string{views.AlertPod, views.AlertNode, views.AlertPVC}

// objectKinds is the Kubernetes kind of each kind of alert's object.
var objectKinds = map[string]string{views.AlertPod: "Pod", views.AlertNode: "Node", views.AlertPVC: "PersistentVolumeClaim"}

// FromRow is the alert a row of the Alerts tab stands for, as the history
// keeps it; ok is false when the row is no alert: a pod or node that
// recovered, or a kind the history does not keep.
func FromRow(cluster string, r views.AlertRow) (Alert, bool) {
	kind, known := objectKinds[r.Kind]
	if !known || views.AlertRank(r.Severity) == 0 {
		return Alert{}, false
	}
	reason, message := views.AlertSummary(r)
	if reason == "" {
		reason = r.Status
	}
	return Alert{Cluster: cluster, Kind: r.Kind, ObjectKind: kind, Namespace: r.Namespace, Name: r.Name, UID: r.UID,
		Severity: r.Severity, Reason: reason, Message: message, FromPods: views.AlertFromPods(r)}, true
}

// sameObject says whether an alert of the history and one found now are
// about one object: the same kind and name, and the same UID where both
// have one. A pod made again under its name is another object, and its
// alert another alert.
func sameObject(kept, now Alert) bool {
	if kept.Kind != now.Kind || kept.Namespace != now.Namespace || kept.Name != now.Name {
		return false
	}
	return kept.UID == "" || now.UID == "" || kept.UID == now.UID
}
