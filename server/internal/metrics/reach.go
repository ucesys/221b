package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"time"
)

// --- How far back a store's data reaches (MX-09) ---
//
// Every chart's answer carries the store's reach: the oldest moment it
// holds data of, and, for a store that started just now, when it
// started, so that a chart draws the span before its data hatched and a
// rate that matches nothing in a store too young to have two scrapes
// waits rather than says "No series matched".
//
// What each store says, read on real ones (December 14, 2026):
//
//   - Prometheus 3.12: status/runtimeinfo has startTime and
//     storageRetention ("1d", "15d or 50GiB"); status/tsdb/blocks lists
//     the persisted blocks with their minTime; status/tsdb has the head's
//     minTime. Retention deletes whole blocks, so the oldest block can
//     begin a little before now less the retention.
//   - Thanos query 0.41: status/runtimeinfo has a startTime, its own and
//     not its data's, and no storageRetention; status/tsdb/blocks is 404;
//     status/tsdb answers with an empty head (no series, minTime 0). So
//     only the source's test's probe of the oldest sample says anything.
//
// The reach is the later of the store's oldest data and now less its
// retention. A store's start is said only where it holds nothing from
// before it: a Prometheus restarted on its volume replays what it had,
// and is not young.

// The bases of a reach: what says where the store's data begins.
const (
	// ReachRetention: now less the retention the store says it keeps.
	ReachRetention = "retention"
	// ReachProbe: now less how far back the source's test found samples,
	// for a store that does not say its retention (a Thanos query).
	ReachProbe = "probe"
	// ReachOldest: the store's oldest block or sample.
	ReachOldest = "oldest"
	// ReachStarted: the store started then, and holds nothing older.
	ReachStarted = "started"
)

// Reach is how far back a store's data reaches.
type Reach struct {
	// From is the oldest moment the store holds data of.
	From time.Time `json:"from"`
	// Basis says what puts it there: ReachRetention, ReachProbe,
	// ReachOldest or ReachStarted.
	Basis string `json:"basis"`
	// RetentionSeconds is how long the store keeps data, where it is
	// known.
	RetentionSeconds int64 `json:"retentionSeconds,omitempty"`
	// Started is when the store started, only for one that holds nothing
	// from before its start: a store that is young.
	Started *time.Time `json:"started,omitempty"`
	// Scrape is how often the store scrapes (30 s where it is not known):
	// how soon a young store's rates draw.
	Scrape time.Duration `json:"-"`
	// at is when the store was asked.
	at time.Time
}

// A store holds nothing from before its start when its oldest sample is
// no more than youngSlack before its start (none should be) and no more
// than firstScrape after it: its targets found and first scraped. A store
// that has run longer than it keeps data has an oldest sample long after
// its start, and says nothing of it.
const (
	youngSlack  = time.Minute
	firstScrape = 10 * time.Minute
)

// sinceStart says whether a store's oldest sample is its first scrape.
func sinceStart(oldest, started time.Time) bool {
	return !oldest.Before(started.Add(-youngSlack)) && !oldest.After(started.Add(firstScrape))
}

// Reach is how far back the client's store reaches, from what it says of
// itself and the source's last test (nil: none kept); nil where nothing
// says it. What the store says is read as one snapshot, its three reads
// together, and kept in the cluster's cache as one answer for the cache's
// time: a drawer of seven charts and the next one within it ask the store
// once, and a start read at one moment is never put with blocks read at
// another (a store restarted in between would look young since a start it
// no longer has).
func (c *Client) Reach(ctx context.Context, last *LastTest) *Reach {
	key := c.t.Key() + " reach"
	now := c.now()
	var st storeStatus
	if b, ok := c.cache.get(key, now); ok && !c.fresh && json.Unmarshal(b, &st) == nil {
		return reachOf(st, last, now)
	}
	st = c.Fresh().storeStatus(ctx)
	if b, err := json.Marshal(st); err == nil {
		c.cache.put(key, b, now.Add(c.lim.CacheFor))
	}
	return reachOf(st, last, now)
}

// storeStatus reads what the store says of its start, retention, blocks
// and head.
func (c *Client) storeStatus(ctx context.Context) storeStatus {
	var st storeStatus
	var rt struct {
		StartTime        string `json:"startTime"`
		StorageRetention string `json:"storageRetention"`
	}
	if _, err := c.data(ctx, "/api/v1/status/runtimeinfo", nil, &rt); err == nil {
		st.Retention, st.HasRetention = rt.StorageRetention, rt.StorageRetention != ""
		if t, err := time.Parse(time.RFC3339Nano, rt.StartTime); err == nil {
			st.Started = t
		}
	}
	// Only a Prometheus says its retention, and only its start is its
	// data's: the blocks and the head are asked of it alone.
	if !st.HasRetention {
		return st
	}
	var bl struct {
		Blocks []struct {
			MinTime int64 `json:"minTime"`
		} `json:"blocks"`
	}
	if _, err := c.data(ctx, "/api/v1/status/tsdb/blocks", nil, &bl); err == nil && bl.Blocks != nil {
		st.BlocksKnown = true
		for _, b := range bl.Blocks {
			st.Blocks = append(st.Blocks, time.UnixMilli(b.MinTime).UTC())
		}
	}
	// The head is read only where no block is older than it: a store's
	// first hours.
	if len(st.Blocks) == 0 {
		var ts struct {
			Head *struct {
				NumSeries int64 `json:"numSeries"`
				MinTime   int64 `json:"minTime"`
			} `json:"headStats"`
		}
		if _, err := c.data(ctx, "/api/v1/status/tsdb", url.Values{"limit": {"1"}}, &ts); err == nil && ts.Head != nil {
			st.HeadKnown, st.HeadSeries = true, ts.Head.NumSeries
			if ts.Head.NumSeries > 0 && ts.Head.MinTime > 0 && ts.Head.MinTime < math.MaxInt64 {
				st.HeadMin = time.UnixMilli(ts.Head.MinTime).UTC()
			}
		}
	}
	return st
}

