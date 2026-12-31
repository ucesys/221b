package watson

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"

	"github.com/ucesys/221b/server/internal/apps"
	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/credentials"
	"github.com/ucesys/221b/server/internal/kube"
)

// The commands of every cluster and person: reads run at once, changes
// wait on an approval card (P6-04) that shows the exact command, the
// objects it touches, a server-side dry run and its impact. An approval
// lapses after ten minutes, or when those objects change; it runs as the
// person who approved it (P6-05), behind a second person on production
// clusters when an administrator asks for that (P6-07), and every step is
// audited (P6-08).

// Statuses of a command.
const (
	StatusPending   = "pending"   // waiting for its card to be approved (or a read to be run)
	StatusQueued    = "queued"    // approved, waiting for the command before it
	StatusRunning   = "running"   // running
	StatusDone      = "done"      // finished with exit code 0
	StatusFailed    = "failed"    // finished with another exit code
	StatusStopped   = "stopped"   // stopped part way
	StatusLapsed    = "lapsed"    // its approval lapsed
	StatusDiscarded = "discarded" // discarded unrun
	StatusRefused   = "refused"   // refused by a rule, never run
)

// Audit actions.
const (
	ActionCommand = "watson.command"
	ActionApprove = "watson.approve"
	ActionRefuse  = "watson.refuse"
	ActionResult  = "watson.result"
	ActionLapse   = "watson.lapse"
	ActionDiscard = "watson.discard"
)

// Cluster is what Watson needs to know of a connection.
type Cluster struct {
	ID   string
	Name string
	// Env is production, staging, development or other.
	Env string
	// ReadOnly is a connection that may not change anything (P6-05), and
	// ReadOnlyHow says where that is set.
	ReadOnly    bool
	ReadOnlyHow string
	// Locked, when set, is why every change here is refused although the
	// connection allows them: the cluster's roles allow more than the ones
	// 221B ships, and rbac.enforce is strict (RB-36).
	Locked string
	// Config is the console's connection to it.
	Config *rest.Config
}

// Who is the person acting.
type Who struct {
	// Session is the browser session.
	Session string
	// Person is who the cluster sees; zero with sign-in off.
	Person kube.Person
	// User tells people apart for the two-person rule; empty with sign-in off.
	User string
	// Name is how the console shows them.
	Name string
	// Admin is a SuperAdmin, who alone approves a node shell (TB-32).
	Admin bool
	// ManageApps holds a role that manages Helm applications: --app reads
	// a record with the console's account, so the role is checked here,
	// and Options.AppAccess asks about the namespace.
	ManageApps bool
	// ViewOnly is a person whose roles change nothing (a Viewer or a
	// SuperViewer): a change they ask for or would approve is refused,
	// and they hold no standing approval (R2-04).
	ViewOnly bool
	Audit    audit.Who
	From     string
}

// Line is one line of output.
type Line struct {
	// K is out, err or info (Watson's own notes).
	K string `json:"k"`
	T string `json:"t"`
}

// Plan is what an approval card shows.
type Plan struct {
	// Ready is false while Watson is still working the card out.
	Ready bool `json:"ready"`
	// Targets name the objects the command acts on.
	Targets []string `json:"targets,omitempty"`
	// Impact says what the change does, one fact per line.
	Impact []string `json:"impact,omitempty"`
	// DryRun is the server's answer to the same command with
	// --dry-run=server, as the person who asked.
	DryRun     []Line `json:"dryRun,omitempty"`
	DryRunExit int    `json:"dryRunExit"`
	// DryRunNote says something about the dry run.
	DryRunNote string `json:"dryRunNote,omitempty"`
	// DryRunning is true while the dry run runs.
	DryRunning bool `json:"dryRunning,omitempty"`
	// Object is the YAML of what a session creates or patches (TB-36).
	Object string `json:"object,omitempty"`
	// Tone is "warn" for a deploy that removes values the release has,
	// "danger" for a change to the console's own release; Alert says the
	// latter before anything else (asked November 17, 2026).
	Tone  string `json:"tone,omitempty"`
	Alert string `json:"alert,omitempty"`
	// refusal says why the card may not be approved, or "".
	refusal string
	guards  []guard
	// pin is what an install or upgrade card showed, which its run holds to.
	pin *appPin
	// what, state and of are ActionPlan's, of a card of Watson's own kinds.
	what, state, of string
}

