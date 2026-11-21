package webui

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func site() fstest.MapFS {
	return fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>Cendoryx</title>" + strings.Repeat(" ", 2000))},
		"assets/app-1a2b.js": {Data: []byte("console.log('cendoryx');" + strings.Repeat("//pad\n", 400))},
		"assets/logo-9f.svg": {Data: []byte("<svg/>")},
		"favicon.svg":        {Data: []byte("<svg/>")},
	}
}

func get(h http.Handler, p string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, p, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The same headers web/web.conf set: CSP, framing, nosniff, caching per file kind.
func TestHeadersAndCaching(t *testing.T) {
	h, ok := New(site())
	if !ok {
		t.Fatal("no index")
	}
	idx := get(h, "/")
	if idx.Code != 200 || idx.Header().Get("Content-Security-Policy") != CSP || idx.Header().Get("X-Frame-Options") != "DENY" ||
		idx.Header().Get("Cache-Control") != "no-cache" || idx.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("index headers = %v", idx.Header())
	}
	if idx.Header().Get("Strict-Transport-Security") != "" {
		t.Fatal("HSTS over plain http")
	}
	asset := get(h, "/assets/app-1a2b.js", "X-Forwarded-Proto", "https")
	if asset.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || !strings.Contains(asset.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("asset headers = %v", asset.Header())
	}
	if asset.Header().Get("Strict-Transport-Security") == "" {
		t.Fatal("no HSTS behind an https proxy")
	}
}

// Unknown paths fall back to index.html (hash-routed SPA); a missing hashed asset is 404.
func TestSPAFallbackAndMissingAssets(t *testing.T) {
	h, _ := New(site())
	if w := get(h, "/settings/whatever"); w.Code != 200 || !strings.Contains(w.Body.String(), "<title>Cendoryx</title>") {
		t.Fatalf("fallback = %d", w.Code)
	}
	if w := get(h, "/assets/old-build.js"); w.Code != 404 {
		t.Fatalf("missing asset = %d", w.Code)
	}
	if w := get(h, "/../../etc/passwd"); w.Code != 200 || !strings.Contains(w.Body.String(), "Cendoryx") {
		t.Fatalf("traversal = %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", w.Code)
	}
}

func TestGzipForText(t *testing.T) {
	h, _ := New(site())
	w := get(h, "/assets/app-1a2b.js", "Accept-Encoding", "gzip, br")
	if w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("not gzipped: %v", w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if !strings.HasPrefix(string(body), "console.log") {
		t.Fatalf("body = %q", body[:20])
	}
	if w := get(h, "/favicon.svg", "Accept-Encoding", "gzip"); w.Header().Get("Content-Encoding") != "" {
		t.Fatal("a tiny file was gzipped")
	}
}

func TestNoBuildMeansNoDashboard(t *testing.T) {
	if _, ok := New(fstest.MapFS{"README.txt": {Data: []byte("x")}}); ok {
		t.Fatal("a build without index.html was served")
	}
}
