package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

// A question carries the zone the person reads times in (MX-77), and
// Sherlock is told it with the time.
func TestSherlockIsToldTheReadersZone(t *testing.T) {
	srv, ops, fake, _, _, svc := sherlockSetup(t, "ops@corp.example", nil)
	enableSherlock(t, srv, ops, `{"clusters":{"local":true},"model":"claude-opus-5-5","dailyUSD":20,"monthlyUSD":200}`)
	b, _ := json.Marshal(map[string]string{"question": "When did the last pod start?", "zone": "Europe/Paris"})
	if r, text := send(t, ops, http.MethodPost, srv.URL+"/api/v1/sherlock/ask", string(b)); r.StatusCode != http.StatusAccepted {
		t.Fatalf("ask %d %s", r.StatusCode, text)
	}
	svc.Wait()
	reqs := fake.Requests()
	if len(reqs) == 0 {
		t.Fatal("nothing reached the Claude API")
	}
	if !bytes.Contains(reqs[0], []byte(`The person reads times in Europe/Paris, where it is `)) {
		t.Fatalf("the zone is not in what Sherlock is told: %s", reqs[0])
	}
}
