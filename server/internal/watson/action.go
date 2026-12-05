package watson

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/options"
)

// Cards of Watson's own kinds (owner-45): what a person starts that
// changes a cluster, or runs something on a node or host, and is neither a
// command nor a session. Each is made of fixed fields, never of text, and
// follows the rules of every card: the two-person rule, the connection's
// mode and the role check, standing down when what it acts on changed,
// standing approvals, the audit log. It runs as the person who approves
// it. Watson plans it, waits for the approval and hands it back to the API
// to run, as it does a session.
//
// A card may hold values: a Secret's new ones, or a host's credential.
// They are kept apart from the card, in this replica's memory alone
// (held), so no copy of a card has them. They are cleared as the card
// runs, and when it ends any other way, which is said on the card; a card
// that lost its values is never approved.

// The kinds of the cards, which are also their names in the audit log.
const (
	KindNamespaceCreate = "namespace.create"
	KindSecretCreate    = "secret.create"
	KindSecretUpdate    = "secret.update"
	KindFactsCollect    = "facts.collect"
	KindHostPair        = "host.pair"
	KindHostTrust       = "host.trust"
	KindHostRemove      = "host.remove"
	// KindMetricsRole makes the Role a metrics source read through the
	// service proxy needs, and its RoleBinding (Phase 14, MX-02).
	KindMetricsRole = "metrics.role"
)

// Who may ask for a card and approve it, beside Kubernetes, which decides
// every write.
const (
	// NeedsAdmin is Admin, in any namespace, or SuperAdmin.
	NeedsAdmin = "Admin"
	// NeedsSuperAdmin is SuperAdmin alone.
	NeedsSuperAdmin = "SuperAdmin"
)

// ActionCard is a card of one of these kinds.
type ActionCard struct {
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
	// Request is what is asked for: one of the request types below, which
	// have no field for a value.
	Request any `json:"request"`
	// Needs is the role that asks for it and approves it; "" is anyone's.
	Needs string `json:"needs,omitempty"`
	// Holds says the card was made with values, and Minutes how long it is
	// good for with them.
	Holds   bool `json:"holds,omitempty"`
	Minutes int  `json:"minutes,omitempty"`
}

// NamespaceRequest makes a namespace.
type NamespaceRequest struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

// SecretRequest makes a Secret, or changes the one of that version.
type SecretRequest struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	// Set and Remove name keys.
	Set    []string `json:"set,omitempty"`
	Remove []string `json:"remove,omitempty"`
	// Version and UID are the Secret's, as the change was made over it.
	Version string `json:"version,omitempty"`
	UID     string `json:"uid,omitempty"`
}

// MetricsRoleRequest lets the account a connection signs in as get
// services/proxy for one Service, by "<service>:<port>" (Phase 14, MX-02):
// the Role and RoleBinding of a metrics source's manifest.
type MetricsRoleRequest struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Port      int    `json:"port"`
	// Subject is the account, as the API server names it:
	// "system:serviceaccount:<namespace>:<name>", or a user.
	Subject string `json:"subject"`
}

// FactsRequest reads the facts of nodes with the one fixed script.
type FactsRequest struct {
	Nodes []string `json:"nodes"`
}

// How a host is paired.
const (
	PairPassword = "password"
	PairKey      = "private key"
	// PairSetup is by its setup command, run there by hand: the card logs
	// in with the console's certificate and needs no credential.
	PairSetup = "setup command"
)

// HostsRequest pairs hosts outside Kubernetes, trusts the key of one, or
// removes one.
type HostsRequest struct {
	Hosts []HostTarget `json:"hosts"`
	// Method is how they are paired, and User the account signed in with.
	Method string `json:"method,omitempty"`
	User   string `json:"user,omitempty"`
}

// HostTarget is a host as its card was made: the card does something to
// it only while all of it still holds.
type HostTarget struct {
	Name        string `json:"name"`
	Address     string `json:"address"`
	Port        int    `json:"port"`
	LoginUser   string `json:"loginUser"`
	Fingerprint string `json:"fingerprint"`
	// Trust says Fingerprint is of a key to be trusted with this card,
	// which the host showed; otherwise it is the pinned key's.
	Trust bool `json:"trust,omitempty"`
}

