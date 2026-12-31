package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/access"
	"github.com/ucesys/221b/server/internal/acks"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/auth"
	"github.com/ucesys/221b/server/internal/casework"
	"github.com/ucesys/221b/server/internal/clusters"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/live"
	"github.com/ucesys/221b/server/internal/stats"
	"github.com/ucesys/221b/server/internal/verdicts"
	"github.com/ucesys/221b/server/internal/views"
)

// Observability › Anomalies (Phase 14 M2, MX-22, MX-23, MX-25): what the
// watch, Lestrade, raised, in one table for every cluster the person may
// see, filtered by what they may see there, as Observability › Alerts is:
//
//   - GET /api/v1/observability/anomalies?cluster=&asOf=&all=&duringChange=
//     lists the early warnings active at the moment (now unless asOf), with
//     all=1 also those that ended in the day before it, and with
//     duringChange=1 the firings recorded during a planned change, which
//     raised nothing. A pilot's firings are not listed: they show on the
//     signature's page (decision 5).
//   - GET /api/v1/observability/early-warnings/{alertHistoryId} is one
//     warning, by the key of any of its firings.
//   - POST …/{alertHistoryId}/ack acknowledges it: through the
//     acknowledgments (acks), key early-warning:<id>, as an alert's is,
//     and the warning ends at once (MX-22). It changes nothing in a
//     cluster.
//
// A warning is shown with the objects the person may list and nothing of
// the others: its sentence is said again of those alone, and one of which
// they may list none is not shown.
//
// Phase 14 M3 (MX-24) adds what the steady and slow lanes find: a metric
// anomaly, confirmed or not, and a trend toward a limit, each a row of
// type anomaly or trend with its finding (figures and a basis) and the
// points of its own series Lestrade kept for its Shape (MX-52), filtered by
// access as a warning's objects are:
//
//   - the list takes unconfirmed=1 for the anomalies not confirmed yet,
//     which raise nothing and are listed only behind Show unconfirmed
//     (decision 17), and type= (repeatable) to keep some types;
//   - GET /api/v1/observability/anomalies/{alertHistoryId} is one anomaly
//     or trend, as its drawer shows it, with the early warnings beside it
//     (MX-45); its Timeline is a link there and in its row;
//   - GET …/{alertHistoryId}/chart is its series with its usual range
//     (MX-45; anomalychart.go);
//   - POST …/{alertHistoryId}/ack acknowledges one: through the
//     acknowledgments, key anomaly:<id>, it ends at once, audited as
//     anomaly.ack. It changes nothing in a cluster.
//
// After M3 (the owner, December 16, 2026): Wiggins triages each confirmed
// anomaly with no open case (the Anomaly triage job), and a person acts on
// an anomaly. A row of type anomaly carries its newest triage (verdict,
// reason, confidence, mode, model, and what people did since) and its
// dismissal; one dismissed, by a person or by Wiggins, is listed only with
// dismissed=1 (Show dismissed). Whoever may acknowledge it (signed in, and
// may see its object) may, each action audited, changing nothing in a
// cluster:
//
//   - POST /api/v1/observability/anomalies/{alertHistoryId}/case opens a
//     case for it, with no AI: at P3, with its evidence snapshot, linked
//     to it (anomaly.case). Where a case is open on it, its object, its
//     workload or its node, it is refused with 409 and that case.
//   - POST …/{alertHistoryId}/diagnose starts one Alert diagnosis run of
//     it (the Troubleshooter), whatever the job's severity setting,
//     within its budget, once at a time (anomaly.diagnose). It is refused
//     with 409 and the reason when the job is off or its budget spent, or
//     a diagnosis of it is under way.
//   - POST …/{alertHistoryId}/dismiss {"kind": "normal", "reason": "…"}
//     dismisses it (anomaly.dismiss): kind is normal (Expected for this
//     workload: the nightly pass then counts its hours in the usual range,
//     and its risk is set to low with who marked it and when, MX-68),
//     accepted, too-small or other, and reason the person's own words,
//     which other, the kind when none is given, needs (MX-46). POST
//     …/{alertHistoryId}/restore restores it (anomaly.restore). It answers
//     the anomaly as it is then.
//
// Each row has its number, A-123 to people, and its risk, low, medium or
// high with why (MX-46): the page hides the low ones until asked.
//
// Since the detection was made precise (the owner, December 21, 2026), a
// finding carries what the leak test found (its stage, how long it
// climbed, the restarts, how many of the workload's pods climb; MX-63),
// what the workload's other metric did over the same span (MX-61), and
// how many of the workload's pods show it (N of M, MX-64). A row of a
// cluster event names it (event, the first anomaly's id), and one
// anomaly's answer lists the others of its event the person may see
// (eventOthers).
//
// A person's action is the outcome Wiggins learns from: a dismissal, a
// case opened from one Wiggins dismissed or watched, a restore of one it
// dismissed, and a case it opened closed as not a problem. Each answers
// the anomaly as GET does, with its triages.
//
// Since the owner's seventh list (December 21, 2026), each row says whether
// it holds at the moment (active) or ended, and an anomaly its highest risk
// at any look (peakRisk). An anomaly rated high, once confirmed, needs
// attention until a person dismisses it (MX-70): after it ended, in every
// list for as long as it is kept, and after Wiggins dismissed it. A person
// may dismiss and restore an anomaly that ended, and dismiss one such that
// Wiggins dismissed, their dismissal taking the place of its.

// Anomalies is what the API reads of the early warnings, and how one is
// ended; lestrade.Store implements it.
type Anomalies interface {
	Warnings(ctx context.Context, q lestrade.Query) ([]lestrade.Warning, error)
	Warning(ctx context.Context, id string) (lestrade.Warning, bool, error)
	End(ctx context.Context, group string, at time.Time, reason string) (bool, error)
}

func (s *Server) anomaliesRoutes() {
	s.handle("GET /api/v1/observability/anomalies", "anomalies", s.getAnomalies)
	s.handle("GET /api/v1/admin/observability/less-sensitive", "observability-less-sensitive", s.getLessSensitive)
	s.handle("GET /api/v1/observability/early-warnings/{alertHistoryId}", "early-warning", s.getEarlyWarning)
	s.handle("POST /api/v1/observability/early-warnings/{alertHistoryId}/ack", "early-warning-ack", s.postEarlyWarningAck)
	s.handle("GET /api/v1/observability/anomalies/{alertHistoryId}", "anomaly", s.getAnomaly)
	s.handle("GET /api/v1/observability/anomalies/{alertHistoryId}/chart", "anomaly-chart", s.getAnomalyChart)
	s.handle("POST /api/v1/observability/anomalies/{alertHistoryId}/ack", "anomaly-ack", s.postAnomalyAck)
	s.handle("POST /api/v1/observability/anomalies/{alertHistoryId}/case", "anomaly-case", s.postAnomalyCase)
	s.handle("POST /api/v1/observability/anomalies/{alertHistoryId}/diagnose", "anomaly-diagnose", s.postAnomalyDiagnose)
	s.handle("POST /api/v1/observability/anomalies/{alertHistoryId}/dismiss", "anomaly-dismiss", s.postAnomalyDismiss)
	s.handle("POST /api/v1/observability/anomalies/{alertHistoryId}/restore", "anomaly-restore", s.postAnomalyRestore)
}

// anomaliesAnswer is Observability › Anomalies.
type anomaliesAnswer struct {
	AsOf      *time.Time      `json:"asOf,omitempty"`
	At        time.Time       `json:"at"`
	KeptDays  int             `json:"keptDays,omitempty"`
	Clusters  []alertsCluster `json:"clusters"`
	Anomalies []anomalyRow    `json:"anomalies"`
	// Unread says why the anomalies and trends could not be read, when
	// only the early warnings could.
	Unread string `json:"unread,omitempty"`
}

