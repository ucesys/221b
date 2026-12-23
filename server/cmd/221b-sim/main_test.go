package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ucesys/221b/server/internal/sim/promsim"
)

// TestPromDirect: the simulated Prometheus at its direct address asks for
// the credential it was given, and only that.
func TestPromDirect(t *testing.T) {
	p, err := promsim.New(promsim.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"token:x", "basic:nopassword"} {
		if _, err := promDirect(p, bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	try := func(h http.Handler, set func(*http.Request)) int {
		srv := httptest.NewServer(h)
		defer srv.Close()
		req, _ := http.NewRequest("GET", srv.URL+"/api/v1/query?query=1", nil)
		if set != nil {
			set(req)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	open, _ := promDirect(p, "")
	if code := try(open, nil); code != 200 {
		t.Fatalf("with no credential asked: %d", code)
	}
	bearer, _ := promDirect(p, "bearer:fake-token")
	for name, c := range map[string]struct {
		set  func(*http.Request)
		code int
	}{
		"none":  {nil, 401},
		"wrong": {func(r *http.Request) { r.Header.Set("Authorization", "Bearer other") }, 401},
		"right": {func(r *http.Request) { r.Header.Set("Authorization", "Bearer fake-token") }, 200},
		"basic": {func(r *http.Request) { r.SetBasicAuth("fake-token", "") }, 401},
	} {
		if code := try(bearer, c.set); code != c.code {
			t.Errorf("bearer, %s: %d, want %d", name, code, c.code)
		}
	}
	basic, _ := promDirect(p, "basic:reader:fake-password")
	for name, c := range map[string]struct {
		set  func(*http.Request)
		code int
	}{
		"none":  {nil, 401},
		"wrong": {func(r *http.Request) { r.SetBasicAuth("reader", "other") }, 401},
		"right": {func(r *http.Request) { r.SetBasicAuth("reader", "fake-password") }, 200},
	} {
		if code := try(basic, c.set); code != c.code {
			t.Errorf("basic, %s: %d, want %d", name, code, c.code)
		}
	}
}
