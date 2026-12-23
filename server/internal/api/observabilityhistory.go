package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ucesys/221b/server/internal/alerthistory"
	"github.com/ucesys/221b/server/internal/metrics"
)

// --- Administration › Observability › History (MX-35, MX-36; the drawing
// AdminHistory) ---
//
// The page's one setting is the option observability.history_days, read
// and saved through the options' API as All options does. This says what
// it sets: how far back Alerts' As of reaches on each cluster, how far the
// charts reach (each store keeps its own days), and what the history
// holds now. A SuperAdmin's, as the rest of the page.

// historyView is the page's figures.
type historyView struct {
	// At is when they were read.
	At time.Time `json:"at"`
	// Days is the option's value; DaysError why it could not be read.
	Days      int    `json:"days,omitempty"`
	DaysError string `json:"daysError,omitempty"`
	// Kept is what the history holds; nil where the console keeps none.
	Kept *alerthistory.Kept `json:"kept,omitempty"`
	// Clusters are every cluster, by name.
	Clusters []historyCluster `json:"clusters"`
}

// historyCluster is how far back one cluster can be looked at.
type historyCluster struct {
	Cluster string `json:"cluster"`
	Name    string `json:"name"`
	// AsOfFrom is how far back Alerts' As of reaches: the latest of the
	// option's days, when the history began to be kept, and when the
	// cluster was connected; Bound says which ("days", "since" or
	// "connected").
	AsOfFrom *time.Time `json:"asOfFrom,omitempty"`
	Bound    string     `json:"bound,omitempty"`
	// Store is how far the charts reach: "kept" (StoreSeconds and
	// StoreFrom, from its last test), "untested", "none" or "off".
	Store        string     `json:"store"`
	StoreSeconds int64      `json:"storeSeconds,omitempty"`
	StoreFrom    *time.Time `json:"storeFrom,omitempty"`
}

func (s *Server) getObservabilityHistory(w http.ResponseWriter, r *http.Request) {
	if !s.isSuperAdmin(r) {
		jsonError(w, http.StatusForbidden, "Only a SuperAdmin sees how long alerts are kept.")
		return
	}
	now := s.opts.Now().UTC()
	v := historyView{At: now, Clusters: []historyCluster{}}
	if s.opts.AlertHistoryDays != nil {
		if d, err := s.opts.AlertHistoryDays(r.Context()); err != nil {
			v.DaysError = err.Error()
		} else {
			v.Days = d
		}
	}
	if k, ok := s.opts.AlertHistory.(alerthistory.Keeper); ok && k != nil {
		kept, err := k.Kept(r.Context())
		if err != nil {
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		v.Kept = &kept
	}
	list := s.metricClusters()
	sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
	for _, c := range list {
		hc := historyCluster{Cluster: c.ID, Name: c.Name, Store: "none"}
		if v.Kept != nil && v.Days > 0 {
			from, bound := now.Add(-time.Duration(v.Days)*24*time.Hour), "days"
			if v.Kept.Since != nil && v.Kept.Since.After(from) {
				from, bound = *v.Kept.Since, "since"
			}
			if !c.Added.IsZero() && c.Added.After(from) {
				from, bound = c.Added.UTC(), "connected"
			}
			hc.AsOfFrom, hc.Bound = &from, bound
		}
		switch {
		case s.opts.Metrics == nil:
		case !s.opts.Metrics.Enabled():
			hc.Store = "off"
		default:
			src, _, err := s.opts.Metrics.Effective(r.Context(), c.ID)
			switch {
			case err != nil || src.Kind == metrics.KindNone:
			case src.Test == nil || !src.Test.OK || src.Test.RetentionSeconds == 0:
				hc.Store = "untested"
			default:
				from := now.Add(-time.Duration(src.Test.RetentionSeconds) * time.Second)
				hc.Store, hc.StoreSeconds, hc.StoreFrom = "kept", src.Test.RetentionSeconds, &from
			}
		}
		v.Clusters = append(v.Clusters, hc)
	}
	b, _ := json.Marshal(v)
	writeJSON(w, r, b)
}