// Values are what a card holds. Clear overwrites them.
type Values interface {
	Size() int
	Clear()
}

// What cards may hold together, so that what waits stays small.
const (
	MaxHeld       = 32
	MaxHeldByOne  = 8
	MaxHeldBytes  = 16 << 20
	valuesGone    = "The values it held are gone: enter them again to ask again."
	valuesLost    = "This card lost the values it held, so it cannot be approved."
	ruleValues    = "values"
	ruleRole      = "role"
	ruleDryRun    = "dry run"
	lookEvery     = 30 * time.Second
	actionTimeout = 60 * time.Second
)

// How long a card that holds values is good for, whoever has to approve
// it (owner-45): an option, read as the card is made.
const (
	CardMinutesOption  = "watson.secret_card_minutes"
	DefaultCardMinutes = 30
	MinCardMinutes     = 5
	MaxCardMinutes     = 120
)

// OptionGroup is the options of Watson's cards, in All options.
var OptionGroup = &options.Group{ID: "watson-cards", Name: "Watson's cards", Sets: []options.Set{{
	ID: CardMinutesOption,
	Options: []options.Option{{
		ID: CardMinutesOption, Name: "Cards that hold secret values", Kind: options.Int, Default: DefaultCardMinutes,
		Bounded: true, Min: MinCardMinutes, Max: MaxCardMinutes, Unit: "minutes",
		Description: "How long a card that holds a Secret's new values, or a host's credential, waits for its approval, also when a second person has to approve it. The values are kept in memory alone and dropped when it expires; they must then be entered again. A change is for new cards; other cards keep their times.",
	}},
}}}

// Look is how closely Stands looks at the person who asked.
type Look int

const (
	// LookSession is their session and role, as they are at hand.
	LookSession Look = iota
	// LookRights asks Kubernetes too whether they may still make the change.
	LookRights
	// LookDirectory reads their groups in the directory again as well.
	LookDirectory
)

// ActionPlan is what a card of these kinds shows, and what it depends on.
type ActionPlan struct {
	Targets    []string
	Impact     []string
	DryRun     []Line
	DryRunExit int
	DryRunNote string
	Object     string
	// Refused ends the card, with its values: there is nothing to approve.
	Refused string
	// What names what the card depends on, and State is how it is now: one
	// text the card only compares.
	What, State string
	// Of is the connection it was worked out through: the run holds to it.
	Of string
}

// ActionHooks are the API's part of the cards. No hook may keep the values
// it is given, nor put one, or text it cannot vouch for (Kubernetes' for a
// Secret), in what it returns or says: that goes on the card, to the audit
// log and to the log.
type ActionHooks struct {
	// Plan works the card out as the person who asked.
	Plan func(ctx context.Context, cl Cluster, it Item, v Values) ActionPlan
	// State reads what the card depends on now.
	State func(ctx context.Context, cl Cluster, it Item) (string, error)
	// Stands says why the person who asked may no longer, or "". An error
	// is one that could not be told.
	Stands func(ctx context.Context, cl Cluster, it Item, look Look) (string, error)
	// Run does what was approved, as the approver, under the connection's
	// rules as they are then, and says each step with say (out, err or
	// info). A *Refusal is one of those rules; a Changed is what it acts on
	// having changed.
	Run func(ctx context.Context, cl Cluster, it Item, approver Who, v Values, say func(kind, text string)) error
}

// Changed is why a card that was approved changed nothing: what it acts on
// is not what it showed.
type Changed string

func (c Changed) Error() string { return string(c) }

// Of is the connection a card of these kinds was worked out through.
func (it Item) Of() string {
	if it.Plan == nil {
		return ""
	}
	return it.Plan.of
}

// readOnlyKinds are the kinds of cards a read-only connection takes too,
// for they change nothing there; they still need their approval, and the
// role check (rbac.enforce strict) still refuses them. Removing a host
// changes 221B's own records alone, and contacts nothing (owner-50).
// Reading facts changes nothing on a node (owner-51).
var readOnlyKinds = []string{KindHostRemove, KindFactsCollect}

// CardRefusal says why a cluster takes no card of a kind (read-only, or
// locked by the role check), or nil, for a card's run to ask of the
// connection it acts through.
func CardRefusal(kind string, cl Cluster) *Refusal {
	if slices.Contains(readOnlyKinds, kind) {
		cl.ReadOnly = false
	}
	return connRefusal(cl)
}

