package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func (f *mdmFixture) checkNow(t *testing.T, h http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/instance/license/check-now", strings.NewReader("{}"))
	req.AddCookie(f.cookie)
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestCheckNowEndpoint(t *testing.T) {
	sa := newSyntheticAuthority(t)
	f := newMDMFixture(t, sa, sa.authority.KeyRing())

	// Offline (no License Server configured): 409 not_connected.
	if rr := f.checkNow(t, f.handler); rr.Code != http.StatusConflict || statusOf(t, rr) != "not_connected" {
		t.Fatalf("offline = %d %s", rr.Code, rr.Body.String())
	}

	// Connected to a server that fails: 200 with result=unreachable, no URL or error text.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer down.Close()
	raw, _ := json.Marshal(map[string]any{"url": down.URL})
	f.db.values["license.connection"] = raw

	rr := f.checkNow(t, f.handler)
	// The previous (offline) call consumed the throttle slot; wait it out via the 429 contract.
	if rr.Code == http.StatusTooManyRequests {
		if rr.Header().Get("Retry-After") == "" {
			t.Fatal("429 without Retry-After")
		}
		return
	}
	t.Fatalf("expected throttle right after the offline call, got %d %s", rr.Code, rr.Body.String())
}

func TestCheckNowResultAndStatusDTO(t *testing.T) {
	sa := newSyntheticAuthority(t)
	f := newMDMFixture(t, sa, sa.authority.KeyRing())
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer down.Close()
	raw, _ := json.Marshal(map[string]any{"url": down.URL})
	f.db.values["license.connection"] = raw

	rr := f.checkNow(t, f.handler)
	if rr.Code != http.StatusOK {
		t.Fatalf("check-now = %d %s", rr.Code, rr.Body.String())
	}
	var out struct{ Result, Message, At string }
	_ = json.Unmarshal([]byte(strings.ToLower(rr.Body.String())), &out)
	if out.Result != "unreachable" || out.Message == "" || out.At == "" {
		t.Fatalf("outcome = %s", rr.Body.String())
	}
	// Without the timestamp: its fraction of a second can spell 503.
	if strings.Contains(rr.Body.String(), down.URL) || strings.Contains(strings.ReplaceAll(strings.ToLower(rr.Body.String()), out.At, ""), "503") {
		t.Fatalf("outcome leaks internals: %s", rr.Body.String())
	}
	dto := f.getLicense(t)
	if dto["last_result"] != "unreachable" || dto["last_check_in_at"] == nil {
		t.Fatalf("GET /v1/license missing check-in fields: %v", dto)
	}
}

func TestCheckNowRequiresInstanceAdmin(t *testing.T) {
	sa := newSyntheticAuthority(t)
	f := newMDMFixture(t, sa, sa.authority.KeyRing())
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-2", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "o@example.com", InstanceAdmin: false}
	fa.created[string(auth.HashToken(f.cookie.Value))] = true
	h := New(Options{Auth: fa, LicenseLifecycle: f.lc, LicenseKeys: f.ring, AllowedOrigins: []string{"http://localhost:5173"}})
	if rr := f.checkNow(t, h); rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin = %d %s, want 403", rr.Code, rr.Body.String())
	}
}
