package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/db"
	"github.com/ucesys/221b/server/internal/earlywarnings"
	"github.com/ucesys/221b/server/internal/firetest"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/profiles"
	"github.com/ucesys/221b/server/internal/stats"
)

// Administration › Observability › Profiles (MX-43): a cluster's last
// passes, what its profiles cover, what changed since the pass before,
// what has too little history, each list cut with its count said, and
// every profile for the CSV; a SuperAdmin's alone.
func TestObservabilityProfiles(t *testing.T) {
	ctx := context.Background()
	store := profiles.NewMemory()
	first := time.Date(2026, 12, 16, 3, 30, 0, 0, time.UTC)
	second := first.Add(24 * time.Hour)
	pass := func(at time.Time, state, why string, removed int) {
		t.Helper()
		p := profiles.Pass{ID: db.NewID(), Cluster: "local", Started: at}
		if err := store.StartPass(ctx, p); err != nil {
			t.Fatal(err)
		}
		if state == profiles.PassRunning {
			return
		}
		end := at.Add(3 * time.Minute)
		p.Ended, p.State, p.Error, p.Removed, p.Profiled, p.Capped, p.Queries = &end, state, why, removed, 4, 2, 935
		if err := store.EndPass(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	made := func(at time.Time, name, kind string) stats.Profile {
		return stats.Profile{Object: firetest.Object{Cluster: "local", Kind: "Deployment", Namespace: "analytics", Name: name}, WatchedFor: stats.WatchedCatalogue,
			CatalogueKey: "workload.memory-floor", Metric: "container_memory_working_set_bytes", Kind: kind, Median: 5, Low: 1, High: 9, Min: -2, Max: 12, Samples: 40,
			HistoryStart: at.Add(-10 * time.Hour), HistoryEnd: at, Excluded: time.Hour, ProfiledAt: at}
	}
	write := func(list ...stats.Profile) {
		t.Helper()
		if err := store.Upsert(ctx, list); err != nil {
			t.Fatal(err)
		}
	}
	limits, limitsErr := profiles.Limits{PerCluster: 500, Budget: 30 * time.Minute}, error(nil)
	srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
		o.Metrics, o.Profiles, o.EarlyWarnings = metrics.New(metrics.Options{Enabled: true}), store, earlywarnings.NewMemory()
		o.ProfileLimits = func(context.Context) (profiles.Limits, error) { return limits, limitsErr }
	})
	url := srv.URL + "/api/v1/admin/observability/profiles"
	get := func(query string) profilesView {
		t.Helper()
		resp, body := send(t, c, http.MethodGet, url+query, "")
		var v profilesView
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &v) != nil || strings.Contains(body, "null") {
			t.Fatalf("%s %s", resp.Status, body)
		}
		return v
	}
	// Before the first pass.
	if v := get(""); !v.Kept || v.Cluster != "local" || len(v.Clusters) != 1 || v.Clusters[0].Name != "Here" || v.Limit != 500 || v.BudgetMinutes != 30 || len(v.Passes) != 0 || v.Since != nil {
		t.Fatalf("before the first pass: %+v", v)
	}
	pass(first, profiles.PassDone, "", 0)
	write(made(first, "a", stats.ProfileNoisy), made(first, "b", stats.ProfileTooLittleHistory))
	pass(second, profiles.PassPartial, "the time budget of 30 minutes ended", 7)
	write(made(second, "a", stats.ProfileTrending), made(second, "b", stats.ProfileTooLittleHistory), made(second, "c", stats.ProfileNoisy))
	// One that failed since, and one that runs: what changed is still the
	// last pass that wrote profiles.
	pass(second.Add(time.Hour), profiles.PassFailed, "no answer", 0)
	pass(second.Add(2*time.Hour), profiles.PassRunning, "", 0)
	v := get("?cluster=local")
	if len(v.Passes) != 4 || v.Passes[0].State != "running" || v.Passes[0].Ended != nil || v.Passes[1].Error != "no answer" || v.Passes[2].Queries != 935 || v.Passes[2].Capped != 2 {
		t.Fatalf("the passes: %+v", v.Passes)
	}
	if v.Since == nil || !v.Since.Equal(second) || v.Removed != 7 || v.Profiles != 3 || fmt.Sprint(v.Kinds) != "[{Deployment noisy 1} {Deployment too-little-history 1} {Deployment trending 1}]" {
		t.Fatalf("the coverage: %+v", v)
	}
	if v.Changed.Count != 1 || v.Changed.Rows[0] != (profileRow{ObjectKind: "Deployment", Namespace: "analytics", Name: "a", WatchedFor: "catalogue", Check: "Memory floor",
		Metric: "container_memory_working_set_bytes", Kind: "trending", KindBefore: "noisy", HistorySeconds: 9 * 3600}) {
		t.Fatalf("what changed: %+v", v.Changed)
	}
	if v.New.Count != 1 || v.New.Rows[0].Name != "c" || v.TooLittle.Count != 1 || v.TooLittle.Rows[0].Name != "b" {
		t.Fatalf("new %+v, too little %+v", v.New, v.TooLittle)
	}
	// A long list is cut, its count said; the download has every one.
	var many []stats.Profile
	for i := range reviewRows + 5 {
		many = append(many, made(second, fmt.Sprintf("n%03d", i), stats.ProfileTooLittleHistory))
	}
	write(many...)
	if v := get(""); v.TooLittle.Count != reviewRows+6 || len(v.TooLittle.Rows) != reviewRows {
		t.Fatalf("a long list: %d of %d", len(v.TooLittle.Rows), v.TooLittle.Count)
	}
	resp, body := send(t, c, http.MethodGet, url+"/local", "")
	var all struct{ Profiles []profileLine }
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &all) != nil || len(all.Profiles) != reviewRows+8 {
		t.Fatalf("every profile: %s, %d", resp.Status, len(all.Profiles))
	}
	if p := all.Profiles[0]; p.Name != "a" || p.Unit != "bytes" || p.Median != 5 || p.Low != 1 || p.High != 9 || p.Min != -2 || p.Max != 12 || p.Samples != 40 || !p.ProfiledAt.Equal(second) {
		t.Fatalf("a line: %+v", p)
	}
	for _, u := range []string{url + "?cluster=nowhere", url + "/nowhere"} {
		if resp, _ := send(t, c, http.MethodGet, u, ""); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %s", u, resp.Status)
		}
	}
	viewer := signIn(t, srv, "viewer@corp.example")
	for _, u := range []string{url, url + "/local"} {
		if resp, _ := send(t, viewer, http.MethodGet, u, ""); resp.StatusCode != http.StatusForbidden {
			t.Errorf("a viewer at %s: %s", u, resp.Status)
		}
	}
	// Early warnings says the same cap; what cannot be read is the built-in
	// limits, as the pass takes them.
	var ew earlyWarningsView
	if _, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/observability/early-warnings", ""); json.Unmarshal([]byte(body), &ew) != nil || ew.SeriesCap != 500 {
		t.Errorf("Early warnings' cap: %d", ew.SeriesCap)
	}
	limitsErr = errors.New("the database is away")
	if v := get(""); v.Limit != profiles.DefaultPerCluster || v.BudgetMinutes != profiles.DefaultPassMinutes {
		t.Errorf("with no option to read: %+v", v)
	}
}

// A console that keeps no profiles says so.
func TestObservabilityProfilesWithNone(t *testing.T) {
	srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) { o.Metrics = metrics.New(metrics.Options{Enabled: true}) })
	resp, body := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/observability/profiles", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"kept":false`) {
		t.Fatalf("%s %s", resp.Status, body)
	}
	if resp, _ := send(t, c, http.MethodGet, srv.URL+"/api/v1/admin/observability/profiles/local", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("every profile: %s", resp.Status)
	}
}
