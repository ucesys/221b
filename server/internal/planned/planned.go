package planned

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/audit"
	"github.com/ucesys/221b/server/internal/automation"
	"github.com/ucesys/221b/server/internal/cards"
	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/fixes"
	"github.com/ucesys/221b/server/internal/platform"
)

// ProgressDeadline is how long a rollout or a change of replicas may go
// without progress before it counts as stuck rather than under way:
// Kubernetes' own default for a Deployment (progressDeadlineSeconds, 600),
// used for the kinds that have none. A workload whose new pods never get
// ready would otherwise keep every signature on it quiet for as long as it
// stays broken.
const ProgressDeadline = 10 * time.Minute

// MaxInFlight is the longest a command, an approved change or a script's
// part on a node counts as in flight with no record of its end: a replica
// that stopped while one ran leaves no end behind it.
const MaxInFlight = time.Hour

// What is remembered, and how fresh a look must be.
const (
	// keep is how long a change seen in the cache is remembered after it
	// ended, for a question about a moment a little in the past.
	keep = time.Hour
	// maxEntries bounds the changes remembered of one cluster.
	maxEntries = 5000
	// fresh is how old the last look at a cluster's cache may be when
	// UnderWay is asked: older, it looks again first.
	fresh = 2 * time.Second
	// recordsFor is how long the console's records read are used before
	// they are read again.
	recordsFor = 5 * time.Second
)

// Options configure a Tracker. Each source may be nil: what it would say
// is then not known, and nothing is reported from it.
type Options struct {
	// Clusters lists the clusters Run looks at.
	Clusters func() []string
	// Objects is a cluster's cache, as this replica reads it; false when
	// the cluster is not connected. A cache that says it is not Complete
	// (at a start, after a reconnection) is not looked at, so that objects
	// not listed yet never read as deleted.
	Objects func(cluster string) (platform.Source, bool)
	// Audit is the audit log, newest first (audit.Log.Events): Watson's
	// commands and the console's deletions.
	Audit func(ctx context.Context) ([]audit.Event, error)
	// Cards are a cluster's proposed changes (cards.Store.List).
	Cards func(ctx context.Context, cluster string) ([]cards.Card, error)
	// Runs are Automation's runs, newest first, the ones running here as
	// they are now (automation.Engine.Runs).
	Runs func(ctx context.Context) ([]automation.Run, error)
	// Fixes are the fixes saved from cases (fixes.Service.List).
	Fixes func(ctx context.Context) ([]fixes.Fix, error)
	// Leads says whether this replica reads the clusters: only it looks
	// at them in Run. Nil always does.
	Leads func() bool
	// Now is the clock: Lestrade's, so that a moment it asks about and a
	// moment a change was seen are on one clock.
	Now func() time.Time
	// Every is how often Run looks at the clusters' caches: 10 s.
	Every  time.Duration
	Logger *slog.Logger
}

// Tracker is the Detector: it looks at every cluster's cache on its own,
// so that a change that ended before anyone asked is still known for
// Settle after it, and it reads the console's own records (the audit log
// for Watson's commands and deletions, the proposed changes, Automation's
// runs, the fixes) when it is asked.
type Tracker struct {
	o Options

	mu       sync.Mutex
	clusters map[string]*memory

	recMu sync.Mutex
	rec   recordCache
	quiet db.Quiet
}

var _ Detector = (*Tracker)(nil)

