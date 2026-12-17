package lestrade

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/signatures"
	"github.com/ucesys/221b/server/internal/verdicts"
)

// Memory is the firings in memory, for the tests. It also keeps what the
// signatures' repository gives the firings (the versions, their scores,
// the cluster states) and implements signatures.Repo and
// signatures.Watchlist over them, so that a test needs no other store.
type Memory struct {
	mu       sync.Mutex
	firings  []Firing
	told     map[string][]Told
	sigs     map[string]signatures.Signature
	versions map[string]signatures.Version
	states   map[string]signatures.ClusterState
	// channels names the channels a delivery names.
	channels map[string]string
	// results counts AddResult's calls, the second ones too.
	results int
	// anomalies are the anomalies and trends (Phase 14 M3), verdicts the
	// verdicts a test kept for them.
	anomalies []memAnomaly
	verdicts  map[string]verdicts.Verdict
	// numbers is the last number given (anomaly_numbers).
	numbers int64
	// triages are the anomalies' triages, with their outcomes (after M3).
	triages []Triage
}

// NewMemory is an empty store in memory.
func NewMemory() *Memory {
	return &Memory{told: map[string][]Told{}, sigs: map[string]signatures.Signature{}, versions: map[string]signatures.Version{},
		states: map[string]signatures.ClusterState{}, channels: map[string]string{}}
}

// Watch adds a signature and its version in effect, as a test's
// signatures' repository would hold them.
func (m *Memory) Watch(s signatures.Signature, v signatures.Version) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.ID == "" {
		s.ID = "sig-" + s.Check
	}
	if v.ID == "" {
		v.ID = fmt.Sprintf("%s-v%d", s.ID, max(v.Number, 1))
	}
	v.SignatureID, v.Check = s.ID, s.Check
	s.LiveVersionID = v.ID
	m.sigs[s.ID], m.versions[v.ID] = s, v
}

// NameChannel names a channel, as notification_channels does.
func (m *Memory) NameChannel(id, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.channels[id] = name
}

// Watched are the signatures in pilot or live, with their versions in
// effect (signatures.Watchlist).
func (m *Memory) Watched(context.Context) ([]signatures.Watched, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []signatures.Watched
	for _, s := range m.sigs {
		if s.State == signatures.StatePilot || s.State == signatures.StateLive {
			out = append(out, signatures.Watched{Signature: s, Version: m.versions[s.LiveVersionID]})
		}
	}
	slices.SortFunc(out, func(a, b signatures.Watched) int { return compareText(a.Signature.Check, b.Signature.Check) })
	return out, nil
}

// AddResult gives a firing its result and counts it on its version, once
// (signatures.Repo).
func (m *Memory) AddResult(_ context.Context, r signatures.FiringResult) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.results++
	for i := range m.firings {
		f := &m.firings[i]
		if f.ID != r.AlertHistoryID || f.Result != signatures.ResultPending {
			continue
		}
		at := r.At
		f.Result, f.ResultAt, f.OutcomeSeenKind, f.ActedRef = r.Result, &at, r.OutcomeSeenKind, r.ActedRef
		if !r.OutcomeSeenAt.IsZero() {
			seen := r.OutcomeSeenAt
			f.OutcomeSeenAt = &seen
		}
		v := m.versions[r.VersionID]
		switch r.Result {
		case signatures.ResultFollowed:
			v.Counts.Followed++
		case signatures.ResultPrevented:
			v.Counts.Prevented++
		case signatures.ResultNotFollowed:
			v.Counts.NotFollowed++
		case signatures.ResultDuringChange:
			v.Counts.DuringChange++
		}
		m.versions[r.VersionID] = v
	}
	return nil
}

// SetClusterStates keeps each signature's state on each cluster
// (signatures.Repo).
func (m *Memory) SetClusterStates(_ context.Context, states []signatures.ClusterState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range states {
		m.states[s.SignatureID+"/"+s.Cluster] = s
	}
	return nil
}

// ClusterState is a signature's state on a cluster, as kept.
func (m *Memory) ClusterState(signature, cluster string) (signatures.ClusterState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.states[signature+"/"+cluster]
	return s, ok
}

// Version is a version as kept now, with its score.
func (m *Memory) Version(id string) signatures.Version {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versions[id]
}

// Results counts AddResult's calls.
func (m *Memory) Results() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.results
}

// Firings are every firing kept, in the order they were added.
func (m *Memory) Firings() []Firing {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Firing, len(m.firings))
	for i, f := range m.firings {
		out[i] = cloneFiring(f)
	}
	return out
}

func (m *Memory) Recent(_ context.Context, cluster string, since time.Time) ([]Firing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Firing
	for _, f := range m.firings {
		if f.Cluster == cluster && (f.Ended == nil || !f.Began.Before(since) || !f.Seen.Before(since)) {
			out = append(out, cloneFiring(f))
		}
	}
	return out, nil
}

func (m *Memory) Open(context.Context) ([]Firing, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Firing
	for _, f := range m.firings {
		if f.Raised && f.Ended == nil {
			out = append(out, cloneFiring(f))
		}
	}
	return out, nil
}

