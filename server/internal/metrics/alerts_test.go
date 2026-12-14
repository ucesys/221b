package metrics

import (
	"errors"
	"net/http"
	"testing"
	"time"
)

// TestAlertsReadsTheStoresAlerts: /api/v1/alerts as a real Prometheus 3.12
// answers it (labels, annotations, state, activeAt, value), read as the
// console with nothing narrowed (MX-27).
func TestAlertsReadsTheStoresAlerts(t *testing.T) {
	p := newProm(t)
	p.answer("/api/v1/alerts", `{"status":"success","data":{"alerts":[`+
		`{"labels":{"alertname":"Watchdog","severity":"none"},"annotations":{"summary":"An alert that should always be firing."},"state":"firing","activeAt":"2026-12-01T09:00:00.12345Z","value":"1e+00"},`+
		`{"labels":{"alertname":"KubeStatefulSetReplicasMismatch","namespace":"shop","statefulset":"db","pod":"kube-state-metrics-5d8f6b7c9-x4k2m","severity":"warning"},"annotations":{"description":"StatefulSet shop/db has not matched the expected number of replicas for longer than 15 minutes.","runbook_url":"https://runbooks.example.com/kubestatefulsetreplicasmismatch"},"state":"pending","activeAt":"2026-12-01T09:58:30Z","value":"5e+00"},`+
		`{"state":"firing","activeAt":"2026-12-01T09:59:00Z","value":"1e+00"}]}}`)
	c, ctx := p.client(t, Limits{}), ctxT(t)
	got, err := c.Alerts(ctx)
	if err != nil || len(got) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	w := got[1]
	if w.State != AlertPending || w.Labels["statefulset"] != "db" || w.Annotations["runbook_url"] == "" || w.Value != "5e+00" || !w.ActiveAt.Equal(time.Date(2026, 12, 1, 9, 58, 30, 0, time.UTC)) {
		t.Errorf("%+v", w)
	}
	if got[0].State != AlertFiring || got[0].Labels["alertname"] != "Watchdog" {
		t.Errorf("%+v", got[0])
	}
	if got[2].Labels == nil || got[2].Annotations == nil {
		t.Error("an alert without labels has nil maps")
	}
	if q := p.lastQuery(); len(q) != 0 {
		t.Errorf("sent %v", q)
	}
	// The store's own error comes back as its own.
	p.handle("/api/v1/alerts", func(w http.ResponseWriter, r *http.Request) {
		writeProm(w, http.StatusServiceUnavailable, `{"status":"error","errorType":"unavailable","error":"the rule manager is not ready"}`)
	})
	var se *StoreError
	if _, err := c.Fresh().Alerts(ctx); !errors.As(err, &se) || se.Type != "unavailable" {
		t.Errorf("an error: %v", err)
	}
	p.answer("/api/v1/alerts", `{"status":"success","data":{"alerts":"none"}}`)
	if _, err := c.Fresh().Alerts(ctx); err == nil {
		t.Error("an answer that is not the API's")
	}
}
