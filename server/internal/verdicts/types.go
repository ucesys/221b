// Package verdicts keeps the AI judge's answers on metric names (Phase 14
// M3, MX-26; decisions 22 and 23 of the M3 contract): when a watched
// namespace's constant series breaks and no signature covers it, the
// judge is asked, once for each metric name across the console, whether a
// change in that metric is a credible sign of trouble. The question runs
// as an Anomaly triage run (after M3; it was an Alert diagnosis run), so its spend counts in that job's budget and
// Lestrade spends nothing; at most OptionPerDay are asked in a UTC day.
//
// This file holds the types the parts of M3 agreed on (the contract
// commit). The repository (metric_verdicts), Note and Of, and the cap are
// this package's own work.
package verdicts

import "time"

// The states of a verdict (metric_verdicts.state).
const (
	// StateWaiting: not asked yet, for the day's cap or because the Alert
	// diagnosis job is off (Reason says which); asked first the next day.
	StateWaiting = "waiting"
	// StateAsked: the question is out, as an Anomaly triage run.
	StateAsked = "asked"
	// StateCredible: a break of it is a credible sign of trouble; it
	// confirms the anomaly that waits for it.
	StateCredible = "credible"
	// StateNotCredible: it is not; its breaks are recorded unconfirmed,
	// and it is not asked again.
	StateNotCredible = "not-credible"
	// StateFailed: the run failed, or its answer could not be read.
	StateFailed = "failed"
	// StateNoAI: the console has no AI provider.
	StateNoAI = "no-ai"
)

// OptionPerDay is the option that caps the questions asked in a UTC day,
// counted by asked_at: 0 to 200, 20 as built in.
const OptionPerDay = "observability.verdicts_per_day"

// Verdict is a row of metric_verdicts: the judge's answer for one metric
// name.
type Verdict struct {
	// ID is metric_verdict_id.
	ID string
	// Metric is the metric's name (unique across the console); Type and
	// Help what the store's metadata says of it (help at most 500 bytes).
	Metric string
	Type   string
	Help   string
	// State is one of the State constants; Reason the judge's why, or why
	// it waits.
	State  string
	Reason string
	// FirstCluster and FirstSeen are where and when it first broke;
	// Breaks how many breaks were recorded of it.
	FirstCluster string
	FirstSeen    time.Time
	Breaks       int
	// AskedAt is when it was asked (what the day's cap counts) and
	// AnsweredAt when it was answered; nil before.
	AskedAt    *time.Time
	AnsweredAt *time.Time
	// RunKey is the Anomaly triage run that asked it, as people read it
	// (run-12; job_run_key); "" for none. Error says why it failed; "".
	RunKey string
	Error  string
}
