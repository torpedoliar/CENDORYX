// Package webui serves the dashboard build from inside the binary (pilot plan Task 7), with
// the same headers the nginx container used (web/web.conf): a strict CSP, no framing,
// immutable caching for hashed assets, no caching for the entry document, gzip for text,
// and the SPA fallback (every unknown path is index.html; the app routes by hash).
//
// The build is copied into site/ by the release script (deploy/build-release.*) before
// `go build`. A binary built without it serves no dashboard and says so.
package webui

import (
	"compress/gzip"
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
)

//go:embed all:site
var embedded embed.FS

// CSP allows only this origin: the embedded dashboard calls the API on the same origin.
const CSP = "default-src 'self'; connect-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; font-src 'self' data:; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"

// Handler serves the embedded build. ok is false when the binary carries no dashboard.
func Handler() (h http.Handler, ok bool) {
	site, err := fs.Sub(embedded, "site")
	if err != nil {
		return nil, false
	}
	return New(site)
}

// New serves a dashboard build from fsys (tests pass a fstest.MapFS).
func New(fsys fs.FS) (http.Handler, bool) {
	index, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		return nil, false
	}
	return &server{fsys: fsys, index: index}, true
}

type server struct {
	fsys  fs.FS
	index []byte
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", CSP)
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name != "" && name != "index.html" {
		if data, err := fs.ReadFile(s.fsys, name); err == nil {
			if strings.HasPrefix(name, "assets/") {
				h.Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				h.Set("Cache-Control", "no-cache")
			}
			s.write(w, r, name, data)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			// A missing hashed asset is a stale page asking for an old build: 404, never
			// index.html served as JavaScript.
			http.NotFound(w, r)
			return
		}
	}
	h.Set("Cache-Control", "no-cache")
	s.write(w, r, "index.html", s.index)
}

var gzPool = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed); return w }}

func (s *server) write(w http.ResponseWriter, r *http.Request, name string, data []byte) {
	ctype := mime.TypeByExtension(path.Ext(name))
	if ctype == "" {
		ctype = http.DetectContentType(data)
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Add("Vary", "Accept-Encoding")
	compressible := strings.HasPrefix(ctype, "text/") || strings.Contains(ctype, "javascript") ||
		strings.Contains(ctype, "json") || strings.Contains(ctype, "svg")
	if !compressible || len(data) < 1024 || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	gz := gzPool.Get().(*gzip.Writer)
	gz.Reset(w)
	_, _ = gz.Write(data)
	_ = gz.Close()
	gzPool.Put(gz)
}
