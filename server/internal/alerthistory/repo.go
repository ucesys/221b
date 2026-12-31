package alerthistory

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/ucesys/221b/server/internal/db"
)

// Repo keeps the history (database.md, *Writing a domain's repository*):
// in the database (PG), or in memory for the tests (Memory). Both keep the
// same promises, tested by one set of tests.
type Repo interface {
	// Look records one look at a cluster's alerts, made at a time. decide
	// is given the cluster's alerts that are open in the history, of the
	// kinds the Recorder keeps, and says what changes; the changes are
	// made together, and no other look at the cluster is recorded
	// meanwhile. Every open alert that is not ended is marked seen then.
	// decide may be called more than once, and must only read.
	Look(ctx context.Context, cluster string, at time.Time, decide func(open []Alert) Changes) error
	// Active lists the alerts that were active at a moment, of the
	// clusters named (of every cluster when none is), the newest first:
	// those of the kinds the Recorder keeps (Kinds), Kubernetes' own. A
	// firing of a signature, a row of its own kind, is listed under
	// Anomalies, never here (Phase 14 M2).
	Active(ctx context.Context, clusters []string, at time.Time) ([]Alert, error)
	// Between lists a cluster's alerts that began after from and no later
	// than to, of the kinds the Recorder keeps (Kinds), the oldest first:
	// the outcomes of the past the console saw itself, which the firing
	// test's outcomes look for (Phase 14 M2, part B's firetest.Finder).
	Between(ctx context.Context, cluster string, from, to time.Time) ([]Alert, error)
	// During lists the clusters' alerts that were on at any time in a
	// window, of the kinds the Recorder keeps (Kinds), the newest first:
	// what Home's bars are drawn from (HM-18).
	During(ctx context.Context, clusters []string, from, to time.Time) ([]Alert, error)
	// Watches lists the stretches in which the clusters were looked at
	// that had not ended before a moment, the oldest first; WatchedSince
	// is when each was first (HM-19). Look keeps them: each moves the last
	// one on, or begins another after WatchGap without a look.
	Watches(ctx context.Context, clusters []string, from time.Time) ([]Watch, error)
	WatchedSince(ctx context.Context, clusters []string) (map[string]time.Time, error)
	// Sweep, at a time, deletes the alerts that ended before another, and
	// the open ones last seen before it (a cluster no longer looked at),
	// says how many, and keeps the sweep (Kept's LastSweep). The stretches
	// that ended before it go too, and are not counted.
	Sweep(ctx context.Context, at, before time.Time) (int64, error)
}

// Changes are what one look changes in a cluster's history.
type Changes struct {
	// Begin are the alerts that appeared; each is given its key. One
	// whose object has an open alert already is left out: another look
	// recorded it first.
	Begin []Alert
	// Raise are open alerts, by their key, that grew more severe: their
	// severity, reason, message and FromPods are written.
	Raise []Alert
	// End are the keys of open alerts that cleared.
	End []string
}

// Empty says whether the look changes nothing but when the open alerts
// were seen.
func (c Changes) Empty() bool { return len(c.Begin) == 0 && len(c.Raise) == 0 && len(c.End) == 0 }

// newest orders alerts the newest first, then by cluster and object.
func newest(a, b Alert) int {
	if c := b.Began.Compare(a.Began); c != 0 {
		return c
	}
	return cmp.Or(cmp.Compare(a.Cluster, b.Cluster), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
}

// later is the later of two times: an alert never ends before it began,
// nor is seen before it was, whatever another replica's clock said.
func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Memory is the history in memory, for the tests.
type Memory struct {
	mu   sync.Mutex
	rows []Alert
	// watches are the stretches in which each cluster was looked at.
	watches []Watch
	// since is when it began to keep the history (Kept).
	since *time.Time
	// swept is the last sweep (Kept).
	swept *Sweep
}

// NewMemory is an empty history in memory.
func NewMemory() *Memory { return NewMemorySince(time.Now()) }

// NewMemorySince is an empty history in memory, kept since a moment.
func NewMemorySince(t time.Time) *Memory {
	t = t.UTC()
	return &Memory{since: &t}
}

func (m *Memory) Look(_ context.Context, cluster string, at time.Time, decide func(open []Alert) Changes) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.watched(cluster, at)
	var open []Alert
	where := map[string]int{}
	for i, a := range m.rows {
		if a.Cluster == cluster && a.Ended == nil && slices.Contains(Kinds, a.Kind) {
			open = append(open, cloneAlert(a))
			where[a.ID] = i
		}
	}
	c := decide(open)
	for _, id := range c.End {
		if i, ok := where[id]; ok {
			end := later(m.rows[i].Began, at)
			m.rows[i].Ended, m.rows[i].Seen = &end, later(m.rows[i].Seen, at)
			delete(where, id)
		}
	}
	for _, r := range c.Raise {
		if i, ok := where[r.ID]; ok {
			m.rows[i].Severity, m.rows[i].Reason, m.rows[i].Message, m.rows[i].FromPods = r.Severity, r.Reason, r.Message, r.FromPods
		}
	}
	for _, i := range where {
		m.rows[i].Seen = later(m.rows[i].Seen, at)
	}
	for _, b := range c.Begin {
		taken := false
		for _, a := range m.rows {
			if a.Cluster == cluster && a.Ended == nil && a.Kind == b.Kind && a.Namespace == b.Namespace && a.Name == b.Name {
				taken = true
			}
		}
		if taken {
			continue
		}
		b.ID, b.Cluster, b.Began, b.Seen, b.Ended = db.NewID(), cluster, at, at, nil
		m.rows = append(m.rows, b)
	}
	return nil
}

func (m *Memory) Active(_ context.Context, clusters []string, at time.Time) ([]Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Alert{}
	for _, a := range m.rows {
		if (len(clusters) == 0 || slices.Contains(clusters, a.Cluster)) && slices.Contains(Kinds, a.Kind) && a.ActiveAt(at) {
			out = append(out, cloneAlert(a))
		}
	}
	slices.SortFunc(out, newest)
	return out, nil
}

func (m *Memory) Between(_ context.Context, cluster string, from, to time.Time) ([]Alert, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Alert{}
	for _, a := range m.rows {
		if a.Cluster == cluster && slices.Contains(Kinds, a.Kind) && a.Began.After(from) && !a.Began.After(to) {
			out = append(out, cloneAlert(a))
		}
	}
	slices.SortStableFunc(out, func(a, b Alert) int {
		if c := a.Began.Compare(b.Began); c != 0 {
			return c
		}
		return newest(b, a)
	})
	return out, nil
}

func (m *Memory) Sweep(_ context.Context, at, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.rows)
	m.rows = slices.DeleteFunc(m.rows, func(a Alert) bool {
		if a.Ended != nil {
			return a.Ended.Before(before)
		}
		return a.Seen.Before(before)
	})
	deleted := int64(n - len(m.rows))
	m.watches = slices.DeleteFunc(m.watches, func(w Watch) bool { return w.Seen.Before(before) })
	m.swept = &Sweep{At: at.UTC(), Before: before.UTC(), Deleted: deleted}
	return deleted, nil
}

func cloneAlert(a Alert) Alert {
	if a.Ended != nil {
		end := *a.Ended
		a.Ended = &end
	}
	return a
}
