package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// --- Administration › Observability › Profiles (MX-43; the drawing
// AdminProfiles) ---
//
// The profiles are not for operations: they choose the watch's tests. This
// is where a person reviews them from time to time: how the last nightly
// passes of a cluster went, what its profiles cover, what changed since
// the pass before, and what has too little history to be really watched.
// The page's settings are options, read and saved through the options'
// API as All options does. A SuperAdmin's, as the rest of the page.

// reviewRows is how many rows each of the page's lists holds at most; the
// download has every profile.
const reviewRows = 100

type profilesView struct {
	// At is when it was read.
	At time.Time `json:"at"`
	// Clusters are every cluster, by name; Cluster the one this is about,
	// "" for none.
	Clusters []profilesCluster `json:"clusters"`
	Cluster  string            `json:"cluster"`
	// Kept says this console keeps profiles; without it there is nothing
	// below.
	Kept bool `json:"kept"`
	// Limit and BudgetMinutes are what the next pass will go by.
	Limit         int `json:"limit"`
	BudgetMinutes int `json:"budgetMinutes"`
	// Passes are its last passes, the newest first.
	Passes []profilesPass `json:"passes"`
	// Profiles is how many it has, Kinds how many by the object's kind and
	// the profile's.
	Profiles int            `json:"profiles"`
	Kinds    []profilesKind `json:"kinds"`
	// Since is the start of the last pass that wrote profiles, which
	// Changed, New and Removed are about; absent when none did.
	Since   *time.Time `json:"since,omitempty"`
	Changed rowsView   `json:"changed"`
	New     rowsView   `json:"new"`
	Removed int        `json:"removed"`
	// TooLittle are those with too little history.
	TooLittle rowsView `json:"tooLittle"`
}

type profilesCluster struct {
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
}

type profilesPass struct {
	Started  time.Time  `json:"started"`
	Ended    *time.Time `json:"ended,omitempty"`
	State    string     `json:"state"`
	Profiled int        `json:"profiled"`
	Capped   int        `json:"capped"`
	Removed  int        `json:"removed"`
	Queries  int        `json:"queries"`
	// Error says why it was partial or failed.
	Error string `json:"error,omitempty"`
}

type profilesKind struct {
	ObjectKind string `json:"objectKind"`
	Kind       string `json:"kind"`
	Count      int    `json:"count"`
}

// rowsView is the first rows of a list, and how many it has in all.
type rowsView struct {
	Count int          `json:"count"`
	Rows  []profileRow `json:"rows"`
}

