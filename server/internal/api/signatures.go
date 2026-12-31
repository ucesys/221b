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

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/promscope"
	"github.com/ucesys/221b/server/internal/signatures"
)

// --- Observability › Signatures (Phase 14 M2, MX-17 to MX-20) ---
//
// Everyone signed in reads the signatures, as the Signatures tab lists
// them, each with its texts, backtests and score; of its firings each
// person sees those on objects they may see elsewhere. Only a SuperAdmin
// writes one, saves a new version, backtests it or changes its state;
// anyone else is refused (403). None of it changes a cluster (own): a
// signature is 221B's own record, and a backtest reads the cluster's store
// with GET requests as the console, narrowed to the cluster. The screens
// are Signatures and Signature (docs/design/observability/).

func (s *Server) signaturesRoutes() {
	// The store a backtest asks, as the console itself: the API knows the
	// connections and the sources.
	s.opts.Signatures.SetReach(s.signatureReach)
	s.handle("GET /api/v1/observability/signatures", "signatures", s.getSignatures)
	s.handle("GET /api/v1/observability/signatures/{signatureId}", "signature", s.getSignature)
	// signatureId "new" makes one, and so does a key (a UUID) nobody has.
	s.handle("PUT /api/v1/observability/signatures/{signatureId}", "signature-save", s.putSignature)
	s.handle("POST /api/v1/observability/signatures/{signatureId}/state", "signature-state", s.postSignatureState)
	s.handle("POST /api/v1/observability/signatures/{signatureId}/score", "signature-score", s.postSignatureScore)
	s.handle("POST /api/v1/observability/signatures/{signatureId}/backtests", "signature-backtest", s.postSignatureBacktest)
	s.handle("GET /api/v1/observability/signatures/{signatureId}/firings", "signature-firings", s.getSignatureFirings)
}

