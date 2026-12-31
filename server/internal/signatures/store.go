package signatures

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/db"
)

// Entry is a signature with what its page says of it.
type Entry struct {
	Signature Signature
	// Versions are its texts, oldest first: the last is the newest.
	Versions []Version
	// Backtests are those of its versions, the newest first.
	Backtests []Backtest
	// ClusterStates are whether it could be evaluated on each cluster at
	// the last look, and why not.
	ClusterStates []ClusterState
	// LastFired is when its newest firing still kept began; nil for none.
	LastFired *time.Time
	// MedianLead is the median warning of the followed firings of the
	// version in effect that are still kept, Leads how many those are
	// (decision 1: the counts outlive the sweep, the median does not).
	MedianLead time.Duration
	Leads      int
}

// Newest is its newest version.
func (e Entry) Newest() Version {
	if len(e.Versions) == 0 {
		return Version{}
	}
	return e.Versions[len(e.Versions)-1]
}

// InEffect is the version the watch evaluates, live_signature_version_id;
// false before it went to pilot or live.
func (e Entry) InEffect() (Version, bool) {
	return e.VersionByID(e.Signature.LiveVersionID)
}

// VersionByID is one of its versions.
func (e Entry) VersionByID(id string) (Version, bool) {
	if id == "" {
		return Version{}, false
	}
	for _, v := range e.Versions {
		if v.ID == id {
			return v, true
		}
	}
	return Version{}, false
}

// Scored is the version whose score its row shows: the one in effect, or
// else the newest.
func (e Entry) Scored() Version {
	if v, ok := e.InEffect(); ok {
		return v
	}
	return e.Newest()
}

// Backtest is a row of signature_backtests: a version's test replayed over
// one cluster's history, and its four numbers (MX-18).
type Backtest struct {
	ID        string
	VersionID string
	// VersionNumber is its version's number, read with it.
	VersionNumber int
	Cluster       string
	// State is one of the Backtest constants.
	State string
	// From and To are the span of the store's history it replayed.
	From, To     time.Time
	Fired        int
	DuringChange int
	Followed     int
	MedianLead   time.Duration
	// Error says why it failed, or how much history the store holds when
	// it holds too little.
	Error     string
	StartedAt time.Time
	EndedAt   *time.Time
	StartedBy string
}

// Finished says its numbers are there: done, or too little history.
func (b Backtest) Finished() bool { return b.State == BacktestDone || b.State == BacktestTooLittle }

// Firing is a firing of a pilot or live signature, as its page lists it:
// its row of signature_firings with what its row of alert_history says of
// where and when.
type Firing struct {
	AlertHistoryID string
	SignatureID    string
	VersionID      string
	VersionNumber  int
	// GroupID is the first firing of its warning, its own id for that one.
	GroupID string
	// Cluster, ObjectKind, Namespace and Name are its alert's object.
	Cluster    string
	ObjectKind string
	Namespace  string
	Name       string
	// Began is when it fired; Ended when its warning ended, nil while on.
	Began        time.Time
	Ended        *time.Time
	Pilot        bool
	Raised       bool
	Value        float64
	WorkloadKind string
	WorkloadName string
	Node         string
	DuringChange bool
	ChangeKind   string
	ChangeRef    string
	HoldsUntil   time.Time
	OutcomeDueAt time.Time
	EndedReason  string
	// Result is one of the Result constants; ResultPending until given.
	Result          string
	ResultAt        *time.Time
	OutcomeSeenKind string
	OutcomeSeenAt   *time.Time
	ActedRef        string
	CaseKey         string
}

// Channel is a notification channel, as a signature names it.
type Channel struct {
	ID   string
	Name string
	Kind string
	// EarlyWarnings says it is switched on for early warnings (decision 2).
	EarlyWarnings bool
}

// StateChange is one change of a signature's state.
type StateChange struct {
	From, To string
	Reason   string
	// VersionID is the version in effect after it: set when it goes to
	// pilot or live, "" to leave the one there.
	VersionID string
	At        time.Time
	By        string
}

