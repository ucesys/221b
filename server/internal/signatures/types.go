// Package signatures keeps the signatures: the early-warning rules about
// metrics that Lestrade evaluates (Phase 14 M2, MX-17, MX-19, MX-20;
// docs/observability.md, "Signatures"). A signature has a check name, a
// state and versions; a version is the form its author wrote, parsed into
// fields, and keeps its own score.
//
// This file holds the types and the interfaces the parts of M2 agreed on
// (the contract commit). Parse, the repository, the states and the
// estimate are this package's own work.
package signatures

import (
	"context"
	"time"
)

// The states of a signature (signatures.state).
const (
	// StateDraft: written or suggested; does nothing.
	StateDraft = "draft"
	// StateTest: backtested; its four numbers are on its page.
	StateTest = "test"
	// StatePilot: evaluated by the watch, fires silently and is scored.
	StatePilot = "pilot"
	// StateLive: raises early warnings and tells people.
	StateLive = "live"
	// StateRetired: evaluated no more; kept with its versions and score.
	StateRetired = "retired"
)

// Where a signature came from (signatures.origin).
const (
	OriginOperator  = "operator"  // written by a person
	OriginBuiltin   = "builtin"   // shipped with the console
	OriginSuggested = "suggested" // proposed from a closed case
	OriginPack      = "pack"      // from a pack for an engine or product
)

// What a firing during a planned change does (signature_versions.during_change).
const (
	DuringRecord = "record" // kept and shown on the object's page; raises nothing
	DuringWarn   = "warn"   // raised as a warning that names the change
	DuringFire   = "fire"   // raised as any other
)

// The results of a firing (signature_firings.result).
const (
	ResultPending      = ""              // its outcome_due_at has not passed
	ResultFollowed     = "followed"      // the outcome was seen on the object in time
	ResultPrevented    = "prevented"     // not seen, and someone acted on the object or its node in time
	ResultNotFollowed  = "not-followed"  // not seen, and nobody acted
	ResultDuringChange = "during-change" // fired during a planned change: counts neither way
)

// The states of a signature on a cluster (signature_cluster_states.state).
const (
	ClusterEvaluated = "evaluated"
	ClusterNoSeries  = "no-series" // the metric matches no series
	ClusterNoObject  = "no-object" // nothing the signature applies to
	ClusterNoSource  = "no-source" // the cluster has no metrics source
)

// The states of a backtest (signature_backtests.state).
const (
	BacktestRunning   = "running"
	BacktestDone      = "done"
	BacktestFailed    = "failed"
	BacktestTooLittle = "too-little-history"
)

// AlertKind is the kind of a firing's row of alert_history.
const AlertKind = "early-warning"

// Signature is a row of signatures.
type Signature struct {
	// ID is signature_id.
	ID string
	// Check is its check name, check_name (engine.fabric-drop): what it
	// finds is named like any finding, so that exceptions and known issues
	// work for it.
	Check string
	// State is one of the State constants.
	State string
	// Origin is one of the Origin constants.
	Origin string
	// OriginCase is the case it was mined from, as people read it (C-41),
	// origin_case_key; "" for none.
	OriginCase string
	// LiveVersionID is the version the watch evaluates while it is in
	// pilot or live (live_signature_version_id): set when it goes to
	// either; "" before.
	LiveVersionID string
	// StateChangedAt, StateChangedBy and StateReason are its last change
	// of state: when, who, and why (required when it goes live untested,
	// decision 8).
	StateChangedAt time.Time
	StateChangedBy string
	StateReason    string
	CreatedAt      time.Time
	CreatedBy      string

	// --- Learned from cases (Phase 14 M4, MX-29) ---

	// Suggestion is why its metric would predict the problem, as the agent
	// that suggested it says, and SuggestionRun the run it did so in; ""
	// for a signature a person wrote (suggestion_reason,
	// suggestion_run_key).
	Suggestion    string
	SuggestionRun string
	// ReviewedAt is when a SuperAdmin looked at its poor score and kept
	// it, nil for never, ReviewedBy who, and ReviewedNotFollowed how many
	// of its firings were not followed by then (score_reviewed_*).
	ReviewedAt          *time.Time
	ReviewedBy          string
	ReviewedNotFollowed int
}