// anomalyRow is one row: an early warning, the firings of one recorded
// during a planned change, a metric anomaly or a trend (M3).
type anomalyRow struct {
	// Number is what people call it by, A-123 (MX-46); 0, left out, for
	// one that has none.
	Number         int64  `json:"number,omitempty"`
	EarlyWarningID string `json:"earlyWarningId"`
	// Type is early-warning, recorded-during-change, anomaly or trend.
	Type        string `json:"type"`
	Cluster     string `json:"cluster"`
	SignatureID string `json:"signatureId"`
	Check       string `json:"check"`
	Title       string `json:"title"`
	Metric      string `json:"metric"`
	// Sentence says what happened, with no time of day; Basis what it has
	// meant before.
	Sentence       string           `json:"sentence"`
	Basis          string           `json:"basis"`
	Severity       string           `json:"severity"`
	Objects        []anomalyObject  `json:"objects"`
	Workload       *anomalyWorkload `json:"workload,omitempty"`
	Began          time.Time        `json:"began"`
	HoldsUntil     time.Time        `json:"holdsUntil,omitzero"`
	OutcomeDueAt   time.Time        `json:"outcomeDueAt,omitzero"`
	Ended          *time.Time       `json:"ended,omitempty"`
	State          string           `json:"state"`
	NeedsAttention bool             `json:"needsAttention"`
	Change         *anomalyChange   `json:"change,omitempty"`
	Told           []anomalyTold    `json:"told"`
	Case           *anomalyCase     `json:"case,omitempty"`
	// An anomaly's or a trend's (M3): its alert_history_id, the finding's
	// kind for the row's glyph, whether and by what it was confirmed, the
	// judge's verdict on its metric, the finding, and its diagnosis.
	AnomalyID   string            `json:"anomalyId,omitempty"`
	Shape       string            `json:"shape,omitempty"`
	Confirmed   *bool             `json:"confirmed,omitempty"`
	ConfirmedBy string            `json:"confirmedBy,omitempty"`
	Verdict     *anomalyVerdict   `json:"verdict,omitempty"`
	Finding     *anomalyFinding   `json:"finding,omitempty"`
	Diagnosis   *anomalyDiagnosis `json:"diagnosis,omitempty"`
	// Risk is how much it matters, and why (MX-46); none for a firing
	// recorded during a planned change, and for one that was not rated.
	// PeakRisk is the highest level any look rated an anomaly or a trend
	// (MX-70), which a person's mark does not lower; "" for none.
	Risk     *anomalyRisk `json:"risk,omitempty"`
	PeakRisk string       `json:"peakRisk,omitempty"`
	// Sketch is an anomaly's or a trend's own series over its window, as
	// Lestrade kept it at its looks, for the row's Shape (MX-52); none for
	// an early warning, a constant's break and one of before it.
	Sketch *anomalySketch `json:"sketch,omitempty"`
	// After M3: an anomaly's newest triage by Wiggins, and its dismissal.
	Triage    *anomalyTriage    `json:"triage,omitempty"`
	Dismissed *anomalyDismissal `json:"dismissed,omitempty"`
	// Event is the cluster event it is part of, its first anomaly's id
	// (MX-64); "" when it fired alone.
	Event string `json:"event,omitempty"`
	// Active is a row that holds at the moment, Past one that ended: the
	// tag of its State (MX-70). A past anomaly rated high needs attention
	// until a person dismisses it.
	Active bool `json:"active"`
	// predicts is what an early warning's signature predicts, for Home.
	predicts string
}

// anomalySketch is the points of an anomaly's own series, as few and as
// short as a line 72 pixels wide needs: [seconds, "value"], as Prometheus
// writes them and the drawer's chart has them, each value to four
// significant figures, so that a list of 500 rows stays small. Usual is the
// usual range they are drawn against; nil for none.
type anomalySketch struct {
	Points [][2]any      `json:"points"`
	Usual  *anomalyRange `json:"usual,omitempty"`
}

type anomalyRange struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

// sketchView is an anomaly's points as of a moment: none after it, nil
// with fewer than two left, which draw no line.
func sketchView(a lestrade.Anomaly, at time.Time) *anomalySketch {
	out := &anomalySketch{Points: [][2]any{}}
	for _, pt := range a.Points {
		if !pt.T.After(at) {
			out.Points = append(out.Points, [2]any{pt.T.Unix(), strconv.FormatFloat(pt.V, 'g', 4, 64)})
		}
	}
	if len(out.Points) < 2 {
		return nil
	}
	if u := a.Usual; u != nil {
		out.Usual = &anomalyRange{Low: u.Low, High: u.High}
	}
	return out
}

// anomalyRisk is a row's risk: low, medium or high, and why. Expected is
// why it was concluded Expected for this workload, by a person's mark or
// by the app (MX-68, MX-69), the reason without those words; "" when it
// was not.
type anomalyRisk struct {
	Level    string `json:"level"`
	Reason   string `json:"reason"`
	Expected string `json:"expected,omitempty"`
}

func riskView(r lestrade.Risk) *anomalyRisk {
	if r.Level == "" {
		return nil
	}
	v := &anomalyRisk{Level: r.Level, Reason: r.Reason}
	if why, ok := r.ExpectedWhy(); ok {
		v.Expected = why
	}
	return v
}

// anomalyTriage is a triage of an anomaly by Wiggins, as the row and the
// drawer say it.
type anomalyTriage struct {
	ID         string                 `json:"id"`
	State      string                 `json:"state"`
	Mode       string                 `json:"mode"`
	Verdict    string                 `json:"verdict,omitempty"`
	Reason     string                 `json:"reason,omitempty"`
	Confidence string                 `json:"confidence,omitempty"`
	Title      string                 `json:"title,omitempty"`
	Priority   string                 `json:"priority,omitempty"`
	Model      string                 `json:"model,omitempty"`
	Provider   string                 `json:"provider,omitempty"`
	CostUSD    float64                `json:"costUSD"`
	RunKey     string                 `json:"runKey,omitempty"`
	Error      string                 `json:"error,omitempty"`
	Case       *anomalyCase           `json:"case,omitempty"`
	Created    time.Time              `json:"created"`
	Answered   *time.Time             `json:"answered,omitempty"`
	Second     *anomalySecond         `json:"second,omitempty"`
	Outcomes   []anomalyTriageOutcome `json:"outcomes"`
}

