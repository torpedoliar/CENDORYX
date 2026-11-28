package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/agentapk"
)

// The device listener must not become a second door to the dashboard: devices need
// /v1/agent/* and the provisioning APK, and the dashboard owns everything else on its own
// listener. Zero is not enough: a route registered for the dashboard must answer 404 here.
func TestAgentListenerServesOnlyDeviceRoutes(t *testing.T) {
	h := New(Options{Auth: &fakeAuth{}, Devices: &fakeReader{}, Enrollment: &fakeDevice{}, Agent: &fakeAgent{}, Now: time.Now})
	agent := NewAgent(h)

	rr := httptest.NewRecorder()
	agent.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("healthz on the device listener = %d, want 200", rr.Code)
	}

	// A device route must still reach the handler (401 is the missing-credential answer,
	// which only requireDevice can produce) so the allowlist is not a blanket 404.
	rr = httptest.NewRecorder()
	agent.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/agent/heartbeat", strings.NewReader("{}")))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("heartbeat on the device listener = %d, want 401 from requireDevice", rr.Code)
	}

	for _, path := range []string{"/v1/auth/login", "/v1/devices", "/v1/setup", "/v1/instance/settings", "/readyz", "/v1/version", "/"} {
		rr = httptest.NewRecorder()
		agent.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != http.StatusNotFound {
			t.Errorf("%s on the device listener = %d, want 404", path, rr.Code)
		}
	}
}

// The provisioning APK is fetched by handsets without any credential, and the QR points at
// the device host when no dashboard URL is stored, so the path must survive the allowlist.
func TestAgentListenerServesTheProvisioningAPK(t *testing.T) {
	dir := t.TempDir()
	st, err := agentapk.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	h := New(Options{AgentAPK: st})
	agent := NewAgent(h)

	rr := httptest.NewRecorder()
	agent.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, AgentAPKPath, nil))
	// No APK uploaded: 404 comes from the handler's own "not found" answer, which still
	// proves the path reached it rather than the allowlist.
	if body := rr.Body.String(); rr.Code != http.StatusNotFound || !strings.Contains(body, "no agent APK has been uploaded") {
		t.Fatalf("provisioning APK on the device listener = %d %s, want the handler's own 404", rr.Code, body)
	}
}

// The dashboard listener keeps every route, so the allowlist never becomes the only way to
// reach the management API.
func TestDashboardListenerKeepsEveryRoute(t *testing.T) {
	h := New(Options{Auth: &fakeAuth{}, Devices: &fakeReader{}, Now: time.Now})
	for _, path := range []string{"/healthz", "/readyz", "/v1/devices"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code == http.StatusNotFound {
			t.Errorf("%s on the dashboard listener = 404, the dashboard must keep serving it", path)
		}
	}
}

// A demo deployment must not leak its unauthenticated inventory through the device listener
// even though both listeners share one handler source (design item 8).
func TestDemoInventoryIsNotServedOnTheDeviceListener(t *testing.T) {
	h := New(Options{Devices: &fakeReader{}, TenantID: "00000000-0000-0000-0000-000000000011"})
	agent := NewAgent(h)
	rr := httptest.NewRecorder()
	agent.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/devices", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("demo inventory on the device listener = %d, want 404", rr.Code)
	}
}

// The allowlist must judge the path the mux will actually route, not the raw spelling:
// otherwise /v1/agent/../v1/devices passes the prefix test and ServeMux redirects it to the
// dashboard route, turning the device port back into a door to the management API.
func TestAgentListenerRejectsDotDotTraversal(t *testing.T) {
	h := New(Options{Auth: &fakeAuth{}, Devices: &fakeReader{}})
	agent := NewAgent(h)
	for _, raw := range []string{
		"/v1/agent/../v1/devices",
		"/v1/agent/../../v1/devices",
		"/v1/agent/./../v1/devices",
		"/v1/agent/%2e%2e/v1/devices",
		"/v1/agent/../v1/setup",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://x"+raw, nil)
		rr := httptest.NewRecorder()
		agent.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Errorf("%s reached the dashboard (%d, Location %q)", raw, rr.Code, rr.Header().Get("Location"))
		}
	}
}
