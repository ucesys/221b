// Package settings keeps the console's shared settings: the ones every open
// browser follows, such as the refresh rate. They are kept on the server,
// in a ConfigMap when it runs in a cluster, so that one setting governs one
// read of the cluster however many browsers are open.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/acks"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/fleets"
	"github.com/ucesys/221b/server/internal/kv"
	"github.com/ucesys/221b/server/internal/sherlock"
)

// Settings is what the Settings dialog changes for everyone.
type Settings struct {
	// RefreshSeconds is how often the server reads what it does not watch
	// (CPU and memory in use), rebuilds the rows that changed and sends every
	// browser the same update at the same moment.
	RefreshSeconds int `json:"refreshSeconds"`
	// TimeFormat is how every console shows dates and times, each in its
	// browser's time zone; nil is the default, 2026-05-03 1:34pm PDT.
	TimeFormat *TimeFormat `json:"timeFormat,omitempty"`
	// Fleets are each cluster's fleets (P4-01), by the cluster's
	// connection id.
	Fleets map[string][]fleets.Fleet `json:"fleets,omitempty"`
	// Acks are each cluster's acknowledged alerts, by the cluster's
	// connection id.
	Acks map[string][]acks.Ack `json:"acks,omitempty"`
	// Sherlock is how Sherlock answers (P5-05); nil is the defaults, with
	// Sherlock off everywhere.
	Sherlock *Sherlock `json:"sherlock,omitempty"`
	// Watson is how Watson approves changes (Phase 6); nil is the
	// defaults.
	Watson *Watson `json:"watson,omitempty"`
	// PendingGraceSeconds is how long a pod may wait, pending or running
	// but not ready, before it raises an alert; nil is
	// DefaultPendingGrace.
	PendingGraceSeconds *int `json:"pendingGraceSeconds,omitempty"`
	// AlertBanners says whether every tab but Alerts shows what the Alerts
	// tab has in banners at the top; nil is false (off by default since 0.13,
	// the owner, November 22, 2026). Off, the Alerts tab's name still turns
	// red or amber (asked at the second Toolbox review).
	AlertBanners *bool `json:"alertBanners,omitempty"`
	// FleetsPage says whether the Fleets tab shows; nil is true. Off, the
	// Nodes tab's fleet list is where fleets are made and kept (Phase 10.1
	// review, R2-03).
	FleetsPage *bool `json:"fleetsPage,omitempty"`
	// ImageChecks says whether the leader asks the registries of the
	// images Helm releases run for newer ones (HA-23); nil is true. Off,
	// no registry is asked and the Helm tab shows no notice.
	ImageChecks *bool `json:"imageChecks,omitempty"`
	// HideCosts hides every dollar amount from the console's pages for
	// everyone, but the budgets where they are set (Phase 12, wave 6c,
	// CF-40): a SuperAdmin's switch, Administration › AI › Agents › Show costs. The
	// budgets are kept all the same. A State says it as showCosts.
	HideCosts bool `json:"hideCosts,omitempty"`
	// StarPrompt was 0.13.2's switch, whether its dialog asked the
	// installers to star 221B on GitHub (CU-21). Since 0.14.0 every
	// SuperAdmin is asked in a banner until they say never, each for
	// themselves: the value is ignored and never written, kept as it was
	// stored for a rollback to 0.13.2, and neither the settings API nor
	// the browsers see it (State.MarshalJSON).
	StarPrompt *bool `json:"starPrompt,omitempty"`
}

// ShowsCosts says whether the pages show what AI costs (CF-40).
func (s Settings) ShowsCosts() bool { return !s.HideCosts }

// ShowsFleets says whether the Fleets tab shows.
func (s Settings) ShowsFleets() bool { return s.FleetsPage == nil || *s.FleetsPage }

// ChecksImages says whether newer images are looked for (HA-23).
func (s Settings) ChecksImages() bool { return s.ImageChecks == nil || *s.ImageChecks }