// SetActionHooks sets the API's part of the cards: the API sets it once it
// is built, before any request.
func (s *Service) SetActionHooks(h ActionHooks) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.actions = h
}

// heldValues are one card's values, waiting.
type heldValues struct {
	v    Values
	by   string
	size int
	// lent says the dry run uses them now: they are cleared as it gives
	// them back, when gone says the card ended meanwhile, and cancel ends it.
	lent, gone bool
	cancel     context.CancelFunc
	// looked is when the person's rights were last asked about.
	looked time.Time
}

// holder is whose values they are, for the limit.
func holder(w Who) string {
	if w.User != "" {
		return "user " + w.User
	}
	return "session " + w.Session
}

// roomLocked says why a card cannot hold these values now, or nil.
func (s *Service) roomLocked(who Who, v Values) *Refusal {
	if s.draining || (s.opts.Leads != nil && !s.opts.Leads()) {
		return refuse(ruleValues, "Refused: the console is moving to another replica. Try again in a moment.")
	}
	mine, bytes := 0, v.Size()
	for _, h := range s.held {
		if h.by == holder(who) {
			mine++
		}
		bytes += h.size
	}
	switch {
	case mine >= MaxHeldByOne:
		return refuse(ruleValues, "Refused: %d of your cards with values wait already. Approve or discard one first.", mine)
	case len(s.held) >= MaxHeld:
		return refuse(ruleValues, "Refused: %d cards with values wait on this console already. Try again once one is decided.", len(s.held))
	case bytes > MaxHeldBytes:
		return refuse(ruleValues, "Refused: the values that wait on this console would take more than %d MiB. Try again once a card is decided.", MaxHeldBytes>>20)
	}
	return nil
}

// lend gives a card's values to its dry run until back is called; cancel
// is called if the card ends meanwhile.
func (s *Service) lend(id string, cancel context.CancelFunc) (v Values, back func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.held[id]
	if h == nil || h.lent {
		return nil, func() {}, false
	}
	h.lent, h.cancel = true, cancel
	return h.v, func() {
		s.mu.Lock()
		h.lent, h.cancel = false, nil
		gone := h.gone
		s.mu.Unlock()
		if gone {
			h.v.Clear()
		}
	}, true
}

// takeLocked gives a card's values to its run, which clears them; nil when
// there are none to give.
func (s *Service) takeLocked(id string) Values {
	h := s.held[id]
	if h == nil || h.lent {
		return nil
	}
	delete(s.held, id)
	return h.v
}

// dropLocked clears what a card holds, and says whether it held any.
func (s *Service) dropLocked(id string) bool {
	h := s.held[id]
	if h == nil {
		return false
	}
	delete(s.held, id)
	if !h.lent {
		h.v.Clear()
		return true
	}
	h.gone = true
	if h.cancel != nil {
		h.cancel()
	}
	return true
}

// Held is how many cards hold values now.
func (s *Service) Held() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.held)
}

// StandDown is DropValues as this replica stops leading: it also stops
// what runs with a card's values.
func (s *Service) StandDown(why string) {
	s.DropValues(why)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.items {
		if it.Action != nil && it.Action.Holds && it.Status == StatusRunning && it.cancel != nil {
			it.cancel()
		}
	}
}

// DropValues ends every card that waits and holds values. What runs with
// some has them, and clears them as it ends.
func (s *Service) DropValues(why string) {
	s.mu.Lock()
	var ended []*Item
	for id := range s.held {
		it := s.items[id]
		if it == nil || it.Status != StatusPending {
			s.dropLocked(id)
			continue
		}
		it.Status, it.Reason, it.Finished = StatusLapsed, why, s.opts.Now()
		s.changedLocked(it)
		ended = append(ended, it)
	}
	s.mu.Unlock()
	for _, it := range ended {
		s.record(ActionLapse, it, it.Requester, audit.OutcomeDenied, "reason="+quote(why))
	}
}

// roleRefusal says why a person may not ask for a card or approve it.
func roleRefusal(a *ActionCard, who Who) *Refusal {
	switch {
	case a == nil:
	case a.Needs == NeedsSuperAdmin && !who.Admin:
		return refuse(ruleRole, "Only a SuperAdmin asks for this and approves it.")
	case a.Needs == NeedsAdmin && !who.Admin && !who.ManageApps:
		return refuse(ruleRole, "Only an Admin or a SuperAdmin asks for this and approves it.")
	}
	return nil
}

