package sim

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The sink keeps what a channel is told, by name, and answers as asked.
func TestTheWebhookSinkKeepsWhatItIsTold(t *testing.T) {
	_, srv := newServer(t, Options{Nodes: 1, Pods: 1})
	post := func(path, body string) int {
		t.Helper()
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("/sim/webhook/ops", `{"event":"early-warning","text":"t"}`); code != http.StatusOK {
		t.Fatalf("POST answered %d", code)
	}
	if code := post("/sim/webhook/ops?answer=503", "not json"); code != http.StatusServiceUnavailable {
		t.Fatalf("POST ?answer=503 answered %d", code)
	}
	get := func(name string) []webhookMessage {
		t.Helper()
		resp, err := http.Get(srv.URL + "/sim/webhook/" + name)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct{ Messages []webhookMessage }
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out.Messages
	}
	got := get("ops")
	if len(got) != 2 || got[0].ContentType != "application/json" || string(got[0].JSON) != `{"event":"early-warning","text":"t"}` || got[1].Body != "not json" || got[1].JSON != nil || got[0].At.IsZero() {
		t.Fatalf("kept %+v", got)
	}
	if other := get("pager"); len(other) != 0 {
		t.Fatalf("another name kept %+v", other)
	}
	for range webhookKeep + 5 {
		post("/sim/webhook/many", "{}")
	}
	if n := len(get("many")); n != webhookKeep {
		t.Fatalf("kept %d", n)
	}
}
