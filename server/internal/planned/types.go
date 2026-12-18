// Package planned knows when a change is under way on an object or its
// node, and what someone did to one in a span of time (Phase 14 M2, MX-14;
// docs/observability.md, "Planned changes" and "A signature keeps score"):
// a rollout, replicas changing, a pod deleted on request, a node cordoned
// or draining, a Watson command or an Automation run in flight. Lestrade
// asks it before it raises a firing (the signature's during_change) and
// when it gives a firing its result (prevented).
//
// This file holds the types the parts of M2 agreed on (the contract
// commit); the Detector is this package's own work.
package planned

import (
	"context"
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// Settle is how long after a change ends it still counts as under way: what
// moves in the minutes after a rollout or a drain is expected.
const Settle = 5 * time.Minute

// The kinds of change (Change.Kind, signature_firings.change_kind).
const (
	// Read from the cluster's cache.
	KindRollout      = "rollout"       // generation not yet observed, revisions differ, replicas not yet updated
	KindReplicas     = "replicas"      // replicas being changed
	KindPodDeleting  = "pod-deleting"  // a pod being deleted
	KindNodeCordoned = "node-cordoned" // a node cordoned
	KindNodeDraining = "node-draining" // a node being drained
	// Read from the console's own records.
	KindWatsonCommand  = "watson-command"  // a Watson card approved, or applied within Settle
	KindApprovedChange = "approved-change" // a proposed change approved
	KindAutomationRun  = "automation-run"  // an Automation run in flight, or a script run
	KindConsoleDelete  = "console-delete"  // a deletion made through the console, from the audit log
	KindCaseFix        = "case-fix"        // a fix recorded on the object's case
)

// Change is a change on an object or on its node.
type Change struct {
	// Kind is one of the Kind constants.
	Kind string
	// Words say it for people: "rollout of StatefulSet engine-executor",
	// "node w-07 draining".
	Words string
	// Ref names the record behind it, for a link: a card's, a run's or a
	// change's id, an audit record's; "" for one read from the cache.
	Ref string
	// On is the object the change is on: the object asked about, its
	// workload or its node.
	On firetest.Object
	// OnNode says the change is on the object's node, not on the object.
	OnNode bool
	// Began is when it began, as far as it is known; Ended when it ended,
	// zero while it is under way.
	Began time.Time
	Ended time.Time
	// Search is what finds a Watson command's record in the audit log
	// where its Words say less than the record: the start of the command
	// as recorded, before the first value it sets on a Secret (MX-49); ""
	// where the Words are the command.
	Search string
	// Others says its command also names what is no object of a
	// namespace but a node (a namespace, a storage class, a custom kind's):
	// whoever shows it on one object shows it only to whoever may see its
	// record, as the whole cluster's Timeline does (MX-49, MX-53).
	Others bool
}

// Act is something done through the console, for the Timeline of a whole
// cluster (Tracker.Acted): its Change, whose On is not set, and what it was
// done to.
type Act struct {
	Change
	// Objects are what its record names, each once: pods, workloads and
	// nodes; a Helm release (Kind "HelmRelease"); any other of Kubernetes'
	// own kinds in a namespace that a command names, a ConfigMap, a Secret,
	// a Service (MX-49); a namespace, where a command names every one of a
	// kind in it. None where the record names nothing the console knows as
	// an object.
	Objects []firetest.Object
	// Its Change's Others says a command also names what is none of
	// Objects: an object of no namespace but a node (a namespace, a storage
	// class), or of a custom kind. It is then shown as one on no object
	// (MX-49).
	//
	// Named is what the record says it was about in its own words, where
	// there are no Objects: a fix's "the disk of w-01 at 90%"; "" for none.
	Named string
}

// Detector says whether a change is under way, and what was done.
type Detector interface {
	// UnderWay is a change under way on obj or its node at the moment at,
	// or one that ended less than Settle before it; false for none.
	UnderWay(ctx context.Context, obj firetest.Object, at time.Time) (Change, bool)
	// ActedOn is what someone did to obj or its node between from and to
	// (a Watson command, an approved change, a script run, a fix recorded
	// on its case): what makes a firing that was not followed prevented.
	ActedOn(ctx context.Context, obj firetest.Object, from, to time.Time) ([]Change, error)
}
