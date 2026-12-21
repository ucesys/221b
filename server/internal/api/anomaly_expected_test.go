package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ucesys/221b/server/internal/lestrade"
)

// An anomaly concluded Expected for this workload says so beside its risk,
// the reason without those words, whether a person marked it or the app
// concluded it; one not concluded says nothing more; a dismissal kept in
// the words of before MX-68 is answered in today's (MX-68, MX-69).
func TestAnAnomalySaysItWasConcludedExpectedMX68(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	obs := observations(now)
	at := time.Date(2026, 12, 21, 14, 2, 0, 0, time.UTC)
	d := lestrade.Dismissal{At: at, By: "viewer@corp.example", ByKind: lestrade.DismissedByPerson, Reason: "Normal for this workload: the nightly batch.", ReasonKind: lestrade.DismissNormal}
	for i := range obs.list {
		switch obs.list[i].ID {
		case "a2":
			obs.list[i].Risk, obs.list[i].Dismissed = lestrade.MarkedRisk(d, time.UTC), &d
		case "a3":
			obs.list[i].Risk = lestrade.Risk{Level: lestrade.RiskLow, Reason: "Expected for this workload: it changed with Helm release shop revision 15 at 14:02, and nothing was harmed."}
		case "a8":
			obs.list[i].Risk = lestrade.Risk{Level: lestrade.RiskHigh, Reason: "Within 10% of its limit."}
		}
	}
	srv, viewer, _, _, _, _ := multiSetupWith(t, "viewer@corp.example", map[string]bool{"pods/kube-system": true}, withObservations(obs))
	read := func(id string) string {
		t.Helper()
		resp, b := send(t, viewer, http.MethodGet, srv.URL+"/api/v1/observability/anomalies/"+id, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", id, resp.StatusCode, b)
		}
		return b
	}
	if b := read("a2"); !strings.Contains(b, `"risk":{"level":"low","reason":"Expected for this workload: marked by viewer@corp.example at 14:02.","expected":"marked by viewer@corp.example at 14:02."}`) ||
		!strings.Contains(b, `"reason":"Expected for this workload: the nightly batch."`) || strings.Contains(b, "Normal for this workload") {
		t.Errorf("a person's Expected:\n%s", b)
	}
	if b := read("a3"); !strings.Contains(b, `"expected":"it changed with Helm release shop revision 15 at 14:02, and nothing was harmed."`) {
		t.Errorf("the app's Expected:\n%s", b)
	}
	if b := read("a8"); !strings.Contains(b, `"risk":{"level":"high","reason":"Within 10% of its limit."}`) || strings.Contains(b, `"expected"`) {
		t.Errorf("one not concluded:\n%s", b)
	}
}
