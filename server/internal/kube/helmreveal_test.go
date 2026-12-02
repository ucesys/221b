package kube

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
)

// A place tells apart keys that the listed paths do not (a dot, a slash,
// a list's item), each masked value has one, and what is there is what
// comes back, a long number with all its digits.
func TestAPlaceNamesOneMaskedValue(t *testing.T) {
	rec := `{"name":"shop","namespace":"web","version":2,"config":{"a.password":"fake-dot","a":{"password":"fake-nested"},
		"x/y~z":{"token":"fake-slash"},"passwords":["fake-0",{"":"fake-empty-key"}],"pin":1,"secretPin":12345678901234567890,
		"args":["--password","fake-flag"],"shown":"yes","passwordOff":false,"password":""}}`
	got, err := RecordValues([]byte(rec))
	if err != nil || got.Name != "shop" || got.Namespace != "web" || got.Version != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	var paths []string
	places := MaskedPlaces(ShowValues(got.Config, "", &paths))
	want := map[string]string{"/a.password": "fake-dot", "/a/password": "fake-nested", "/x~1y~0z/token": "fake-slash", "/passwords/0": "fake-0",
		"/passwords/1/": "fake-empty-key", "/secretPin": "12345678901234567890", "/args/1": "fake-flag"}
	if len(places) != len(want) || len(paths) != len(want) {
		t.Errorf("places %q for paths %q", places, paths)
	}
	for _, p := range places {
		if v, err := Reveal(got.Config, p); err != nil || v != want[p] {
			t.Errorf("%s: %q %v, want %q", p, v, err, want[p])
		}
	}
	for _, p := range []string{"/shown", "/pin", "/passwordOff", "/password", "/args/0", "/args/2", "/passwords", "/a", "/none", "/args/01", "/args/+1"} {
		if v, err := Reveal(got.Config, p); !errors.Is(err, ErrNotMasked) {
			t.Errorf("%s: %q %v", p, v, err)
		}
	}
	// A value that is the placeholder itself hides nothing.
	if _, err := Reveal(map[string]any{"password": MaskedValue, "note": MaskedValue}, "/note"); !errors.Is(err, ErrNotMasked) {
		t.Errorf("the placeholder as a value: %v", err)
	}
}

// What is uncovered is bounded, and a record that cannot be read says
// nothing of what it holds.
func TestWhatIsUncoveredIsBounded(t *testing.T) {
	big := map[string]any{"password": strings.Repeat("f", MaxRevealed+1)}
	if _, err := Reveal(big, "/password"); !errors.Is(err, ErrTooLong) {
		t.Errorf("a long value: %v", err)
	}
	big = map[string]any{"password": "fake", "note": strings.Repeat("n", maxValues)}
	if _, err := Reveal(big, "/password"); !errors.Is(err, ErrTooLong) {
		t.Errorf("values too long to be shown: %v", err)
	}
	many := make([]any, maxMasked+10)
	for i := range many {
		many[i] = MaskedValue
	}
	if n := len(MaskedPlaces(many)); n != maxMasked {
		t.Errorf("%d places", n)
	}
	var deep any = MaskedValue
	for range maxDepth + 1 {
		deep = map[string]any{"a": deep}
	}
	if p := MaskedPlaces(deep); len(p) != 0 {
		t.Errorf("a place too deep: %v", p)
	}
	if p := MaskedPlaces(map[string]any{strings.Repeat("k", MaxPlace): MaskedValue}); len(p) != 0 {
		t.Errorf("a place too long: %d", len(p[0]))
	}
	for _, bad := range []string{"", "hunter2", `{"config":"hunter2"}`, `{"config":{"password":"hunter2`} {
		if _, err := RecordValues([]byte(bad)); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// The newest record is the one of the highest revision, of Helm's own
// type, and nothing of the others stays.
func TestTheNewestRecordIsTheHighestRevision(t *testing.T) {
	sec := func(version string, typ corev1.SecretType) corev1.Secret {
		return corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "v" + version, Labels: map[string]string{"version": version}}, Type: typ, Data: map[string][]byte{"release": []byte("fake" + version)}}
	}
	items := []corev1.Secret{sec("9", HelmSecretType), sec("10", HelmSecretType), sec("x", HelmSecretType), sec("11", corev1.SecretTypeOpaque)}
	old := items[0].Data["release"]
	got := NewestRecord(items)
	if got == nil || got.Name != "v10" || string(got.Data["release"]) != "fake10" {
		t.Fatalf("%+v", got)
	}
	if items[0].Data != nil || strings.Contains(string(old), "fake") || items[3].Data != nil {
		t.Error("another record's data stays")
	}
	if NewestRecord(items[2:]) != nil {
		t.Error("a Secret that is no record was taken")
	}
}

// The newest record is listed live, as the person, for that release
// alone, with no warning logged; Kubernetes' refusal, and a release that
// is not there, are said as such.
func TestTheNewestReleaseIsReadAsThePerson(t *testing.T) {
	var asked []string
	code, items := http.StatusOK, `{"metadata":{"name":"v1","labels":{"version":"1"}},"type":"helm.sh/release.v1","data":{"release":"b25l"}},
		{"metadata":{"name":"v2","labels":{"version":"2"}},"type":"helm.sh/release.v1","data":{"release":"dHdv"}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.URL.Query().Get("labelSelector")+" by "+r.Header.Get("Impersonate-User"))
		w.Header().Add("Warning", `299 - "a webhook saw fake-value"`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if code != http.StatusOK {
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"no"}`))
			return
		}
		_, _ = w.Write([]byte(`{"kind":"SecretList","apiVersion":"v1","items":[` + items + `]}`))
	}))
	defer srv.Close()
	log := &recorded{}
	c, err := New(&rest.Config{Host: srv.URL, WarningHandlerWithContext: log}, Options{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	sec, err := c.NewestRelease(context.Background(), Person{User: "ann"}, "web", "shop")
	if err != nil || sec.Name != "v2" || string(sec.Data["release"]) != "two" {
		t.Fatalf("%+v %v", sec, err)
	}
	if want := []string{"GET /api/v1/namespaces/web/secrets name=shop,owner=helm by ann"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, want %q", asked, want)
	}
	items = ""
	if _, err := c.NewestRelease(context.Background(), Person{User: "ann"}, "web", "shop"); !apierrors.IsNotFound(err) {
		t.Errorf("no release: %v", err)
	}
	code = http.StatusForbidden
	if _, err := c.NewestRelease(context.Background(), Person{User: "ann"}, "web", "shop"); !apierrors.IsForbidden(err) {
		t.Errorf("a refusal: %v", err)
	}
	if len(log.got) > 0 {
		t.Errorf("a warning was logged: %v", log.got)
	}
}