// Store keeps the signatures (database.md, "Writing a domain's
// repository"): in the database (PG), or in memory for the tests
// (Memory). Both keep the same promises, tested by one set of tests. It is
// also the Repo and the Watchlist that Lestrade uses.
type Store interface {
	Repo
	Watchlist
	// List is every signature, by check name.
	List(ctx context.Context) ([]Entry, error)
	// Get is one; ErrNotFound when there is none.
	Get(ctx context.Context, id string) (Entry, error)
	// Create makes a signature with its first version, the channels by
	// name; a *CheckTakenError when another has its check name, an
	// *UnknownChannelError when a name is no channel's.
	Create(ctx context.Context, s Signature, v Version) (Entry, error)
	// AddVersion saves a new version of a signature, numbered after the
	// last, the channels by name as for Create.
	AddVersion(ctx context.Context, signatureID string, v Version) (Entry, error)
	// ChangeState changes a signature's state as decide says, given the
	// signature as it is, with no other change of it meanwhile. A version
	// in effect that is not the signature's own is refused.
	ChangeState(ctx context.Context, id string, decide func(Entry) (StateChange, error)) (Entry, StateChange, error)
	// ReviewScore records that a person looked at a signature's score and
	// kept it, with how many firings were not followed by then.
	ReviewScore(ctx context.Context, id string, at time.Time, by string, notFollowed int) (Entry, error)
	// StartBacktest records a backtest that has begun, and gives its id.
	StartBacktest(ctx context.Context, b Backtest) (Backtest, error)
	// EndBacktest records how a backtest ended: its state, numbers, error
	// and end.
	EndBacktest(ctx context.Context, b Backtest) error
	// Firings are a signature's firings still kept, the newest first, at
	// most limit.
	Firings(ctx context.Context, signatureID string, limit int) ([]Firing, error)
	// EnsureBuiltin makes a built-in signature with its first version in
	// effect, unless one has its check name already; true when it made it.
	EnsureBuiltin(ctx context.Context, s Signature, v Version) (bool, error)
	// Channels are the notification channels, in their order.
	Channels(ctx context.Context) ([]Channel, error)
	// Naming are the check names of the signatures in pilot or live whose
	// version in effect names a channel.
	Naming(ctx context.Context, channelID string) ([]string, error)
}

// ErrNotFound is a signature that is not there.
var ErrNotFound = errors.New("no such signature")

// ErrNoFiring is a result given to a firing that is not kept: one the
// history swept, or never recorded.
var ErrNoFiring = errors.New("no such firing")

// CheckTakenError is a check name another signature has.
type CheckTakenError struct {
	Check string
	// ID is the signature that has it.
	ID string
}

func (e *CheckTakenError) Error() string {
	return fmt.Sprintf("%s is a signature already: open it to edit it", e.Check)
}

// UnknownChannelError names what a version names that is no notification
// channel's name or id.
type UnknownChannelError struct{ Names []string }

func (e *UnknownChannelError) Error() string {
	return fmt.Sprintf("no notification channel is called %s (Settings › Notifications)", strings.Join(quoted(e.Names), " or "))
}

// AmbiguousChannelError is a name a version names that more than one
// notification channel has: channel names are not unique in Settings ›
// Notifications, so such a name is refused rather than guessed.
type AmbiguousChannelError struct {
	Name string
	// IDs are the channels that have it.
	IDs []string
}

func (e *AmbiguousChannelError) Error() string {
	return fmt.Sprintf("%d notification channels are called %q: name it by its id (%s)", len(e.IDs), e.Name, strings.Join(e.IDs, ", "))
}

func quoted(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = fmt.Sprintf("%q", n)
	}
	return out
}

// resolveChannels gives the ids of the channels a version names, by name
// or id, in the order named.
func resolveChannels(all []Channel, names []string) ([]string, error) {
	var ids, unknown []string
	for _, n := range names {
		id := ""
		for _, c := range all {
			if c.ID == n {
				id = c.ID
				break
			}
		}
		if id == "" {
			var match []string
			for _, c := range all {
				if strings.EqualFold(c.Name, n) {
					match = append(match, c.ID)
				}
			}
			if len(match) > 1 {
				return nil, &AmbiguousChannelError{Name: n, IDs: match}
			}
			if len(match) == 1 {
				id = match[0]
			}
		}
		if id == "" {
			unknown = append(unknown, n)
			continue
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(unknown) > 0 {
		return nil, &UnknownChannelError{Names: unknown}
	}
	return ids, nil
}

// countsWith adds a result to counts.
func countsWith(c Counts, result string) Counts {
	switch result {
	case ResultFollowed:
		c.Followed++
	case ResultPrevented:
		c.Prevented++
	case ResultNotFollowed:
		c.NotFollowed++
	case ResultDuringChange:
		c.DuringChange++
	}
	return c
}

// validResult says a firing's result is one a firing is given.
func validResult(r string) bool {
	return r == ResultFollowed || r == ResultPrevented || r == ResultNotFollowed || r == ResultDuringChange
}

// median is the middle of the durations, the mean of the two in the
// middle for an even count; 0 for none.
func median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// Memory keeps the signatures in memory, for the tests.
type Memory struct {
	mu        sync.Mutex
	sigs      map[string]Signature
	versions  map[string][]Version
	backtests []Backtest
	states    map[[2]string]ClusterState
	firings   []Firing
	channels  []Channel
}

// NewMemory keeps the signatures in memory.
func NewMemory() *Memory {
	return &Memory{sigs: map[string]Signature{}, versions: map[string][]Version{}, states: map[[2]string]ClusterState{}}
}

// SetChannels sets the notification channels the memory knows of.
func (m *Memory) SetChannels(cs []Channel) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.channels = slices.Clone(cs)
}

// AddFiring keeps a firing, as Lestrade records one in the database.
func (m *Memory) AddFiring(f Firing) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f.GroupID == "" {
		f.GroupID = f.AlertHistoryID
	}
	m.firings = append(m.firings, f)
}

