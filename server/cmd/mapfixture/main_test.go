package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The fixture must expose the same routes the dashboard uses, so the browser harness can
// reproduce Range/206 and glyph behaviour from the stored fixture alone.
func newTestServer() http.Handler {
	tile := mvtTile()
	archive := pmtilesArchive(tile)
	style := styleJSON("/v1/maps/tiles.pmtiles", "/v1/maps/glyphs/{fontstack}/{range}.pbf")
	return newMux(archive, style, tile)
}

func TestTilesRangeAndHead(t *testing.T) {
	h := newTestServer()

	full := httptest.NewRecorder()
	h.ServeHTTP(full, httptest.NewRequest(http.MethodGet, "/v1/maps/tiles.pmtiles", nil))
	if full.Code != http.StatusOK {
		t.Fatalf("full archive = %d", full.Code)
	}
	if got := full.Header().Get("Accept-Ranges"); got != "bytes" {
		t.Fatalf("Accept-Ranges = %q", got)
	}
	if got := full.Header().Get("Last-Modified"); got == "" {
		t.Fatal("a fixed Last-Modified must be set for reproducible ServeContent")
	}

	part := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/maps/tiles.pmtiles", nil)
	req.Header.Set("Range", "bytes=0-126")
	h.ServeHTTP(part, req)
	if part.Code != http.StatusPartialContent {
		t.Fatalf("range = %d", part.Code)
	}
	if !strings.HasPrefix(part.Header().Get("Content-Range"), "bytes 0-126/") {
		t.Fatalf("Content-Range = %q", part.Header().Get("Content-Range"))
	}
	if !bytes.HasPrefix(part.Body.Bytes(), []byte("PMTiles")) {
		t.Fatalf("range body does not start with the archive magic: %q", part.Body.Bytes()[:min(16, part.Body.Len())])
	}

	head := httptest.NewRecorder()
	h.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/v1/maps/tiles.pmtiles", nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("head = %d body=%d", head.Code, head.Body.Len())
	}
}

func TestGlyphsTheStyleNeeds(t *testing.T) {
	h := newTestServer()
	// MapLibre requests "{fontstack}/{range}.pbf"; the style names the standard stack the
	// dashboard uses. The fixture must answer for it (a valid empty glyph PBF is enough:
	// the style declares glyphs but no label layer needs shaped outlines).
	// The space in the fontstack travels as %20 on the wire; net/http decodes it before
	// routing, so both spellings reach the same handler.
	for _, path := range []string{
		"/v1/maps/glyphs/Noto%20Sans%20Regular/0-255.pbf",
		"/v1/maps/glyphs/NotoSans/0-255.pbf",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", path, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/x-protobuf" {
			t.Fatalf("%s Content-Type = %q", path, got)
		}
	}
	// A glyph range outside the declared stack is not served.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/maps/glyphs/Other%20Font/0-255.pbf", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown fontstack = %d, want 404", rec.Code)
	}
}

// The fixture serves only its own in-memory data: no path from the request reaches the
// filesystem, and an unknown path is a plain 404.
func TestNoArbitraryFileAccess(t *testing.T) {
	h := newTestServer()
	for _, path := range []string{
		"/../go.mod", "/v1/maps/../../server/go.mod", "/debug/../go.mod", "/v1/maps/style.json/../../x",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code == http.StatusOK {
			t.Fatalf("%s = 200, the fixture must not serve files", path)
		}
	}
	// /debug/archive-size is diagnostic only and gone from the served surface.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/archive-size", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("/debug/archive-size = %d, want 404 (diagnostic route removed)", rec.Code)
	}
}
