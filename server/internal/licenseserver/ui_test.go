package licenseserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedUIServesWithSecurityHeaders(t *testing.T) {
	h := newTestHarness(t)
	rec := h.do(http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d, want 200", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("CSP = %q", csp)
	}
	if xfo := rec.Header().Get("X-Frame-Options"); xfo != "DENY" {
		t.Fatalf("X-Frame-Options = %q", xfo)
	}
	if nosniff := rec.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", nosniff)
	}
	if !strings.Contains(rec.Body.String(), "Cendoryx") {
		t.Fatal("embedded UI HTML missing Cendoryx marker")
	}

	req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	recJS := httptest.NewRecorder()
	h.handler.ServeHTTP(recJS, req)
	if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("GET /assets/app.js = %d ct=%q", recJS.Code, recJS.Header().Get("Content-Type"))
	}
}