// DefaultPendingGrace gives a pod time to pull its image and start before
// it is an alert (asked at the Toolbox review).
const DefaultPendingGrace = 2 * time.Minute

// MaxPendingGrace keeps a stuck pod from going unnoticed for long.
const MaxPendingGrace = time.Hour

// PendingGrace returns the grace period in force.
func (s Settings) PendingGrace() time.Duration {
	if s.PendingGraceSeconds == nil {
		return DefaultPendingGrace
	}
	return time.Duration(*s.PendingGraceSeconds) * time.Second
}

// TimeFormat is how dates and times read in every console.
type TimeFormat struct {
	// Date is iso (2026-05-03), us (05/03/2026), eu (03/05/2026) or long
	// (May 3, 2026).
	Date string `json:"date"`
	// Clock is 12h (1:34pm) or 24h (13:34).
	Clock string `json:"clock"`
}

// Validate reports what is wrong with the time format.
func (t TimeFormat) Validate() error {
	switch t.Date {
	case "iso", "us", "eu", "long":
	default:
		return fmt.Errorf("the date format must be iso, us, eu or long")
	}
	switch t.Clock {
	case "12h", "24h":
	default:
		return fmt.Errorf("the clock must be 12h or 24h")
	}
	return nil
}

// Watson is what an administrator chooses for Watson.
type Watson struct {
	// TwoPerson requires a second person to approve every change on a
	// cluster tagged production (P6-07).
	TwoPerson bool `json:"twoPerson"`
	// ApproveAllMinutes is the longest standing approval a person may
	// give Watson: for that long, every card they could approve is
	// approved as it is ready (R2-04). 0 offers none.
	ApproveAllMinutes int `json:"approveAllMinutes,omitempty"`
	// WaitingRunMinutes is how long an Automation run whose own values
	// wait for approval may wait: after that it expires and is asked for
	// again (FU-05a). 0 is DefaultWaitingRunMinutes.
	WaitingRunMinutes int `json:"waitingRunMinutes,omitempty"`
}

// MaxApproveAll bounds a standing approval.
const MaxApproveAll = 240

// How long a run may wait for approval: an hour unless set, 5 minutes to
// 7 days.
const (
	DefaultWaitingRunMinutes = 60
	MinWaitingRunMinutes     = 5
	MaxWaitingRunMinutes     = 7 * 24 * 60
)

// Validate reports what is wrong with Watson's settings.
func (w Watson) Validate() error {
	if w.ApproveAllMinutes < 0 || w.ApproveAllMinutes > MaxApproveAll {
		return fmt.Errorf("approveAllMinutes must be between 0 and %d", MaxApproveAll)
	}
	if w.WaitingRunMinutes != 0 && (w.WaitingRunMinutes < MinWaitingRunMinutes || w.WaitingRunMinutes > MaxWaitingRunMinutes) {
		return fmt.Errorf("a run waits for approval 5 minutes to 7 days (waitingRunMinutes %d to %d)", MinWaitingRunMinutes, MaxWaitingRunMinutes)
	}
	return nil
}

// WaitingRunFor is how long a run may wait for approval.
func (w Watson) WaitingRunFor() time.Duration {
	if w.WaitingRunMinutes == 0 {
		return DefaultWaitingRunMinutes * time.Minute
	}
	return time.Duration(w.WaitingRunMinutes) * time.Minute
}

// WatsonOrDefault returns the Watson settings in force.
func (s Settings) WatsonOrDefault() Watson {
	if s.Watson == nil {
		return Watson{}
	}
	return *s.Watson
}