// SessionCard is what a toolbox session's card carries (TB-36): the tool,
// its request as the API received it, and once approved the session it
// opened. Watson does not run it: it plans it, waits for the approval and
// hands it to the toolbox.
type SessionCard struct {
	Tool    string `json:"tool"`
	Summary string `json:"summary"`
	// Request is the toolbox request, kept as the dialog sent it.
	Request any `json:"request"`
	// NeedsTwo needs a second person whatever the cluster (TB-32).
	NeedsTwo bool   `json:"needsTwo,omitempty"`
	Minutes  int    `json:"minutes,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// SessionID is the session the approval opened.
	SessionID string `json:"sessionId,omitempty"`
}

// Item is one command.
type Item struct {
	ID      string
	Cluster string
	cmd     *Command
	Line    string
	Change  bool
	// From says where it came from: typed, Sherlock, a button.
	From string
	// Why is the note its source gave, such as Sherlock's reason.
	Why       string
	Status    string
	Requester Who
	Created   time.Time
	Expires   time.Time
	Plan      *Plan
	Approver  *Who
	// Approved is when Approver approved it.
	Approved time.Time
	Started  time.Time
	Finished time.Time
	Exit     int
	// Lines is its output, as Sherlock and the agents may have it, and
	// shown the same as people see it; nil when it is Lines (owner-52).
	Lines []Line
	shown []Line
	bytes int
	cut   bool
	// Reason says why it lapsed, was refused or stopped.
	Reason string
	// Rule names the rule that refused it.
	Rule string
	// Rev counts its changes, for the streams.
	Rev int
	// Session is set on a toolbox session's card (Phase 9).
	Session *SessionCard
	// Action is set on a card of Watson's own kinds (owner-45). The values
	// such a card may hold are never on it (Service.held).
	Action *ActionCard
	cancel context.CancelFunc
	// stoppedBy is who pressed Stop on it; nil when the console stopped it.
	stoppedBy *Who
	// ended says the end hook heard of it (Phase 12).
	ended bool
}

// Options configure the service.
type Options struct {
	Audit  *audit.Log
	Logger *slog.Logger
	Now    func() time.Time
	// Lapse is how long an approval card stays valid (P6-04): 10 minutes.
	Lapse time.Duration
	// CheckEvery is how often pending cards check their objects.
	CheckEvery time.Duration
	// MaxOutput bounds one command's output, in bytes.
	MaxOutput int
	// Keep is how long finished commands stay.
	Keep time.Duration
	// MaxItems bounds the commands kept per session and cluster.
	MaxItems int
	// TwoPerson says whether changes on a cluster need a second person
	// (P6-07).
	TwoPerson func(c Cluster) bool
	// Run runs a command; tests replace it. Nil runs it for real.
	Run func(ctx context.Context, c *Command, t Target, out, errOut io.Writer, extra ...string) int
	// PlanSession works out a session card (TB-36): Kubernetes' dry run
	// or access review, as the person who asked. StartSession opens the
	// session once approved, as the person who asked (TB-37), and
	// returns its ID; an ID with an error is a card that opened it and
	// not all of the others it asked for.
	PlanSession  func(ctx context.Context, cl Cluster, it Item) *Plan
	StartSession func(cl Cluster, it Item, approver Who) (string, error)
	// Apps keeps the Helm applications (Phase 10); nil keeps none.
	Apps apps.Store
	// Repos are the chart repositories and OCI registries charts come
	// from besides git (Phase 12, wave 5, HR-07); nil is git alone.
	Repos *apps.Repos
	// Credentials are Administration › Credentials (0.12.1, CR-11): a git
	// source's credential; nil fetches without one.
	Credentials *credentials.Service
	// Reread reads a standing approval's holder again as the sign-in sees
	// them now; false means their session has ended or they may no longer
	// use the console. Nil keeps the holder as they were.
	Reread func(Who) (Who, bool)
	// AppAccess asks Kubernetes whether a person may manage applications
	// in a namespace, as them. Nil leaves --app to the role alone.
	AppAccess func(ctx context.Context, cl Cluster, who Who, ns string) (bool, error)
	// Self is the Helm release that runs this console; its cards say so,
	// and one that removes values from it is refused.
	Self apps.SelfRelease
	// ApproveAllMax is the longest standing approval a person may give on
	// a cluster (R2-04); nil or 0 offers none.
	ApproveAllMax func(c Cluster) time.Duration
	// LapseWaiting is how long a card waiting for a second person stays
	// valid (TB-38): 30 minutes.
	LapseWaiting time.Duration
	// Rules reads a cluster's rules as they are now (read-only, locked,
	// its name, environment and connection), for what runs after the
	// request that asked for it: a queued change when it starts, a card
	// approved under a standing approval. Nil keeps the cluster as the
	// request saw it.
	Rules func(id string) (Cluster, bool)
	// Leads says whether this replica leads: only then does a card hold
	// values. Nil always does.
	Leads func() bool
	// CardMinutes is how long a card that holds values is good for
	// (CardMinutesOption); nil is the default.
	CardMinutes func() int
}

// Service keeps the commands.
type Service struct {
	grants map[string]Grant
	opts   Options
	disc   Discovery

	mu     sync.Mutex
	items  map[string]*Item
	queues map[string]*runQueue
	subs   map[*Sub]struct{}
	// held is what the cards that wait hold, by card: in memory alone, and
	// in nothing that is copied, streamed, answered or saved.
	held    map[string]*heldValues
	actions ActionHooks
	// draining says the console is stopping: nothing more starts. workers
	// counts the goroutines that run the queues.
	draining bool
	workers  sync.WaitGroup
	// onEnd hears of each change that ends (Phase 12, SetOnEnd); onFinish
	// of every command that ends (wave 6f, AddOnFinish).
	onEnd    func(Item)
	onFinish []func(Item)
}

type runQueue struct {
	ids     []string
	running bool
}

// Sub is a stream's subscription: the IDs of items that changed.
type Sub struct {
	Cluster string
	C       chan string
}

// New starts the service.
func New(o Options) *Service {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Lapse <= 0 {
		o.Lapse = 10 * time.Minute
	}
	if o.LapseWaiting <= 0 {
		o.LapseWaiting = 30 * time.Minute
	}
	if o.CheckEvery <= 0 {
		o.CheckEvery = 3 * time.Second
	}
	if o.MaxOutput <= 0 {
		o.MaxOutput = 2 << 20
	}
	if o.Keep <= 0 {
		o.Keep = 12 * time.Hour
	}
	if o.MaxItems <= 0 {
		o.MaxItems = 200
	}
	if o.TwoPerson == nil {
		o.TwoPerson = func(Cluster) bool { return false }
	}
	if o.Run == nil {
		o.Run = Exec
	}
	return &Service{opts: o, items: map[string]*Item{}, queues: map[string]*runQueue{}, subs: map[*Sub]struct{}{}, held: map[string]*heldValues{}}
}

// Exec runs a parsed command against a target: kubectl or helm.
func Exec(ctx context.Context, c *Command, t Target, out, errOut io.Writer, extra ...string) int {
	if c.Tool == "helm" {
		if len(extra) > 0 {
			cp := *c
			cp.Flags = map[string][]string{}
			for k, v := range c.Flags {
				cp.Flags[k] = v
			}
			for _, e := range extra {
				name, value, _ := strings.Cut(strings.TrimPrefix(e, "--"), "=")
				cp.Flags[name] = []string{value}
			}
			c = &cp
		}
		return runHelm(ctx, c, t, out, errOut)
	}
	return runKubectl(ctx, c, t, out, errOut, extra...)
}

// Subscribe follows the changes of a cluster's commands; of every
// cluster's with "".
func (s *Service) Subscribe(cluster string) *Sub {
	sub := &Sub{Cluster: cluster, C: make(chan string, 256)}
	s.mu.Lock()
	s.subs[sub] = struct{}{}
	s.mu.Unlock()
	return sub
}

// Unsubscribe ends a subscription.
func (s *Service) Unsubscribe(sub *Sub) {
	s.mu.Lock()
	delete(s.subs, sub)
	s.mu.Unlock()
}

// changedLocked tells the streams an item changed.
func (s *Service) changedLocked(it *Item) {
	it.Rev++
	if !it.ended && finished(it.Status) {
		it.ended = true
		if s.dropLocked(it.ID) {
			// Whatever ended it, it runs no more: what it held is cleared.
			it.Reason = strings.TrimSpace(it.Reason + " " + valuesGone)
		}
		s.endedLocked(it)
	}
	for sub := range s.subs {
		if sub.Cluster != "" && sub.Cluster != it.Cluster {
			continue
		}
		select {
		case sub.C <- it.ID:
		default:
		}
	}
}

func newID() string {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Service) record(action string, it *Item, who Who, outcome, detail string) {
	if s.opts.Audit == nil {
		return
	}
	// The values of the command's parameters are hidden, their names kept
	// (DB-74): the record says which command ran with which parameters.
	d := "command=" + quote(MaskLine(it.Line))
	if detail != "" {
		d += " " + detail
	}
	s.opts.Audit.Record(audit.Event{Action: action, Who: who.Audit, Cluster: it.Cluster, Target: it.cmdName(), Detail: d, Outcome: outcome, From: who.From})
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

func (it *Item) cmdName() string {
	switch {
	case it.cmd != nil:
		return it.cmd.Name()
	case it.Action != nil:
		return it.Action.Kind
	}
	return "watson"
}

// Errors the API turns into answers.
var (
	ErrNotFound = errors.New("no such command")
	ErrNotYours = errors.New("that command is someone else's")
	ErrState    = errors.New("the command cannot do that now")
)

// Submit adds commands: a block may hold several, one per line, as
// Sherlock writes them. A read runs at once when run is set; a change
// gets an approval card.
func (s *Service) Submit(ctx context.Context, cl Cluster, who Who, text, from, why string, run bool) []*Item {
	lines := SplitCommands(text)
	if len(lines) == 0 {
		lines = []string{strings.TrimSpace(text)}
	}
	var out []*Item
	for i, line := range lines {
		if i == MaxCommands {
			// One request makes a bounded number of cards: each plans
			// against the cluster and holds memory until it ends.
			now := s.opts.Now()
			it := &Item{ID: newID(), Cluster: cl.ID, Line: fmt.Sprintf("(%d more commands)", len(lines)-i), From: from, Why: why, Requester: who, Created: now, Exit: -1,
				Status: StatusRefused, Rule: "too many", Reason: fmt.Sprintf("Watson takes at most %d commands at once; the other %d were not run. Send them again.", MaxCommands, len(lines)-i)}
			s.add(it)
			s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(it.Rule)+" reason="+quote(it.Reason))
			out = append(out, it)
			break
		}
		out = append(out, s.submitOne(ctx, cl, who, line, from, why, run))
	}
	return out
}

// MaxCommands bounds the commands one request sends.
const MaxCommands = 20

func (s *Service) submitOne(ctx context.Context, cl Cluster, who Who, line, from, why string, run bool) *Item {
	now := s.opts.Now()
	it := &Item{ID: newID(), Cluster: cl.ID, Line: strings.TrimSpace(line), From: from, Why: why, Requester: who, Created: now, Exit: -1}
	c, err := Parse(line)
	if err != nil {
		var r *Refusal
		it.Status, it.Reason, it.Rule = StatusRefused, err.Error(), "invalid"
		if errors.As(err, &r) {
			it.Rule = r.Rule
		}
		s.add(it)
		s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(it.Rule)+" reason="+quote(it.Reason))
		return it
	}
	if why := s.appRefusal(ctx, cl, who, c); why != "" {
		it.Status, it.Reason, it.Rule = StatusRefused, why, "apps"
		s.add(it)
		s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(it.Rule)+" reason="+quote(it.Reason))
		return it
	}
	it.cmd = c
	it.Line = c.Line
	// A change asked as a dry run changes nothing: it runs like a read.
	it.Change = c.Change && !c.DryRun()
	s.record(ActionCommand, it, who, audit.OutcomeOK, map[bool]string{true: "kind=change", false: "kind=read"}[it.Change]+" from="+quote(from))
	if it.Change {
		if r := s.refusalFor(cl, who, nil, false, false); r != nil {
			it.Status, it.Reason, it.Rule = StatusRefused, r.Message, r.Rule
			s.add(it)
			s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(r.Rule)+" reason="+quote(r.Message))
			return it
		}
		it.Status = StatusPending
		it.Expires = now.Add(s.opts.Lapse)
		it.Plan = &Plan{}
		s.add(it)
		go s.plan(cl, it.ID)
		return it
	}
	it.Status = StatusPending
	s.add(it)
	if run {
		s.mu.Lock()
		s.enqueueLocked(cl, it, who)
		s.mu.Unlock()
	}
	return it
}

// refusalFor checks the rules a change must pass (P6-05, P6-07); with an
// approver, whether that person may approve it. A session card (session)
// opens as the requester, with the requester's rights, so the second person
// who approves one is a SuperAdmin, never just anyone signed in (TB-07,
// TB-37): a Watson command runs as its approver, which bounds it; a
// session does not.
func (s *Service) refusalFor(cl Cluster, requester Who, approver *Who, session, needsTwo bool) *Refusal {
	if requester.ViewOnly || approver != nil && approver.ViewOnly {
		return refuse("read-only role", "Refused: only an Admin or a SuperAdmin changes anything. For every other role Watson runs the commands that read.")
	}
	if r := connRefusal(cl); r != nil {
		return r
	}
	if s.opts.TwoPerson(cl) {
		if requester.User == "" {
			return refuse("two people", "Refused: changes to %s need a second person's approval, and with sign-in off the console cannot tell people apart. Turn sign-in on, or an administrator can turn the two-person rule off in Settings.", cl.Name)
		}
		if approver != nil && approver.User == requester.User {
			return refuse("two people", "Someone other than %s must approve this change: %s is a production cluster, where an administrator requires a second person.", requester.Name, cl.Name)
		}
		if session && approver != nil && !approver.Admin {
			return refuse("two people", "Only a SuperAdmin approves a session: it opens as %s, with their rights, not as the person who approves it.", requester.Name)
		}
	}
	if needsTwo {
		if requester.User == "" {
			return refuse("two people", "Refused: a node shell needs a second person's approval on every cluster, and with sign-in off the console cannot tell people apart.")
		}
		if approver != nil && approver.User == requester.User {
			return refuse("two people", "Someone other than %s must approve this: a node shell needs a second person on every cluster (toolbox.nodeShell.approval).", requester.Name)
		}
		if approver != nil && !approver.Admin {
			return refuse("two people", "Only a SuperAdmin approves a node shell.")
		}
	}
	return nil
}

// connRefusal says why the connection takes no change: it is locked by
// the role check, or read-only (P6-05, RB-36).
func connRefusal(cl Cluster) *Refusal {
	if cl.Locked != "" {
		return refuse("roles", "Refused: %s", cl.Locked)
	}
	if cl.ReadOnly {
		how := cl.ReadOnlyHow
		if how == "" {
			how = "An administrator can allow changes in the connection's settings."
		}
		return refuse("read-only cluster", "Refused: %s is connected read-only, so Watson changes nothing there. %s", cl.Name, how)
	}
	return nil
}

// SetRules sets how a cluster's rules are read again: the API sets it once
// it is built, before any request.
func (s *Service) SetRules(f func(id string) (Cluster, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Rules = f
}

// current is a cluster with its rules as they are now: what a request saw
// can only be made stricter (read-only, locked), since the person's own
// part of it (an anonymous Viewer makes no change) does not change; the
// name, environment and connection are taken as they are now. It is
// called without the lock.
func (s *Service) current(cl Cluster) Cluster {
	s.mu.Lock()
	rules := s.opts.Rules
	s.mu.Unlock()
	if rules == nil {
		return cl
	}
	now, ok := rules(cl.ID)
	if !ok {
		return cl
	}
	if now.ReadOnly {
		cl.ReadOnly, cl.ReadOnlyHow = true, now.ReadOnlyHow
	}
	if now.Locked != "" {
		cl.Locked = now.Locked
	}
	if now.Name != "" {
		cl.Name = now.Name
	}
	if now.Env != "" {
		cl.Env = now.Env
	}
	if now.Config != nil {
		cl.Config = now.Config
	}
	return cl
}

// Refusal says why a change from this person could not run here at all
// (a locked or read-only cluster), or nil.
func (s *Service) Refusal(cl Cluster, who Who) *Refusal {
	return s.refusalFor(cl, who, nil, false, false)
}

// SetSessionHooks sets the toolbox's hooks for session cards: the API
// sets them once it is built, before any request.
func (s *Service) SetSessionHooks(plan func(ctx context.Context, cl Cluster, it Item) *Plan, start func(cl Cluster, it Item, approver Who) (string, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.PlanSession, s.opts.StartSession = plan, start
}

// SetAppAccess sets how a person's rights in a namespace are asked for
// --app: the API sets it once it is built, before any request.
func (s *Service) SetAppAccess(f func(ctx context.Context, cl Cluster, who Who, ns string) (bool, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.AppAccess = f
}

// SetReread sets how a standing approval's holder is read again: the API
// sets it once it is built, before any request.
func (s *Service) SetReread(f func(Who) (Who, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Reread = f
}

// A Grant is a person's standing approval on a cluster (R2-04): until
// it ends, every card they could approve is approved as it is ready,
// their own (the first approval) and, where a second person is needed,
// other people's.
type Grant struct {
	Who   Who
	Until time.Time
	// Given is when it was given: the settings' limit counts from then.
	Given time.Time
}

func grantKey(cluster, session string) string { return cluster + "\x00" + session }

// ErrGrant is a standing approval the settings do not allow.
var ErrGrant = errors.New("standing approval")

// ApproveAll gives a person's standing approval on a cluster for d, which
// the settings bound; it replaces the one they had.
func (s *Service) ApproveAll(cl Cluster, who Who, d time.Duration) (Grant, error) {
	max := time.Duration(0)
	if s.opts.ApproveAllMax != nil {
		max = s.opts.ApproveAllMax(cl)
	}
	switch {
	case max <= 0:
		return Grant{}, fmt.Errorf("%w: an administrator has not allowed standing approvals in Settings", ErrGrant)
	case cl.ReadOnly:
		return Grant{}, fmt.Errorf("%w: %s is connected read-only", ErrGrant, cl.Name)
	case who.Session == "":
		return Grant{}, fmt.Errorf("%w: no session", ErrGrant)
	case who.ViewOnly:
		return Grant{}, fmt.Errorf("%w: your roles change nothing on %s, so a change you approved would fail", ErrGrant, cl.Name)
	case d < time.Minute || d > max:
		return Grant{}, fmt.Errorf("%w: between 1 and %s", ErrGrant, minutes(max))
	}
	now := s.opts.Now()
	g := Grant{Who: who, Until: now.Add(d), Given: now}
	s.mu.Lock()
	if s.grants == nil {
		s.grants = map[string]Grant{}
	}
	s.grants[grantKey(cl.ID, who.Session)] = g
	ready := s.readyLocked(cl)
	s.mu.Unlock()
	if s.opts.Audit != nil {
		s.opts.Audit.Record(audit.Event{Time: s.opts.Now(), Action: ActionApproveAll, Who: who.Audit, From: who.From, Cluster: cl.ID, Outcome: audit.OutcomeOK, Detail: "until=" + g.Until.UTC().Format(time.RFC3339) + " minutes=" + strconv.Itoa(int(d/time.Minute))})
	}
	for _, id := range ready {
		go s.autoApprove(cl, id)
	}
	return g, nil
}

// Revoke ends a person's standing approval on a cluster.
func (s *Service) Revoke(cl Cluster, who Who) {
	s.mu.Lock()
	_, had := s.grants[grantKey(cl.ID, who.Session)]
	delete(s.grants, grantKey(cl.ID, who.Session))
	s.mu.Unlock()
	if had && s.opts.Audit != nil {
		s.opts.Audit.Record(audit.Event{Time: s.opts.Now(), Action: ActionApproveAll, Who: who.Audit, From: who.From, Cluster: cl.ID, Outcome: audit.OutcomeOK, Detail: "ended"})
	}
}

// Standing returns a person's standing approval on a cluster, if it holds.
func (s *Service) Standing(cl Cluster, who Who) (Grant, bool) {
	s.mu.Lock()
	g, ok := s.grants[grantKey(cl.ID, who.Session)]
	var ended []Grant
	if ok {
		g, ok = s.holdsLocked(cl, grantKey(cl.ID, who.Session), g, s.opts.Now(), &ended)
	}
	s.mu.Unlock()
	s.recordEnded(cl, ended)
	if !ok {
		return Grant{}, false
	}
	return g, true
}

// holdsLocked says whether a grant holds now under the settings as they
// are now (R2-04): standing approvals turned off end it, and a lower limit
// shortens it to that long from when it was given. A grant the settings
// end is removed and added to ended, for the audit log.
func (s *Service) holdsLocked(cl Cluster, key string, g Grant, now time.Time, ended *[]Grant) (Grant, bool) {
	max := time.Duration(0)
	if s.opts.ApproveAllMax != nil {
		max = s.opts.ApproveAllMax(cl)
	}
	if max <= 0 {
		delete(s.grants, key)
		*ended = append(*ended, g)
		return g, false
	}
	if g.Given.IsZero() {
		g.Given = now
	}
	if limit := g.Given.Add(max); limit.Before(g.Until) {
		g.Until = limit
		s.grants[key] = g
	}
	return g, g.Until.After(now)
}

// recordEnded audits the grants the settings ended.
func (s *Service) recordEnded(cl Cluster, ended []Grant) {
	if s.opts.Audit == nil {
		return
	}
	for _, g := range ended {
		s.opts.Audit.Record(audit.Event{Time: s.opts.Now(), Action: ActionApproveAll, Who: g.Who.Audit, From: g.Who.From, Cluster: cl.ID, Outcome: audit.OutcomeOK, Detail: "ended reason=\"standing approvals are off in Settings\""})
	}
}

// readyLocked lists the cluster's pending cards whose plan is ready.
func (s *Service) readyLocked(cl Cluster) []string {
	var out []string
	for id, it := range s.items {
		if it.Cluster == cl.ID && it.Status == StatusPending && it.Plan != nil && it.Plan.Ready {
			out = append(out, id)
		}
	}
	return out
}

// autoApprove approves a ready card under a standing approval: the
// requester's own, or, where a second person is needed, another holder's.
// Approve applies every rule a click would (P6-04, P6-07, TB-32).
func (s *Service) autoApprove(cl Cluster, id string) {
	defer s.recoverIn("approving a card under a standing approval")
	// The card was planned with the cluster its request saw; it is
	// approved under the rules as they are now (P6-05). On a read-only
	// connection nobody can give one (ApproveAll), and none given before
	// counts there: the cards it takes (readOnlyKinds) wait for a click.
	cl = s.current(cl)
	if cl.ReadOnly {
		return
	}
	s.mu.Lock()
	it := s.items[id]
	if it == nil || it.Status != StatusPending || it.Plan == nil || !it.Plan.Ready || !it.Change {
		s.mu.Unlock()
		return
	}
	now := s.opts.Now()
	var holders []Who
	var ended []Grant
	if g, ok := s.grants[grantKey(cl.ID, it.Requester.Session)]; ok {
		if g, ok = s.holdsLocked(cl, grantKey(cl.ID, it.Requester.Session), g, now, &ended); ok {
			holders = append(holders, g.Who)
		}
	}
	if s.needsTwo(cl, it) {
		holders = holders[:0]
		for k, g := range s.grants {
			if !strings.HasPrefix(k, cl.ID+"\x00") {
				continue
			}
			if g, ok := s.holdsLocked(cl, k, g, now, &ended); ok && g.Who.User != "" && g.Who.User != it.Requester.User {
				holders = append(holders, g.Who)
			}
		}
	}
	reread := s.opts.Reread
	s.mu.Unlock()
	s.recordEnded(cl, ended)
	if len(holders) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, w := range holders {
		if reread != nil {
			fresh, ok := reread(w)
			if !ok {
				s.Revoke(cl, w)
				continue
			}
			w = fresh
		}
		if w.ViewOnly {
			// Their roles change nothing any more: what they approve would
			// run as them and fail.
			s.Revoke(cl, w)
			continue
		}
		if _, err := s.Approve(ctx, cl, w, id); err == nil {
			return
		}
	}
}

// recoverIn logs a panic of a goroutine of the service instead of ending
// the process: a damaged record read for one card must not take the
// console down for everyone.
func (s *Service) recoverIn(what string) {
	if r := recover(); r != nil {
		s.opts.Logger.Error(what+" failed", "panic", fmt.Sprint(r))
	}
}

// ActionApproveAll is the audit action of a standing approval given or ended.
const ActionApproveAll = "watson.approveAll"

// needsTwo says whether an item waits for a second person.
func (s *Service) needsTwo(cl Cluster, it *Item) bool {
	return it.Change && (s.opts.TwoPerson(cl) || (it.Session != nil && it.Session.NeedsTwo))
}

// NeedsTwo says whether an item waits for a second person, for the API.
func (s *Service) NeedsTwo(cl Cluster, it *Item) bool { return s.needsTwo(cl, it) }

// SubmitSession adds a toolbox session's card (TB-36): it always waits for
// an approval, the requester's own on an ordinary cluster and a second
// person's where the two-person rule or the tool says so.
func (s *Service) SubmitSession(cl Cluster, who Who, card SessionCard, from string) *Item {
	now := s.opts.Now()
	c := card
	it := &Item{ID: newID(), Cluster: cl.ID, Line: "session: " + card.Summary, Change: true, From: from, Why: card.Reason, Requester: who, Created: now, Exit: -1, Session: &c}
	s.record(ActionCommand, it, who, audit.OutcomeOK, "kind=session tool="+quote(card.Tool)+" from="+quote(from))
	if r := s.refusalFor(cl, who, nil, true, card.NeedsTwo); r != nil {
		it.Status, it.Reason, it.Rule = StatusRefused, r.Message, r.Rule
		s.add(it)
		s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(r.Rule)+" reason="+quote(r.Message))
		return it
	}
	it.Status = StatusPending
	it.Expires = now.Add(s.opts.Lapse)
	if s.needsTwo(cl, it) {
		it.Expires = now.Add(s.opts.LapseWaiting)
	}
	it.Plan = &Plan{DryRunning: true}
	s.add(it)
	go s.planSession(cl, it.ID)
	return it
}

func (s *Service) planSession(cl Cluster, id string) {
	defer s.autoApprove(cl, id)
	s.mu.Lock()
	it := s.items[id]
	var cp Item
	if it != nil {
		cp = *it
	}
	s.mu.Unlock()
	if it == nil {
		return
	}
	p := &Plan{Ready: true}
	s.mu.Lock()
	plan := s.opts.PlanSession
	s.mu.Unlock()
	if plan != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		if got := plan(ctx, cl, cp); got != nil {
			p = got
		}
		cancel()
	}
	p.Ready = true
	s.mu.Lock()
	defer s.mu.Unlock()
	if it.Status == StatusPending {
		it.Plan = p
		s.changedLocked(it)
	}
}

// startSession opens an approved session and closes the card with its ID.
func (s *Service) startSession(cl Cluster, it *Item, approver Who) {
	var id string
	var err error
	s.mu.Lock()
	start := s.opts.StartSession
	cp := *it
	s.mu.Unlock()
	if start == nil {
		err = errors.New("the toolbox is not part of this console")
	} else {
		id, err = start(cl, cp, approver)
	}
	s.mu.Lock()
	it.Finished = s.opts.Now()
	outcome := audit.OutcomeOK
	detail := "session=" + quote(id)
	if id == "" && err != nil {
		it.Status, it.Exit, outcome = StatusFailed, 1, audit.OutcomeFailed
		it.addLine(Line{K: "err", T: err.Error()})
	} else {
		it.Status, it.Exit = StatusDone, 0
		it.Session.SessionID = id
		it.addLine(Line{K: "info", T: "Session " + id + " opened: it is a tab in the dock."})
		if err != nil {
			it.addLine(Line{K: "err", T: err.Error()})
			detail += " failed=" + quote(err.Error())
		}
	}
	s.changedLocked(it)
	s.mu.Unlock()
	s.record(ActionResult, it, approver, outcome, detail)
}

func (s *Service) add(it *Item) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addLocked(it)
}

func (s *Service) addLocked(it *Item) {
	if finished(it.Status) && it.Finished.IsZero() {
		// Refused as it came: it ended then, and is kept as long as others.
		it.Finished = it.Created
	}
	s.items[it.ID] = it
	s.trimLocked(it.Requester.Session, it.Cluster)
	s.changedLocked(it)
}

// trimLocked drops the oldest finished commands past the limit.
func (s *Service) trimLocked(session, cluster string) {
	var mine []*Item
	cutoff := s.opts.Now().Add(-s.opts.Keep)
	for _, it := range s.items {
		if it.Requester.Session == session && it.Cluster == cluster {
			mine = append(mine, it)
		}
		switch {
		case finished(it.Status) && !it.Finished.IsZero() && it.Finished.Before(cutoff):
			delete(s.items, it.ID)
		case it.Status == StatusPending && !it.Change && it.Created.Before(cutoff):
			// A read never run: nothing waits on it.
			delete(s.items, it.ID)
		}
	}
	if len(mine) <= s.opts.MaxItems {
		return
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].Created.Before(mine[j].Created) })
	for _, it := range mine[:len(mine)-s.opts.MaxItems] {
		if finished(it.Status) {
			delete(s.items, it.ID)
		}
	}
}

// Ended says whether the command has ended, run or not.
func (it Item) Ended() bool { return finished(it.Status) }

func finished(status string) bool {
	switch status {
	case StatusDone, StatusFailed, StatusStopped, StatusLapsed, StatusDiscarded, StatusRefused:
		return true
	}
	return false
}

// plan works out an approval card: the objects, what changes, and the
// server-side dry run as the person who asked.
func (s *Service) plan(cl Cluster, id string) {
	s.mu.Lock()
	it := s.items[id]
	s.mu.Unlock()
	if it == nil {
		return
	}
	// A card that cannot be worked out is never approved, and a panic
	// working it out must not end the console for everyone.
	defer func() {
		if r := recover(); r != nil {
			s.opts.Logger.Error("working out a card failed", "command", MaskLine(it.Line), "panic", fmt.Sprint(r))
			s.mu.Lock()
			if it.Status == StatusPending {
				it.Plan = &Plan{Ready: true, Impact: []string{fmt.Sprintf("Watson failed working out this card (%v): it cannot be approved. Send the command again for a fresh card.", r)},
					guards: []guard{unreadable("the objects this command acts on", fmt.Errorf("%v", r))}}
				s.changedLocked(it)
			}
			s.mu.Unlock()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := &Plan{pin: &appPin{}}
	// The card reads as the person who asked (ADR-51): it shows them
	// nothing their own access does not.
	asker := Target{Config: cl.Config, Person: it.Requester.Person, Cluster: cl.ID, Apps: s.opts.Apps, Repos: s.opts.Repos, Credentials: s.opts.Credentials, pin: p.pin}
	d, err := s.disc.For(cl.ID, cl.Config)
	var cs *clients
	if err == nil {
		asker.Discovery = d
		cs, err = clientsFor(ctx, asker)
	}
	if err == nil {
		p.Targets, p.guards, p.Impact = cardFor(ctx, cs, it.cmd, asker)
		p.Tone, p.Alert, p.refusal = s.cardAlert(cl.ID, it.cmd, p.pin)
	} else {
		p.Impact = []string{"Watson could not read the cluster to work out the impact: " + err.Error()}
		p.guards = []guard{unreadable("the objects this command acts on", err)}
	}
	// The impact shows while the dry run runs; approval waits for both.
	s.mu.Lock()
	if it.Status == StatusPending {
		early := *p
		early.DryRunning = true
		it.Plan = &early
		s.changedLocked(it)
	}
	s.mu.Unlock()
	// The same command with --dry-run=server, as the person who asked.
	var buf lineBuffer
	buf.max = 64 << 10
	extra := []string{"--dry-run=server"}
	if it.cmd.Name() == "kubectl drain" && !it.cmd.Has("timeout") {
		// A budget that allows no eviction would hold the dry run, as it
		// holds the drain: it gives up after a few retries.
		extra = append(extra, "--timeout=12s")
		p.DryRunNote = "The dry run gives up after 12 seconds; the drain itself waits as long as --timeout says."
	}
	p.DryRunExit = s.opts.Run(ctx, it.cmd, asker, buf.writer(&buf.out), buf.writer(&buf.err), extra...)
	p.DryRun = buf.lines()
	p.Ready = true
	s.mu.Lock()
	ready := it.Status == StatusPending
	if ready {
		it.Plan = p
		s.changedLocked(it)
	}
	s.mu.Unlock()
	if ready {
		s.autoApprove(cl, id)
	}
}

// view finds an item a person may see.
func (s *Service) itemLocked(id string) (*Item, error) {
	it := s.items[id]
	if it == nil {
		return nil, ErrNotFound
	}
	return it, nil
}

// Visible says whether a person sees a command on a cluster: their own,
// and, where two people are needed, everyone's changes waiting for
// approval; a session card waiting for its second person is shown to
// SuperAdmins, the only people who may approve it (TB-07), and a card of
// Watson's own kinds to those with the role to. A command is
// only ever seen, approved, stopped or discarded on the cluster it was
// planned for, so a card checked on one cluster never runs on another.
func (s *Service) Visible(it *Item, who Who, cl Cluster) bool {
	if it.Cluster != cl.ID {
		return false
	}
	if it.Requester.Session == who.Session {
		return true
	}
	if who.User != "" && it.Requester.User == who.User {
		return true
	}
	if it.Approver != nil && it.Approver.Session == who.Session {
		return true
	}
	return it.Change && it.Status == StatusPending && who.User != "" && !who.ViewOnly && s.needsTwo(cl, it) && (it.Session == nil || who.Admin) && roleRefusal(it.Action, who) == nil
}

// Approve approves a change (or runs a read): it checks the card still
// holds, then queues it to run as the approver.
func (s *Service) Approve(ctx context.Context, cl Cluster, who Who, id string) (*Item, error) {
	s.mu.Lock()
	it, err := s.itemLocked(id)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if !s.Visible(it, who, cl) {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	if it.Status != StatusPending {
		s.mu.Unlock()
		return it, fmt.Errorf("%w: %s", ErrState, decidedText(it))
	}
	if !it.Change {
		if it.Requester.Session != who.Session {
			s.mu.Unlock()
			return it, ErrNotYours
		}
		s.enqueueLocked(cl, it, who)
		s.mu.Unlock()
		return it, nil
	}
	if it.Plan == nil || !it.Plan.Ready {
		s.mu.Unlock()
		return it, fmt.Errorf("%w: Watson is still working out what it changes", ErrState)
	}
	if r := s.refusalOf(cl, it, &who); r != nil {
		s.mu.Unlock()
		s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(r.Rule)+" reason="+quote(r.Message))
		return it, r
	}
	if it.Plan.refusal != "" {
		r := refuse("own release", "%s", it.Plan.refusal)
		s.mu.Unlock()
		s.record(ActionRefuse, it, who, audit.OutcomeDenied, "rule="+quote(r.Rule)+" reason="+quote(r.Message))
		return it, r
	}
	if s.opts.Now().After(it.Expires) {
		s.lapseLocked(it, lapsedText(it))
		s.mu.Unlock()
		return it, fmt.Errorf("%w: %s", ErrState, it.Reason)
	}
	if it.Action != nil {
		cp := *it
		s.mu.Unlock()
		return s.approveCard(ctx, cl, who, it, cp)
	}
	guards := it.Plan.guards
	s.mu.Unlock()
	// The objects must be as the card showed them (P6-04). Objects that
	// cannot be read leave the card waiting, not approved.
	if why, changed := checkGuards(ctx, s.consoleClients(ctx, cl), guards); why != "" {
		if changed {
			s.mu.Lock()
			s.lapseLocked(it, why)
			s.mu.Unlock()
		}
		return it, fmt.Errorf("%w: %s", ErrState, why)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if it.Status != StatusPending {
		return it, fmt.Errorf("%w: %s", ErrState, decidedText(it))
	}
	w := who
	it.Approver, it.Approved = &w, s.opts.Now()
	s.record(ActionApprove, it, who, audit.OutcomeOK, "requested_by="+quote(it.Requester.Name))
	if it.Session != nil {
		it.Status, it.Started = StatusRunning, s.opts.Now()
		s.changedLocked(it)
		go s.startSession(cl, it, w)
		return it, nil
	}
	s.enqueueLocked(cl, it, who)
	return it, nil
}

// decidedText says why a card no longer waits: who approved it and when,
// for the second person who pressed Approve (Phase 12, IB-09).
func decidedText(it *Item) string {
	if it.Approver != nil && !it.Approved.IsZero() {
		name := it.Approver.Name
		if name == "" {
			name = "someone"
		}
		return fmt.Sprintf("already approved by %s at %s; it is %s", name, it.Approved.UTC().Format("2006-01-02 15:04:05 UTC"), it.Status)
	}
	return "it is " + it.Status
}

// lapsedText says a card's time is up, with how long it was good for: a
// card waiting for a second person is good for longer (TB-38).
func lapsedText(it *Item) string {
	if it.Action != nil {
		return fmt.Sprintf("The approval lapsed: this card was good for %s. Ask for it again for a fresh card.", minutes(it.Expires.Sub(it.Created)))
	}
	return fmt.Sprintf("The approval lapsed: this card was good for %s. Send the command again for a fresh card.", minutes(it.Expires.Sub(it.Created)))
}

func minutes(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return d.String()
}

func (s *Service) lapseLocked(it *Item, why string) {
	if it.Status != StatusPending {
		return
	}
	it.Status, it.Reason, it.Finished = StatusLapsed, why, s.opts.Now()
	s.changedLocked(it)
	go s.record(ActionLapse, it, it.Requester, audit.OutcomeDenied, "reason="+quote(why))
}

func (s *Service) consoleClients(ctx context.Context, cl Cluster) *clients {
	t := Target{Config: cl.Config}
	d, err := s.disc.For(cl.ID, cl.Config)
	if err != nil {
		return nil
	}
	t.Discovery = d
	cs, err := clientsFor(ctx, t)
	if err != nil {
		return nil
	}
	return cs
}

// Discard drops a command that has not run.
func (s *Service) Discard(cl Cluster, who Who, id string) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, err := s.itemLocked(id)
	if err != nil || !s.Visible(it, who, cl) {
		return nil, ErrNotFound
	}
	if it.Requester.Session != who.Session && (who.User == "" || it.Requester.User != who.User) {
		return it, ErrNotYours
	}
	if it.Status != StatusPending {
		return it, fmt.Errorf("%w: it is %s", ErrState, it.Status)
	}
	it.Status, it.Finished = StatusDiscarded, s.opts.Now()
	s.changedLocked(it)
	go s.record(ActionDiscard, it, who, audit.OutcomeOK, "")
	return it, nil
}

// Edit replaces a pending command's text: the old card goes, a new one
// takes its place.
func (s *Service) Edit(ctx context.Context, cl Cluster, who Who, id, line string) ([]*Item, error) {
	if cur := s.Get(id); cur != nil && cur.Session != nil {
		return nil, fmt.Errorf("%w: a session's card is changed in its dialog, not as text", ErrState)
	} else if cur != nil && cur.Action != nil {
		return nil, fmt.Errorf("%w: this card cannot be edited: discard it, and ask for the change again where you asked for it", ErrState)
	}
	it, err := s.Discard(cl, who, id)
	if err != nil {
		return nil, err
	}
	return s.Submit(ctx, cl, who, line, it.From, it.Why, false), nil
}

// Stop stops a running command, or a queued one before it starts.
func (s *Service) Stop(cl Cluster, who Who, id string) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, err := s.itemLocked(id)
	if err != nil || !s.Visible(it, who, cl) {
		return nil, ErrNotFound
	}
	switch it.Status {
	case StatusRunning:
		if it.cancel != nil {
			it.stoppedBy = &who
			it.cancel()
		}
	case StatusQueued:
		it.Status, it.Finished, it.Reason = StatusStopped, s.opts.Now(), "Stopped before it started."
		s.changedLocked(it)
		go s.record(ActionResult, it, who, audit.OutcomeStopped, "stopped before it started")
	default:
		return it, fmt.Errorf("%w: it is %s", ErrState, it.Status)
	}
	return it, nil
}

// Clear removes a person's finished commands on a cluster.
func (s *Service) Clear(cl Cluster, who Who) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, it := range s.items {
		mine := it.Requester.Session == who.Session || (who.User != "" && it.Requester.User == who.User)
		if it.Cluster == cl.ID && mine && finished(it.Status) {
			delete(s.items, id)
			for sub := range s.subs {
				if sub.Cluster == cl.ID {
					select {
					case sub.C <- id:
					default:
					}
				}
			}
		}
	}
}

// Items lists what a person sees on a cluster, oldest first.
func (s *Service) Items(cl Cluster, who Who) []*Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Item
	for _, it := range s.items {
		if it.Cluster == cl.ID && s.Visible(it, who, cl) {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// Listed is Items as copies made under the lock, for a reader outside
// the service: a queue's worker changes an item's status while it runs,
// and a reader of the items themselves would race with it.
func (s *Service) Listed(cl Cluster, who Who) []Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Item
	for _, it := range s.items {
		if it.Cluster == cl.ID && s.Visible(it, who, cl) {
			out = append(out, *it)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// Waiting are the ids of the commands that change something and wait for
// approval, on every cluster.
func (s *Service) Waiting() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, it := range s.items {
		if it.Change && it.Status == StatusPending {
			out = append(out, it.ID)
		}
	}
	sort.Strings(out)
	return out
}

// Get returns one item, or nil when it is gone.
func (s *Service) Get(id string) *Item {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.items[id]
}

// Snapshot copies an item under the lock, for a stream: lines from the
// given one on, as Sherlock and the agents may have them.
func (s *Service) Snapshot(id string, from int) (Item, []Line, bool) {
	return s.snapshot(id, from, false)
}

// SnapshotShown is Snapshot with the lines as people see them (owner-52).
// For one id the lines already given never change: what people see beyond
// Lines comes after them.
func (s *Service) SnapshotShown(id string, from int) (Item, []Line, bool) {
	return s.snapshot(id, from, true)
}

func (s *Service) snapshot(id string, from int, people bool) (Item, []Line, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it := s.items[id]
	if it == nil {
		return Item{}, nil, false
	}
	all := it.Lines
	if people && it.shown != nil {
		all = it.shown
	}
	cp := *it
	if it.Plan != nil {
		p := *it.Plan
		cp.Plan = &p
	}
	if it.Session != nil {
		sc := *it.Session
		cp.Session = &sc
	}
	if from < 0 || from > len(all) {
		from = len(all)
	}
	lines := append([]Line(nil), all[from:]...)
	cp.Lines, cp.shown = nil, nil
	return cp, lines, true
}

// LineCount is how many lines an item has.
func (s *Service) LineCount(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if it := s.items[id]; it != nil {
		return len(it.Lines)
	}
	return 0
}

// enqueueLocked queues a command behind the person's others on the
// cluster, so they run in order.
func (s *Service) enqueueLocked(cl Cluster, it *Item, runner Who) {
	key := it.Requester.Session + "\x00" + it.Cluster
	if it.Approver != nil {
		key = it.Approver.Session + "\x00" + it.Cluster
	}
	it.Status = StatusQueued
	if it.Approver == nil {
		w := runner
		it.Approver, it.Approved = &w, s.opts.Now()
	}
	if s.draining {
		s.stopQueuedLocked(it)
		go s.record(ActionResult, it, *it.Approver, audit.OutcomeStopped, "the console stopped before it started")
		return
	}
	q := s.queues[key]
	if q == nil {
		q = &runQueue{}
		s.queues[key] = q
	}
	s.changedLocked(it)
	q.ids = append(q.ids, it.ID)
	if !q.running {
		q.running = true
		s.workers.Add(1)
		go s.work(cl, key, q)
	}
}

// stopQueuedLocked ends a queued command the console will not run.
func (s *Service) stopQueuedLocked(it *Item) {
	it.Status, it.Finished, it.Reason = StatusStopped, s.opts.Now(), "The console stopped before it started."
	s.changedLocked(it)
}

// Drain stops the queues and waits for the running commands until ctx
// ends, for shutdown: a helm upgrade killed with the process can leave
// its release pending. What still runs then is stopped, and has settle
// more to end and record its result.
func (s *Service) Drain(ctx context.Context, settle time.Duration) {
	s.mu.Lock()
	s.draining = true
	s.mu.Unlock()
	s.DropValues("The console stopped, so this card is gone.")
	s.mu.Lock()
	var queued []*Item
	for _, it := range s.items {
		if it.Status == StatusQueued {
			s.stopQueuedLocked(it)
			queued = append(queued, it)
		}
	}
	s.mu.Unlock()
	for _, it := range queued {
		s.record(ActionResult, it, *it.Approver, audit.OutcomeStopped, "the console stopped before it started")
	}
	done := make(chan struct{})
	go func() {
		s.workers.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	s.mu.Lock()
	for _, it := range s.items {
		if it.Status == StatusRunning && it.cancel != nil {
			it.cancel()
		}
	}
	s.mu.Unlock()
	t := time.NewTimer(settle)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		s.opts.Logger.Warn("commands were still ending when the console stopped")
	}
}

func (s *Service) work(cl Cluster, key string, q *runQueue) {
	defer s.workers.Done()
	approvedOn := cl
	for {
		// Each change starts under the cluster's rules as they are then,
		// not as they were when the queue's first change was approved: a
		// connection made read-only or locked meanwhile runs none of them.
		cl := s.current(approvedOn)
		s.mu.Lock()
		if len(q.ids) == 0 {
			q.running = false
			delete(s.queues, key)
			s.mu.Unlock()
			return
		}
		id := q.ids[0]
		q.ids = q.ids[1:]
		it := s.items[id]
		if it == nil || it.Status != StatusQueued {
			s.mu.Unlock()
			continue
		}
		if r := connRefusal(cl); r != nil && it.Change {
			it.Status, it.Reason, it.Rule, it.Finished = StatusRefused, r.Message, r.Rule, s.opts.Now()
			s.changedLocked(it)
			go s.record(ActionRefuse, it, *it.Approver, audit.OutcomeDenied, "rule="+quote(r.Rule)+" reason="+quote(r.Message))
			s.mu.Unlock()
			continue
		}
		var guards []guard
		if it.Change && it.Plan != nil {
			guards = it.Plan.guards
		}
		if len(guards) > 0 {
			// A change that waited behind another, a drain held up by a
			// budget, say, must still find its objects as the card showed
			// them when it starts (P6-04).
			s.mu.Unlock()
			// Already approved, it has no one left to ask: objects that
			// cannot be read end it like objects that changed.
			why, _ := checkGuards(context.Background(), s.consoleClients(context.Background(), cl), guards)
			s.mu.Lock()
			if it.Status != StatusQueued {
				s.mu.Unlock()
				continue
			}
			if why != "" {
				it.Status, it.Reason, it.Finished = StatusLapsed, why, s.opts.Now()
				s.changedLocked(it)
				go s.record(ActionLapse, it, *it.Approver, audit.OutcomeDenied, "reason="+quote(why))
				s.mu.Unlock()
				continue
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		it.cancel = cancel
		it.Status, it.Started = StatusRunning, s.opts.Now()
		runner := *it.Approver
		s.changedLocked(it)
		s.mu.Unlock()
		s.execute(ctx, cl, it, runner)
		cancel()
	}
}

// RunLine runs one kubectl line for Automation (AT32): a Kubernetes script
// or a hook, as the identity given. Its approval is the script version's,
// so there is no card; the connection's limits still hold, and a dry run
// never changes anything.
func (s *Service) RunLine(ctx context.Context, cl Cluster, p kube.Person, line string, dryRun bool, out io.Writer) (int, error) {
	c, err := Parse(line)
	if err != nil {
		return 1, err
	}
	if c.Tool != "kubectl" {
		return 1, fmt.Errorf("a script runs kubectl lines only")
	}
	if c.Change && dryRun {
		// The dry run is added to the parsed command, not to the text: a
		// comment at the end of the line would swallow it there, and the
		// line would make the real change (asked November 24, 2026).
		asked := c.DryRun()
		c = asDryRun(c)
		if !c.DryRun() {
			return 1, fmt.Errorf("refused: Watson could not make %s a dry run, so it ran nothing", c.Name())
		}
		if !asked && c.Name() == "kubectl drain" && !c.Has("timeout") {
			// As a card's dry run: a budget that allows no eviction would
			// hold the dry run as it holds the drain.
			c.Flags["timeout"] = []string{"12s"}
			c.Args = append(c.Args, "--timeout=12s")
		}
	}
	if c.Change && !c.DryRun() {
		switch {
		case cl.ReadOnly:
			return 1, fmt.Errorf("this connection is read-only")
		case cl.Locked != "":
			return 1, fmt.Errorf("changes are refused here: %s", cl.Locked)
		}
	}
	d, err := s.disc.For(cl.ID, cl.Config)
	if err != nil {
		return 1, fmt.Errorf("cannot reach the cluster: %w", err)
	}
	return s.opts.Run(ctx, c, Target{Config: cl.Config, Person: p, Cluster: cl.ID, Discovery: d}, out, out), nil
}

// asDryRun is a change as a server-side dry run: a copy of the parsed
// command with --dry-run=server after its own arguments, which kubectl
// takes over an earlier --dry-run. A command that is a dry run already
// comes back as it is.
func asDryRun(c *Command) *Command {
	if c.DryRun() {
		return c
	}
	cp := *c
	cp.Flags = make(map[string][]string, len(c.Flags)+1)
	for k, v := range c.Flags {
		cp.Flags[k] = v
	}
	cp.Flags["dry-run"] = append(append([]string(nil), c.Flags["dry-run"]...), "server")
	cp.Args = append(append([]string(nil), c.Args...), "--dry-run=server")
	return &cp
}

// execute runs one command as the person who approved it.
func (s *Service) execute(ctx context.Context, cl Cluster, it *Item, runner Who) {
	t := Target{Config: cl.Config, Person: runner.Person, Cluster: cl.ID, Apps: s.opts.Apps, Repos: s.opts.Repos, Credentials: s.opts.Credentials}
	if it.Plan != nil {
		t.pin = it.Plan.pin
	}
	d, err := s.disc.For(cl.ID, cl.Config)
	code := 1
	out := &itemWriter{s: s, it: it, k: "out"}
	errOut := &itemWriter{s: s, it: it, k: "err"}
	if err != nil {
		fmt.Fprintf(errOut, "watson: cannot reach the cluster: %v\n", err)
	} else if why := s.appRefusal(ctx, cl, runner, it.cmd); why != "" {
		// Whoever runs it reads the record as much as whoever asked.
		fmt.Fprintf(errOut, "Error: %s\n", why)
	} else {
		t.Discovery = d
		if it.cmd != nil && it.cmd.Name() == "helm uninstall" {
			t.mayForget = s.mayManageApp(ctx, cl, runner, helmNamespace(it.cmd))
		}
		code = s.opts.Run(ctx, it.cmd, t, out, errOut)
	}
	out.flush()
	errOut.flush()
	s.mu.Lock()
	it.Exit, it.Finished, it.cancel = code, s.opts.Now(), nil
	outcome := audit.OutcomeOK
	who := runner
	switch {
	case ctx.Err() != nil:
		it.Status, it.Reason, outcome = StatusStopped, "The console stopped.", audit.OutcomeStopped
		if it.stoppedBy != nil {
			who = *it.stoppedBy
			it.Reason = "Stopped by " + who.Name + "."
		}
	case code == 0:
		it.Status = StatusDone
	default:
		it.Status, outcome = StatusFailed, audit.OutcomeFailed
	}
	if it.cut {
		it.addLine(Line{K: "info", T: fmt.Sprintf("# watson: output cut at %d MB", s.opts.MaxOutput>>20)})
	}
	s.changedLocked(it)
	s.mu.Unlock()
	s.record(ActionResult, it, who, outcome, fmt.Sprintf("exit=%d duration=%s", code, it.Finished.Sub(it.Started).Round(time.Millisecond)))
}

// itemWriter appends a command's output to it line by line.
type itemWriter struct {
	s       *Service
	it      *Item
	k       string
	partial []byte
}

func (w *itemWriter) Write(p []byte) (int, error) {
	w.partial = append(w.partial, p...)
	var lines []Line
	for {
		i := bytes.IndexByte(w.partial, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, Line{K: w.k, T: strings.TrimRight(string(w.partial[:i]), "\r")})
		w.partial = w.partial[i+1:]
	}
	if len(lines) > 0 {
		w.push(lines)
	}
	return len(p), nil
}

func (w *itemWriter) flush() {
	if len(w.partial) > 0 {
		w.push([]Line{{K: w.k, T: string(w.partial)}})
		w.partial = nil
	}
}

func (w *itemWriter) push(lines []Line) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	for _, l := range lines {
		if w.it.bytes+len(l.T) > w.s.opts.MaxOutput {
			w.it.cut = true
			break
		}
		w.it.bytes += len(l.T) + 1
		w.it.addLine(l)
	}
	w.s.changedLocked(w.it)
}

// writeBoth adds output that people see otherwise than everyone else
// (shownWriter): text goes to Lines, shown to what people see.
func (w *itemWriter) writeBoth(text, shown []byte) {
	w.flush()
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	it := w.it
	if it.shown == nil {
		it.shown = append(make([]Line, 0, len(it.Lines)), it.Lines...)
	}
	used, most := it.bytes, it.bytes
	for _, part := range []struct {
		to   *[]Line
		text []byte
	}{{&it.Lines, text}, {&it.shown, shown}} {
		n := used
		for l := range strings.Lines(string(part.text)) {
			l = strings.TrimRight(l, "\r\n")
			if n+len(l) > w.s.opts.MaxOutput {
				it.cut = true
				break
			}
			n += len(l) + 1
			*part.to = append(*part.to, Line{K: w.k, T: l})
		}
		most = max(most, n)
	}
	it.bytes = most
	w.s.changedLocked(it)
}

// addLine adds a line everyone sees.
func (it *Item) addLine(l Line) {
	it.Lines = append(it.Lines, l)
	if it.shown != nil {
		it.shown = append(it.shown, l)
	}
}

// lineBuffer collects output for a card's dry run, max bytes of it.
type lineBuffer struct {
	mu       sync.Mutex
	out, err bytes.Buffer
	max      int
	cut      bool
}

// writer writes to one of the buffers, up to the bound both share.
func (b *lineBuffer) writer(to *bytes.Buffer) io.Writer { return boundWriter{b: b, to: to} }

type boundWriter struct {
	b  *lineBuffer
	to *bytes.Buffer
}

func (w boundWriter) Write(p []byte) (int, error) {
	w.b.mu.Lock()
	defer w.b.mu.Unlock()
	room := w.b.max - w.b.out.Len() - w.b.err.Len()
	if w.b.max > 0 && len(p) > room {
		w.b.cut = true
		if room > 0 {
			w.to.Write(p[:room])
		}
		return len(p), nil
	}
	w.to.Write(p)
	return len(p), nil
}

func (b *lineBuffer) lines() []Line {
	var out []Line
	add := func(k string, buf *bytes.Buffer) {
		for _, l := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
			if l != "" {
				out = append(out, Line{K: k, T: l})
			}
		}
	}
	add("out", &b.out)
	add("err", &b.err)
	if b.cut {
		out = append(out, Line{K: "info", T: fmt.Sprintf("# watson: the dry run's output was cut at %d KB", b.max>>10)})
	}
	if len(out) > 200 {
		n := len(out)
		out = append(out[:200], Line{K: "info", T: fmt.Sprintf("# … and %d more lines", n-200)})
	}
	return out
}

// Watch lapses pending cards whose time is up or whose objects changed,
// until ctx ends.
func (s *Service) Watch(ctx context.Context, clusterOf func(id string) (Cluster, bool)) {
	t := time.NewTicker(s.opts.CheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		now := s.opts.Now()
		type check struct {
			it     *Item
			guards []guard
			// card is a copy of a card of Watson's own kinds.
			card *Item
		}
		var checks []check
		s.sweepLocked()
		for _, it := range s.items {
			if it.Status != StatusPending || !it.Change {
				continue
			}
			if now.After(it.Expires) {
				s.lapseLocked(it, lapsedText(it))
				continue
			}
			switch {
			case it.Action != nil:
				cp := *it
				if cp.Plan != nil && !cp.Plan.Ready {
					// Worked out still: the person is looked at all the same.
					cp.Plan = nil
				}
				checks = append(checks, check{it: it, card: &cp})
			case it.Plan != nil && it.Plan.Ready && len(it.Plan.guards) > 0:
				checks = append(checks, check{it: it, guards: it.Plan.guards})
			}
		}
		s.mu.Unlock()
		for _, c := range checks {
			cl, ok := clusterOf(c.it.Cluster)
			if !ok && c.card == nil {
				continue
			}
			if !ok {
				// Who asked is looked at wherever the cluster went.
				cl = Cluster{ID: c.it.Cluster}
			}
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			if c.card != nil {
				s.watchCard(cctx, cl, c.it, *c.card)
				cancel()
				continue
			}
			why, changed := checkGuards(cctx, s.consoleClients(cctx, cl), c.guards)
			cancel()
			if changed {
				s.mu.Lock()
				s.lapseLocked(c.it, why)
				s.mu.Unlock()
			}
		}
	}
}
