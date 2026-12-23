package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/lestrade"
	"github.com/ucesys/221b/server/internal/metrics"
)

// MX-52: the list and the drawer carry each anomaly's own points, as
// Lestrade kept them, for the row's Shape: [seconds, "value"] to four
// significant figures, with the usual range; none for one that has none,
// and as of a past moment only those taken by then. A row's points stay
// small enough for a list of hundreds.
func TestTheAnomaliesCarryTheirPointsMX52(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obs := observations(now)
	from := now.Add(-4 * time.Hour)
	var points []metrics.Point
	for i := range lestrade.SketchPoints {
		points = append(points, metrics.Point{T: from.Add(time.Duration(i) * 5 * time.Minute), V: 2147483648.123456 + float64(i)*1e7})
	}
	obs.list[0].Points, obs.list[0].Usual = points, &lestrade.Usual{Low: 1.8e9, High: 2.5e9}
	srv, viewer, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{"pods/kube-system": true}, withObservations(obs))
	base := srv.URL + "/api/v1/observability/anomalies"
	_, a, b := askAnomalies(t, viewer, base+"?unconfirmed=1")
	rows := map[string]anomalyRow{}
	for _, r := range a.Anomalies {
		rows[r.AnomalyID] = r
	}
	sk := rows["a1"].Sketch
	if sk == nil || len(sk.Points) != lestrade.SketchPoints || sk.Usual == nil || sk.Usual.Low != 1.8e9 || sk.Usual.High != 2.5e9 {
		t.Fatalf("a1's points: %+v\n%s", sk, b)
	}
	if p := sk.Points[0]; p[0] != float64(from.Unix()) || p[1] != "2.147e+09" {
		t.Fatalf("a point as Prometheus writes it, to four figures: %v", p)
	}
	// One without points has none; its row keeps its kind for the glyph.
	if r := rows["a2"]; r.Sketch != nil || r.Shape == "" {
		t.Fatalf("a2: %+v %q", r.Sketch, r.Shape)
	}
	// The points of one row, as written, stay near a kilobyte.
	raw, _ := json.Marshal(sk)
	if len(raw) > 1300 {
		t.Fatalf("a row's points take %d bytes: %s", len(raw), raw)
	}
	// As of a past moment, only those taken by then.
	_, a, _ = askAnomalies(t, viewer, base+"?unconfirmed=1&"+asOfQuery(from.Add(time.Hour)))
	for _, r := range a.Anomalies {
		if r.AnomalyID == "a1" && (r.Sketch == nil || len(r.Sketch.Points) != 13) {
			t.Fatalf("a1 as of an hour into its points: %+v", r.Sketch)
		}
	}
	// The drawer's answer carries them too.
	resp, body := send(t, viewer, http.MethodGet, base+"/a1", "")
	var v anomalyView
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &v) != nil || v.Sketch == nil || len(v.Sketch.Points) != lestrade.SketchPoints {
		t.Fatalf("the drawer: %d %s", resp.StatusCode, body)
	}
}
