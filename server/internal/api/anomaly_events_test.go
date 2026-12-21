package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/stats"
)

// MX-61, MX-63, MX-64: an anomaly's row carries what the leak test found,
// what the workload's other metric did, N of M pods and its cluster event;
// its drawer's answer lists the others of the event the person may see,
// not those of a namespace they may not.
func TestAnAnomalyCarriesItsLeakOtherMetricPodsAndEventMX64(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obs := observations(now)
	f := &obs.list[1].Finding // a2, shop's
	f.Kind = stats.FindingLeak
	f.Leak = &stats.Leak{Stage: stats.LeakAtCeiling, ClimbFor: 9 * time.Hour, Restarts: 2, Ceiling: 8e9, Pods: 2, PodsOf: 6}
	f.Together = &stats.Together{Other: "vCPU", Change: 0.02}
	f.Peers = &stats.Peers{Of: 6, Showing: 2, Words: "2 of 6 pods"}
	// a2 is the first of an event with a3, in web, and a5, in kube-system.
	obs.list[1].Event, obs.list[2].Event, obs.list[4].Event = "a2", "a2", "a2"
	srv, viewer, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{"pods/kube-system": true}, withObservations(obs))
	base := srv.URL + "/api/v1/observability/anomalies"
	_, list, body := askAnomalies(t, viewer, base+"?unconfirmed=1")
	rows := map[string]anomalyRow{}
	for _, r := range list.Anomalies {
		rows[r.AnomalyID] = r
	}
	r := rows["a2"]
	if r.Event != "a2" || rows["a3"].Event != "a2" || rows["a1"].Event != "" {
		t.Fatalf("the rows' events: %q %q %q\n%s", r.Event, rows["a3"].Event, rows["a1"].Event, body)
	}
	l := r.Finding.Leak
	if r.Finding.Kind != stats.FindingLeak || l == nil || l.Stage != stats.LeakAtCeiling || l.ClimbSeconds != 9*3600 || l.Restarts != 2 || l.Ceiling == nil || *l.Ceiling != 8e9 ||
		l.Pods != 2 || l.PodsOf != 6 || l.FollowsVCPU {
		t.Fatalf("the leak: %+v", l)
	}
	if tg := r.Finding.Together; tg == nil || tg.Other != "vCPU" || tg.Change != 0.02 || tg.Same {
		t.Fatalf("the other metric: %+v", tg)
	}
	if p := r.Finding.Peers; p == nil || p.Of != 6 || p.Showing != 2 {
		t.Fatalf("N of M pods: %+v", p)
	}
	if rows["a1"].Finding.Leak != nil || rows["a1"].Finding.Together != nil {
		t.Fatalf("a trend with no leak or other metric: %+v", rows["a1"].Finding)
	}
	resp, b := send(t, viewer, http.MethodGet, base+"/a2", "")
	var v anomalyView
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(b), &v) != nil {
		t.Fatalf("the drawer: %d %s", resp.StatusCode, b)
	}
	if len(v.EventOthers) != 1 || v.EventOthers[0].AnomalyID != "a3" || v.EventOthers[0].Name != "shop" || v.EventOthers[0].Kind != "Deployment" ||
		v.EventOthers[0].Cluster != "local" || v.EventOthers[0].State != lestrade.AnomalyUnconfirmed || v.EventUnread != "" {
		t.Fatalf("the others of its event: %+v %q", v.EventOthers, v.EventUnread)
	}
	// From a3's drawer, the first is the other.
	_, b = send(t, viewer, http.MethodGet, base+"/a3", "")
	v = anomalyView{}
	if json.Unmarshal([]byte(b), &v) != nil || len(v.EventOthers) != 1 || v.EventOthers[0].AnomalyID != "a2" {
		t.Fatalf("a3's others: %s", b)
	}
	// One of no event lists none.
	_, b = send(t, viewer, http.MethodGet, base+"/a1", "")
	v = anomalyView{}
	if json.Unmarshal([]byte(b), &v) != nil || len(v.EventOthers) != 0 {
		t.Fatalf("a1's others: %s", b)
	}
}

// The detection's thresholds are in All options, a SuperAdmin's, with the
// owner's defaults, and saved within their bounds (MX-60 to MX-65).
func TestTheDetectionsThresholdsAreInAllOptions(t *testing.T) {
	srv, _ := optionsWorldWith(t, lestrade.DetectionOptionGroup)
	sam, vic := signIn(t, srv, "sam"), signIn(t, srv, "vic")
	list, put := srv.URL+"/api/v1/admin/options", srv.URL+"/api/v1/admin/options/"+lestrade.DetectionOptionSet
	if r, _ := send(t, vic, http.MethodGet, list, ""); r.StatusCode != http.StatusForbidden {
		t.Errorf("a SuperViewer's: %d", r.StatusCode)
	}
	r, b := send(t, sam, http.MethodGet, list, "")
	for id, want := range map[string]string{lestrade.OptionHoldOffHours: "6", lestrade.OptionMinVCPU: "0.1", lestrade.OptionMinMiB: "64", lestrade.OptionTogetherPercent: "10",
		lestrade.OptionClimbHours: "6", lestrade.OptionProfileDays: "7", lestrade.OptionDipPercent: "5", lestrade.OptionLeakMediumHours: "12"} {
		if o := optionIn(t, b, id); r.StatusCode != http.StatusOK || string(o.Value) != want || o.Changed {
			t.Errorf("%s: %d %+v", id, r.StatusCode, o)
		}
	}
	vs := map[string]int{}
	for _, o := range lestrade.DetectionOptionGroup.Options() {
		vs[o.ID] = 0
	}
	raw, _ := json.Marshal(vs)
	versions := `"versions":` + string(raw)
	if r, b := send(t, sam, http.MethodPut, put, `{"values":{"observability.detect_dip_percent":60},`+versions+`}`); r.StatusCode != http.StatusBadRequest {
		t.Errorf("a dip of 60%%: %d %s", r.StatusCode, b)
	}
	r, b = send(t, sam, http.MethodPut, put, `{"values":{"observability.detect_hold_off_hours":2},`+versions+`}`)
	if o := optionIn(t, b, lestrade.OptionHoldOffHours); r.StatusCode != http.StatusOK || string(o.Value) != "2" || !o.Changed || o.UpdatedBy != "Sam" {
		t.Errorf("a hold-off of 2 hours: %d %+v", r.StatusCode, o)
	}
}