type anomalySecond struct {
	Verdict  string `json:"verdict,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Model    string `json:"model,omitempty"`
	Provider string `json:"provider,omitempty"`
	Error    string `json:"error,omitempty"`
}

// anomalyTriageOutcome is what a person did with a triaged anomaly.
type anomalyTriageOutcome struct {
	Kind      string    `json:"kind"`
	Overruled bool      `json:"overruled"`
	By        string    `json:"by,omitempty"`
	At        time.Time `json:"at"`
}

// anomalyDismissal is an anomaly's dismissal: by a person, or by Wiggins.
type anomalyDismissal struct {
	By        string    `json:"by"`
	ByWiggins bool      `json:"byWiggins,omitempty"`
	At        time.Time `json:"at"`
	Reason    string    `json:"reason"`
	// ReasonKind is a person's: normal, accepted, too-small or other; ""
	// for one kept before the kinds were.
	ReasonKind string `json:"reasonKind,omitempty"`
}

// triageView is a triage as the API says it.
func triageView(t lestrade.Triage) *anomalyTriage {
	v := &anomalyTriage{ID: t.ID, State: t.State, Mode: t.Mode, Verdict: t.Verdict, Reason: t.Reason, Confidence: t.Confidence, Title: t.Title, Priority: t.Priority,
		Model: t.Model, Provider: t.Provider, CostUSD: t.CostUSD, RunKey: t.RunKey, Error: t.Error, Created: t.Created, Answered: t.Answered, Outcomes: []anomalyTriageOutcome{}}
	if n, ok := caseNumber(t.Case); ok {
		v.Case = &anomalyCase{ID: t.Case, Number: n}
	}
	if s := t.Second; s != nil {
		v.Second = &anomalySecond{Verdict: s.Verdict, Reason: s.Reason, Model: s.Model, Provider: s.Provider, Error: s.Error}
	}
	for _, o := range t.Outcomes {
		v.Outcomes = append(v.Outcomes, anomalyTriageOutcome{Kind: o.Kind, Overruled: o.Overruled, By: o.By, At: o.At})
	}
	return v
}

// anomalyFinding is what an anomaly or a trend found, as its row says it:
// two numbers and the words of its basis, never a sample.
type anomalyFinding struct {
	Kind     string         `json:"kind"`
	Onset    time.Time      `json:"onset"`
	Detail   string         `json:"detail"`
	Basis    string         `json:"basis"`
	Value    float64        `json:"value"`
	Baseline float64        `json:"baseline"`
	Slope    *anomalySlope  `json:"slope,omitempty"`
	Limit    *anomalyLimit  `json:"limit,omitempty"`
	Arrives  *anomalyWindow `json:"arrives,omitempty"`
	Peers    *anomalyPeers  `json:"peers,omitempty"`
	// Leak is what the leak test found (MX-63), Together what the
	// workload's other metric did meanwhile (MX-61); none for none.
	Leak          *anomalyLeak     `json:"leak,omitempty"`
	Together      *anomalyTogether `json:"together,omitempty"`
	CoincidesWith string           `json:"coincidesWith,omitempty"`
	Profile       string           `json:"profile,omitempty"`
	Window        anomalyWindow    `json:"window"`
}

type anomalySlope struct {
	PerHour float64 `json:"perHour"`
	Low     float64 `json:"low"`
	High    float64 `json:"high"`
}

type anomalyLimit struct {
	Value float64 `json:"value"`
	Text  string  `json:"text"`
}

type anomalyWindow struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type anomalyPeers struct {
	Of      int    `json:"of"`
	Showing int    `json:"showing"`
	Words   string `json:"words"`
}

// anomalyLeak is a leak: its stage, how long its floor rose, the restarts
// and kills of its pods meanwhile, the ceiling it stays at (none before
// one), how many of the workload's pods climb of how many, and whether
// their vCPU followed it.
type anomalyLeak struct {
	Stage        string   `json:"stage"`
	ClimbSeconds int64    `json:"climbSeconds"`
	Restarts     int      `json:"restarts"`
	Ceiling      *float64 `json:"ceiling,omitempty"`
	Pods         int      `json:"pods"`
	PodsOf       int      `json:"podsOf"`
	FollowsVCPU  bool     `json:"followsVcpu"`
}

// anomalyTogether is what the workload's other metric did: its name, its
// move as a share of its level before, signed, and whether the two moved
// the same way.
type anomalyTogether struct {
	Other  string  `json:"other"`
	Change float64 `json:"change"`
	Same   bool    `json:"same"`
}

// eventAnomaly is another anomaly of a cluster event, as the drawer lists
// it: a link that opens it over the page.
type eventAnomaly struct {
	AnomalyID string    `json:"anomalyId"`
	Number    int64     `json:"number,omitempty"`
	Cluster   string    `json:"cluster"`
	Kind      string    `json:"kind"`
	Namespace string    `json:"namespace,omitempty"`
	Name      string    `json:"name"`
	Onset     time.Time `json:"onset"`
	State     string    `json:"state"`
}

type anomalyVerdict struct {
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type anomalyDiagnosis struct {
	State  string     `json:"state"`
	At     *time.Time `json:"at,omitempty"`
	RunKey string     `json:"runKey,omitempty"`
}

type anomalyObject struct {
	Kind      string          `json:"kind"`
	Namespace string          `json:"namespace,omitempty"`
	Name      string          `json:"name"`
	Node      string          `json:"node,omitempty"`
	Value     float64         `json:"value"`
	FirstAt   time.Time       `json:"firstAt"`
	Result    string          `json:"result,omitempty"`
	Outcome   *anomalyOutcome `json:"outcome,omitempty"`
}

type anomalyOutcome struct {
	Kind string    `json:"kind"`
	At   time.Time `json:"at"`
}

type anomalyWorkload struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

type anomalyChange struct {
	Kind  string `json:"kind"`
	Words string `json:"words"`
	Ref   string `json:"ref,omitempty"`
}

type anomalyTold struct {
	Channel string    `json:"channel"`
	Name    string    `json:"name,omitempty"`
	At      time.Time `json:"at"`
	Error   string    `json:"error,omitempty"`
}

type anomalyCase struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
}

// earlyWarningView is one early warning, as its page shows it.
type earlyWarningView struct {
	anomalyRow
	earlyWarningExtra
}

// earlyWarningExtra is what a warning's page says beyond its row.
type earlyWarningExtra struct {
	Predicts      string         `json:"predicts"`
	Outcomes      []string       `json:"outcomes"`
	WithinSeconds int            `json:"withinSeconds"`
	Likelihood    *int           `json:"likelihood,omitempty"`
	LeadTime      string         `json:"leadTime,omitempty"`
	Score         earlyWarnScore `json:"score"`
	Checks        []string       `json:"checks"`
	KnownIssue    string         `json:"knownIssue,omitempty"`
	RaisedBy      string         `json:"raisedBy"`
	MayAck        bool           `json:"mayAck"`
	Acknowledged  *anomalyAck    `json:"acknowledged,omitempty"`
}

type earlyWarnScore struct {
	Followed     int  `json:"followed"`
	Prevented    int  `json:"prevented"`
	NotFollowed  int  `json:"notFollowed"`
	DuringChange int  `json:"duringChange"`
	Estimate     *int `json:"estimate,omitempty"`
}

type anomalyAck struct {
	By string    `json:"by,omitempty"`
	At time.Time `json:"at"`
}

// The types of row.
const (
	anomalyEarlyWarning = "early-warning"
	anomalyRecorded     = "recorded-during-change"
)

// anomaliesOff answers a console that keeps no early warnings.
func (s *Server) anomaliesOff(w http.ResponseWriter) bool {
	if s.opts.Anomalies == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no early warnings")
		return true
	}
	return false
}

// getAnomalies answers Observability › Anomalies.
func (s *Server) getAnomalies(w http.ResponseWriter, r *http.Request) {
	if s.opts.Observations.Anomalies == nil && s.anomaliesOff(w) {
		return
	}
	asOf, ok := s.asOf(w, r)
	if !ok {
		return
	}
	now := s.opts.Now().UTC()
	ask := anomalyAsk{At: now, Ended: yes(r, "all"), DuringChange: yes(r, "duringChange"), Unconfirmed: yes(r, "unconfirmed"), Dismissed: yes(r, "dismissed")}
	if asOf != nil {
		ask.At = *asOf
	}
	ids := s.clusterIDs()
	if only := r.URL.Query()["cluster"]; len(only) > 0 {
		ids = slices.DeleteFunc(ids, func(id string) bool { return !slices.Contains(only, id) })
	}
	out := anomaliesAnswer{AsOf: asOf, At: now, Clusters: []alertsCluster{}, Anomalies: []anomalyRow{}}
	if s.opts.AlertHistoryDays != nil {
		if days, err := s.opts.AlertHistoryDays(r.Context()); err == nil {
			out.KeptDays = days
		}
	}
	if len(ids) == 0 {
		writeAnswer(w, r, out)
		return
	}
	read, err := s.anomalyRows(r, ids, ask)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the early warnings cannot be read: "+err.Error())
		return
	}
	out.Clusters, out.Anomalies, out.Unread = read.clusters, read.rows, read.unread
	if types := r.URL.Query()["type"]; len(types) > 0 {
		out.Anomalies = slices.DeleteFunc(out.Anomalies, func(a anomalyRow) bool { return !slices.Contains(types, a.Type) })
	}
	writeAnswer(w, r, out)
}

// clusterIDs are the console's clusters, by id.
func (s *Server) clusterIDs() []string {
	if s.opts.Clusters == nil {
		return []string{clusters.LocalID}
	}
	var ids []string
	for _, sum := range s.opts.Clusters.List() {
		ids = append(ids, sum.ID)
	}
	return ids
}

// anomalyAsk is what the anomalies are asked for: those active at a moment,
// and with the flags those that ended in the day before it, the firings
// recorded during a planned change, the anomalies not confirmed yet and
// the dismissed ones.
type anomalyAsk struct {
	At                                          time.Time
	Ended, DuringChange, Unconfirmed, Dismissed bool
}

// anomaliesRead is what anomalyRows read: each cluster as the person sees
// it, the rows newest first, and why the anomalies and trends could not be
// read when only the early warnings could.
type anomaliesRead struct {
	clusters []alertsCluster
	rows     []anomalyRow
	unread   string
}

// anomalyRows are the rows of Observability › Anomalies of these clusters,
// as the person sees them: Observability › Anomalies and the home page
// (MX-59) read them alike. An error is the early warnings', which could
// not be read.
func (s *Server) anomalyRows(r *http.Request, ids []string, ask anomalyAsk) (anomaliesRead, error) {
	out := anomaliesRead{clusters: []alertsCluster{}, rows: []anomalyRow{}}
	at := ask.At
	var list []lestrade.Warning
	if s.opts.Anomalies != nil {
		q := lestrade.Query{Clusters: ids, At: at, Ended: ask.Ended, DuringChange: ask.DuringChange}
		var err error
		if list, err = s.opts.Anomalies.Warnings(r.Context(), q); err != nil {
			return out, err
		}
	}
	byCluster := map[string][]lestrade.Warning{}
	for _, wn := range list {
		byCluster[wn.Head().Cluster] = append(byCluster[wn.Head().Cluster], wn)
	}
	// The anomalies and trends (M3): those not confirmed only when asked.
	observed := map[string][]lestrade.Anomaly{}
	if st := s.opts.Observations.Anomalies; st != nil {
		found, err := st.Anomalies(r.Context(), lestrade.AnomalyQuery{Clusters: ids, At: at, Ended: ask.Ended, Unconfirmed: ask.Unconfirmed, Dismissed: ask.Dismissed})
		if err != nil {
			out.unread = "The anomalies and trends cannot be read: " + err.Error()
		}
		for _, a := range found {
			observed[a.Cluster] = append(observed[a.Cluster], a)
		}
	}
	// Each anomaly's newest triage, in one read (after M3).
	triages := map[string]lestrade.Triage{}
	if act := s.opts.Observations.Actions; act != nil {
		var list []string
		for _, as := range observed {
			for _, a := range as {
				if a.Kind == lestrade.AlertKindAnomaly {
					list = append(list, a.ID)
				}
			}
		}
		if len(list) > 0 {
			if got, err := act.LatestTriages(r.Context(), list); err == nil {
				triages = got
			}
		}
	}
	for _, id := range ids {
		sc := s.scopeOf(r, id, append(namespacesOf(byCluster[id]), observedNamespaces(observed[id])...))
		out.clusters = append(out.clusters, sc.cluster)
		if !sc.shown {
			continue
		}
		for _, wn := range byCluster[id] {
			if row, ok := sc.anomaly(wn, at); ok {
				out.rows = append(out.rows, row)
			}
		}
		for _, a := range observed[id] {
			if row, ok := sc.observation(r.Context(), a, at); ok && (ask.Unconfirmed || row.State != lestrade.AnomalyUnconfirmed && row.State != lestrade.AnomalyVerdictPending) {
				if t, ok := triages[a.ID]; ok && !t.Created.After(at) {
					row.Triage = triageView(t)
				}
				out.rows = append(out.rows, row)
			}
		}
	}
	slices.SortStableFunc(out.rows, func(a, b anomalyRow) int { return b.Began.Compare(a.Began) })
	return out, nil
}

func writeAnswer(w http.ResponseWriter, r *http.Request, v any) {
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

// yes reads a flag of the query: 1 or true.
func yes(r *http.Request, name string) bool {
	v := strings.ToLower(r.URL.Query().Get(name))
	return v == "1" || v == "true" || v == "yes"
}

// namespacesOf are the namespaces warnings' objects are in, for asking
// what a person may see there.
func namespacesOf(list []lestrade.Warning) []string {
	var out []string
	for _, wn := range list {
		for _, f := range wn.Firings {
			if f.Object.Namespace != "" {
				out = append(out, f.Object.Namespace)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// seesObject says whether the person may see an object a warning fired on:
// a pod, a node or a claim as its alert is filtered on the Alerts tab, a
// workload's own series by its namespace.
func (sc alertsScope) seesObject(o firetest.Object) bool {
	if sc.filter == nil {
		return true
	}
	switch o.Kind {
	case "Pod":
		return sc.filter.Allow(live.ViewAlerts, views.AlertKey(views.AlertPod, o.Namespace, o.Name))
	case "Node":
		return sc.filter.Allow(live.ViewAlerts, views.AlertKey(views.AlertNode, "", o.Name))
	case "PersistentVolumeClaim":
		return sc.filter.Allow(live.ViewAlerts, views.AlertKey(views.AlertPVC, o.Namespace, o.Name))
	}
	return o.Namespace != "" && sc.filter.AllowNamespace(o.Namespace)
}

// anomaly is a warning as the person sees it as of a moment; false when
// they may see none of its objects.
func (sc alertsScope) anomaly(wn lestrade.Warning, at time.Time) (anomalyRow, bool) {
	var seen []lestrade.Firing
	for _, f := range wn.Firings {
		if sc.seesObject(f.Object) {
			seen = append(seen, f)
		}
	}
	if len(seen) == 0 {
		return anomalyRow{}, false
	}
	h, v := wn.Head(), wn.Version
	row := anomalyRow{Number: h.Number, Risk: riskView(lestrade.WarningRisk(h.Severity)), EarlyWarningID: h.ID, Type: anomalyEarlyWarning, Cluster: h.Cluster, SignatureID: h.SignatureID, Check: h.Check,
		Title: v.Title, Metric: v.Metric, Sentence: lestrade.Sentence(seen, v), Basis: lestrade.Basis(v), Severity: h.Severity,
		Objects: []anomalyObject{}, Began: h.Began, HoldsUntil: wn.HoldsUntil(), OutcomeDueAt: h.OutcomeDue, Ended: wn.Ended(at),
		State: wn.State(at), NeedsAttention: wn.Active(at), Told: []anomalyTold{}}
	row.Active, row.predicts = row.Ended == nil, v.Predicts
	if !h.Raised {
		row.Type, row.Risk = anomalyRecorded, nil
	}
	if row.Check == "" {
		row.Check = wn.Signature.Check
	}
	for _, f := range seen {
		o := anomalyObject{Kind: f.Object.Kind, Namespace: f.Object.Namespace, Name: f.Object.Name, Node: f.Object.Node, Value: f.Value, FirstAt: f.Began}
		if f.Object.Kind == "Node" {
			o.Node = ""
		}
		if f.ResultAt != nil && !f.ResultAt.After(at) {
			o.Result = f.Result
			if f.OutcomeSeenAt != nil {
				o.Outcome = &anomalyOutcome{Kind: f.OutcomeSeenKind, At: *f.OutcomeSeenAt}
			}
		}
		row.Objects = append(row.Objects, o)
	}
	if wk := sharedWorkload(seen); wk != nil {
		row.Workload = wk
	}
	if h.DuringChange {
		row.Change = &anomalyChange{Kind: h.ChangeKind, Words: h.ChangeWords, Ref: h.ChangeRef}
		if row.Change.Words == "" {
			row.Change.Words = lestrade.ChangeWords(h.ChangeKind, h.Object)
		}
	}
	for _, t := range wn.Told {
		if t.At.After(at) {
			continue
		}
		row.Told = append(row.Told, anomalyTold{Channel: t.ChannelID, Name: t.Name, At: t.At, Error: t.Error})
	}
	if n, ok := caseNumber(h.Case); ok {
		row.Case = &anomalyCase{ID: h.Case, Number: n}
	}
	return row, true
}

// sharedWorkload is the workload every object shares; nil when they do
// not share one.
func sharedWorkload(list []lestrade.Firing) *anomalyWorkload {
	first := list[0].Object
	if first.WorkloadName == "" {
		return nil
	}
	for _, f := range list[1:] {
		if f.Object.WorkloadKind != first.WorkloadKind || f.Object.WorkloadName != first.WorkloadName || f.Object.Namespace != first.Namespace {
			return nil
		}
	}
	return &anomalyWorkload{Kind: first.WorkloadKind, Namespace: first.Namespace, Name: first.WorkloadName}
}

// caseNumber reads a case's id, C-12.
func caseNumber(id string) (int, bool) {
	rest, ok := strings.CutPrefix(id, "C-")
	if !ok || rest == "" {
		return 0, false
	}
	n := 0
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// earlyWarning is a warning by the key of one of its firings, as the
// person sees it now; false (answered) when there is none they may see.
func (s *Server) earlyWarning(w http.ResponseWriter, r *http.Request) (lestrade.Warning, earlyWarningView, alertsScope, bool) {
	if s.anomaliesOff(w) {
		return lestrade.Warning{}, earlyWarningView{}, alertsScope{}, false
	}
	id := r.PathValue("alertHistoryId")
	wn, found, err := s.opts.Anomalies.Warning(r.Context(), id)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the early warning cannot be read: "+err.Error())
		return wn, earlyWarningView{}, alertsScope{}, false
	}
	const none = "no early warning has this id, or none you may see"
	if !found || len(wn.Firings) == 0 || wn.Head().Pilot || s.opts.Clusters != nil && !s.knownCluster(wn.Head().Cluster) {
		jsonError(w, http.StatusNotFound, none)
		return wn, earlyWarningView{}, alertsScope{}, false
	}
	sc := s.scopeOf(r, wn.Head().Cluster, namespacesOf([]lestrade.Warning{wn}))
	now := s.opts.Now().UTC()
	row, ok := sc.anomaly(wn, now)
	if !sc.shown || !ok {
		jsonError(w, http.StatusNotFound, none)
		return wn, earlyWarningView{}, alertsScope{}, false
	}
	v := wn.Version
	ext := earlyWarningExtra{Predicts: v.Predicts, Outcomes: []string{}, WithinSeconds: int(v.Within / time.Second), Likelihood: v.Likelihood,
		LeadTime: v.LeadTime, Checks: append([]string{}, v.Checks...), KnownIssue: v.KnownIssue, RaisedBy: lestrade.RaisedBy,
		Score: earlyWarnScore{Followed: v.Counts.Followed, Prevented: v.Counts.Prevented, NotFollowed: v.Counts.NotFollowed, DuringChange: v.Counts.DuringChange, Estimate: lestrade.Estimate(v)}}
	for _, o := range v.Outcomes {
		ext.Outcomes = append(ext.Outcomes, o.Kind)
	}
	ext.MayAck = row.State == lestrade.StateWaiting && s.mayAcknowledge(r)
	if row.State == lestrade.StateAcknowledged && row.Ended != nil {
		ext.Acknowledged = &anomalyAck{At: *row.Ended}
		if s.opts.Settings != nil {
			for _, a := range s.opts.Settings.Current().Acks[wn.Head().Cluster] {
				if a.Key == lestrade.Key(wn.Head().ID) {
					ext.Acknowledged.By = a.By
				}
			}
		}
	}
	return wn, earlyWarningView{anomalyRow: row, earlyWarningExtra: ext}, sc, true
}

// knownCluster says whether a cluster is one of the console's.
func (s *Server) knownCluster(id string) bool {
	_, ok := s.opts.Clusters.Summary(id)
	return ok
}

// getEarlyWarning answers one warning's page.
func (s *Server) getEarlyWarning(w http.ResponseWriter, r *http.Request) {
	if _, view, _, ok := s.earlyWarning(w, r); ok {
		writeAnswer(w, r, view)
	}
}

// postEarlyWarningAck acknowledges an early warning for everyone (MX-22):
// anyone signed in who may see one of its objects may, as an alert's
// acknowledgment; it is kept with the acknowledgments under the
// warning's key, the warning ends at once, and it is audited. A warning
// that has ended has nothing to acknowledge.
func (s *Server) postEarlyWarningAck(w http.ResponseWriter, r *http.Request) {
	sess, signedIn := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && !signedIn {
		jsonError(w, http.StatusUnauthorized, "sign in to acknowledge early warnings")
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the acknowledgment as application/json")
		return
	}
	var in struct{}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, http.StatusBadRequest, "send {} to acknowledge the early warning")
		return
	}
	wn, view, _, ok := s.earlyWarning(w, r)
	if !ok {
		return
	}
	if view.State != lestrade.StateWaiting {
		jsonError(w, http.StatusConflict, "this early warning has ended: there is nothing to acknowledge")
		return
	}
	who := "anonymous"
	if signedIn {
		for _, v := range []string{sess.User.Email, sess.User.Name, sess.User.Username, sess.User.Subject} {
			if v != "" {
				who = v
				break
			}
		}
	}
	h := wn.Head()
	now := s.opts.Now().UTC()
	if s.opts.Settings != nil {
		if _, err := s.opts.Settings.UpdateAcks(r.Context(), h.Cluster, func(list []acks.Ack) []acks.Ack {
			return acks.Set(list, acks.Ack{Key: lestrade.Key(h.ID), Fingerprint: h.ID, By: who, At: now})
		}); err != nil {
			jsonError(w, settingsStatus(err, http.StatusBadRequest), "The acknowledgment was not saved: "+err.Error())
			return
		}
	}
	ended, err := s.opts.Anomalies.End(r.Context(), h.ID, now, lestrade.EndedAcknowledged)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the early warning could not be ended: "+err.Error())
		return
	}
	if !ended {
		jsonError(w, http.StatusConflict, "this early warning has ended: there is nothing to acknowledge")
		return
	}
	s.opts.Logger.Info("early warning acknowledged", "cluster", h.Cluster, "warning", h.ID, "user", who)
	if s.opts.Audit != nil {
		ev := audit.Event{Action: lestrade.ActionAck, Cluster: h.Cluster, Target: lestrade.Key(h.ID), Outcome: audit.OutcomeOK, From: fromAddr(r),
			Detail: "early warning " + h.Check + " acknowledged: " + view.Sentence}
		if signedIn {
			ev.Who = audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}
		}
		s.opts.Audit.Record(ev)
	}
	if _, view, _, ok := s.earlyWarning(w, r); ok {
		writeAnswer(w, r, view)
	}
}

// --- Anomalies and trends (Phase 14 M3, MX-24) ---

// anomalyKey is an anomaly's or a trend's key among the acknowledgments.
func anomalyKey(id string) string { return "anomaly:" + id }

// observedNamespaces are the namespaces anomalies' objects are in.
func observedNamespaces(list []lestrade.Anomaly) []string {
	var out []string
	for _, a := range list {
		if a.Object.Namespace != "" {
			out = append(out, a.Object.Namespace)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// seesObserved says whether the person may see what an anomaly is about:
// as a warning's object, and the cluster as a whole only by one who lists
// pods everywhere.
func (sc alertsScope) seesObserved(ctx context.Context, o firetest.Object) bool {
	if sc.filter == nil {
		return true
	}
	if o.Kind != "Cluster" {
		return sc.seesObject(o)
	}
	return sc.seesAll(ctx)
}

// seesAll says whether the person lists pods in every namespace of the
// cluster, asked for when it is not known yet.
func (sc alertsScope) seesAll(ctx context.Context) bool {
	if sc.filter == nil {
		return true
	}
	if a, ok := sc.filter.(*access.Access); ok {
		pairs := []access.Pair{{Resource: "pods"}}
		if a.Stale(pairs) {
			pctx, cancel := context.WithTimeout(ctx, prepareTimeout)
			_, _ = a.Prepare(pctx, pairs, 0)
			cancel()
		}
	}
	return sc.filter.AllowCluster("pods")
}

// observationState is where an anomaly or a trend stands at a moment:
// ended (returned, acknowledged, arrived), or active: confirmed, waiting
// for the judge's verdict on its metric, or not confirmed. A trend is
// raised once found (decision 20), so it is never unconfirmed.
func observationState(a lestrade.Anomaly, at time.Time) (string, *time.Time) {
	if a.Ended != nil && !a.Ended.After(at) {
		reason := a.EndedReason
		if reason == "" {
			reason = lestrade.AnomalyReturned
		}
		return reason, a.Ended
	}
	confirmed := a.Confirmed && (a.ConfirmedAt == nil || !a.ConfirmedAt.After(at))
	switch {
	case confirmed || a.Kind == lestrade.AlertKindTrend:
		return lestrade.AnomalyConfirmed, nil
	case a.Finding.Kind == stats.FindingConstantBreak && (a.Verdict == nil || a.Verdict.State == verdicts.StateWaiting || a.Verdict.State == verdicts.StateAsked):
		return lestrade.AnomalyVerdictPending, nil
	}
	return lestrade.AnomalyUnconfirmed, nil
}

// observation is an anomaly or a trend as the person sees it as of a
// moment; false when they may not see what it is about.
func (sc alertsScope) observation(ctx context.Context, a lestrade.Anomaly, at time.Time) (anomalyRow, bool) {
	if !sc.seesObserved(ctx, a.Object) {
		return anomalyRow{}, false
	}
	f := a.Finding
	state, ended := observationState(a, at)
	typ := lestrade.TypeAnomaly
	if a.Kind == lestrade.AlertKindTrend {
		typ = lestrade.TypeTrend
	}
	check := a.Check
	if check == "" {
		check = f.Check
	}
	confirmed := state == lestrade.AnomalyConfirmed || ended != nil && a.Confirmed
	// Rated high at any look, it needs attention until a person dismisses
	// it, ended or dismissed by Wiggins (MX-70).
	held := lestrade.HeldForAPerson(a, at)
	row := anomalyRow{Number: a.Number, Risk: riskView(a.Risk), PeakRisk: a.PeakRisk, AnomalyID: a.ID, Type: typ, Cluster: a.Cluster, Check: check, Title: check, Metric: f.Metric, Sentence: a.Sentence, Basis: f.Basis,
		Severity: a.Severity, Objects: []anomalyObject{}, Began: a.Began, Ended: ended, State: state, NeedsAttention: state == lestrade.AnomalyConfirmed || held,
		Active: ended == nil, Told: []anomalyTold{}, Shape: f.Kind, Confirmed: &confirmed, Sketch: sketchView(a, at)}
	if row.Sentence == "" {
		row.Sentence = f.Detail
	}
	if row.Severity == "" {
		row.Severity = "warning"
	}
	if confirmed {
		row.ConfirmedBy = a.ConfirmedBy
		if a.Kind == lestrade.AlertKindTrend && row.ConfirmedBy == "" {
			row.ConfirmedBy = lestrade.ConfirmedLasted
		}
	}
	o := anomalyObject{Kind: a.Object.Kind, Namespace: a.Object.Namespace, Name: a.Object.Name, Node: a.Object.Node, Value: f.Value, FirstAt: a.Began}
	if o.Kind == "Node" {
		o.Node = ""
	}
	row.Objects = append(row.Objects, o)
	if a.Object.Kind == "Pod" && a.Object.WorkloadName != "" {
		row.Workload = &anomalyWorkload{Kind: a.Object.WorkloadKind, Namespace: a.Object.Namespace, Name: a.Object.WorkloadName}
	}
	if f.CoincidesWith != "" || a.ChangeKind != "" {
		row.Change = &anomalyChange{Kind: a.ChangeKind, Words: f.CoincidesWith, Ref: a.ChangeRef}
	}
	for _, t := range a.Told {
		if t.At.After(at) {
			continue
		}
		row.Told = append(row.Told, anomalyTold{Channel: t.ChannelID, Name: t.Name, At: t.At, Error: t.Error})
	}
	if n, ok := caseNumber(a.Case); ok {
		row.Case = &anomalyCase{ID: a.Case, Number: n}
	}
	if v := a.Verdict; v != nil {
		row.Verdict = &anomalyVerdict{State: v.State, Reason: v.Reason}
	}
	fv := &anomalyFinding{Kind: f.Kind, Onset: f.Onset, Detail: f.Detail, Basis: f.Basis, Value: f.Value, Baseline: f.Baseline,
		CoincidesWith: f.CoincidesWith, Profile: f.Profile, Window: anomalyWindow{From: f.Window.From, To: f.Window.To}}
	if f.Slope != nil {
		fv.Slope = &anomalySlope{PerHour: f.Slope.PerHour, Low: f.Slope.Low, High: f.Slope.High}
	}
	if f.Limit != nil {
		fv.Limit = &anomalyLimit{Value: f.Limit.Value, Text: f.Limit.Text}
	}
	if f.Arrives != nil {
		fv.Arrives = &anomalyWindow{From: f.Arrives.From, To: f.Arrives.To}
	}
	if f.Peers != nil {
		fv.Peers = &anomalyPeers{Of: f.Peers.Of, Showing: f.Peers.Showing, Words: f.Peers.Words}
	}
	if l := f.Leak; l != nil {
		fv.Leak = &anomalyLeak{Stage: l.Stage, ClimbSeconds: int64(l.ClimbFor / time.Second), Restarts: l.Restarts, Pods: l.Pods, PodsOf: l.PodsOf, FollowsVCPU: l.FollowsVCPU}
		if l.Ceiling != 0 {
			c := l.Ceiling
			fv.Leak.Ceiling = &c
		}
	}
	if t := f.Together; t != nil {
		fv.Together = &anomalyTogether{Other: t.Other, Change: t.Change, Same: t.Same}
	}
	row.Finding = fv
	row.Event = a.Event
	if d := a.DiagnosisStarted; d != nil && !d.After(at) {
		row.Diagnosis = &anomalyDiagnosis{State: "started", At: d}
	}
	// Dismissed, it needs nobody: listed behind Show dismissed (after M3);
	// but one held for a person, which Wiggins dismissed (MX-70).
	if d := a.Dismissed; d != nil && !d.At.After(at) {
		row.Dismissed = &anomalyDismissal{By: d.By, ByWiggins: d.ByKind == lestrade.DismissedByWiggins, At: d.At, Reason: d.ReasonWords(), ReasonKind: d.ReasonKind}
		row.NeedsAttention = held
	}
	return row, true
}

// anomalyView is one anomaly or trend: its row, and whether the person may
// acknowledge it, or who did; for an anomaly, whether they may act on it
// (open a case, ask a diagnosis, dismiss and restore; after M3), and its
// triages, the newest first.
type anomalyView struct {
	anomalyRow
	MayAck       bool             `json:"mayAck"`
	Acknowledged *anomalyAck      `json:"acknowledged,omitempty"`
	MayAct       bool             `json:"mayAct"`
	Triages      []*anomalyTriage `json:"triages,omitempty"`
	// Warnings are the early warnings raised on its object, its workload or
	// its node around it, the newest first, that the person may see;
	// WarningsUnread says why they could not be read (MX-45).
	Warnings       []besideWarning `json:"warnings"`
	WarningsUnread string          `json:"warningsUnread,omitempty"`
	// EventOthers are the other anomalies of its cluster event that the
	// person may see, the first raised first (MX-64); EventUnread says why
	// they could not be read.
	EventOthers []eventAnomaly `json:"eventOthers,omitempty"`
	EventUnread string         `json:"eventUnread,omitempty"`
	// SimilarCases are the completed cases it resembles, the most alike
	// first, for those who read the cases; SimilarUnread says why they
	// could not be read (MX-30).
	SimilarCases  []similarCase `json:"similarCases,omitempty"`
	SimilarUnread string        `json:"similarUnread,omitempty"`
	// LessSensitive says its check is less sensitive on its workload,
	// since people dismissed most of what it raised there (Phase 14 M4).
	LessSensitive *lessSensitive `json:"lessSensitive,omitempty"`
}

// eventReader is a store that reads a cluster event's anomalies
// (lestrade's Memory and PG).
type eventReader interface {
	EventAnomalies(ctx context.Context, event string) ([]lestrade.Anomaly, error)
}

// eventOthers are the other anomalies of a's cluster event that the person
// may see, as of now.
func (s *Server) eventOthers(r *http.Request, a lestrade.Anomaly, now time.Time) ([]eventAnomaly, error) {
	st, ok := s.opts.Observations.Anomalies.(eventReader)
	if a.Event == "" || !ok {
		return nil, nil
	}
	list, err := st.EventAnomalies(r.Context(), a.Event)
	if err != nil {
		return nil, err
	}
	var out []eventAnomaly
	for _, b := range list {
		if b.ID == a.ID || b.Began.After(now) {
			continue
		}
		var nss []string
		if b.Object.Namespace != "" {
			nss = []string{b.Object.Namespace}
		}
		sc := s.scopeOf(r, b.Cluster, nss)
		if !sc.shown || !sc.seesObserved(r.Context(), b.Object) {
			continue
		}
		state, _ := observationState(b, now)
		out = append(out, eventAnomaly{AnomalyID: b.ID, Number: b.Number, Cluster: b.Cluster, Kind: b.Object.Kind, Namespace: b.Object.Namespace,
			Name: b.Object.Name, Onset: b.Finding.Onset, State: state})
	}
	return out, nil
}

// observedRow is an anomaly or a trend by its id and its row, as the
// person sees it now; false (answered) when there is none they may see.
func (s *Server) observedRow(w http.ResponseWriter, r *http.Request) (lestrade.Anomaly, anomalyRow, bool) {
	st := s.opts.Observations.Anomalies
	if st == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no anomalies or trends")
		return lestrade.Anomaly{}, anomalyRow{}, false
	}
	a, found, err := st.Anomaly(r.Context(), r.PathValue("alertHistoryId"))
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the anomaly cannot be read: "+err.Error())
		return a, anomalyRow{}, false
	}
	const none = "no anomaly or trend has this id, or none you may see"
	if !found || s.opts.Clusters != nil && !s.knownCluster(a.Cluster) {
		jsonError(w, http.StatusNotFound, none)
		return a, anomalyRow{}, false
	}
	var nss []string
	if a.Object.Namespace != "" {
		nss = []string{a.Object.Namespace}
	}
	sc := s.scopeOf(r, a.Cluster, nss)
	row, ok := sc.observation(r.Context(), a, s.opts.Now().UTC())
	if !sc.shown || !ok {
		jsonError(w, http.StatusNotFound, none)
		return a, anomalyRow{}, false
	}
	return a, row, true
}

// observed is an anomaly or a trend by its id, as its drawer shows it to
// the person now; false (answered) when there is none they may see.
func (s *Server) observed(w http.ResponseWriter, r *http.Request) (lestrade.Anomaly, anomalyView, bool) {
	a, row, ok := s.observedRow(w, r)
	if !ok {
		return a, anomalyView{}, false
	}
	view := anomalyView{anomalyRow: row}
	var err error
	if view.Warnings, err = s.warningsBeside(r, a, s.opts.Now().UTC()); err != nil {
		view.WarningsUnread = "The early warnings beside it cannot be read: " + err.Error()
	}
	if view.EventOthers, err = s.eventOthers(r, a, s.opts.Now().UTC()); err != nil {
		view.EventUnread = "The other anomalies of its event cannot be read: " + err.Error()
	}
	if view.SimilarCases, err = s.similarCases(r, a); err != nil {
		view.SimilarUnread = "The past cases it resembles cannot be read: " + err.Error()
	}
	view.LessSensitive = s.lessSensitiveOf(r, a)
	view.MayAck = row.Ended == nil && s.mayAcknowledge(r)
	// Whoever works the cases may act on an anomaly.
	if act := s.opts.Observations.Actions; act != nil && a.Kind == lestrade.AlertKindAnomaly {
		view.MayAct = s.mayWorkCases(r)
		if list, err := act.TriagesOf(r.Context(), a.ID); err == nil {
			for _, t := range list {
				view.Triages = append(view.Triages, triageView(t))
			}
			if len(list) > 0 {
				view.Triage = view.Triages[0]
			}
		}
	}
	if row.State == lestrade.AnomalyAcknowledged && row.Ended != nil {
		view.Acknowledged = &anomalyAck{At: *row.Ended}
		if s.opts.Settings != nil {
			for _, k := range s.opts.Settings.Current().Acks[a.Cluster] {
				if k.Key == anomalyKey(a.ID) {
					view.Acknowledged.By = k.By
				}
			}
		}
	}
	return a, view, true
}

// getAnomaly answers one anomaly or trend.
func (s *Server) getAnomaly(w http.ResponseWriter, r *http.Request) {
	if _, view, ok := s.observed(w, r); ok {
		writeAnswer(w, r, view)
	}
}

// mayAcknowledge says whether the person may acknowledge what they see:
// an Admin or a SuperAdmin, not a role that only reads.
func (s *Server) mayAcknowledge(r *http.Request) bool {
	if s.opts.Auth == nil {
		return true
	}
	sess, signedIn := auth.SessionFrom(r.Context())
	return signedIn && mayChange(sess)
}

// mayWorkCases says whether the person works the cases (CU-11), and so
// acts on an anomaly.
func (s *Server) mayWorkCases(r *http.Request) bool {
	c, signedIn := s.caseworkCaller(r)
	return signedIn && c.Approver
}

// postAnomalyAck acknowledges an anomaly or a trend for everyone: an Admin
// or a SuperAdmin who may see its object may, as an early warning's
// acknowledgment; it is kept with the acknowledgments under its key, it
// ends at once, and it is audited. One that has ended has nothing to
// acknowledge.
func (s *Server) postAnomalyAck(w http.ResponseWriter, r *http.Request) {
	sess, signedIn := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && !signedIn {
		jsonError(w, http.StatusUnauthorized, "sign in to acknowledge anomalies")
		return
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send the acknowledgment as application/json")
		return
	}
	var in struct{}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, http.StatusBadRequest, "send {} to acknowledge the anomaly")
		return
	}
	a, view, ok := s.observed(w, r)
	if !ok {
		return
	}
	const over = "this anomaly has ended: there is nothing to acknowledge"
	if view.Ended != nil {
		jsonError(w, http.StatusConflict, over)
		return
	}
	who := "anonymous"
	if signedIn {
		for _, v := range []string{sess.User.Email, sess.User.Name, sess.User.Username, sess.User.Subject} {
			if v != "" {
				who = v
				break
			}
		}
	}
	now := s.opts.Now().UTC()
	if s.opts.Settings != nil {
		if _, err := s.opts.Settings.UpdateAcks(r.Context(), a.Cluster, func(list []acks.Ack) []acks.Ack {
			return acks.Set(list, acks.Ack{Key: anomalyKey(a.ID), Fingerprint: a.ID, By: who, At: now})
		}); err != nil {
			jsonError(w, settingsStatus(err, http.StatusBadRequest), "The acknowledgment was not saved: "+err.Error())
			return
		}
	}
	ended, err := s.opts.Observations.Anomalies.EndAnomaly(r.Context(), a.ID, now, lestrade.AnomalyAcknowledged)
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "the anomaly could not be ended: "+err.Error())
		return
	}
	if !ended {
		jsonError(w, http.StatusConflict, over)
		return
	}
	s.opts.Logger.Info("anomaly acknowledged", "cluster", a.Cluster, "anomaly", a.ID, "user", who)
	if s.opts.Audit != nil {
		ev := audit.Event{Action: lestrade.ActionAnomalyAck, Cluster: a.Cluster, Target: anomalyKey(a.ID), Outcome: audit.OutcomeOK, From: fromAddr(r),
			Detail: view.Type + " " + view.Check + " acknowledged: " + view.Sentence}
		if signedIn {
			ev.Who = audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}
		}
		s.opts.Audit.Record(ev)
	}
	if _, view, ok := s.observed(w, r); ok {
		writeAnswer(w, r, view)
	}
}

// --- A person's actions on an anomaly (after M3) ---

// AnomalyActions are a person's actions on an anomaly and its triages
// (lestrade.Watch).
type AnomalyActions interface {
	OpenCase(ctx context.Context, id string, by casework.Caller) (string, int, error)
	Diagnose(ctx context.Context, id string) error
	Dismiss(ctx context.Context, id, by, kind, reason string) (lestrade.Dismissal, error)
	Restore(ctx context.Context, id, by string) (lestrade.Dismissal, error)
	TriagesOf(ctx context.Context, id string) ([]lestrade.Triage, error)
	LatestTriages(ctx context.Context, ids []string) (map[string]lestrade.Triage, error)
}

// anomalyAction is what each action reads first: who asks, signed in where
// sign-in is on, and one of those who work the cases; the body, as JSON; the anomaly as they may see it (404
// otherwise); and the actions, on a console that has them. ok is false
// when it answered.
func (s *Server) anomalyAction(w http.ResponseWriter, r *http.Request, what string, body any) (lestrade.Anomaly, anomalyView, string, audit.Who, bool) {
	sess, signedIn := auth.SessionFrom(r.Context())
	if s.opts.Auth != nil && !signedIn {
		jsonError(w, http.StatusUnauthorized, "sign in to "+what)
		return lestrade.Anomaly{}, anomalyView{}, "", audit.Who{}, false
	}
	if !s.mayWorkCases(r) {
		jsonError(w, http.StatusForbidden, "Only the people who work the cases (who may approve proposed changes, cases.approverRoles, or triage reports, issues.operatorRoles) act on an anomaly.")
		return lestrade.Anomaly{}, anomalyView{}, "", audit.Who{}, false
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send it as application/json")
		return lestrade.Anomaly{}, anomalyView{}, "", audit.Who{}, false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(body); err != nil && !errors.Is(err, io.EOF) {
		jsonError(w, http.StatusBadRequest, "the body is not what this action takes: "+err.Error())
		return lestrade.Anomaly{}, anomalyView{}, "", audit.Who{}, false
	}
	if s.opts.Observations.Actions == nil {
		jsonError(w, http.StatusNotFound, "this console keeps no triages of anomalies")
		return lestrade.Anomaly{}, anomalyView{}, "", audit.Who{}, false
	}
	a, view, ok := s.observed(w, r)
	if !ok {
		return a, view, "", audit.Who{}, false
	}
	if a.Kind != lestrade.AlertKindAnomaly {
		jsonError(w, http.StatusConflict, "a trend has a case of its own: open it from its row")
		return a, view, "", audit.Who{}, false
	}
	label, who := "anonymous", audit.Who{}
	if signedIn {
		for _, v := range []string{sess.User.Email, sess.User.Name, sess.User.Username, sess.User.Subject} {
			if v != "" {
				label = v
				break
			}
		}
		who = audit.Who{Subject: sess.User.Subject, Email: sess.User.Email, Name: sess.User.Name}
	}
	return a, view, label, who, true
}

// actionRefused answers an action refused, in its own words; false for
// another error.
func actionRefused(w http.ResponseWriter, err error) bool {
	var exists lestrade.CaseExists
	switch {
	case errors.As(err, &exists):
		b, _ := json.Marshal(map[string]any{"error": err.Error(), "case": anomalyCase{ID: exists.Case, Number: exists.Number}})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write(b)
		return true
	case errors.Is(err, lestrade.ErrActionRefused):
		jsonError(w, http.StatusConflict, err.Error())
		return true
	}
	return false
}

// auditAction records an action on an anomaly.
func (s *Server) auditAction(r *http.Request, action string, a lestrade.Anomaly, who audit.Who, outcome, detail string) {
	if s.opts.Audit == nil {
		return
	}
	s.opts.Audit.Record(audit.Event{Action: action, Who: who, Cluster: a.Cluster, Target: anomalyKey(a.ID), Outcome: outcome, From: fromAddr(r), Detail: detail})
}

// answerAction answers an action with the anomaly as it is now.
func (s *Server) answerAction(w http.ResponseWriter, r *http.Request) {
	if _, view, ok := s.observed(w, r); ok {
		writeAnswer(w, r, view)
	}
}

// postAnomalyCase opens a case for an anomaly, with no AI (after M3).
func (s *Server) postAnomalyCase(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	a, view, _, who, ok := s.anomalyAction(w, r, "open a case", &in)
	if !ok {
		return
	}
	c, signed := s.caseworkCaller(r)
	if !signed {
		jsonError(w, http.StatusUnauthorized, "sign in to open a case")
		return
	}
	key, _, err := s.opts.Observations.Actions.OpenCase(r.Context(), a.ID, c)
	if err != nil {
		if actionRefused(w, err) {
			s.auditAction(r, lestrade.ActionAnomalyCase, a, who, audit.OutcomeDenied, "no case opened for anomaly "+a.Named()+": "+err.Error())
			return
		}
		jsonError(w, http.StatusServiceUnavailable, "the case could not be opened: "+err.Error())
		return
	}
	s.auditAction(r, lestrade.ActionAnomalyCase, a, who, audit.OutcomeOK, fmt.Sprintf("case %s opened from anomaly %s (no AI): %s", key, a.Named(), view.Sentence))
	s.answerAction(w, r)
}

// postAnomalyDiagnose starts one Alert diagnosis run of an anomaly (after
// M3).
func (s *Server) postAnomalyDiagnose(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	a, view, _, who, ok := s.anomalyAction(w, r, "ask for a diagnosis", &in)
	if !ok {
		return
	}
	if err := s.opts.Observations.Actions.Diagnose(r.Context(), a.ID); err != nil {
		if actionRefused(w, err) {
			s.auditAction(r, lestrade.ActionAnomalyDiagnose, a, who, audit.OutcomeDenied, "no diagnosis of anomaly "+a.Named()+": "+err.Error())
			return
		}
		jsonError(w, http.StatusServiceUnavailable, "the diagnosis could not be started: "+err.Error())
		return
	}
	s.auditAction(r, lestrade.ActionAnomalyDiagnose, a, who, audit.OutcomeOK, "an Alert diagnosis run asked of anomaly "+a.Named()+": "+view.Sentence)
	s.answerAction(w, r)
}

// postAnomalyDismiss dismisses an anomaly, with a reason (after M3).
func (s *Server) postAnomalyDismiss(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
	}
	a, view, label, who, ok := s.anomalyAction(w, r, "dismiss anomalies", &in)
	if !ok {
		return
	}
	switch in.Kind {
	case lestrade.DismissNormal, lestrade.DismissAccepted, lestrade.DismissTooSmall:
	case "", lestrade.DismissOther:
		if strings.TrimSpace(in.Reason) == "" {
			jsonError(w, http.StatusBadRequest, "say why it is dismissed: {\"kind\": \"other\", \"reason\": \"…\"}")
			return
		}
	default:
		jsonError(w, http.StatusBadRequest, "kind is normal, accepted, too-small or other")
		return
	}
	d, err := s.opts.Observations.Actions.Dismiss(r.Context(), a.ID, label, in.Kind, in.Reason)
	if err != nil {
		if actionRefused(w, err) {
			return
		}
		jsonError(w, http.StatusServiceUnavailable, "the anomaly could not be dismissed: "+err.Error())
		return
	}
	s.auditAction(r, lestrade.ActionAnomalyDismiss, a, who, audit.OutcomeOK, "anomaly "+a.Named()+" dismissed: "+d.Reason+" — "+view.Sentence)
	s.answerAction(w, r)
}

// postAnomalyRestore restores a dismissed anomaly (after M3).
func (s *Server) postAnomalyRestore(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	a, view, label, who, ok := s.anomalyAction(w, r, "restore anomalies", &in)
	if !ok {
		return
	}
	d, err := s.opts.Observations.Actions.Restore(r.Context(), a.ID, label)
	if err != nil {
		if actionRefused(w, err) {
			return
		}
		jsonError(w, http.StatusServiceUnavailable, "the anomaly could not be restored: "+err.Error())
		return
	}
	s.auditAction(r, lestrade.ActionAnomalyRestore, a, who, audit.OutcomeOK, fmt.Sprintf("anomaly %s restored, dismissed by %s: %s — %s", a.Named(), d.By, d.Reason, view.Sentence))
	s.answerAction(w, r)
}
