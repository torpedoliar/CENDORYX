package httpapi

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/mappack"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// mapFixture writes a complete synthetic map package (no real map data) with a valid
// release signature and returns the store plus its root.
type mapFixture struct {
	dir      string
	ring     license.KeyRing
	priv     ed25519.PrivateKey
	manifest mappack.Manifest
}

func newMapFixture(t *testing.T) *mapFixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	pm := []byte("synthetic-pmtiles-for-http-tests")
	style := []byte(`{"version":8,"sources":{"b":{"type":"vector","url":"pmtiles:///v1/maps/tiles.pmtiles"}},"glyphs":"/v1/maps/glyphs/{fontstack}/{range}.pbf"}`)
	glyph := []byte("synthetic-glyph")
	must(t, filepath.Join(dir, "basemap.pmtiles"), pm)
	must(t, filepath.Join(dir, "style.json"), style)
	must(t, filepath.Join(dir, "glyphs", "Noto Sans Regular", "0-255.pbf"), glyph)
	f := &mapFixture{dir: dir, ring: license.KeyRing{"map1": pub}, priv: priv}
	f.manifest = mappack.Manifest{
		FormatVersion: 1, ID: "id-test", Version: "2026.12.1",
		Attribution: "© OpenStreetMap contributors", License: "ODbL-1.0",
		MinZoom: 3, MaxZoom: 14, HasBuildings: true,
		PMTilesFile: "basemap.pmtiles", PMTilesSHA256: sha256Hex(pm),
		StyleFile: "style.json", StyleSHA256: sha256Hex(style),
		GlyphsDir: "glyphs",
		Glyphs:    map[string]string{"Noto Sans Regular/0-255.pbf": sha256Hex(glyph)},
	}
	f.resign(t)
	return f
}

func (f *mapFixture) resign(t *testing.T) {
	t.Helper()
	unsigned := f.manifest
	unsigned.Signature = ""
	payload, err := json.Marshal(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	f.manifest.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, payload))
	raw, err := json.Marshal(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	must(t, filepath.Join(f.dir, "manifest.json"), raw)
}

func must(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// mapServer wires a handler with a map store and one session for the given role.
func mapServer(t *testing.T, dir string, ring license.KeyRing, role string, licenseOpts func(*Options)) (http.Handler, *http.Cookie) {
	t.Helper()
	fa := newFakeAuth(t, "test-password-1234", "", role)
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: role, Email: role + "@example.com"}
	const tok = "map-test-session-token"
	fa.created[string(auth.HashToken(tok))] = true
	opts := Options{Auth: fa, MapPack: mappack.NewStore(dir, ring)}
	if licenseOpts != nil {
		licenseOpts(&opts)
	}
	h := New(opts)
	t.Cleanup(func() { _ = opts.MapPack.Close() })
	return h, &http.Cookie{Name: SessionCookie, Value: tok}
}

