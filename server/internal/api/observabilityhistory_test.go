package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/metrics"
	"github.com/ucesys/221b/server/internal/views"
)

// Administration › Observability › History (MX-35, MX-36): the option's
// days, what the history keeps by kind, how far back As of reaches on each
// cluster (the days, when the history began, or when the cluster was
// connected, whichever is latest) and how far its store reaches; a
// SuperAdmin's alone.
func TestObservabilityHistory(t *testing.T) {
	since := time.Now().Add(-10 * 24 * time.Hour).UTC().Truncate(time.Second)
	hist := alerthistory.NewMemorySince(since)
	if err := hist.Look(context.Background(), "local", since.Add(time.Hour), func([]alerthistory.Alert) alerthistory.Changes {
		return alerthistory.Changes{Begin: []alerthistory.Alert{{Kind: views.AlertPod, ObjectKind: "Pod", Namespace: "web", Name: "a", Severity: "failed"}}}
	}); err != nil {
		t.Fatal(err)
	}
	days := 90
	var daysErr error
	for _, enabled := range []bool{true, false} {
		svc := metrics.New(metrics.Options{Enabled: enabled})
		srv, c, _, _, _, _ := multiSetupWith(t, "ops@corp.example", nil, func(o *Options) {
			o.Metrics, o.AlertHistory = svc, hist
			o.AlertHistoryDays = func(context.Context) (int, error) { return days, daysErr }
		})
		url := srv.URL + "/api/v1/admin/observability/history"
		resp, got := send(t, c, http.MethodGet, url, "")
		var v historyView
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(got), &v) != nil {
			t.Fatalf("%s %s", resp.Status, got)
		}
		if v.Days != 90 || v.Kept == nil || v.Kept.Kinds[0].Rows != 1 || v.Kept.Since == nil || !v.Kept.Since.Equal(since) || len(v.Clusters) != 1 {
			t.Fatalf("%+v", v)
		}
		cl := v.Clusters[0]
		if cl.Cluster != "local" || cl.AsOfFrom == nil || (cl.Bound != "since" && cl.Bound != "connected") || cl.AsOfFrom.Before(since) {
			t.Errorf("as of: %+v", cl)
		}
		if want := map[bool]string{true: "none", false: "off"}[enabled]; cl.Store != want {
			t.Errorf("store %q, want %q", cl.Store, want)
		}
		if enabled {
			// A tested source reaches as far as its store keeps.
			src := metrics.Source{Cluster: "local", Kind: metrics.KindProxy, Namespace: "monitoring", Service: "prom", Port: 9090}
			saved, err := svc.Repo().Save(context.Background(), src, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.Repo().NoteTest(context.Background(), "local", saved.Version, metrics.LastTest{At: time.Now(), OK: true, RetentionSeconds: 15 * 86400, ScrapeIntervalSeconds: 30}); err != nil {
				t.Fatal(err)
			}
			_, got = send(t, c, http.MethodGet, url, "")
			v = historyView{}
			_ = json.Unmarshal([]byte(got), &v)
			if cl := v.Clusters[0]; cl.Store != "kept" || cl.StoreSeconds != 15*86400 || cl.StoreFrom == nil || time.Since(*cl.StoreFrom) < 14*24*time.Hour {
				t.Errorf("a tested store: %+v", cl)
			}
			// A short history is bound by its days.
			days = 2
			_, got = send(t, c, http.MethodGet, url, "")
			v = historyView{}
			_ = json.Unmarshal([]byte(got), &v)
			if cl := v.Clusters[0]; cl.Bound != "days" && cl.Bound != "connected" {
				t.Errorf("two days: %+v", cl)
			}
			days, daysErr = 0, errors.New("the options cannot be read")
			_, got = send(t, c, http.MethodGet, url, "")
			v = historyView{}
			_ = json.Unmarshal([]byte(got), &v)
			if v.DaysError == "" || v.Clusters[0].AsOfFrom != nil {
				t.Errorf("days unknown: %+v", v)
			}
			days, daysErr = 90, nil
		}
		if resp, _ := send(t, signIn(t, srv, "viewer@corp.example"), http.MethodGet, url, ""); resp.StatusCode != http.StatusForbidden {
			t.Errorf("a viewer: %s", resp.Status)
		}
	}
}
