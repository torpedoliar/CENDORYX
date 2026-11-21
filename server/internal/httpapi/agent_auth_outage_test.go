package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// A database outage during device authentication must answer 503 (retry), never 401: the
// agent treats 401 as "credential dead" and would drop its identity, stranding the fleet
// after a single Postgres restart.
func TestDeviceAuthOutageIsRetryableNotUnauthorized(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"database down", errors.New("failed to connect to postgres"), http.StatusServiceUnavailable},
		{"real bad credential", store.ErrDeviceUnauthenticated, http.StatusUnauthorized},
	} {
		h := New(Options{Enrollment: &fakeDevice{err: tc.err}, Agent: &fakeAgent{}, Now: time.Now})
		req := httptest.NewRequest(http.MethodPost, "/v1/agent/heartbeat", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer raw-token")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, rr.Code, tc.want)
		}
	}
}