func cloneVersion(v Version) Version {
	// The form's source is the signature's, never the version's.
	v.Origin, v.OriginCase = "", ""
	v.Outcomes, v.Checks, v.Channels = slices.Clone(v.Outcomes), slices.Clone(v.Checks), slices.Clone(v.Channels)
	if v.Likelihood != nil {
		n := *v.Likelihood
		v.Likelihood = &n
	}
	return v
}

// entry builds a signature's entry; m.mu is held.
func (m *Memory) entry(id string) Entry {
	e := Entry{Signature: m.sigs[id]}
	for _, v := range m.versions[id] {
		e.Versions = append(e.Versions, cloneVersion(v))
	}
	// The newest first: by when each started, then the later made.
	for i := len(m.backtests) - 1; i >= 0; i-- {
		b := m.backtests[i]
		for _, v := range e.Versions {
			if v.ID == b.VersionID {
				b.VersionNumber = v.Number
				e.Backtests = append(e.Backtests, b)
			}
		}
	}
	sort.SliceStable(e.Backtests, func(i, j int) bool { return e.Backtests[i].StartedAt.After(e.Backtests[j].StartedAt) })
	for k, s := range m.states {
		if k[0] == id {
			e.ClusterStates = append(e.ClusterStates, s)
		}
	}
	slices.SortFunc(e.ClusterStates, func(a, b ClusterState) int { return cmp.Compare(a.Cluster, b.Cluster) })
	var leads []time.Duration
	for _, f := range m.firings {
		if f.SignatureID != id {
			continue
		}
		if e.LastFired == nil || f.Began.After(*e.LastFired) {
			t := f.Began
			e.LastFired = &t
		}
		if f.VersionID == e.Signature.LiveVersionID && f.Result == ResultFollowed && f.OutcomeSeenAt != nil {
			leads = append(leads, f.OutcomeSeenAt.Sub(f.Began))
		}
	}
	e.MedianLead, e.Leads = median(leads), len(leads)
	return e
}

func (m *Memory) List(context.Context) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Entry{}
	for id := range m.sigs {
		out = append(out, m.entry(id))
	}
	slices.SortFunc(out, func(a, b Entry) int { return cmp.Compare(a.Signature.Check, b.Signature.Check) })
	return out, nil
}

func (m *Memory) Get(_ context.Context, id string) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sigs[id]; !ok {
		return Entry{}, ErrNotFound
	}
	return m.entry(id), nil
}

func (m *Memory) Create(_ context.Context, s Signature, v Version) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.sigs {
		if o.Check == s.Check {
			return Entry{}, &CheckTakenError{Check: s.Check, ID: o.ID}
		}
	}
	ids, err := resolveChannels(m.channels, v.Channels)
	if err != nil {
		return Entry{}, err
	}
	if s.ID == "" {
		s.ID = db.NewID()
	}
	v = cloneVersion(v)
	v.ID, v.SignatureID, v.Number, v.Channels, v.Counts, v.Check = db.NewID(), s.ID, 1, ids, Counts{}, s.Check
	m.sigs[s.ID] = s
	m.versions[s.ID] = []Version{v}
	return m.entry(s.ID), nil
}

func (m *Memory) AddVersion(_ context.Context, signatureID string, v Version) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sigs[signatureID]
	if !ok {
		return Entry{}, ErrNotFound
	}
	ids, err := resolveChannels(m.channels, v.Channels)
	if err != nil {
		return Entry{}, err
	}
	list := m.versions[signatureID]
	v = cloneVersion(v)
	v.ID, v.SignatureID, v.Number, v.Channels, v.Counts, v.Check = db.NewID(), signatureID, list[len(list)-1].Number+1, ids, Counts{}, s.Check
	m.versions[signatureID] = append(list, v)
	return m.entry(signatureID), nil
}

func (m *Memory) ChangeState(_ context.Context, id string, decide func(Entry) (StateChange, error)) (Entry, StateChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sigs[id]
	if !ok {
		return Entry{}, StateChange{}, ErrNotFound
	}
	e := m.entry(id)
	c, err := decide(e)
	if err != nil {
		return Entry{}, StateChange{}, err
	}
	if c.VersionID != "" {
		if _, ok := e.VersionByID(c.VersionID); !ok {
			return Entry{}, StateChange{}, fmt.Errorf("version %s is not one of %s's", c.VersionID, s.Check)
		}
		s.LiveVersionID = c.VersionID
	}
	s.State, s.StateChangedAt, s.StateChangedBy, s.StateReason = c.To, c.At, c.By, c.Reason
	m.sigs[id] = s
	return m.entry(id), c, nil
}

