package casework

import (
	"time"

	"github.com/ucesys/221b/server/internal/firetest"
)

// The case of an early warning (Phase 14 M2, MX-23; docs/observability.md,
// "How it reaches people"): opened the moment the warning is raised, so
// that there is a place for the diagnosis, or joined where a case is open
// on the warning's object or its node.
//
// This file holds the type the parts of M2 agreed on (the contract
// commit): lestrade.CaseOpener names it. Opening is this package's own
// work, as *Service's method OpenForEarlyWarning, of the shape
// lestrade.CaseOpener gives, modelled on openForAlert.

// EarlyWarningInput is what an early warning opens or joins a case with.
type EarlyWarningInput struct {
	// Cluster is the cluster's id.
	Cluster string
	// Key is the warning's alert key, early-warning:<cluster>/<id>, where
	// id is the warning's first firing's alert_history_id: the key the
	// Alert diagnosis job's run and the acknowledgment take too.
	Key string
	// Check is the signature's check name (engine.fabric-drop), Title its
	// title.
	Check string
	Title string
	// Severity is the signature's: error or warning.
	Severity string
	// Sentence is what happened, Basis what it has meant before, and
	// Checks what to look at first, as the warning says them.
	Sentence string
	Basis    string
	Checks   []string
	// Objects are what it fired on, all of them for a grouped warning;
	// the case is joined where one is open on any of them or their nodes.
	Objects []firetest.Object
	// KnownIssue is the signature's known issue (KI-12); "" for none.
	KnownIssue string
	// Began is the warning's first firing.
	Began time.Time
}