// Version is a row of signature_versions with its lists: one text of a
// signature, never changed once saved. Parse gives one from a form, with
// no ID, SignatureID, Number or Counts.
type Version struct {
	// ID is signature_version_id; SignatureID its signature's.
	ID          string
	SignatureID string
	// Number counts the signature's versions from 1 (version_number).
	Number int
	// Check is the form's id: the signature's check name. It is kept on
	// the signature's row, not the version's.
	Check string
	// Form is the form as its author wrote it (form_text).
	Form  string
	Title string

	// What it watches: the objects it applies to, each "" for any.
	AppliesKind      string // StatefulSet
	AppliesNamespace string // a namespace
	AppliesSelector  string // app.kubernetes.io/component=executor
	// Detector is one of firetest's Detector constants: one of M2's three,
	// or a profile test (firetest.ProfileTestDetectors, whose Metric is the
	// metric it reads; decision 33 of the M3 contract).
	Detector string
	// Metric is the metric it watches (metric_name); "" for
	// target-not-scraped.
	Metric string
	// Condition is the PromQL condition of a detector of kind query
	// (condition_query); "" otherwise.
	Condition string
	// Fires says when it fires, as the form says it ("at once").
	Fires string
	// FiresAfter is how long its condition must have held before it
	// fires (fires_after_seconds; the form's "fires: after <d>", 1 minute
	// to 1 hour; decision 32 of the M3 contract): zero is at once, on the
	// fast lane; otherwise it runs on the steady lane (firetest.Spec's
	// HeldFor).
	FiresAfter time.Duration
	// DuringChange is one of the During constants.
	DuringChange string
	// Hold is how long a warning stays with no news (hold_seconds): the
	// form's, else twice the upper lead time (decision 7).
	Hold time.Duration

	// What it predicts: in words for people, the outcomes the console
	// can check, within how long, how likely (as its author says; nil when
	// no figure was stated) and how much warning it gives, in words.
	Predicts   string
	Outcomes   []Outcome
	Within     time.Duration
	Likelihood *int
	LeadTime   string
	// Severity is error or warning.
	Severity string
	// Channels are the notification channels it tells, by id
	// (notification_channel_id); none: every channel switched on for
	// early warnings. Parse gives them as the form names them, and the
	// repository resolves a channel's name to its id when it saves the
	// version, refusing a name that is no channel's.
	Channels []string
	// Checks are what the person should look at first, in order.
	Checks []string
	// KnownIssue is the known issue it is (KI-12), known_issue_key; "".
	KnownIssue string

	// Origin and OriginCase are the form's source: where the signature
	// came from (an Origin constant) and the case it was mined from
	// (C-41). Parse gives them; they are kept on the signature's row when
	// it is made, origin and origin_case_key, never on the version's.
	Origin     string
	OriginCase string

	// Counts is its score.
	Counts Counts

	CreatedAt time.Time
	CreatedBy string
}

// Outcome is one outcome a version predicts (signature_version_outcomes).
type Outcome struct {
	// Kind is one of firetest's Outcome constants.
	Kind string
	// Query is the PromQL condition of the kind query; "" otherwise.
	Query string
}

// Counts are a version's score: the results of its firings, counted as
// each is given (decision 1), so that they outlive the firings the
// history's days sweep.
type Counts struct {
	Followed     int
	Prevented    int
	NotFollowed  int
	DuringChange int
}

// FieldError is what Parse found wrong with one field of a form.
type FieldError struct {
	// Field is the form's name of the field (outcome, within…); "" for
	// the form as a whole.
	Field string
	// Line is the form's line it is on, from 1; 0 when it is missing.
	Line int
	// Message says what is wrong, for the person who wrote it.
	Message string
}

// ParseFunc is the shape of Parse: the form's text as a Version, with
// what is wrong with it field by field (MX-17). A form with errors gives
// the fields it could read.
type ParseFunc func(text string) (Version, []FieldError)

// Watched is a signature the watch evaluates: one in pilot or live, with
// the version in effect, live_signature_version_id.
type Watched struct {
	Signature Signature
	Version   Version
}

// Watchlist is what Lestrade reads of the signatures.
type Watchlist interface {
	// Watched are the signatures in pilot or live, each with the version
	// in effect.
	Watched(ctx context.Context) ([]Watched, error)
}

// FiringResult is the result a firing is given when its outcome_due_at has
// passed, or its outcome was seen.
type FiringResult struct {
	// AlertHistoryID is the firing's key; VersionID the version that
	// fired, whose counts the result adds to.
	AlertHistoryID string
	VersionID      string
	// Result is ResultFollowed, ResultPrevented, ResultNotFollowed or
	// ResultDuringChange; At is when it was given (result_at).
	Result string
	At     time.Time
	// OutcomeSeenKind and OutcomeSeenAt are the outcome seen, for
	// ResultFollowed; "" and zero otherwise.
	OutcomeSeenKind string
	OutcomeSeenAt   time.Time
	// ActedRef is what someone did on the object or its node in time, for
	// ResultPrevented (a card's, a run's or a fix's id); "" otherwise.
	ActedRef string
}

// ClusterState is whether a signature could be evaluated on a cluster at
// the last look, and why not (signature_cluster_states).
type ClusterState struct {
	SignatureID string
	Cluster     string
	// State is one of the Cluster constants.
	State string
	// Reason says why, in words ("no series of fabric_connection_drops_total").
	Reason    string
	CheckedAt time.Time
}

// Repo is what Lestrade writes of the signatures. This package's own
// repository has more (the signatures, their versions, states and
// backtests) under a name of its own; its stores implement Repo and
// Watchlist too. Repo keeps to these two methods, so that a fake of it
// stays small.
type Repo interface {
	// AddResult gives the firing r.AlertHistoryID its result and adds it
	// to its version's counts, in one transaction (decision 1). A firing
	// that has its result already is left as it is and counted once: a
	// second call changes nothing and is no error.
	AddResult(ctx context.Context, r FiringResult) error
	// SetClusterStates keeps each signature's state on each cluster,
	// replacing what the last look kept for the same pair.
	SetClusterStates(ctx context.Context, states []ClusterState) error
}