func (m *Memory) Pending(context.Context) ([]Pending, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Pending
	for _, f := range m.firings {
		if f.Result != signatures.ResultPending {
			continue
		}
		p := Pending{Firing: cloneFiring(f)}
		for _, o := range m.versions[f.VersionID].Outcomes {
			p.Outcomes = append(p.Outcomes, firetest.OutcomeSpec{Kind: o.Kind, Query: o.Query})
		}
		out = append(out, p)
	}
	return out, nil
}

func (m *Memory) Add(_ context.Context, list []Firing) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	known := map[string]bool{}
	for _, f := range m.firings {
		known[f.ID] = true
	}
	for _, f := range list {
		if f.ID == "" || f.Group == "" || known[f.ID] {
			return fmt.Errorf("a firing needs a new id and its warning's")
		}
		if f.Group != f.ID && !known[f.Group] {
			return fmt.Errorf("the warning %s of firing %s is not kept", f.Group, f.ID)
		}
		if _, ok := m.versions[f.VersionID]; !ok {
			return fmt.Errorf("the version %s of firing %s is not kept", f.VersionID, f.ID)
		}
		known[f.ID] = true
	}
	for i, f := range list {
		f.Number = 0
		if f.numbered() {
			m.numbers++
			f.Number = m.numbers
		}
		list[i].Number = f.Number
		f.Result, f.ResultAt, f.OutcomeSeenAt = signatures.ResultPending, nil, nil
		m.firings = append(m.firings, cloneFiring(f))
	}
	return nil
}

func (m *Memory) Touch(_ context.Context, list []Touch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range list {
		for i := range m.firings {
			f := &m.firings[i]
			if f.ID != t.ID {
				continue
			}
			f.Seen = later(f.Seen, t.Seen)
			if !t.HoldsUntil.IsZero() {
				f.HoldsUntil = later(f.HoldsUntil, t.HoldsUntil)
			}
		}
	}
	return nil
}

func (m *Memory) End(_ context.Context, group string, at time.Time, reason string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ended := false
	for i := range m.firings {
		f := &m.firings[i]
		if f.Group != group || f.Ended != nil {
			continue
		}
		e := later(f.Began, at)
		f.Ended, f.Seen, f.EndedReason = &e, later(f.Seen, at), reason
		ended = true
	}
	return ended, nil
}

func (m *Memory) SetCase(_ context.Context, group, caseKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.firings {
		if m.firings[i].Group == group {
			m.firings[i].Case = caseKey
		}
	}
	return nil
}

func (m *Memory) AddDeliveries(_ context.Context, group string, list []cards.Delivery) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range list {
		m.told[group] = slices.DeleteFunc(m.told[group], func(t Told) bool { return t.ChannelID == d.ChannelID })
		m.told[group] = append(m.told[group], Told{ChannelID: d.ChannelID, At: d.At, Error: d.Error})
	}
	return nil
}

func (m *Memory) Warnings(_ context.Context, q Query) ([]Warning, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Warning
	for _, f := range m.firings {
		if f.ID != f.Group {
			continue
		}
		w := m.warning(f.Group)
		if q.keep(w) {
			out = append(out, q.said(w))
		}
	}
	slices.SortFunc(out, newestFirst)
	if len(out) > maxWarnings {
		out = out[:maxWarnings]
	}
	return out, nil
}

func (m *Memory) Warning(_ context.Context, id string) (Warning, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, f := range m.firings {
		if f.ID == id {
			return m.warning(f.Group), true, nil
		}
	}
	return Warning{}, false, nil
}

// warning is a warning as kept, by its key.
func (m *Memory) warning(group string) Warning {
	var w Warning
	for _, f := range m.firings {
		if f.Group == group {
			w.Firings = append(w.Firings, cloneFiring(f))
		}
	}
	sortFirings(w.Firings)
	for _, t := range m.told[group] {
		t.Name = m.channels[t.ChannelID]
		w.Told = append(w.Told, t)
	}
	slices.SortFunc(w.Told, func(a, b Told) int { return compareText(a.ChannelID, b.ChannelID) })
	h := w.Firings[0]
	w.Version, w.Signature = m.versions[h.VersionID], m.sigs[h.SignatureID]
	w.Version.Outcomes, w.Version.Checks, w.Version.Channels = slices.Clone(w.Version.Outcomes), slices.Clone(w.Version.Checks), slices.Clone(w.Version.Channels)
	return w
}

// newestFirst orders warnings the newest first, then by key.
func newestFirst(a, b Warning) int {
	if c := b.Head().Began.Compare(a.Head().Began); c != 0 {
		return c
	}
	return compareText(a.Head().ID, b.Head().ID)
}

func compareText(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// later is the later of two times.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func cloneFiring(f Firing) Firing {
	for _, p := range []**time.Time{&f.Ended, &f.ResultAt, &f.OutcomeSeenAt} {
		if *p != nil {
			t := **p
			*p = &t
		}
	}
	return f
}