// refusalOf is refusalFor of a card, its role included.
func (s *Service) refusalOf(cl Cluster, it *Item, approver *Who) *Refusal {
	rules := cl
	if it.Action != nil {
		if r := CardRefusal(it.Action.Kind, cl); r != nil {
			return r
		}
		rules.ReadOnly = false
	}
	if r := s.refusalFor(rules, it.Requester, approver, it.Session != nil, it.Session != nil && it.Session.NeedsTwo); r != nil {
		return r
	}
	who := it.Requester
	if approver != nil {
		who = *approver
	}
	return roleRefusal(it.Action, who)
}

// SubmitCard adds a card of one of these kinds; v are the values it is to
// hold, or nil. The service has them from here, and clears them whatever
// becomes of the card.
func (s *Service) SubmitCard(cl Cluster, who Who, card ActionCard, v Values, from string) *Item {
	now := s.opts.Now()
	c := card
	c.Holds, c.Minutes = v != nil, 0
	it := &Item{ID: newID(), Cluster: cl.ID, Line: c.Summary, Change: true, From: from, Requester: who, Created: now, Exit: -1, Action: &c}
	it.Expires = now.Add(s.opts.Lapse)
	if s.needsTwo(cl, it) {
		it.Expires = now.Add(s.opts.LapseWaiting)
	}
	if c.Holds {
		c.Minutes = DefaultCardMinutes
		if s.opts.CardMinutes != nil {
			c.Minutes = min(max(s.opts.CardMinutes(), MinCardMinutes), MaxCardMinutes)
		}
		it.Expires = now.Add(time.Duration(c.Minutes) * time.Minute)
	}
	s.record(ActionCommand, it, who, audit.OutcomeOK, "kind="+c.Kind+" from="+quote(from))
	r := s.refusalOf(cl, it, nil)
	s.mu.Lock()
	if r == nil && v != nil {
		r = s.roomLocked(who, v)
	}
	if r != nil {
		it.Status, it.Reason, it.Rule, it.Expires = StatusRefused, r.Message, r.Rule, time.Time{}
	} else {
		it.Status, it.Plan = StatusPending, &Plan{DryRunning: true}
		if v != nil {
			s.held[it.ID] = &heldValues{v: v, by: holder(who), size: v.Size(), looked: now}
		}
	}
	s.addLocked(it)
	s.mu.Unlock()
	if r != nil {
		if v != nil {
			v.Clear()
		}
		s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(r.Rule)+" reason="+quote(r.Message))
		return it
	}
	go s.planCard(cl, it.ID)
	return it
}

// planCard works a card out. Its values are lent to it, for a dry run. A
// card that holds values and whose dry run does not pass is refused: it
// could only be sent again, with its values.
func (s *Service) planCard(cl Cluster, id string) {
	defer s.autoApprove(cl, id)
	ctx, cancel := context.WithTimeout(context.Background(), actionTimeout)
	defer cancel()
	s.mu.Lock()
	it, hooks := s.items[id], s.actions
	var cp Item
	if it != nil {
		cp = *it
	}
	s.mu.Unlock()
	if it == nil || cp.Action == nil {
		return
	}
	var v Values
	back := func() {}
	if cp.Action.Holds {
		var ok bool
		if v, back, ok = s.lend(id, cancel); !ok {
			return
		}
	}
	p := s.askPlan(ctx, hooks, cl, cp, v)
	back()
	s.mu.Lock()
	if it.Status != StatusPending {
		s.mu.Unlock()
		return
	}
	it.Plan = &Plan{Ready: true, Targets: p.Targets, Impact: p.Impact, DryRun: p.DryRun, DryRunExit: p.DryRunExit, DryRunNote: p.DryRunNote, Object: p.Object, what: p.What, state: p.State, of: p.Of}
	if p.Refused != "" {
		it.Status, it.Reason, it.Rule, it.Finished = StatusRefused, p.Refused, ruleDryRun, s.opts.Now()
	}
	s.changedLocked(it)
	s.mu.Unlock()
	if p.Refused != "" {
		s.record(ActionRefuse, it, cp.Requester, audit.OutcomeDenied, "rule="+quote(ruleDryRun)+" reason="+quote(p.Refused))
	}
}

