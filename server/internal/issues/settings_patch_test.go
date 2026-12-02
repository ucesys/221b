package issues

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ucesys/221b/server/internal/kv"
)

// A save of some of the settings leaves the others as they are then, also
// those someone else changed since they were read (check-18).
func TestAPatchOfTheSettingsChangesWhatIsGivenAlone(t *testing.T) {
	s, who := New(Options{Backend: &kv.Memory{}}), admin
	h := s.Handler(func(*http.Request) (Caller, bool) { return who, true })
	call := func(method, body string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/issues/v1/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code, w.Body.String()
	}
	theirs := DefaultSettings()
	theirs.MatchThreshold, theirs.Company, theirs.RatePerHour = 66, "Example IT", 33
	theirs.Targets["1"] = Target{ResponseMinutes: 5, ResolveMinutes: 50}
	theirs.Webhook = Webhook{URL: "https://hooks.example.com/x", Events: []string{"opened"}}
	if _, err := s.SaveSettings(ctx, admin, theirs); err != nil {
		t.Fatal(err)
	}
	if code, body := call("PATCH", `{"company":" Acme IT "}`); code != http.StatusOK || !strings.Contains(body, `"company":"Acme IT"`) {
		t.Fatalf("%d %s", code, body)
	}
	want := theirs
	want.Company = "Acme IT"
	if got, _ := s.Settings(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %+v, want %+v", got, want)
	}
	// Each is given whole: the events are none now.
	if code, body := call("PATCH", `{"webhook":{"url":"https://hooks.example.com/y"}}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	want.Webhook = Webhook{URL: "https://hooks.example.com/y"}
	if got, _ := s.Settings(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("saved %+v, want %+v", got, want)
	}
	for body, why := range map[string]string{`{"matchThreshold":0}`: "match threshold", `{"other":1}`: "no issue setting", `{"reportURL":"https://x.example.com"}`: "no issue setting", `{"company":5}`: "not valid"} {
		if code, answer := call("PATCH", body); code != http.StatusBadRequest || !strings.Contains(answer, why) {
			t.Errorf("%s: %d %s", body, code, answer)
		}
	}
	who = operator
	if code, body := call("PATCH", `{"company":"Other"}`); code != http.StatusForbidden {
		t.Errorf("an operator: %d %s", code, body)
	}
	if got, _ := s.Settings(ctx); !reflect.DeepEqual(got, want) {
		t.Fatalf("a refused change was saved: %+v", got)
	}
}
