package ui

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func gzipOf(t *testing.T, s string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var appScript = strings.Repeat("console.log('221B');\n", 200)

func appWithCopies(t *testing.T) (http.Handler, []byte) {
	t.Helper()
	gz := gzipOf(t, appScript)
	page := "<!doctype html><html><head><title>221B</title></head></html>"
	return handler(fstest.MapFS{
		"index.html":             {Data: []byte(page)},
		"index.html.gz":          {Data: gzipOf(t, page)},
		"report.html":            {Data: []byte(page)},
		"report.html.gz":         {Data: gzipOf(t, page)},
		"assets/main-abc123.js":  {Data: []byte(appScript)},
		"assets/main-abc123.css": {Data: []byte(".a{}")},
		// Not smaller, so not used.
		"assets/main-abc123.css.gz":  {Data: gzipOf(t, ".a{}")},
		"assets/main-abc123.js.gz":   {Data: gz},
		"assets/plex-abc123.woff2":   {Data: []byte("wOF2" + strings.Repeat("x", 100))},
		"favicon.svg":                {Data: []byte("<svg>" + strings.Repeat(" ", 2000) + "</svg>")},
		"favicon.svg.gz":             {Data: gzipOf(t, "<svg>"+strings.Repeat(" ", 2000)+"</svg>")},
		"assets/orphan-abc123.js.gz": {Data: gz},
	}), gz
}

func ask(h http.Handler, method, path string, headers map[string]string) *http.Response {
	r := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	rec.Header().Set("Content-Security-Policy", "style-src 'self'")
	h.ServeHTTP(rec, r)
	return rec.Result()
}

func body(t *testing.T, r *http.Response) []byte {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The app's files are sent as the gzipped copies the build made, to a
// browser that takes them (check-29).
func TestTheAppIsSentCompressed(t *testing.T) {
	h, gz := appWithCopies(t)
	r := ask(h, "GET", "/assets/main-abc123.js", map[string]string{"Accept-Encoding": "gzip, deflate, br, zstd"})
	if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("%d %v", r.StatusCode, r.Header)
	}
	for k, want := range map[string]string{
		"Content-Type":   "text/javascript; charset=utf-8",
		"Vary":           "Accept-Encoding",
		"Cache-Control":  "public, max-age=31536000, immutable",
		"Content-Length": strconv.Itoa(len(gz)),
	} {
		if got := r.Header.Get(k); got != want {
			t.Errorf("%s is %q, not %q", k, got, want)
		}
	}
	b := body(t, r)
	if !bytes.Equal(b, gz) {
		t.Fatal("not the copy the build made")
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil || string(plain) != appScript {
		t.Fatalf("it unpacks to something else: %v", err)
	}
	r = ask(h, "GET", "/favicon.svg", map[string]string{"Accept-Encoding": "gzip"})
	if r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("Content-Type") != "image/svg+xml" || r.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("favicon: %v", r.Header)
	}
	r = ask(h, "HEAD", "/assets/main-abc123.js", map[string]string{"Accept-Encoding": "gzip"})
	if r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("Content-Length") != strconv.Itoa(len(gz)) || len(body(t, r)) != 0 {
		t.Errorf("HEAD: %v", r.Header)
	}
}

// Who does not take gzip gets the file as it is, and the same Vary, so a
// cache in front keeps the two apart (check-29).
func TestTheAppIsSentPlainToWhoDoesNotTakeGzip(t *testing.T) {
	h, _ := appWithCopies(t)
	for _, accept := range []string{"", "identity", "br", "deflate, br;q=1.0", "gzip;q=0", "gzip; q=0.0, *", "*;q=0", "gzip;q=none", "xgzip"} {
		headers := map[string]string{}
		if accept != "" {
			headers["Accept-Encoding"] = accept
		}
		r := ask(h, "GET", "/assets/main-abc123.js", headers)
		if r.Header.Get("Content-Encoding") != "" || string(body(t, r)) != appScript {
			t.Errorf("%q got %v", accept, r.Header)
		}
		if r.Header.Get("Vary") != "Accept-Encoding" || r.Header.Get("Content-Length") != strconv.Itoa(len(appScript)) || r.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Errorf("%q: %v", accept, r.Header)
		}
	}
	for _, accept := range []string{"gzip", "GZIP", "gzip;q=0.5", "br;q=1.0, gzip; Q=0.8", "x-gzip", "*", "*;q=0, gzip", "identity;q=0.5, *;q=0.1"} {
		if r := ask(h, "GET", "/assets/main-abc123.js", map[string]string{"Accept-Encoding": accept}); r.Header.Get("Content-Encoding") != "gzip" {
			t.Errorf("%q got it plain", accept)
		}
	}
	// A part of it is a part of the plain file.
	r := ask(h, "GET", "/assets/main-abc123.js", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-9"})
	if r.StatusCode != 206 || r.Header.Get("Content-Encoding") != "" || string(body(t, r)) != appScript[:10] {
		t.Errorf("a range: %d %v", r.StatusCode, r.Header)
	}
}

// Each form has a tag of its own, and is not sent again while it is the
// same (check-29).
func TestTheAppsFilesHaveTags(t *testing.T) {
	h, _ := appWithCopies(t)
	gzip := map[string]string{"Accept-Encoding": "gzip"}
	gzTag := ask(h, "GET", "/favicon.svg", gzip).Header.Get("ETag")
	tag := ask(h, "GET", "/favicon.svg", nil).Header.Get("ETag")
	if !strings.HasPrefix(gzTag, `"`) || !strings.HasPrefix(tag, `"`) || gzTag == tag {
		t.Fatalf("tags %s and %s", gzTag, tag)
	}
	if other := ask(h, "GET", "/assets/main-abc123.js", nil).Header.Get("ETag"); other == tag || other == "" {
		t.Errorf("another file's tag is %s", other)
	}
	r := ask(h, "GET", "/favicon.svg", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": gzTag})
	if r.StatusCode != http.StatusNotModified || len(body(t, r)) != 0 || r.Header.Get("ETag") != gzTag || r.Header.Get("Vary") != "Accept-Encoding" || r.Header.Get("Content-Length") != "" {
		t.Errorf("the same: %d %v", r.StatusCode, r.Header)
	}
	// nginx makes a tag weak when it compresses the plain form itself.
	if r := ask(h, "GET", "/favicon.svg", map[string]string{"If-None-Match": "W/" + tag}); r.StatusCode != http.StatusNotModified {
		t.Errorf("a weak tag: %d", r.StatusCode)
	}
	// The plain form's tag does not stand for the gzipped one.
	if r := ask(h, "GET", "/favicon.svg", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": tag}); r.StatusCode != 200 {
		t.Errorf("the other form's tag: %d", r.StatusCode)
	}
}

// Only the app's files are sent compressed. A page carries this load's
// nonce and is never compressed, even where a copy of it was made; a copy
// is no file of its own; a font, compressed already, is sent as it is
// (check-29).
func TestNoPageIsSentCompressed(t *testing.T) {
	h, _ := appWithCopies(t)
	for _, p := range []string{"/", "/index.html", "/nodes/worker-1", "/report", "/report/mine", "/report.html"} {
		r := ask(h, "GET", p, map[string]string{"Accept-Encoding": "gzip"})
		if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "" || r.Header.Get("Cache-Control") != "no-store" || r.Header.Get("ETag") != "" || !strings.Contains(string(body(t, r)), "csp-nonce") {
			t.Errorf("%s: %d %v", p, r.StatusCode, r.Header)
		}
	}
	for _, p := range []string{"/assets/plex-abc123.woff2", "/assets/main-abc123.css"} {
		r := ask(h, "GET", p, map[string]string{"Accept-Encoding": "gzip"})
		if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "" || r.Header.Get("Vary") != "" || r.Header.Get("ETag") == "" {
			t.Errorf("%s: %d %v", p, r.StatusCode, r.Header)
		}
	}
	for _, p := range []string{"/assets/main-abc123.js.gz", "/index.html.gz", "/assets/orphan-abc123.js.gz", "/assets/orphan-abc123.js"} {
		if r := ask(h, "GET", p, map[string]string{"Accept-Encoding": "gzip"}); r.StatusCode != 404 {
			t.Errorf("%s: %d", p, r.StatusCode)
		}
	}
}