// storeStatus is what a store said of itself.
type storeStatus struct {
	Started      time.Time
	Retention    string
	HasRetention bool
	BlocksKnown  bool
	Blocks       []time.Time
	HeadKnown    bool
	HeadSeries   int64
	HeadMin      time.Time
}

// reachOf works the reach out of what the store said and the last test.
func reachOf(st storeStatus, last *LastTest, now time.Time) *Reach {
	r := &Reach{Scrape: 30 * time.Second, at: now}
	if last != nil && last.ScrapeIntervalSeconds > 0 {
		r.Scrape = time.Duration(last.ScrapeIntervalSeconds) * time.Second
	}
	// How long it keeps data: as it says, else as the test found.
	var keep time.Duration
	basis := ""
	if d, ok := retentionOf(st.Retention); ok {
		keep, basis = d, ReachRetention
	} else if !st.HasRetention && last != nil && last.RetentionSeconds > 0 {
		keep, basis = time.Duration(last.RetentionSeconds)*time.Second, ReachProbe
	}
	r.RetentionSeconds = int64(keep / time.Second)
	// Its oldest data: the oldest block; with none, the head's first
	// sample, which is all a store holds in its first hours. Without the
	// list of blocks (a Prometheus before it had one), the head says it
	// only for a store that began with its start.
	var oldest time.Time
	empty := false
	switch {
	case len(st.Blocks) > 0:
		oldest = st.Blocks[0]
		for _, b := range st.Blocks {
			if b.Before(oldest) {
				oldest = b
			}
		}
	case st.HeadKnown && st.HeadSeries == 0:
		empty = true
	case !st.HeadMin.IsZero() && (st.BlocksKnown || !st.Started.IsZero() && sinceStart(st.HeadMin, st.Started)):
		oldest = st.HeadMin
	}
	young := st.HasRetention && !st.Started.IsZero() && (empty || !oldest.IsZero() && sinceStart(oldest, st.Started))
	switch {
	case young:
		r.From, r.Basis = st.Started, ReachStarted
		if oldest.After(st.Started) {
			r.From = oldest
		}
		started := st.Started
		r.Started = &started
	case !oldest.IsZero():
		r.From, r.Basis = oldest, ReachOldest
	}
	if keep > 0 {
		if edge := now.Add(-keep); r.From.IsZero() || edge.After(r.From) {
			r.From, r.Basis = edge, basis
		}
	}
	if r.From.IsZero() {
		return nil
	}
	r.From = r.From.UTC()
	return r
}

// WaitFor is how long after a store's start a chart may still match
// nothing for want of scrapes: four scrape intervals and a step. A rate
// needs two samples in its range; a fresh store's targets are found and
// first scraped within an interval or two of its start (on kind, a store a
// minute old still had one sample a series at a 30 s scrape), and a
// range's points fall every step, so the first point that can draw may be
// a step after the second scrape.
func (r *Reach) WaitFor(step time.Duration) time.Duration {
	if r == nil {
		return 0
	}
	return 4*r.Scrape + max(step, 0)
}

// Waiting says whether a chart that matched nothing over a window ending
// at end does so because the store is young: it had started less than
// WaitFor before the window ended.
func (r *Reach) Waiting(end time.Time, step time.Duration) bool {
	if r == nil || r.Started == nil {
		return false
	}
	age := end.Sub(*r.Started)
	return age >= 0 && age < r.WaitFor(step)
}

// WaitingText says why a young store's chart over a window ending at end
// has nothing yet, as the metric tools and a chart's message say it.
func (r *Reach) WaitingText(end time.Time, step time.Duration) string {
	age := max(end.Sub(*r.Started).Round(time.Second), time.Second)
	when := Ago(age) + " ago"
	if r.at.Sub(end) > time.Minute {
		when = Ago(age) + " before this window ended"
	}
	return fmt.Sprintf("Prometheus started %s and holds nothing older: rates draw from its second scrape, within about %s of its start", when, Ago(r.WaitFor(step)))
}

// BeforeText says where a store's data begins, for a window that starts
// before it.
func (r *Reach) BeforeText() string {
	at := r.From.UTC().Format(time.RFC3339)
	switch r.Basis {
	case ReachRetention:
		return fmt.Sprintf("the store keeps %s, so its data begins at %s", Days(r.RetentionSeconds), at)
	case ReachProbe:
		return fmt.Sprintf("the source's test found samples %s back, so its data begins about %s", Days(r.RetentionSeconds), at)
	case ReachStarted:
		return fmt.Sprintf("Prometheus started at %s and holds nothing older, so its data begins at %s", r.Started.UTC().Format(time.RFC3339), at)
	}
	return "the store holds nothing older than " + at
}

// Ago says a short length of time: "40 s", "3 min", "2 h".
func Ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", int((d+time.Minute-1)/time.Minute))
	}
	return Days(int64(d / time.Second))
}