// panicked logs a panic of a hook by its type: its text may hold a value.
func (s *Service) panicked(what string, it Item, r any) {
	s.opts.Logger.Error(what+" failed", "card", it.ID, "kind", it.Action.Kind, "panic", fmt.Sprintf("%T", r))
}

func (s *Service) askPlan(ctx context.Context, hooks ActionHooks, cl Cluster, it Item, v Values) (p ActionPlan) {
	defer func() {
		if r := recover(); r != nil {
			s.panicked("working out a card", it, r)
			p = ActionPlan{Refused: "Watson failed working out this card, so it cannot be approved. Ask for it again for a fresh card."}
		}
	}()
	if hooks.Plan == nil || hooks.Run == nil || hooks.State == nil || hooks.Stands == nil {
		return ActionPlan{Refused: "This console cannot run such a card."}
	}
	return hooks.Plan(ctx, cl, it, v)
}

// checkCard says why a card does not hold now, or "", as checkGuards does:
// ended tells that it cannot hold any more, for what it acts on changed or
// the person who asked may no longer; otherwise it could not be told, and
// the card waits, not approved.
func (s *Service) checkCard(ctx context.Context, hooks ActionHooks, cl Cluster, it Item, look Look) (why string, ended bool) {
	defer func() {
		if r := recover(); r != nil {
			s.panicked("checking a card", it, r)
			why, ended = "This card cannot be approved: Watson could not check what it acts on. Try again in a moment.", false
		}
	}()
	if hooks.State == nil || hooks.Stands == nil {
		return "This console cannot run such a card.", true
	}
	if it.Action.Holds {
		gone, err := hooks.Stands(ctx, cl, it, look)
		if gone != "" {
			return "The approval lapsed: " + gone, true
		}
		if err != nil {
			return fmt.Sprintf("This card cannot be approved: Watson could not check that %s may still ask for it (%v). Try again in a moment.", it.Requester.Name, err), false
		}
	}
	if it.Plan == nil || it.Plan.what == "" {
		return "", false
	}
	state, err := hooks.State(ctx, cl, it)
	var changed Changed
	switch {
	case errors.As(err, &changed):
		return "The approval lapsed: " + string(changed), true
	case err != nil:
		return fmt.Sprintf("This card cannot be approved: Watson could not check %s (%v). Try again in a moment.", it.Plan.what, err), false
	case state != it.Plan.state:
		return fmt.Sprintf("The approval lapsed: %s changed after this card appeared. Look at how it is now, and ask again for a fresh card.", it.Plan.what), true
	}
	return "", false
}

// approveCard approves a card of these kinds, whose rules hold, and runs
// it: it waits in no queue, so its values wait no longer than they must.
func (s *Service) approveCard(ctx context.Context, cl Cluster, who Who, it *Item, cp Item) (*Item, error) {
	s.mu.Lock()
	hooks := s.actions
	s.mu.Unlock()
	if why, ended := s.checkCard(ctx, hooks, cl, cp, LookDirectory); why != "" {
		if ended {
			s.mu.Lock()
			s.lapseLocked(it, why)
			s.mu.Unlock()
		}
		return it, fmt.Errorf("%w: %s", ErrState, why)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case it.Status != StatusPending:
		return it, fmt.Errorf("%w: %s", ErrState, decidedText(it))
	case s.opts.Now().After(it.Expires):
		// It ran out while it was checked.
		s.lapseLocked(it, lapsedText(it))
		return it, fmt.Errorf("%w: %s", ErrState, it.Reason)
	case s.draining:
		return it, fmt.Errorf("%w: the console is stopping", ErrState)
	}
	var v Values
	if it.Action.Holds {
		if v = s.takeLocked(it.ID); v == nil {
			s.lapseLocked(it, valuesLost+" "+valuesGone)
			return it, fmt.Errorf("%w: %s", ErrState, it.Reason)
		}
	}
	w := who
	it.Approver, it.Approved = &w, s.opts.Now()
	s.record(ActionApprove, it, who, audit.OutcomeOK, "requested_by="+quote(it.Requester.Name))
	rctx, cancel := context.WithCancel(context.Background())
	it.cancel = cancel
	it.Status, it.Started = StatusRunning, s.opts.Now()
	s.changedLocked(it)
	run := *it
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		defer cancel()
		s.runCard(rctx, hooks, cl, it, run, w, v)
	}()
	return it, nil
}

