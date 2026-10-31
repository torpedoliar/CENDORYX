package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthAndReadiness(t *testing.T) {
	h := New()
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/healthz", 200, `"status":"ok"`},
		{"GET", "/readyz", 503, `"status":"not_ready"`},
		// A catch-all "/" route wins over method-not-allowed for unregistered methods.
		{"POST", "/healthz", 404, ""},
		{"GET", "/v1/devices", 404, ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
			if rr.Code != tc.code {
				t.Fatalf("status = %d, want %d", rr.Code, tc.code)
			}
			if tc.body != "" && !strings.Contains(rr.Body.String(), tc.body) {
				t.Errorf("body = %s, want it to contain %s", rr.Body.String(), tc.body)
			}
			if rr.Header().Get("Cache-Control") != "no-store" && tc.body != "" {
				t.Errorf("Cache-Control = %q", rr.Header().Get("Cache-Control"))
			}
		})
	}
}