// New makes a Tracker; Run makes it look at the clusters on its own.
func New(o Options) *Tracker {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Every <= 0 {
		o.Every = 10 * time.Second
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Tracker{o: o, clusters: map[string]*memory{}}
}

// Run looks at every cluster's cache every Every until ctx ends, on the
// replica that reads the clusters, and forgets the clusters no longer
// listed.
func (t *Tracker) Run(ctx context.Context) {
	tick := time.NewTicker(t.o.Every)
	defer tick.Stop()
	for {
		if t.o.Leads == nil || t.o.Leads() {
			t.ScanAll()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// ScanAll looks at every listed cluster's cache once, now.
func (t *Tracker) ScanAll() {
	if t.o.Clusters == nil {
		return
	}
	now := t.o.Now()
	ids := t.o.Clusters()
	listed := map[string]bool{}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, id := range ids {
		listed[id] = true
		t.scanLocked(id, now)
	}
	for id := range t.clusters {
		if !listed[id] {
			delete(t.clusters, id)
		}
	}
}

// Scan looks at one cluster's cache at the moment now.
func (t *Tracker) Scan(cluster string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.scanLocked(cluster, now)
}

// UnderWay is a change under way on obj, its workload or its node at the
// moment at, or one that ended less than Settle before it. Of several, it
// is one still under way before one settling, then the closest (the object
// itself, then its workload, then its node), then the latest begun.
func (t *Tracker) UnderWay(ctx context.Context, obj firetest.Object, at time.Time) (Change, bool) {
	now := t.o.Now()
	t.mu.Lock()
	m := t.memoryLocked(obj.Cluster)
	if now.Sub(m.scanned) >= fresh || m.scanned.IsZero() {
		t.scanLocked(obj.Cluster, now)
	}
	s := m.subject(obj)
	var found []candidate
	for _, e := range m.entries {
		if c, ok := e.place.match(s); ok && activeAt(e.Change, at, false) {
			found = append(found, c.with(e.Change))
		}
	}
	t.mu.Unlock()
	for _, a := range t.acts(ctx, obj.Cluster, false) {
		if !activeAt(a.Change, at, true) {
			continue
		}
		for _, p := range a.places {
			if c, ok := p.match(s); ok {
				found = append(found, c.with(a.Change))
				break
			}
		}
	}
	if len(found) == 0 {
		return Change{}, false
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if (a.change.Ended.IsZero()) != (b.change.Ended.IsZero()) {
			return a.change.Ended.IsZero()
		}
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.sibling != b.sibling {
			// A sibling deleted is what a rollout does: the rollout says it.
			return b.sibling
		}
		if !a.change.Began.Equal(b.change.Began) {
			return a.change.Began.After(b.change.Began)
		}
		// A cordon says least: what else began with it is what happens.
		return a.change.Kind != KindNodeCordoned && b.change.Kind == KindNodeCordoned
	})
	return found[0].change, true
}

// ActedOn is what someone did through the console to obj, its workload or
// its node that began between from and to: a Watson command, an approved
// change, a script's run on its node, a fix recorded on a case about it.
// A change on a sibling pod is not one: it did not act on obj. What the
// cache shows (a rollout started with kubectl elsewhere) is not either:
// the design names the console's own records.
func (t *Tracker) ActedOn(ctx context.Context, obj firetest.Object, from, to time.Time) ([]Change, error) {
	t.mu.Lock()
	s := t.memoryLocked(obj.Cluster).subject(obj)
	t.mu.Unlock()
	acts, err := t.actsErr(ctx, obj.Cluster, true)
	var out []Change
	for _, a := range acts {
		if a.Began.Before(from) || a.Began.After(to) {
			continue
		}
		ch := a.Change
		ch.Others = a.others
		for _, p := range a.places {
			if c, ok := p.match(s); ok && !c.sibling {
				out = append(out, c.with(ch).change)
				break
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Began.Before(out[j].Began) })
	return out, err
}

// Acted is everything done through the console to a cluster that began
// between from and to, the oldest first: what ActedOn says of one object,
// of them all, each once with the objects its record names, and what is on
// no object the console knows (Phase 14, MX-47). Whoever shows it asks
// whether the person may see its objects, or else the record itself.
func (t *Tracker) Acted(ctx context.Context, cluster string, from, to time.Time) ([]Act, error) {
	acts, err := t.actsErr(ctx, cluster, true)
	var out []Act
	for _, a := range acts {
		if a.Began.Before(from) || a.Began.After(to) {
			continue
		}
		o := Act{Change: a.Change, Named: a.named}
		o.Others = a.others
		seen := map[firetest.Object]bool{}
		for _, p := range a.places {
			if obj := p.object(cluster); !seen[obj] {
				seen[obj] = true
				o.Objects = append(o.Objects, obj)
			}
		}
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Began.Before(out[j].Began) })
	return out, err
}

// activeAt says whether a change counts at the moment at: begun by then,
// and not ended, or ended less than Settle before it. One with no end of
// record counts for at most MaxInFlight when it comes from a record.
func activeAt(c Change, at time.Time, record bool) bool {
	if !c.Began.IsZero() && c.Began.After(at) {
		return false
	}
	if c.Ended.IsZero() {
		return !record || c.Began.IsZero() || at.Sub(c.Began) < MaxInFlight
	}
	return at.Sub(c.Ended) < Settle
}

func (t *Tracker) memoryLocked(cluster string) *memory {
	m := t.clusters[cluster]
	if m == nil {
		m = &memory{cluster: cluster, entries: map[string]*entry{}}
		t.clusters[cluster] = m
	}
	return m
}