func (m *Memory) ReviewScore(_ context.Context, id string, at time.Time, by string, notFollowed int) (Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sigs[id]
	if !ok {
		return Entry{}, ErrNotFound
	}
	at = at.UTC()
	s.ReviewedAt, s.ReviewedBy, s.ReviewedNotFollowed = &at, by, notFollowed
	m.sigs[id] = s
	return m.entry(id), nil
}

func (m *Memory) StartBacktest(_ context.Context, b Backtest) (Backtest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b.ID, b.State, b.EndedAt = db.NewID(), BacktestRunning, nil
	m.backtests = append(m.backtests, b)
	return b, nil
}

func (m *Memory) EndBacktest(_ context.Context, b Backtest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.backtests {
		if m.backtests[i].ID == b.ID {
			o := m.backtests[i]
			o.State, o.Fired, o.DuringChange, o.Followed, o.MedianLead, o.Error, o.EndedAt = b.State, b.Fired, b.DuringChange, b.Followed, b.MedianLead.Truncate(time.Second), b.Error, b.EndedAt
			m.backtests[i] = o
			return nil
		}
	}
	return fmt.Errorf("no backtest %s", b.ID)
}

func (m *Memory) Firings(_ context.Context, signatureID string, limit int) ([]Firing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Firing{}
	for _, f := range m.firings {
		if f.SignatureID == signatureID {
			for _, v := range m.versions[signatureID] {
				if v.ID == f.VersionID {
					f.VersionNumber = v.Number
				}
			}
			out = append(out, f)
		}
	}
	slices.SortStableFunc(out, func(a, b Firing) int { return b.Began.Compare(a.Began) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Memory) EnsureBuiltin(_ context.Context, s Signature, v Version) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range m.sigs {
		if o.Check == s.Check {
			return false, nil
		}
	}
	if s.ID == "" {
		s.ID = db.NewID()
	}
	v = cloneVersion(v)
	v.ID, v.SignatureID, v.Number, v.Check, v.Channels = db.NewID(), s.ID, 1, s.Check, nil
	s.LiveVersionID = v.ID
	m.sigs[s.ID] = s
	m.versions[s.ID] = []Version{v}
	return true, nil
}

func (m *Memory) Channels(context.Context) ([]Channel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.channels), nil
}

func (m *Memory) Naming(_ context.Context, channelID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{}
	for id, s := range m.sigs {
		if s.State != StatePilot && s.State != StateLive {
			continue
		}
		if v, ok := m.entry(id).InEffect(); ok && slices.Contains(v.Channels, channelID) {
			out = append(out, s.Check)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (m *Memory) Watched(context.Context) ([]Watched, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Watched{}
	for id, s := range m.sigs {
		if s.State != StatePilot && s.State != StateLive {
			continue
		}
		if v, ok := m.entry(id).InEffect(); ok {
			out = append(out, Watched{Signature: s, Version: v})
		}
	}
	slices.SortFunc(out, func(a, b Watched) int { return cmp.Compare(a.Signature.Check, b.Signature.Check) })
	return out, nil
}

func (m *Memory) AddResult(_ context.Context, r FiringResult) error {
	if !validResult(r.Result) {
		return fmt.Errorf("%q is not a firing's result", r.Result)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.firings {
		f := &m.firings[i]
		if f.AlertHistoryID != r.AlertHistoryID {
			continue
		}
		if f.Result != ResultPending {
			return nil
		}
		at := r.At.UTC()
		f.Result, f.ResultAt, f.OutcomeSeenKind, f.ActedRef = r.Result, &at, r.OutcomeSeenKind, r.ActedRef
		if !r.OutcomeSeenAt.IsZero() {
			seen := r.OutcomeSeenAt.UTC()
			f.OutcomeSeenAt = &seen
		}
		list := m.versions[f.SignatureID]
		for j := range list {
			if list[j].ID == f.VersionID {
				list[j].Counts = countsWith(list[j].Counts, r.Result)
			}
		}
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNoFiring, r.AlertHistoryID)
}

func (m *Memory) SetClusterStates(_ context.Context, states []ClusterState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range states {
		if _, ok := m.sigs[s.SignatureID]; !ok {
			return fmt.Errorf("no signature %s", s.SignatureID)
		}
		s.CheckedAt = s.CheckedAt.UTC()
		m.states[[2]string{s.SignatureID, s.Cluster}] = s
	}
	return nil
}