// Sherlock is what an administrator chooses for Sherlock. The API key is
// not here: it is kept in a Secret and never sent to a browser.
type Sherlock struct {
	// Clusters turns Sherlock on per cluster, by connection id.
	Clusters map[string]bool `json:"clusters,omitempty"`
	// Model is the Claude model it uses.
	Model string `json:"model"`
	// DailyUSD and MonthlyUSD cap what it may spend, in US dollars; 0 is
	// no cap.
	DailyUSD   float64 `json:"dailyUSD"`
	MonthlyUSD float64 `json:"monthlyUSD"`
	// ViewControl lets Sherlock change the asking person's view (P6U-14);
	// nil is on.
	ViewControl *bool `json:"viewControl,omitempty"`
	// Provider is the model's API and how to reach it (Phase 6 review); nil
	// is the Claude API at the chart's sherlock.apiURL.
	Provider *sherlock.Provider `json:"provider,omitempty"`
	// PriceIn and PriceOut are the model's prices in US dollars per million
	// tokens, for the spending caps, when it is not a listed Claude model;
	// 0 counts it at the highest listed price.
	PriceIn  float64 `json:"priceIn,omitempty"`
	PriceOut float64 `json:"priceOut,omitempty"`
	// Notes are what the administrators tell Sherlock about their
	// infrastructure, added to its instructions for every cluster (R2-05).
	Notes string `json:"notes,omitempty"`
	// Instructions replace Sherlock's built-in instructions (the block
	// before the cluster's) when set; "" is the built-in text.
	Instructions string `json:"instructions,omitempty"`
}

// MaxInstructions bounds the instructions.
const MaxInstructions = 64 << 10

// MaxNotes bounds the notes; the prompt is cached, so they are not free.
const MaxNotes = 16 << 10

// ChangesView says whether Sherlock may change the asking person's view.
func (s Sherlock) ChangesView() bool { return s.ViewControl == nil || *s.ViewControl }

// DefaultSherlock is a fresh installation's: off, with caps in place.
var DefaultSherlock = Sherlock{Model: "claude-opus-5-5", DailyUSD: 20, MonthlyUSD: 200}

// SherlockOrDefault returns the Sherlock settings in force.
func (s Settings) SherlockOrDefault() Sherlock {
	if s.Sherlock == nil {
		return DefaultSherlock
	}
	return *s.Sherlock
}

