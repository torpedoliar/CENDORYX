package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin, host string
		tls          bool
		want         bool
	}{
		{"http://localhost:5173", "localhost:5173", false, true},
		{"https://api.example.com", "api.example.com", false, true},
		{"https://api.example.com", "api.example.com", true, true},
		{"http://api.example.com", "api.example.com", true, false},         // http page vs a TLS server
		{"http://api.example.com", "api.example.com:80", false, true},      // default port omitted in Origin
		{"https://api.example.com", "api.example.com:443", false, true},    // default port omitted in Origin
		{"http://api.example.com:443", "api.example.com:443", true, false}, // scheme still differs
		{"http://evil.example.com", "api.example.com", false, false},
		{"http://localhost:5173", "localhost:5174", false, false},
		{"ftp://api.example.com", "api.example.com", false, false},
		{"not a url", "api.example.com", false, false},
	} {
		if got := sameOrigin(tc.origin, tc.host, tc.tls); got != tc.want {
			t.Errorf("sameOrigin(%q, %q, tls=%v) = %v, want %v", tc.origin, tc.host, tc.tls, got, tc.want)
		}
	}
}

func TestRequireWriteOriginPassesNonBrowserClients(t *testing.T) {
	opts := Options{AllowedOrigins: []string{"http://localhost:5173"}}
	h := requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), opts)
	for name, req := range map[string]*http.Request{
		"curl": httptest.NewRequest("POST", "/x", nil),
		"listed origin": func() *http.Request {
			r := httptest.NewRequest("POST", "/x", nil)
			r.Header.Set("Origin", "http://localhost:5173")
			return r
		}(),
		"same origin": func() *http.Request {
			r := httptest.NewRequest("POST", "/x", nil)
			r.Host = "api.example.com"
			r.Header.Set("Origin", "http://api.example.com")
			return r
		}(),
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNoContent {
			t.Errorf("%s: status = %d, want 204", name, rr.Code)
		}
	}
	rr := httptest.NewRecorder()
	bad := httptest.NewRequest("POST", "/x", nil)
	bad.Header.Set("Origin", "https://evil.example")
	h.ServeHTTP(rr, bad)
	if rr.Code != http.StatusForbidden {
		t.Errorf("foreign origin: status = %d, want 403", rr.Code)
	}
}