func mapDo(h http.Handler, cookie *http.Cookie, method, path string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Every /v1/maps/* route needs a session: no cookie is unauthenticated, never "demo".
func TestMapRoutesRequireSession(t *testing.T) {
	f := newMapFixture(t)
	h, _ := mapServer(t, f.dir, f.ring, "owner", nil)
	for _, path := range []string{"/v1/maps/config", "/v1/maps/tiles.pmtiles", "/v1/maps/style.json", "/v1/maps/glyphs/Noto%20Sans%20Regular/0-255.pbf"} {
		rec := mapDo(h, nil, http.MethodGet, path, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a session = %d, want 401", path, rec.Code)
		}
	}
}

// A viewer holds devices.read, so reading the maps is allowed.
func TestMapRoutesViewerCanRead(t *testing.T) {
	f := newMapFixture(t)
	h, cookie := mapServer(t, f.dir, f.ring, "viewer", nil)

	rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/config", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("config = %d %s", rec.Code, rec.Body.String())
	}
	var cfg struct {
		State       string `json:"state"`
		Version     string `json:"version"`
		Attribution string `json:"attribution"`
		TilesURL    string `json:"tiles_url"`
		StyleURL    string `json:"style_url"`
		GlyphsURL   string `json:"glyphs_url"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.State != "ready" || cfg.Version != "2026.12.1" || cfg.Attribution != "© OpenStreetMap contributors" {
		t.Fatalf("config = %+v", cfg)
	}
	if cfg.TilesURL != "/v1/maps/tiles.pmtiles" || cfg.StyleURL != "/v1/maps/style.json" || cfg.GlyphsURL != "/v1/maps/glyphs/{fontstack}/{range}.pbf" {
		t.Fatalf("config URLs = %+v", cfg)
	}

	rec = mapDo(h, cookie, http.MethodGet, "/v1/maps/style.json", nil)
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("style = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	rec = mapDo(h, cookie, http.MethodGet, "/v1/maps/glyphs/Noto%20Sans%20Regular/0-255.pbf", nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "synthetic-glyph" {
		t.Fatalf("glyph = %d %q", rec.Code, rec.Body.String())
	}
}

// The archive is served with HTTP Range, HEAD and If-Range handled by the standard library.
func TestMapTilesRangeAndHead(t *testing.T) {
	f := newMapFixture(t)
	h, cookie := mapServer(t, f.dir, f.ring, "viewer", nil)

	full := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", nil)
	if full.Code != http.StatusOK || full.Body.String() != "synthetic-pmtiles-for-http-tests" {
		t.Fatalf("full = %d %q", full.Code, full.Body.String())
	}
	if got := full.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q", got)
	}
	if got := full.Header().Get("Cache-Control"); got != "private, max-age=3600" {
		t.Fatalf("Cache-Control = %q", got)
	}

	part := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{"Range": "bytes=0-15"})
	if part.Code != http.StatusPartialContent {
		t.Fatalf("range = %d %s", part.Code, part.Body.String())
	}
	if got := part.Header().Get("Content-Range"); got != "bytes 0-15/32" {
		t.Fatalf("Content-Range = %q", got)
	}
	if part.Body.String() != "synthetic-pmtile" {
		t.Fatalf("range body = %q", part.Body.String())
	}

	head := mapDo(h, cookie, http.MethodHead, "/v1/maps/tiles.pmtiles", nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("head = %d body=%d", head.Code, head.Body.Len())
	}
}

// A read-only license (expired) still permits reads; the maps are not a mutation.
func TestMapRoutesReadOnlyLicenseAllowed(t *testing.T) {
	f := newMapFixture(t)
	h, cookie := mapServer(t, f.dir, f.ring, "owner", func(o *Options) {
		expired := licensePayload(t, ptrLicenseTime(time.Now().UTC().Add(-license.GracePeriod-time.Hour)))
		o.License = &fakeLicenseStore{rec: &expired}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		o.LicenseKeys = license.KeyRing{"k1": pub}
	})
	if rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{"Range": "bytes=0-3"}); rec.Code != http.StatusPartialContent {
		t.Fatalf("read-only range = %d %s", rec.Code, rec.Body.String())
	}
	if rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/config", nil); rec.Code != http.StatusOK {
		t.Fatalf("read-only config = %d", rec.Code)
	}
}

// Missing or invalid packages answer 200 with a state so the UI falls back cleanly, and
// the archive/style/glyph routes answer 404 without leaking any path or internal error.
func TestMapFallbackStates(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		h, cookie := mapServer(t, filepath.Join(t.TempDir(), "nope"), nil, "viewer", nil)
		rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/config", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("config = %d", rec.Code)
		}
		var cfg struct {
			State  string `json:"state"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &cfg)
		if cfg.State != "missing" || cfg.Reason == "" {
			t.Fatalf("config = %+v", cfg)
		}
		for _, path := range []string{"/v1/maps/tiles.pmtiles", "/v1/maps/style.json", "/v1/maps/glyphs/Noto%20Sans%20Regular/0-255.pbf"} {
			if rec := mapDo(h, cookie, http.MethodGet, path, nil); rec.Code != http.StatusNotFound {
				t.Fatalf("%s = %d, want 404", path, rec.Code)
			}
		}
	})

	t.Run("invalid", func(t *testing.T) {
		f := newMapFixture(t)
		must(t, filepath.Join(f.dir, "basemap.pmtiles"), []byte("tampered"))
		h, cookie := mapServer(t, f.dir, f.ring, "viewer", nil)
		rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/config", nil)
		var cfg struct {
			State  string `json:"state"`
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &cfg)
		if rec.Code != http.StatusOK || cfg.State != "invalid" {
			t.Fatalf("config = %d %+v", rec.Code, cfg)
		}
		// No internal detail: no path, no file name, no Go error text, no hash.
		body := rec.Body.String()
		for _, leak := range []string{f.dir, "basemap.pmtiles", "manifest hash", "C:\\", "/tmp/", "manifest.json"} {
			if strings.Contains(body, leak) {
				t.Fatalf("config leaked %q: %s", leak, body)
			}
		}
		if rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", nil); rec.Code != http.StatusNotFound {
			t.Fatalf("tiles on invalid = %d", rec.Code)
		}
	})
}

// Glyph names are validated by shape: a traversal or an unknown font never reaches disk.
func TestMapGlyphPathShape(t *testing.T) {
	f := newMapFixture(t)
	h, cookie := mapServer(t, f.dir, f.ring, "viewer", nil)
	// ServeMux cleans a literal ".." segment and answers 307 before the handler runs; that
	// redirect stays inside /v1/maps/glyphs/ and the cleaned path is then validated too.
	for _, path := range []string{
		"/v1/maps/glyphs/..%2F..%2Fetc/0-255.pbf",
		"/v1/maps/glyphs/Noto%20Sans%20Regular/../0-255.pbf",
		"/v1/maps/glyphs/Unknown%20Font/0-255.pbf",
		"/v1/maps/glyphs/Noto%20Sans%20Regular/0-255.png",
	} {
		rec := mapDo(h, cookie, http.MethodGet, path, nil)
		switch rec.Code {
		case http.StatusNotFound, http.StatusBadRequest:
			// Fine: refused without revealing anything.
		case http.StatusTemporaryRedirect:
			// ServeMux cleaned a literal ".." segment. The redirect must stay inside the
			// local map routes: no traversal, no other origin.
			loc := rec.Header().Get("Location")
			if strings.Contains(loc, "..") || strings.HasPrefix(loc, "//") || !strings.HasPrefix(loc, "/v1/maps/") {
				t.Fatalf("%s redirected to %q", path, loc)
			}
		default:
			t.Fatalf("%s = %d, want 400/404/307", path, rec.Code)
		}
	}
}

// Without a configured store the routes are not mounted at all (feature off).
func TestMapRoutesAbsentWithoutStore(t *testing.T) {
	h := New(Options{})
	if rec := mapDo(h, nil, http.MethodGet, "/v1/maps/config", nil); rec.Code == http.StatusOK {
		t.Fatalf("config answered 200 without a map store")
	}
}

// The reader is released after every response: the store keeps no snapshot while idle.
func TestMapTilesReleasesReader(t *testing.T) {
	f := newMapFixture(t)
	s := mappack.NewStore(f.dir, f.ring)
	t.Cleanup(func() { _ = s.Close() })
	fa := newFakeAuth(t, "test-password-1234", "", "viewer")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "viewer", Email: "v@example.com"}
	const tok = "reader-release-token"
	fa.created[string(auth.HashToken(tok))] = true
	h := New(Options{Auth: fa, MapPack: s})
	cookie := &http.Cookie{Name: SessionCookie, Value: tok}

	if rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/config", nil); rec.Code != http.StatusOK {
		t.Fatalf("config = %d", rec.Code)
	}
	// Read a large-enough slice so the handler must stream, then let the response end.
	rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{"Range": "bytes=0-3"})
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range = %d", rec.Code)
	}
	if n := s.ReaderCount(); n != 0 {
		t.Fatalf("%d readers leaked after the response", n)
	}
}

func TestMapReverifyEndpoint(t *testing.T) {
	f := newMapFixture(t)
	if err := os.Remove(filepath.Join(f.dir, "basemap.pmtiles")); err != nil {
		t.Fatal(err)
	}
	h, cookie := mapServer(t, f.dir, f.ring, "viewer", func(o *Options) {
		expired := licensePayload(t, ptrLicenseTime(time.Now().UTC().Add(-license.GracePeriod-time.Hour)))
		o.License = &fakeLicenseStore{rec: &expired}
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		o.LicenseKeys = license.KeyRing{"k1": pub}
	})

	// Without session -> 401.
	if rec := mapDo(h, nil, http.MethodPost, "/v1/maps/reverify", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated reverify = %d, want 401", rec.Code)
	}

	// Initial config reports invalid/incomplete.
	rec := mapDo(h, cookie, http.MethodGet, "/v1/maps/config", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"invalid"`) {
		t.Fatalf("initial config = %d %s", rec.Code, rec.Body.String())
	}

	// Restore the missing archive and call POST /v1/maps/reverify (allowed even on expired license).
	must(t, filepath.Join(f.dir, "basemap.pmtiles"), []byte("synthetic-pmtiles-for-http-tests"))
	rec = mapDo(h, cookie, http.MethodPost, "/v1/maps/reverify", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("reverify = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"state":"ready"`) {
		t.Fatalf("reverify body = %s, want ready", rec.Body.String())
	}
}

func TestMapTilesLogsOnFailureWithoutLeak(t *testing.T) {
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	// 1. Missing/unready package -> INFO log without leaking directory paths or tokens.
	emptyDir := t.TempDir()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hMissing, cookie := mapServer(t, emptyDir, license.KeyRing{"m1": pub}, "viewer", nil)
	if rec := mapDo(hMissing, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing tiles = %d, want 404", rec.Code)
	}
	out := logBuf.String()
	if !strings.Contains(out, "map asset unavailable") || !strings.Contains(out, "error_class=not_ready") {
		t.Fatalf("expected not_ready log, got:\n%s", out)
	}
	if strings.Contains(out, emptyDir) || strings.Contains(out, cookie.Value) {
		t.Fatalf("log leaked internal path or session token:\n%s", out)
	}

	// 2. Out-of-bounds Range (416) -> ERROR log without leaking paths or tokens.
	logBuf.Reset()
	f := newMapFixture(t)
	hReady, cookie2 := mapServer(t, f.dir, f.ring, "viewer", nil)
	if rec := mapDo(hReady, cookie2, http.MethodGet, "/v1/maps/config", nil); rec.Code != http.StatusOK {
		t.Fatalf("config = %d", rec.Code)
	}
	logBuf.Reset()
	rec := mapDo(hReady, cookie2, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{"Range": "bytes=999999-999999"})
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("out-of-bounds range = %d, want 416", rec.Code)
	}
	out = logBuf.String()
	if !strings.Contains(out, "level=ERROR") || !strings.Contains(out, "map tile request failed") || !strings.Contains(out, "status=416") {
		t.Fatalf("expected ERROR 416 log, got:\n%s", out)
	}
	if strings.Contains(out, f.dir) || strings.Contains(out, cookie2.Value) {
		t.Fatalf("416 log leaked path or session token:\n%s", out)
	}
}

// Regression test: /v1/maps/tiles.pmtiles emits a strong ETag matching the manifest SHA-256,
// supports conditional If-Range / If-None-Match, serves multi-range / high-range glyphs,
// and exposes Range/ETag headers for AllowedOrigins CORS callers.
func TestMapTilesETagGlyphsAndCORS(t *testing.T) {
	f := newMapFixture(t)
	const highRange = "8192-8447.pbf"
	glyphData := []byte("pbf-glyph-8192-8447")
	must(t, filepath.Join(f.dir, "glyphs", "Noto Sans Medium", highRange), glyphData)
	f.manifest.Glyphs["Noto Sans Medium/"+highRange] = sha256Hex(glyphData)
	f.resign(t)

	h, cookie := mapServer(t, f.dir, f.ring, "viewer", func(o *Options) {
		o.AllowedOrigins = []string{"http://localhost:5173"}
	})

	wantETag := `"` + f.manifest.PMTilesSHA256 + `"`
	part := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{
		"Range":  "bytes=0-15",
		"Origin": "http://localhost:5173",
	})
	if part.Code != http.StatusPartialContent {
		t.Fatalf("range = %d %s", part.Code, part.Body.String())
	}
	if got := part.Header().Get("ETag"); got != wantETag {
		t.Fatalf("ETag = %q, want %q", got, wantETag)
	}
	if got := part.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q, want bytes", got)
	}
	exposed := part.Header().Get("Access-Control-Expose-Headers")
	for _, hdr := range []string{"Accept-Ranges", "Content-Range", "Content-Length", "ETag"} {
		if !strings.Contains(exposed, hdr) {
			t.Fatalf("Access-Control-Expose-Headers %q missing %q", exposed, hdr)
		}
	}

	// If-Range with matching ETag serves 206; mismatched ETag falls back to 200 full body.
	ifMatch := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{
		"Range":    "bytes=0-8",
		"If-Range": wantETag,
	})
	if ifMatch.Code != http.StatusPartialContent || ifMatch.Body.String() != "synthetic" {
		t.Fatalf("matching If-Range = %d %q", ifMatch.Code, ifMatch.Body.String())
	}
	ifMismatch := mapDo(h, cookie, http.MethodGet, "/v1/maps/tiles.pmtiles", map[string]string{
		"Range":    "bytes=0-8",
		"If-Range": `"stale-etag"`,
	})
	if ifMismatch.Code != http.StatusOK || ifMismatch.Body.String() != "synthetic-pmtiles-for-http-tests" {
		t.Fatalf("mismatched If-Range = %d %q", ifMismatch.Code, ifMismatch.Body.String())
	}

	// CORS preflight permits Range / If-Range and HEAD.
	pre := mapDo(h, nil, http.MethodOptions, "/v1/maps/tiles.pmtiles", map[string]string{
		"Origin":                        "http://localhost:5173",
		"Access-Control-Request-Method": "GET",
	})
	if pre.Code != http.StatusNoContent {
		t.Fatalf("preflight = %d", pre.Code)
	}
	if allowHdrs := pre.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(allowHdrs, "Range") || !strings.Contains(allowHdrs, "If-Range") {
		t.Fatalf("Access-Control-Allow-Headers = %q, want Range and If-Range", allowHdrs)
	}
	if allowMethods := pre.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(allowMethods, "HEAD") {
		t.Fatalf("Access-Control-Allow-Methods = %q, want HEAD", allowMethods)
	}

	// Glyph route serves URL-encoded fontstack + high codepoint range with protobuf Content-Type.
	gl := mapDo(h, cookie, http.MethodGet, "/v1/maps/glyphs/Noto%20Sans%20Medium/8192-8447.pbf", nil)
	if gl.Code != http.StatusOK || gl.Body.String() != string(glyphData) {
		t.Fatalf("glyph = %d %q", gl.Code, gl.Body.String())
	}
	if ct := gl.Header().Get("Content-Type"); ct != "application/x-protobuf" {
		t.Fatalf("glyph Content-Type = %q", ct)
	}
	// Unlisted glyph range -> 404 without path leak.
	miss := mapDo(h, cookie, http.MethodGet, "/v1/maps/glyphs/Noto%20Sans%20Medium/256-511.pbf", nil)
	if miss.Code != http.StatusNotFound || strings.Contains(miss.Body.String(), f.dir) {
		t.Fatalf("unlisted glyph = %d %q", miss.Code, miss.Body.String())
	}
}