func (s *Service) runCard(ctx context.Context, hooks ActionHooks, cl Cluster, it *Item, cp Item, approver Who, v Values) {
	say := func(kind, text string) {
		if text != "" && slices.Contains([]string{"out", "err", "info"}, kind) {
			(&itemWriter{s: s, it: it}).push([]Line{{K: kind, T: text}})
		}
	}
	err := s.doRun(ctx, hooks, s.current(cl), cp, approver, v, say)
	var refusal *Refusal
	var changed Changed
	if err != nil && !errors.As(err, &refusal) && !errors.As(err, &changed) {
		say("err", err.Error())
	}
	s.mu.Lock()
	it.Finished, it.cancel = s.opts.Now(), nil
	action, outcome, who := ActionResult, audit.OutcomeOK, approver
	detail := "requested_by=" + quote(it.Requester.Name)
	switch {
	case refusal != nil:
		it.Status, it.Reason, it.Rule = StatusRefused, refusal.Message, refusal.Rule
		action, outcome = ActionRefuse, audit.OutcomeDenied
		detail += " rule=" + quote(refusal.Rule) + " reason=" + quote(refusal.Message)
	case changed != "":
		it.Status, it.Reason = StatusLapsed, string(changed)
		action, outcome = ActionLapse, audit.OutcomeDenied
		detail += " reason=" + quote(string(changed))
	case err != nil && ctx.Err() != nil:
		it.Status, it.Exit, it.Reason, outcome = StatusStopped, 1, "The console stopped it.", audit.OutcomeStopped
		if it.stoppedBy != nil {
			who = *it.stoppedBy
			it.Reason = "Stopped by " + who.Name + "."
		}
		detail += " reason=" + quote(it.Reason)
	case err != nil:
		it.Status, it.Exit, outcome = StatusFailed, 1, audit.OutcomeFailed
	default:
		it.Status, it.Exit = StatusDone, 0
	}
	detail += fmt.Sprintf(" exit=%d duration=%s", it.Exit, it.Finished.Sub(it.Started).Round(time.Millisecond))
	s.changedLocked(it)
	s.mu.Unlock()
	s.record(action, it, who, outcome, detail)
}

// doRun runs a card, and clears its values however that ends.
func (s *Service) doRun(ctx context.Context, hooks ActionHooks, cl Cluster, it Item, approver Who, v Values, say func(kind, text string)) (err error) {
	if v != nil {
		defer v.Clear()
	}
	defer func() {
		if r := recover(); r != nil {
			s.panicked("running a card", it, r)
			err = errors.New("Watson failed running this. Check what it changed before you ask again.")
		}
	}()
	if r := CardRefusal(it.Action.Kind, cl); r != nil {
		return r
	}
	return hooks.Run(ctx, cl, it, approver, v, say)
}

// watchCard looks at a waiting card of these kinds, between approvals: it
// ends one that does not hold any more.
func (s *Service) watchCard(ctx context.Context, cl Cluster, it *Item, cp Item) {
	s.mu.Lock()
	hooks, look := s.actions, LookSession
	if cp.Action.Holds {
		h, now := s.held[it.ID], s.opts.Now()
		switch {
		case h == nil:
			// Never approvable, so it does not wait.
			s.lapseLocked(it, valuesLost+" "+valuesGone)
			s.mu.Unlock()
			return
		case now.Sub(h.looked) >= lookEvery:
			h.looked, look = now, LookRights
		}
	}
	s.mu.Unlock()
	if why, ended := s.checkCard(ctx, hooks, cl, cp, look); ended {
		s.mu.Lock()
		s.lapseLocked(it, why)
		s.mu.Unlock()
	}
}

// sweepLocked drops what is held for a card that no longer waits. Nothing
// should be: each card that ends drops its own (changedLocked).
func (s *Service) sweepLocked() {
	for id := range s.held {
		if it := s.items[id]; it == nil || it.Status != StatusPending {
			s.dropLocked(id)
		}
	}
}
