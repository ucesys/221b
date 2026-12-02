// Package ui serves the browser app built into the binary.
package ui

import (
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

// The build copies web/dist here before compiling; a checkout without a web
// build holds only .gitkeep, and the server says so instead of an app.
//
//go:embed all:dist
var dist embed.FS

// Handler serves the app: hashed assets are cached for a year, index.html
// never, and unknown paths fall back to index.html so links into the app
// work. The report page (Phase 12, IS-27) is a page of its own,
// report.html, served at /report and below it. A file of the app is sent
// gzipped where the build made a copy (check-29); a page never is.
func Handler() http.Handler {
	files, _ := fs.Sub(dist, "dist")
	return handler(files)
}

func handler(files fs.FS) http.Handler {
	index, err := fs.ReadFile(files, "index.html")
	report, reportErr := fs.ReadFile(files, "report.html")
	static := readStatic(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte("The browser app is not built into this binary. Run `make web` and rebuild, or use `make image`.\n"))
			return
		}
		p := path.Clean("/" + r.URL.Path)
		if p == "/report" || p == "/report.html" || strings.HasPrefix(p, "/report/") {
			page := index
			if reportErr == nil {
				page = report
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(withNonce(w.Header(), page))
			return
		}
		if p != "/" && p != "/index.html" {
			if f := static[strings.TrimPrefix(p, "/")]; f != nil {
				if strings.HasPrefix(p, "/assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				f.serve(w, r, files)
				return
			}
			// A missing file with an extension is a real 404, not a page.
			if path.Ext(p) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(withNonce(w.Header(), index))
	})
}

// compressed are the types of file the build gzips (web/gzip.ts), and
// what they are sent as: the same compressed or not. The type is named
// here, since one worked out from gzipped bytes would be gzip's.
var compressed = map[string]string{
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".json": "application/json",
	".svg":  "image/svg+xml",
	".txt":  "text/plain; charset=utf-8",
}

// staticFile is a file of the app, the same for everyone and readable
// before sign-in, and the size of the gzipped copy the build made of it,
// or 0. Nothing made for one request is here, so nothing compressed can
// hold what is somebody's own (BREACH). The bytes stay in the binary.
type staticFile struct {
	name   string
	gzSize int64
	tag    string // the content's hash, with no quotes
}

// readStatic reads the app's files but its pages, which are written anew
// for each load (withNonce). A gzipped copy belongs to its file, and is no
// file of its own.
func readStatic(files fs.FS) map[string]*staticFile {
	out := map[string]*staticFile{}
	_ = fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(name) == ".html" || path.Ext(name) == ".gz" {
			return nil
		}
		in, err := files.Open(name)
		if err != nil {
			return nil
		}
		defer in.Close()
		sum := sha256.New()
		size, err := io.Copy(sum, in)
		if err != nil {
			return nil
		}
		f := &staticFile{name: name, tag: base64.RawURLEncoding.EncodeToString(sum.Sum(nil)[:12])}
		if compressed[path.Ext(name)] != "" {
			if gz, err := fs.Stat(files, name+".gz"); err == nil && !gz.IsDir() && gz.Size() < size {
				f.gzSize = gz.Size()
			}
		}
		out[name] = f
		return nil
	})
	return out
}

// serve sends the file, gzipped where the browser takes it. The two have
// tags of their own, and Vary says which header chooses, so a cache in
// front gives nobody the one they cannot read. A part of a file (Range) is
// always a part of the plain one.
func (f *staticFile) serve(w http.ResponseWriter, r *http.Request, files fs.FS) {
	h := w.Header()
	if t := compressed[path.Ext(f.name)]; t != "" {
		h.Set("Content-Type", t)
	}
	name, tag := f.name, f.tag
	if f.gzSize > 0 {
		h.Add("Vary", "Accept-Encoding")
		if r.Header.Get("Range") == "" && acceptsGzip(r.Header.Values("Accept-Encoding")) {
			name, tag = f.name+".gz", f.tag+"-gz"
		}
	}
	in, err := files.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer in.Close()
	content, ok := in.(io.ReadSeeker)
	if !ok {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if name != f.name {
		h.Set("Content-Encoding", "gzip")
		// ServeContent leaves the length out of an encoded answer.
		h.Set("Content-Length", strconv.FormatInt(f.gzSize, 10))
	}
	h.Set("ETag", `"`+tag+`"`)
	http.ServeContent(w, r, f.name, time.Time{}, content)
}

// acceptsGzip says whether Accept-Encoding takes gzip: named, or by *
// where gzip is not named, with a quality above zero. No header takes
// none: what is not asked for may not be readable.
func acceptsGzip(accept []string) bool {
	any := false
	for _, part := range strings.Split(strings.Join(accept, ","), ",") {
		coding, params, _ := strings.Cut(part, ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding != "gzip" && coding != "x-gzip" && coding != "*" {
			continue
		}
		takes := true
		for _, param := range strings.Split(params, ";") {
			if k, v, ok := strings.Cut(param, "="); ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
				takes = err == nil && q > 0
			}
		}
		if coding != "*" {
			return takes
		}
		any = takes
	}
	return any
}

// withNonce gives the page a nonce for the style sheets the YAML editor
// makes at runtime (M-06): the CSP's style-src allows that nonce, and the
// page carries it in a meta tag the editor reads. The page is never
// cached, so each load has a nonce of its own. A CSP set by the server
// without style-src 'self' is left as it is.
func withNonce(h http.Header, index []byte) []byte {
	csp := h.Get("Content-Security-Policy")
	if !strings.Contains(csp, "style-src 'self'") {
		return index
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return index
	}
	nonce := base64.StdEncoding.EncodeToString(b[:])
	h.Set("Content-Security-Policy", strings.Replace(csp, "style-src 'self'", "style-src 'self' 'nonce-"+nonce+"'", 1))
	meta := `<meta name="csp-nonce" content="` + nonce + `" />`
	return []byte(strings.Replace(string(index), "</head>", meta+"</head>", 1))
}