// signatureRow is a signature as its row on the Signatures tab shows it.
type signatureRow struct {
	ID             string    `json:"signatureId"`
	Check          string    `json:"check"`
	State          string    `json:"state"`
	Origin         string    `json:"origin"`
	OriginCase     string    `json:"originCase,omitempty"`
	StateChangedAt time.Time `json:"stateChangedAt"`
	StateChangedBy string    `json:"stateChangedBy,omitempty"`
	StateReason    string    `json:"stateReason,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	CreatedBy      string    `json:"createdBy,omitempty"`
	// Suggestion is why its metric would predict the problem, as the agent
	// that suggested it from a case says; Waits says no SuperAdmin has
	// promoted or dismissed it, and ScoresPoorly that most of its firings
	// were not followed and nobody has kept it so since. Both are rows of
	// AIOps › Inbox (MX-29).
	Suggestion    string `json:"suggestion,omitempty"`
	SuggestionRun string `json:"suggestionRun,omitempty"`
	Waits         bool   `json:"waits,omitempty"`
	ScoresPoorly  bool   `json:"scoresPoorly,omitempty"`
	// Newest is the newest version's number, InEffect the number of the
	// version the watch evaluates (0 before it went to pilot or live).
	Newest   int `json:"newest"`
	InEffect int `json:"inEffect,omitempty"`
	// Version is the version the row shows: the one in effect, else the
	// newest; its counts are the score.
	Version signatureVersion `json:"version"`
	// Estimate is the score's estimate (signatures.Estimate); none before
	// there is one.
	Estimate *int `json:"estimate"`
	// MedianLeadSeconds is the median warning of the followed firings
	// still kept, Leads how many those are.
	MedianLeadSeconds *int64     `json:"medianLeadSeconds"`
	Leads             int        `json:"leads"`
	LastFiredAt       *time.Time `json:"lastFiredAt"`
	// NotEvaluated are the clusters it could not be evaluated on at the
	// last look, and why.
	NotEvaluated []signatureClusterState `json:"notEvaluated"`
	// Backtest is the newest version's last backtest; none before one.
	Backtest *signatureBacktest `json:"backtest,omitempty"`
	// Tells says whom its warnings tell.
	Tells signatureTells `json:"tells"`
}

type signatureVersion struct {
	ID               string             `json:"versionId"`
	Number           int                `json:"number"`
	Form             string             `json:"form,omitempty"`
	Title            string             `json:"title"`
	AppliesKind      string             `json:"appliesKind,omitempty"`
	AppliesNamespace string             `json:"appliesNamespace,omitempty"`
	AppliesSelector  string             `json:"appliesSelector,omitempty"`
	Detector         string             `json:"detector"`
	Metric           string             `json:"metric,omitempty"`
	Condition        string             `json:"condition,omitempty"`
	Fires            string             `json:"fires"`
	DuringChange     string             `json:"duringChange"`
	HoldSeconds      int64              `json:"holdSeconds"`
	Predicts         string             `json:"predicts"`
	Outcomes         []signatureOutcome `json:"outcomes"`
	WithinSeconds    int64              `json:"withinSeconds"`
	Likelihood       *int               `json:"likelihood"`
	LeadTime         string             `json:"leadTime,omitempty"`
	Severity         string             `json:"severity"`
	Channels         []signatureChannel `json:"channels"`
	Checks           []string           `json:"checks"`
	KnownIssue       string             `json:"knownIssue,omitempty"`
	Counts           signatureCounts    `json:"counts"`
	CreatedAt        time.Time          `json:"createdAt"`
	CreatedBy        string             `json:"createdBy,omitempty"`
}

// signatureOutcome is an outcome a version predicts: of the list, or a
// query with its condition.
type signatureOutcome struct {
	Kind  string `json:"kind"`
	Query string `json:"query,omitempty"`
}

type signatureCounts struct {
	Followed     int `json:"followed"`
	Prevented    int `json:"prevented"`
	NotFollowed  int `json:"notFollowed"`
	DuringChange int `json:"duringChange"`
}

type signatureChannel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	EarlyWarnings bool   `json:"earlyWarnings"`
}

// signatureTells is whom a signature's warnings tell (decisions 2 and 3):
// the channels it names that are switched on for early warnings, or, when
// it names none, every channel that is. Nobody says none is: the warning
// is listed under Anomalies and told to nobody.
type signatureTells struct {
	Named  bool               `json:"named"`
	Told   []signatureChannel `json:"told"`
	Nobody bool               `json:"nobody"`
}

type signatureClusterState struct {
	Cluster   string    `json:"cluster"`
	Name      string    `json:"name,omitempty"`
	State     string    `json:"state"`
	Reason    string    `json:"reason,omitempty"`
	CheckedAt time.Time `json:"checkedAt"`
}

type signatureBacktest struct {
	ID                string     `json:"backtestId"`
	Version           int        `json:"version"`
	Cluster           string     `json:"cluster"`
	ClusterName       string     `json:"clusterName,omitempty"`
	State             string     `json:"state"`
	From              time.Time  `json:"from"`
	To                time.Time  `json:"to"`
	Fired             int        `json:"fired"`
	DuringChange      int        `json:"duringChange"`
	Followed          int        `json:"followed"`
	MedianLeadSeconds int64      `json:"medianLeadSeconds"`
	Error             string     `json:"error,omitempty"`
	StartedAt         time.Time  `json:"startedAt"`
	EndedAt           *time.Time `json:"endedAt,omitempty"`
	StartedBy         string     `json:"startedBy,omitempty"`
}

// signatureDetail is one signature's page.
type signatureDetail struct {
	signatureRow
	// Text is the newest version, whole, with its form.
	Text signatureVersion `json:"text"`
	// Versions are its versions' numbers, who saved each and when, the
	// newest first.
	Versions  []signatureVersionNote `json:"versions"`
	Backtests []signatureBacktest    `json:"backtests"`
	// MayChange says the person may write, backtest and promote it (a
	// SuperAdmin); CanBacktest that this console can run a backtest.
	MayChange   bool `json:"mayChange"`
	CanBacktest bool `json:"canBacktest"`
}

type signatureVersionNote struct {
	Number    int       `json:"number"`
	CreatedAt time.Time `json:"createdAt"`
	CreatedBy string    `json:"createdBy,omitempty"`
	InEffect  bool      `json:"inEffect,omitempty"`
}

// signatureFiring is a firing as the signature's page lists it.
type signatureFiring struct {
	ID              string     `json:"alertHistoryId"`
	GroupID         string     `json:"groupId"`
	Version         int        `json:"version"`
	Cluster         string     `json:"cluster"`
	ClusterName     string     `json:"clusterName,omitempty"`
	ObjectKind      string     `json:"objectKind"`
	Namespace       string     `json:"namespace,omitempty"`
	Name            string     `json:"name"`
	Node            string     `json:"node,omitempty"`
	WorkloadKind    string     `json:"workloadKind,omitempty"`
	WorkloadName    string     `json:"workloadName,omitempty"`
	Began           time.Time  `json:"began"`
	Ended           *time.Time `json:"ended,omitempty"`
	Pilot           bool       `json:"pilot"`
	Raised          bool       `json:"raised"`
	DuringChange    bool       `json:"duringChange"`
	ChangeKind      string     `json:"changeKind,omitempty"`
	ChangeRef       string     `json:"changeRef,omitempty"`
	HoldsUntil      time.Time  `json:"holdsUntil"`
	OutcomeDueAt    time.Time  `json:"outcomeDueAt"`
	EndedReason     string     `json:"endedReason,omitempty"`
	Result          string     `json:"result"`
	ResultAt        *time.Time `json:"resultAt,omitempty"`
	OutcomeSeenKind string     `json:"outcomeSeenKind,omitempty"`
	OutcomeSeenAt   *time.Time `json:"outcomeSeenAt,omitempty"`
	ActedRef        string     `json:"actedRef,omitempty"`
	CaseKey         string     `json:"caseKey,omitempty"`
}

// signatureFirings is a signature's page's firings: those the person may
// see; Hidden counts those of objects they may not, so the page can say
// so, and Clusters names the clusters whose rights could not be asked.
type signatureFirings struct {
	Firings  []signatureFiring `json:"firings"`
	Hidden   int               `json:"hidden"`
	Clusters []alertsCluster   `json:"clusters"`
}

// firingsShown is how many firings a signature's page lists at most.
const firingsShown = 200

func signatureVersionOf(v signatures.Version, channels map[string]signatures.Channel, withForm bool) signatureVersion {
	out := signatureVersion{ID: v.ID, Number: v.Number, Title: v.Title, AppliesKind: v.AppliesKind, AppliesNamespace: v.AppliesNamespace, AppliesSelector: v.AppliesSelector,
		Detector: v.Detector, Metric: v.Metric, Condition: v.Condition, Fires: v.Fires, DuringChange: v.DuringChange, HoldSeconds: int64(v.Hold / time.Second),
		Predicts: v.Predicts, Outcomes: []signatureOutcome{}, WithinSeconds: int64(v.Within / time.Second), Likelihood: v.Likelihood, LeadTime: v.LeadTime, Severity: v.Severity,
		Channels: []signatureChannel{}, Checks: v.Checks, KnownIssue: v.KnownIssue,
		Counts:    signatureCounts{Followed: v.Counts.Followed, Prevented: v.Counts.Prevented, NotFollowed: v.Counts.NotFollowed, DuringChange: v.Counts.DuringChange},
		CreatedAt: v.CreatedAt, CreatedBy: v.CreatedBy}
	if withForm {
		out.Form = v.Form
	}
	for _, o := range v.Outcomes {
		out.Outcomes = append(out.Outcomes, signatureOutcome(o))
	}
	if out.Checks == nil {
		out.Checks = []string{}
	}
	for _, id := range v.Channels {
		// A channel removed since is named by its id.
		c, ok := channels[id]
		if !ok {
			c = signatures.Channel{ID: id, Name: id}
		}
		out.Channels = append(out.Channels, signatureChannel(c))
	}
	return out
}

func (s *Server) signatureBacktestOf(svc *signatures.Service, b signatures.Backtest) signatureBacktest {
	out := signatureBacktest{ID: b.ID, Version: b.VersionNumber, Cluster: b.Cluster, ClusterName: s.alertClusterName(b.Cluster), State: b.State, From: b.From, To: b.To,
		Fired: b.Fired, DuringChange: b.DuringChange, Followed: b.Followed, MedianLeadSeconds: int64(b.MedianLead / time.Second), Error: b.Error,
		StartedAt: b.StartedAt, EndedAt: b.EndedAt, StartedBy: b.StartedBy}
	if svc.Stale(b) {
		out.State, out.Error = signatures.BacktestFailed, "it was stopped with the console that ran it, before it ended: backtest it again"
	}
	return out
}

func (s *Server) signatureRowOf(e signatures.Entry, channels []signatures.Channel) signatureRow {
	svc := s.opts.Signatures
	byID := map[string]signatures.Channel{}
	for _, c := range channels {
		byID[c.ID] = c
	}
	scored := e.Scored()
	row := signatureRow{ID: e.Signature.ID, Check: e.Signature.Check, State: e.Signature.State, Origin: e.Signature.Origin, OriginCase: e.Signature.OriginCase,
		StateChangedAt: e.Signature.StateChangedAt, StateChangedBy: e.Signature.StateChangedBy, StateReason: e.Signature.StateReason,
		CreatedAt: e.Signature.CreatedAt, CreatedBy: e.Signature.CreatedBy, Newest: e.Newest().Number,
		Suggestion: e.Signature.Suggestion, SuggestionRun: e.Signature.SuggestionRun, Waits: e.Waiting(), ScoresPoorly: e.ScoresPoorly(),
		Version: signatureVersionOf(scored, byID, false), Leads: e.Leads, LastFiredAt: e.LastFired, NotEvaluated: []signatureClusterState{}}
	if v, ok := e.InEffect(); ok {
		row.InEffect = v.Number
	}
	if est, ok := signatures.Estimate(scored.Likelihood, scored.Counts); ok {
		row.Estimate = &est
	}
	if e.Leads > 0 {
		lead := int64(e.MedianLead / time.Second)
		row.MedianLeadSeconds = &lead
	}
	for _, cs := range e.ClusterStates {
		if cs.State != signatures.ClusterEvaluated {
			row.NotEvaluated = append(row.NotEvaluated, signatureClusterState{Cluster: cs.Cluster, Name: s.alertClusterName(cs.Cluster), State: cs.State, Reason: cs.Reason, CheckedAt: cs.CheckedAt})
		}
	}
	newest := e.Newest()
	for _, b := range e.Backtests {
		if b.VersionID == newest.ID {
			bt := s.signatureBacktestOf(svc, b)
			row.Backtest = &bt
			break
		}
	}
	// Whom it tells: the version in effect's channels, else the newest's.
	row.Tells = signatureTells{Named: len(scored.Channels) > 0, Told: []signatureChannel{}}
	for _, c := range channels {
		if c.EarlyWarnings && (!row.Tells.Named || slices.Contains(scored.Channels, c.ID)) {
			row.Tells.Told = append(row.Tells.Told, signatureChannel(c))
		}
	}
	row.Tells.Nobody = len(row.Tells.Told) == 0
	return row
}

// signatureStoreError answers an error of the signatures' store.
func signatureStoreError(w http.ResponseWriter, err error) {
	if db.Refuse(w, err) {
		return
	}
	if errors.Is(err, signatures.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "no such signature")
		return
	}
	jsonError(w, http.StatusInternalServerError, "the signatures cannot be read: "+err.Error())
}

func (s *Server) getSignatures(w http.ResponseWriter, r *http.Request) {
	st := s.opts.Signatures.Store()
	list, err := st.List(r.Context())
	if err != nil {
		signatureStoreError(w, err)
		return
	}
	channels, err := st.Channels(r.Context())
	if err != nil {
		signatureStoreError(w, err)
		return
	}
	out := struct {
		Signatures []signatureRow `json:"signatures"`
		// MayChange says the person may write and promote signatures.
		MayChange bool `json:"mayChange"`
	}{Signatures: []signatureRow{}, MayChange: s.isSuperAdmin(r)}
	reads := s.readsCases(r)
	for _, e := range list {
		row := s.signatureRowOf(e, channels)
		if !reads {
			row.Suggestion, row.SuggestionRun = "", ""
		}
		out.Signatures = append(out.Signatures, row)
	}
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

// readsCases says whether the person reads the cases, or is a SuperAdmin:
// why a signature was suggested is drawn from its case.
func (s *Server) readsCases(r *http.Request) bool {
	if s.isSuperAdmin(r) {
		return true
	}
	c, ok := s.caseworkCaller(r)
	return ok && c.MayRead()
}

// signatureDetailOf is a signature's page.
func (s *Server) signatureDetailOf(r *http.Request, e signatures.Entry) (signatureDetail, error) {
	svc := s.opts.Signatures
	channels, err := svc.Store().Channels(r.Context())
	if err != nil {
		return signatureDetail{}, err
	}
	byID := map[string]signatures.Channel{}
	for _, c := range channels {
		byID[c.ID] = c
	}
	d := signatureDetail{signatureRow: s.signatureRowOf(e, channels), Text: signatureVersionOf(e.Newest(), byID, true),
		Versions: []signatureVersionNote{}, Backtests: []signatureBacktest{}, MayChange: s.isSuperAdmin(r), CanBacktest: svc.CanBacktest()}
	if !s.readsCases(r) {
		d.Suggestion, d.SuggestionRun = "", ""
	}
	for i := len(e.Versions) - 1; i >= 0; i-- {
		v := e.Versions[i]
		d.Versions = append(d.Versions, signatureVersionNote{Number: v.Number, CreatedAt: v.CreatedAt, CreatedBy: v.CreatedBy, InEffect: v.ID == e.Signature.LiveVersionID})
	}
	for _, b := range e.Backtests {
		d.Backtests = append(d.Backtests, s.signatureBacktestOf(svc, b))
	}
	return d, nil
}

func (s *Server) writeSignature(w http.ResponseWriter, r *http.Request, code int, e signatures.Entry) {
	d, err := s.signatureDetailOf(r, e)
	if err != nil {
		signatureStoreError(w, err)
		return
	}
	b, _ := json.Marshal(d)
	writeJSONStatus(w, r, code, b)
}

func (s *Server) getSignature(w http.ResponseWriter, r *http.Request) {
	e, err := s.opts.Signatures.Store().Get(r.Context(), r.PathValue("signatureId"))
	if err != nil {
		signatureStoreError(w, err)
		return
	}
	s.writeSignature(w, r, http.StatusOK, e)
}

// maySignatures refuses anyone but a SuperAdmin a change of the
// signatures (MX-19).
func (s *Server) maySignatures(w http.ResponseWriter, r *http.Request) bool {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin writes, backtests and promotes signatures.")
		return false
	}
	return true
}

// readSignatureBody reads a change's JSON body into v.
func readSignatureBody(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		jsonError(w, http.StatusRequestEntityTooLarge, "the request is too large")
		return false
	}
	if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(strings.ToLower(ct)) != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "send it as application/json")
		return false
	}
	if err := json.Unmarshal(body, v); err != nil {
		jsonError(w, http.StatusBadRequest, "the request is not valid: "+err.Error())
		return false
	}
	return true
}

// putSignature saves a signature's form: a new signature for the id
// "new", else a new version of it.
func (s *Server) putSignature(w http.ResponseWriter, r *http.Request) {
	if !s.maySignatures(w, r) {
		return
	}
	var in struct {
		Form string `json:"form"`
	}
	if !readSignatureBody(w, r, &in) {
		return
	}
	svc, id, by := s.opts.Signatures, r.PathValue("signatureId"), repoBy(r)
	var e signatures.Entry
	var err error
	made := id == "new"
	if made {
		e, err = svc.Create(r.Context(), "", in.Form, by)
	} else {
		e, err = svc.Save(r.Context(), id, in.Form, by)
		if errors.Is(err, signatures.ErrNotFound) {
			// A key nobody has: the signature is made with it.
			made = true
			e, err = svc.Create(r.Context(), id, in.Form, by)
		}
	}
	var fe *signatures.FormError
	var taken *signatures.CheckTakenError
	switch {
	case errors.As(err, &fe):
		type fieldError struct {
			Field   string `json:"field"`
			Line    int    `json:"line"`
			Message string `json:"message"`
		}
		fields := []fieldError{}
		for _, f := range fe.Fields {
			fields = append(fields, fieldError(f))
		}
		b, _ := json.Marshal(map[string]any{"error": fe.Error(), "fields": fields})
		writeJSONStatus(w, r, http.StatusUnprocessableEntity, b)
		return
	case errors.As(err, &taken):
		b, _ := json.Marshal(map[string]any{"error": taken.Error(), "signatureId": taken.ID})
		writeJSONStatus(w, r, http.StatusConflict, b)
		return
	case err != nil:
		signatureStoreError(w, err)
		return
	}
	detail := fmt.Sprintf("version %d", e.Newest().Number)
	code := http.StatusOK
	if made {
		detail, code = "made, version 1", http.StatusCreated
	}
	s.record(r, signatures.ActionSave, e.Signature.Check, detail)
	s.writeSignature(w, r, code, e)
}

// postSignatureState changes a signature's state: {to, reason}.
func (s *Server) postSignatureState(w http.ResponseWriter, r *http.Request) {
	if !s.maySignatures(w, r) {
		return
	}
	var in struct {
		To     string `json:"to"`
		Reason string `json:"reason"`
	}
	if !readSignatureBody(w, r, &in) {
		return
	}
	e, c, err := s.opts.Signatures.SetState(r.Context(), r.PathValue("signatureId"), in.To, in.Reason, repoBy(r))
	var se *signatures.StateError
	switch {
	case errors.As(err, &se):
		code := http.StatusConflict
		if se.NeedsReason {
			code = http.StatusBadRequest
		}
		b, _ := json.Marshal(map[string]any{"error": se.Message, "needsReason": se.NeedsReason})
		writeJSONStatus(w, r, code, b)
		return
	case err != nil:
		signatureStoreError(w, err)
		return
	}
	detail := c.From + " → " + c.To
	if v, ok := e.InEffect(); ok && (c.To == signatures.StatePilot || c.To == signatures.StateLive) {
		detail += fmt.Sprintf(", version %d", v.Number)
	}
	if c.Reason != "" {
		detail += ": " + c.Reason
	}
	s.record(r, signatures.ActionState, e.Signature.Check, detail)
	s.writeSignature(w, r, http.StatusOK, e)
}

// postSignatureBacktest starts a backtest of the newest version on a
// cluster: {cluster}. It answers 202 with the backtest as it starts.
func (s *Server) postSignatureBacktest(w http.ResponseWriter, r *http.Request) {
	if !s.maySignatures(w, r) {
		return
	}
	var in struct {
		Cluster string `json:"cluster"`
	}
	if !readSignatureBody(w, r, &in) {
		return
	}
	if _, _, known := s.alertCluster(in.Cluster); !known {
		jsonError(w, http.StatusBadRequest, "no cluster "+strconv.Quote(in.Cluster))
		return
	}
	svc := s.opts.Signatures
	b, v, err := svc.StartBacktest(r.Context(), r.PathValue("signatureId"), in.Cluster, repoBy(r))
	var be *signatures.BacktestError
	switch {
	case errors.Is(err, signatures.ErrNoBacktest):
		jsonError(w, http.StatusServiceUnavailable, "Backtests cannot be run on this console yet.")
		return
	case errors.As(err, &be):
		e, _ := svc.Store().Get(r.Context(), r.PathValue("signatureId"))
		s.writeAudit(r, in.Cluster, audit.OutcomeFailed, signatures.ActionBacktest, e.Signature.Check, fmt.Sprintf("version %d: %s", v.Number, be.Message))
		jsonError(w, http.StatusConflict, be.Message)
		return
	case err != nil:
		signatureStoreError(w, err)
		return
	}
	e, _ := svc.Store().Get(r.Context(), r.PathValue("signatureId"))
	s.writeAudit(r, in.Cluster, audit.OutcomeOK, signatures.ActionBacktest, e.Signature.Check, fmt.Sprintf("version %d, %s of history", v.Number, spanWords(b.To.Sub(b.From))))
	out, _ := json.Marshal(s.signatureBacktestOf(svc, b))
	writeJSONStatus(w, r, http.StatusAccepted, out)
}

// spanWords says a span of history in days, or hours when under two days.
func spanWords(d time.Duration) string {
	if h := int(d.Round(time.Hour).Hours()); h < 48 {
		return fmt.Sprintf("%d hours", h)
	}
	return fmt.Sprintf("%d days", int(d.Round(24*time.Hour).Hours())/24)
}

// getSignatureFirings lists a signature's firings still kept, the newest
// first: of each cluster, those on objects the person may see there (a
// namespace's pods, or the nodes), as the Alerts tab shows them.
func (s *Server) getSignatureFirings(w http.ResponseWriter, r *http.Request) {
	st := s.opts.Signatures.Store()
	if _, err := st.Get(r.Context(), r.PathValue("signatureId")); err != nil {
		signatureStoreError(w, err)
		return
	}
	list, err := st.Firings(r.Context(), r.PathValue("signatureId"), firingsShown)
	if err != nil {
		signatureStoreError(w, err)
		return
	}
	byCluster := map[string][]signatures.Firing{}
	var ids []string
	for _, f := range list {
		if _, ok := byCluster[f.Cluster]; !ok {
			ids = append(ids, f.Cluster)
		}
		byCluster[f.Cluster] = append(byCluster[f.Cluster], f)
	}
	out := signatureFirings{Firings: []signatureFiring{}, Clusters: []alertsCluster{}}
	scopes := map[string]alertsScope{}
	for _, id := range ids {
		var names []string
		for _, f := range byCluster[id] {
			if f.Namespace != "" {
				names = append(names, f.Namespace)
			}
		}
		sc := s.scopeOf(r, id, names)
		scopes[id] = sc
		out.Clusters = append(out.Clusters, sc.cluster)
	}
	for _, f := range list {
		sc := scopes[f.Cluster]
		if !sc.shown || !firingShown(sc, f) {
			out.Hidden++
			continue
		}
		out.Firings = append(out.Firings, signatureFiring{ID: f.AlertHistoryID, GroupID: f.GroupID, Version: f.VersionNumber, Cluster: f.Cluster, ClusterName: sc.cluster.Name,
			ObjectKind: f.ObjectKind, Namespace: f.Namespace, Name: f.Name, Node: f.Node, WorkloadKind: f.WorkloadKind, WorkloadName: f.WorkloadName,
			Began: f.Began, Ended: f.Ended, Pilot: f.Pilot, Raised: f.Raised, DuringChange: f.DuringChange, ChangeKind: f.ChangeKind, ChangeRef: f.ChangeRef,
			HoldsUntil: f.HoldsUntil, OutcomeDueAt: f.OutcomeDueAt, EndedReason: f.EndedReason, Result: f.Result, ResultAt: f.ResultAt,
			OutcomeSeenKind: f.OutcomeSeenKind, OutcomeSeenAt: f.OutcomeSeenAt, ActedRef: f.ActedRef, CaseKey: f.CaseKey})
	}
	b, _ := json.Marshal(out)
	writeJSON(w, r, b)
}

// firingShown says the person may see a firing: one in a namespace where
// they may list pods, one on a node where they may list nodes; nobody's
// filter (sign-in off) shows all.
func firingShown(sc alertsScope, f signatures.Firing) bool {
	if sc.filter == nil {
		return true
	}
	if f.Namespace != "" {
		return sc.filter.AllowNamespace(f.Namespace)
	}
	return sc.filter.AllowCluster("nodes")
}

// signatureReach is a cluster's store as the console itself asks it, for
// a backtest (the firing test's Querier, firetest.Querier): the source's
// client, a scoper that sees every namespace and the node and volume
// families and keeps the cluster's label on a shared store, and how often
// the store scrapes and how far back it keeps data, as the source's last
// test found them.
func (s *Server) signatureReach(ctx context.Context, cluster string) (signatures.Reach, error) {
	m := s.opts.Metrics
	if m == nil {
		return signatures.Reach{}, errors.New("this console reads no metrics")
	}
	conn := s.running(cluster)
	client, src, err := m.Client(ctx, cluster, conn.cfg)
	switch {
	case errors.Is(err, metrics.ErrDisabled):
		return signatures.Reach{}, errors.New("metrics are off (metrics.enabled): the console asks no cluster for metrics")
	case errors.Is(err, metrics.ErrNoSource):
		return signatures.Reach{}, errors.New("the cluster has no metrics source: set one in Administration › Observability")
	case err != nil:
		return signatures.Reach{}, fmt.Errorf("the cluster's store cannot be asked: %w", err)
	}
	if conn.cl == nil {
		return signatures.Reach{}, errors.New("the connection to " + strconv.Quote(cluster) + " is not running; see its cluster page")
	}
	sc, err := promscope.New(promscope.Grant{All: true, Nodes: true, Volumes: true}, metricsStoreOf(conn.cl, src))
	if err != nil {
		return signatures.Reach{}, err
	}
	rc := signatures.Reach{Client: client, Scoper: sc}
	if t := src.Test; t != nil {
		rc.Scrape, rc.Keeps = time.Duration(t.ScrapeIntervalSeconds)*time.Second, time.Duration(t.RetentionSeconds)*time.Second
	}
	return rc, nil
}