// profileRow is one profile in a list: the object, the metric and why it
// is watched.
type profileRow struct {
	ObjectKind string `json:"objectKind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
	WatchedFor string `json:"watchedFor"`
	// Check is the catalogue item's title; "" for another.
	Check      string `json:"check,omitempty"`
	Metric     string `json:"metric"`
	Kind       string `json:"kind"`
	KindBefore string `json:"kindBefore,omitempty"`
	// HistorySeconds is the history it was worked out from, less the spans
	// left out as abnormal.
	HistorySeconds int64 `json:"historySeconds"`
}

func rowsOf(list []profiles.Reviewed, n int) rowsView {
	v := rowsView{Count: n, Rows: []profileRow{}}
	for _, r := range list {
		v.Rows = append(v.Rows, profileRow{ObjectKind: r.Object.Kind, Namespace: r.Object.Namespace, Name: r.Object.Name, WatchedFor: r.WatchedFor,
			Check: checkTitle(r.CatalogueKey), Metric: r.Metric, Kind: r.Kind, KindBefore: r.KindBefore,
			HistorySeconds: historySeconds(r.HistoryStart, r.HistoryEnd, r.Excluded)})
	}
	return v
}

func checkTitle(key string) string {
	it, _ := profiles.ItemOf(key)
	return it.Title
}

func historySeconds(from, to time.Time, excluded time.Duration) int64 {
	return int64(max(to.Sub(from)-excluded, 0) / time.Second)
}

// profileLimits are the limits of the nightly pass as the options say now;
// the built-in ones where they cannot be read, as the pass takes them.
func (s *Server) profileLimits(ctx context.Context) profiles.Limits {
	if s.opts.ProfileLimits == nil {
		return profiles.DefaultLimits()
	}
	l, err := s.opts.ProfileLimits(ctx)
	if err != nil {
		return profiles.DefaultLimits()
	}
	return l
}

// mayReviewProfiles refuses anyone but a SuperAdmin.
func (s *Server) mayReviewProfiles(w http.ResponseWriter, r *http.Request) bool {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin reviews the profiles.")
		return false
	}
	return true
}

func (s *Server) getObservabilityProfiles(w http.ResponseWriter, r *http.Request) {
	if !s.mayReviewProfiles(w, r) {
		return
	}
	ctx := r.Context()
	limits := s.profileLimits(ctx)
	v := profilesView{At: s.opts.Now().UTC(), Clusters: []profilesCluster{}, Limit: limits.PerCluster, BudgetMinutes: int(limits.Budget / time.Minute),
		Passes: []profilesPass{}, Kinds: []profilesKind{}, Changed: rowsOf(nil, 0), New: rowsOf(nil, 0), TooLittle: rowsOf(nil, 0)}
	list := s.metricClusters()
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	want := r.URL.Query().Get("cluster")
	for _, c := range list {
		v.Clusters = append(v.Clusters, profilesCluster{Cluster: c.ID, Name: c.Name})
		if c.ID == want || want == "" && v.Cluster == "" {
			v.Cluster = c.ID
		}
	}
	if want != "" && v.Cluster == "" {
		jsonError(w, http.StatusNotFound, "There is no such cluster.")
		return
	}
	store, ok := s.opts.Profiles.(profiles.Reviewer)
	if ok && v.Cluster != "" {
		v.Kept = true
		if err := v.read(ctx, store); err != nil {
			jsonError(w, http.StatusBadGateway, "The profiles could not be read: "+err.Error())
			return
		}
	}
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}

// read fills in the cluster's passes and its review.
func (v *profilesView) read(ctx context.Context, store profiles.Reviewer) error {
	passes, err := store.Passes(ctx, v.Cluster, profiles.KeepPasses)
	if err != nil {
		return err
	}
	var since time.Time
	for _, p := range passes {
		v.Passes = append(v.Passes, profilesPass{Started: p.Started, Ended: p.Ended, State: p.State, Profiled: p.Profiled, Capped: p.Capped, Removed: p.Removed,
			Queries: p.Queries, Error: p.Error})
		if since.IsZero() && (p.State == profiles.PassDone || p.State == profiles.PassPartial) {
			since = p.Started
			v.Since, v.Removed = &since, p.Removed
		}
	}
	rev, err := store.Review(ctx, v.Cluster, since, reviewRows)
	if err != nil {
		return err
	}
	v.Profiles = rev.Profiles
	for _, k := range rev.Kinds {
		v.Kinds = append(v.Kinds, profilesKind{ObjectKind: k.ObjectKind, Kind: k.Kind, Count: k.Count})
	}
	v.Changed, v.New, v.TooLittle = rowsOf(rev.Changed, rev.ChangedCount), rowsOf(rev.New, rev.NewCount), rowsOf(rev.TooLittle, rev.TooLittleCount)
	return nil
}

// profileLine is one profile in the download.
type profileLine struct {
	profileRow
	// Unit is its values' ("bytes", "vcpu"); "" where it is not known.
	Unit string `json:"unit,omitempty"`
	// Median is the usual level, Low and High the 1st and the 99th
	// percentile, Min and Max the lowest and the highest.
	Median     float64   `json:"median"`
	Low        float64   `json:"low"`
	High       float64   `json:"high"`
	Min        float64   `json:"min"`
	Max        float64   `json:"max"`
	Samples    int       `json:"samples"`
	ProfiledAt time.Time `json:"profiledAt"`
}

func lineOf(p stats.Profile) profileLine {
	it, _ := profiles.ItemOf(p.CatalogueKey)
	return profileLine{profileRow: profileRow{ObjectKind: p.Object.Kind, Namespace: p.Object.Namespace, Name: p.Object.Name, WatchedFor: p.WatchedFor, Check: it.Title,
		Metric: p.Metric, Kind: p.Kind, HistorySeconds: historySeconds(p.HistoryStart, p.HistoryEnd, p.Excluded)},
		Unit: it.Unit, Median: p.Median, Low: p.Low, High: p.High, Min: p.Min, Max: p.Max, Samples: p.Samples, ProfiledAt: p.ProfiledAt}
}

// getObservabilityProfileList is every profile of a cluster, for the
// page's CSV.
func (s *Server) getObservabilityProfileList(w http.ResponseWriter, r *http.Request) {
	if !s.mayReviewProfiles(w, r) {
		return
	}
	cluster := r.PathValue("cluster")
	known := false
	for _, c := range s.metricClusters() {
		known = known || c.ID == cluster
	}
	store, ok := s.opts.Profiles.(profiles.Reviewer)
	if !known || !ok {
		jsonError(w, http.StatusNotFound, "There is no such cluster, or this console keeps no profiles.")
		return
	}
	list, err := store.Plain(r.Context(), cluster)
	if err != nil {
		jsonError(w, http.StatusBadGateway, "The profiles could not be read: "+err.Error())
		return
	}
	lines := make([]profileLine, 0, len(list))
	for _, p := range list {
		lines = append(lines, lineOf(p))
	}
	b, _ := json.Marshal(map[string]any{"profiles": lines})
	writeJSON(w, r, b)
}