// modelRE takes the model names of the providers Sherlock speaks: Claude's,
// OpenAI's and Azure deployments', Bedrock's ids and inference profiles
// (us.anthropic.claude-…-v1:0) and Vertex's publisher/model.
var modelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:@_/+-]{0,127}$`)

// MaxCapUSD bounds a cap, so a typo does not remove it in effect.
const MaxCapUSD = 100_000

// Validate reports what is wrong with the Sherlock settings.
func (s Sherlock) Validate() error {
	if !modelRE.MatchString(s.Model) {
		return fmt.Errorf("%q is not a model name", s.Model)
	}
	for _, v := range []float64{s.DailyUSD, s.MonthlyUSD} {
		if v < 0 || v > MaxCapUSD || math.IsNaN(v) {
			return fmt.Errorf("a spending cap must be between $0 (no cap) and $%d", MaxCapUSD)
		}
	}
	if s.DailyUSD > 0 && s.MonthlyUSD > 0 && s.DailyUSD > s.MonthlyUSD {
		return fmt.Errorf("the daily cap is above the monthly cap")
	}
	for _, v := range []float64{s.PriceIn, s.PriceOut} {
		if v < 0 || v > 10_000 || math.IsNaN(v) {
			return fmt.Errorf("a price must be between $0 and $10,000 per million tokens")
		}
	}
	if s.Provider != nil {
		if err := s.Provider.Validate(); err != nil {
			return err
		}
	}
	if len(s.Clusters) > 1000 {
		return fmt.Errorf("too many clusters")
	}
	if len(s.Notes) > MaxNotes {
		return fmt.Errorf("the notes have at most %d characters", MaxNotes)
	}
	if len(s.Instructions) > MaxInstructions {
		return fmt.Errorf("the instructions have at most %d characters", MaxInstructions)
	}
	return nil
}

// Refresh limits: a second keeps the server from spinning; ten minutes keeps
// a console from looking current when it is not.
const (
	MinRefresh = 1 * time.Second
	MaxRefresh = 10 * time.Minute
)

// Default is what a fresh installation uses: every change in the cluster
// shows within 5 seconds (X-07), with time to spare.
var Default = Settings{RefreshSeconds: 3}

// Refresh returns the refresh interval as a duration.
func (s Settings) Refresh() time.Duration { return time.Duration(s.RefreshSeconds) * time.Second }

// Validate reports what is wrong with the settings.
func (s Settings) Validate() error {
	if r := s.Refresh(); r < MinRefresh || r > MaxRefresh {
		return fmt.Errorf("refreshSeconds must be between %d and %d", int(MinRefresh/time.Second), int(MaxRefresh/time.Second))
	}
	for cluster, list := range s.Fleets {
		if err := fleets.Validate(list); err != nil {
			return fmt.Errorf("the fleets of %s: %w", cluster, err)
		}
	}
	for cluster, list := range s.Acks {
		if err := acks.Validate(list); err != nil {
			return fmt.Errorf("the acknowledged alerts of %s: %w", cluster, err)
		}
	}
	if s.Sherlock != nil {
		if err := s.Sherlock.Validate(); err != nil {
			return fmt.Errorf("Sherlock: %w", err)
		}
	}
	if s.Watson != nil {
		if err := s.Watson.Validate(); err != nil {
			return fmt.Errorf("Watson: %w", err)
		}
	}
	if g := s.PendingGrace(); g < 0 || g > MaxPendingGrace {
		return fmt.Errorf("pendingGraceSeconds must be between 0 and %d", int(MaxPendingGrace/time.Second))
	}
	if s.TimeFormat != nil {
		if err := s.TimeFormat.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Equal says whether two settings are the same.
func (s Settings) Equal(o Settings) bool { return reflect.DeepEqual(s, o) }

// ErrNotFound is what a Storage returns when nothing has been saved yet.
var ErrNotFound = errors.New("no settings saved")

// ErrConflict is what a Storage returns when the settings changed since
// the version a save was based on: another replica saved first.
var ErrConflict = kv.ErrConflict

// ErrNewer refuses a change to settings a newer 221B saved, whose fields
// this one does not know (P7-03).
var ErrNewer = errors.New("the settings were saved by a newer 221B; upgrade this one")

// Storage keeps the settings between restarts, and shares them between
// replicas (P7-02): every value carries a version, and a save is made only
// over the version it was based on.
type Storage interface {
	// Load returns the saved settings as JSON and the storage's version,
	// or ErrNotFound (with the version, so a first save is conditional too).
	Load(ctx context.Context) ([]byte, string, error)
	// Save writes the settings when the storage is still at version ("" saves
	// over whatever it holds) and returns the new version; ErrConflict when
	// another writer came first.
	Save(ctx context.Context, b []byte, version string) (string, error)
	// Kind names the storage for the browser: "database" (the console's,
	// DB-69), "configmap" or "memory" (tests).
	Kind() string
}

// Memory keeps settings until the server restarts: the laptop and
// simulator modes.
type Memory struct {
	mu      sync.Mutex
	b       []byte
	version int
}

func (m *Memory) Load(context.Context) ([]byte, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := strconv.Itoa(m.version)
	if m.b == nil {
		return nil, v, ErrNotFound
	}
	return append([]byte(nil), m.b...), v, nil
}

func (m *Memory) Save(_ context.Context, b []byte, version string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if version != "" && version != strconv.Itoa(m.version) {
		return "", ErrConflict
	}
	m.b = append([]byte(nil), b...)
	m.version++
	return strconv.Itoa(m.version), nil
}

func (m *Memory) Kind() string { return "memory" }

// State is the settings as the browser receives them: the values, where
// they are kept and when they were last changed.
type State struct {
	Settings
	// Storage is "configmap" when the settings survive a restart and are
	// shared by every replica, "memory" when they last until a restart.
	Storage string `json:"storage"`
	// ChangedAt is when the settings were last saved, if known.
	ChangedAt *time.Time `json:"changedAt,omitempty"`
}

// MarshalJSON says showCosts besides the settings, always, so that every
// page that reads the settings reads it (CF-40), and leaves out 0.13.2's
// star switch, which is no setting any more (CU-21).
func (s State) MarshalJSON() ([]byte, error) {
	type plain State
	p := plain(s)
	p.StarPrompt = nil
	return json.Marshal(struct {
		plain
		ShowCosts bool `json:"showCosts"`
	}{p, s.ShowsCosts()})
}

// ForAnyone is the settings without what belongs to a cluster or to the
// administrators: the part that every signed-in person may have.
// Acknowledgements reach a browser on the alert rows it may see, and
// Sherlock's and Watson's settings have their own pages, for a SuperAdmin.
func (s State) ForAnyone() State {
	s.Fleets, s.Acks, s.Sherlock, s.Watson = nil, nil, nil, nil
	return s
}

// ForCluster is the settings as browsers on one cluster get them: the part
// for anyone, and that cluster's fleets.
func (s State) ForCluster(cluster string) State {
	list, ok := s.Fleets[cluster]
	s = s.ForAnyone()
	if ok {
		s.Fleets = map[string][]fleets.Fleet{cluster: list}
	}
	return s
}

// WithoutFleetNodes leaves out the node names that lists of nodes hold, for
// someone who may not list nodes; what a fleet requires stays, for the
// pages that deploy to it.
func (s State) WithoutFleetNodes() State {
	if s.Fleets == nil {
		return s
	}
	all := make(map[string][]fleets.Fleet, len(s.Fleets))
	for cluster, list := range s.Fleets {
		bare := make([]fleets.Fleet, len(list))
		for i, f := range list {
			f.Nodes = nil
			bare[i] = f
		}
		all[cluster] = bare
	}
	s.Fleets = all
	return s
}

// Service holds the current settings, loads them from storage and saves
// changes to it. With several replicas over one ConfigMap, each change is
// made to what the storage holds at that moment, never to this replica's
// copy, so no replica puts back what another one changed; Run picks up
// the others' changes.
type Service struct {
	storage Storage
	log     *slog.Logger
	// quiet keeps the reads' failures while the database is away to one
	// line (DB-15).
	quiet    db.Quiet
	defaults Settings
	// onChange is told about every change, including the initial load.
	onChange func(State)

	mu      sync.Mutex
	current State
	rules   Rules
	// loaded and version are what storage last held, to notice changes
	// made elsewhere cheaply; newer says it was a newer 221B's format.
	loaded  []byte
	version string
	newer   bool
	// writeMu orders this replica's updates and reloads.
	writeMu sync.Mutex
}

// NewService loads the settings from storage, falling back to defaults.
// onChange is called with the loaded settings and after every change.
func NewService(ctx context.Context, storage Storage, defaults Settings, log *slog.Logger, onChange func(State)) *Service {
	if log == nil {
		log = slog.Default()
	}
	if onChange == nil {
		onChange = func(State) {}
	}
	if defaults.Validate() != nil {
		defaults = Default
	}
	s := &Service{storage: storage, log: log, defaults: defaults, onChange: onChange, current: State{Settings: defaults, Storage: storage.Kind()}}
	s.reload(ctx, true)
	return s
}

// Current returns the settings in force.
func (s *Service) Current() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// Update validates, saves and applies new settings. What it is not given
// it keeps: the Settings dialog sends the refresh rate, not the fleets.
func (s *Service) Update(ctx context.Context, in Settings) (State, error) {
	return s.change(ctx, func(cur *Settings) error {
		next := in
		if next.Fleets == nil {
			next.Fleets = cur.Fleets
		}
		if next.Acks == nil {
			next.Acks = cur.Acks
		}
		if next.Sherlock == nil {
			next.Sherlock = cur.Sherlock
		}
		if next.Watson == nil {
			next.Watson = cur.Watson
		}
		if next.TimeFormat == nil {
			next.TimeFormat = cur.TimeFormat
		}
		if next.PendingGraceSeconds == nil {
			next.PendingGraceSeconds = cur.PendingGraceSeconds
		}
		if next.AlertBanners == nil {
			next.AlertBanners = cur.AlertBanners
		}
		if next.FleetsPage == nil {
			next.FleetsPage = cur.FleetsPage
		}
		if next.ImageChecks == nil {
			next.ImageChecks = cur.ImageChecks
		}
		// 0.13.2's switch stays as it was stored (CU-21).
		next.StarPrompt = cur.StarPrompt
		// Show costs has its own route, a SuperAdmin's (CF-40).
		next.HideCosts = cur.HideCosts
		*cur = next
		return nil
	})
}

// RenameNode carries a node's new name into the lists of nodes that name
// it: a host added under its address takes its hostname (Phase 12).
func (s *Service) RenameNode(ctx context.Context, cluster, from, to string) (State, error) {
	return s.change(ctx, func(cur *Settings) error {
		list := slices.Clone(cur.Fleets[cluster])
		for i, f := range list {
			if f.Kind != fleets.KindNodes || !slices.Contains(f.Nodes, from) {
				continue
			}
			nodes := make([]string, 0, len(f.Nodes))
			for _, n := range f.Nodes {
				switch {
				case n != from:
					nodes = append(nodes, n)
				case !slices.Contains(f.Nodes, to):
					nodes = append(nodes, to)
				}
			}
			list[i].Nodes = nodes
		}
		next := maps.Clone(cur.Fleets)
		if next != nil {
			next[cluster] = list
		}
		cur.Fleets = next
		return nil
	})
}

// InvalidError is a refusal of what would be saved; it says what Validate
// says.
type InvalidError struct{ Err error }

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// Edit is the one way the settings are changed but by a restore: edit
// changes them as they are, so a save of some leaves another's of the
// others. It may be called more than once.
func (s *Service) Edit(ctx context.Context, edit func(*Settings) error) (State, error) {
	return s.change(ctx, edit)
}

// UpdateWatson replaces the Watson settings.
func (s *Service) UpdateWatson(ctx context.Context, w Watson) (State, error) {
	return s.change(ctx, func(cur *Settings) error {
		if err := w.Validate(); err != nil {
			return &InvalidError{err}
		}
		cur.Watson = &w
		return nil
	})
}

// UpdateCosts turns showing what AI costs on or off (CF-40).
func (s *Service) UpdateCosts(ctx context.Context, show bool) (State, error) {
	return s.change(ctx, func(cur *Settings) error {
		cur.HideCosts = !show
		return nil
	})
}

// UpdateSherlock replaces the Sherlock settings.
func (s *Service) UpdateSherlock(ctx context.Context, sh Sherlock) (State, error) {
	return s.EditSherlock(ctx, func(cur *Sherlock) error { *cur = sh; return nil })
}

// EditSherlock is the one way Sherlock's settings are changed but by a
// restore: edit changes them as they are, so that the limits, the default
// provider and where Sherlock is on, saved at once, are all kept. Sherlock
// is on only on clusters there are (Rules).
func (s *Service) EditSherlock(ctx context.Context, edit func(*Sherlock) error) (State, error) {
	return s.change(ctx, func(cur *Settings) error {
		sh := cur.SherlockOrDefault()
		before := maps.Clone(sh.Clusters)
		sh.Clusters = maps.Clone(sh.Clusters)
		if err := edit(&sh); err != nil {
			return err
		}
		// A save of something else keeps them as they are: a cluster whose
		// connection is not back yet after a restore is not turned off by a
		// new limit.
		if has := s.Rules().HasCluster; has != nil && !maps.Equal(before, sh.Clusters) {
			on := map[string]bool{}
			for id, v := range sh.Clusters {
				if v && has(id) {
					on[id] = true
				}
			}
			sh.Clusters = on
		}
		if err := sh.Validate(); err != nil {
			return &InvalidError{err}
		}
		cur.Sherlock = &sh
		return nil
	})
}

// Rules are the checks of a save that depend on the console it runs in.
type Rules struct {
	// ProviderLocked says the chart fixed the default provider
	// (sherlock.lockProvider): no save changes it, a restore's neither.
	ProviderLocked bool
	// HasCluster says whether there is a cluster of that id; nil takes any.
	// A restore's clusters are not held to it: their connections are
	// restored after the settings.
	HasCluster func(id string) bool
}

// ErrProviderLocked refuses a change of a provider the chart fixes.
var ErrProviderLocked = errors.New("the chart fixes Sherlock's provider (sherlock.lockProvider); change it there")

// SetRules gives the service its rules.
func (s *Service) SetRules(r Rules) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules = r
}

// Rules are the rules in force.
func (s *Service) Rules() Rules {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rules
}

// UpdateAcks changes one cluster's acknowledged alerts: change gets the
// list as it is and returns the new one. It may be called more than once,
// when another replica saved in between.
func (s *Service) UpdateAcks(ctx context.Context, cluster string, change func([]acks.Ack) []acks.Ack) (State, error) {
	return s.change(ctx, func(cur *Settings) error {
		list := change(append([]acks.Ack(nil), cur.Acks[cluster]...))
		if err := acks.Validate(list); err != nil {
			return err
		}
		all := map[string][]acks.Ack{}
		for k, v := range cur.Acks {
			all[k] = v
		}
		if len(list) == 0 {
			delete(all, cluster)
		} else {
			all[cluster] = list
		}
		if len(all) == 0 {
			all = nil
		}
		cur.Acks = all
		return nil
	})
}

// UpdateFleets replaces one cluster's fleets.
func (s *Service) UpdateFleets(ctx context.Context, cluster string, list []fleets.Fleet) (State, error) {
	list = fleets.Clean(list)
	if err := fleets.Validate(list); err != nil {
		return State{}, err
	}
	return s.change(ctx, func(cur *Settings) error {
		all := map[string][]fleets.Fleet{}
		for k, v := range cur.Fleets {
			all[k] = v
		}
		if len(list) == 0 {
			delete(all, cluster)
		} else {
			all[cluster] = list
		}
		if len(all) == 0 {
			all = nil
		}
		cur.Fleets = all
		return nil
	})
}

// AddFleet adds a fleet to a cluster's as they are when it is saved, and
// changes none of them (owner-57): one saved meanwhile stays, and a name
// that one of them has is refused. newID makes its id from its name; there
// says which ids they have. It may be called more than once.
func (s *Service) AddFleet(ctx context.Context, cluster string, f fleets.Fleet, newID func(name string, there func(id string) bool) string) (State, fleets.Fleet, error) {
	st, err := s.change(ctx, func(cur *Settings) error {
		was := cur.Fleets[cluster]
		f = fleets.Clean([]fleets.Fleet{f})[0]
		f.ID = newID(f.Name, func(id string) bool {
			return slices.ContainsFunc(was, func(x fleets.Fleet) bool { return x.ID == id })
		})
		list := append(slices.Clone(was), f)
		if err := fleets.Validate(list); err != nil {
			return &InvalidError{err}
		}
		all := maps.Clone(cur.Fleets)
		if all == nil {
			all = map[string][]fleets.Fleet{}
		}
		all[cluster] = list
		cur.Fleets = all
		return nil
	})
	return st, f, err
}

// saveAttempts bounds the retries of a change that keeps meeting another
// replica's saves.
const saveAttempts = 5

// change reads what the storage holds now, applies edit to it, and saves
// the result over that version; when another replica saved first, it
// reads again and applies the edit to that. A change thus never puts
// back what this replica last read.
func (s *Service) change(ctx context.Context, edit func(*Settings) error) (State, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	for attempt := 1; ; attempt++ {
		b, version, err := s.storage.Load(ctx)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return State{}, err
		}
		in, extra := s.Current().Settings, map[string]json.RawMessage(nil)
		if err == nil {
			doc, derr := decode(b)
			switch {
			case derr != nil:
				// Storage that cannot be read is replaced, starting from what
				// is in force here.
				s.log.Warn("the saved settings cannot be read; saving over them", "err", derr)
			case doc.newer:
				return State{}, ErrNewer
			case doc.settings.Validate() != nil:
				// Out of range (edited by hand): start from what is in force,
				// keeping the fields it does not know.
				extra = doc.extra
			default:
				in, extra = doc.settings, doc.extra
			}
		} else {
			in = s.defaults
		}
		provider := in.SherlockOrDefault().Provider
		if err := edit(&in); err != nil {
			return State{}, err
		}
		if s.Rules().ProviderLocked && !reflect.DeepEqual(provider, in.SherlockOrDefault().Provider) {
			return State{}, ErrProviderLocked
		}
		if err := in.Validate(); err != nil {
			return State{}, &InvalidError{err}
		}
		out := encode(in, extra)
		next, err := s.storage.Save(ctx, out, version)
		if errors.Is(err, ErrConflict) && attempt < saveAttempts {
			continue
		}
		if err != nil {
			return State{}, err
		}
		now := time.Now().UTC()
		s.mu.Lock()
		s.current.Settings = in
		s.current.ChangedAt = &now
		s.loaded, s.version, s.newer = out, next, false
		st := s.current
		s.mu.Unlock()
		s.log.Info("settings changed", "refresh", in.Refresh(), "storage", s.storage.Kind())
		s.onChange(st)
		return st, nil
	}
}

// Reload reads the storage again, so a change saved by another replica,
// or a ConfigMap edited by hand, takes effect. It is cheap when nothing
// changed, so Run can call it every few seconds.
func (s *Service) Reload(ctx context.Context) { s.reload(ctx, false) }

func (s *Service) reload(ctx context.Context, initial bool) {
	// Ordered with updates: a read that started before a change was saved
	// would otherwise put the old settings back once the change is in.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	b, version, err := s.storage.Load(ctx)
	switch {
	case errors.Is(err, ErrNotFound):
		s.mu.Lock()
		s.version = version
		s.mu.Unlock()
		if initial {
			s.log.Info("no saved settings; using defaults", "refresh", s.Current().Refresh(), "storage", s.storage.Kind())
			s.onChange(s.Current())
		}
		return
	case err != nil:
		// With the database away it fails at every look: said once, and
		// once when it works again (DB-15).
		s.quiet.Failed(s.log, "cannot read the saved settings", err)
		if initial {
			s.onChange(s.Current())
		}
		return
	}
	s.quiet.Worked(s.log, "the saved settings are read again")
	s.mu.Lock()
	same := (version != "" && version == s.version) || string(b) == string(s.loaded)
	s.version = version
	s.mu.Unlock()
	if same && !initial {
		return
	}
	doc, err := decode(b)
	if err != nil {
		s.log.Warn("the saved settings are not valid JSON; keeping the current ones", "err", err)
		return
	}
	if doc.newer {
		s.log.Warn("the settings were saved by a newer 221B; reading what this one knows of them and saving nothing until it is upgraded", "format", doc.version, "known", FormatVersion)
	}
	in := doc.settings
	if err := in.Validate(); err != nil {
		s.log.Warn("the saved settings are out of range; keeping the current ones", "err", err)
		return
	}
	s.mu.Lock()
	s.loaded, s.newer = b, doc.newer
	changed := !in.Equal(s.current.Settings)
	s.current.Settings = in
	if !initial && changed {
		now := time.Now().UTC()
		s.current.ChangedAt = &now
	}
	st := s.current
	s.mu.Unlock()
	if initial {
		s.log.Info("settings loaded", "refresh", in.Refresh(), "storage", s.storage.Kind(), "format", doc.version)
	} else if changed {
		s.log.Info("settings changed elsewhere", "refresh", in.Refresh())
	}
	if initial || changed {
		s.onChange(st)
	}
}

// Run re-reads the storage every interval until ctx is done.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Reload(ctx)
		}
	}
}
