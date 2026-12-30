package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeSetup struct {
	pending bool
	code    []byte
	got     store.SetupInput
	calls   int
}

func (f *fakeSetup) SetupPending(context.Context) (bool, error) { return f.pending, nil }
func (f *fakeSetup) CheckSetupCode(_ context.Context, h []byte) (bool, error) {
	return f.pending && bytes.Equal(h, f.code), nil
}
func (f *fakeSetup) CompleteSetup(_ context.Context, h []byte, in store.SetupInput) (store.SetupResult, error) {
	f.calls++
	if !f.pending {
		return store.SetupResult{}, store.ErrSetupComplete
	}
	if !bytes.Equal(h, f.code) {
		return store.SetupResult{}, store.ErrSetupCode
	}
	f.got, f.pending = in, false
	return store.SetupResult{TenantID: "00000000-0000-0000-0000-000000000011", GroupID: testGroupID, AdminID: "admin-1"}, nil
}

const testSetupCode = "ABCDE-FGHIJ-KLMNO-PQRST"

func setupServer(t *testing.T) (http.Handler, *fakeSetup, *settingsBackend) {
	t.Helper()
	fs := &fakeSetup{pending: true, code: SetupCodeHash(testSetupCode)}
	be := &settingsBackend{rows: map[string][]byte{}}
	svc := settings.New(be, nil, settings.Defaults())
	fa := newFakeAuth(t, testPassword, "", "owner")
	idHolder := &identity.Holder{}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Enrollment: &fakeEnrollment{}, Now: time.Now, InstanceSettings: svc,
		AllowedOrigins: []string{"http://localhost:5173"}, LoginLimiter: ratelimit.New(50, 50),
		Setup:     NewSetupGate(fs, true),
		BuildInfo: &buildinfo.Info{Version: "0.2.0-setup-test"},
		Identity:  idHolder,
		EnsureIdentity: func(ctx context.Context, actor string) (identity.Identity, error) {
			return idHolder.Ensure(ctx, be, nil, actor, time.Now().UTC())
		},
	})
	return h, fs, be
}

func setupPost(h http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func completeBody(code string, extra map[string]any) string {
	b := map[string]any{"code": code, "organization": "PT Sinar Logam", "site_name": "Cikarang", "time_zone": "Asia/Jakarta",
		"group_name": "Gudang", "admin_name": "IT Admin", "admin_email": "IT@SinarLogam.example", "password": "a-long-enough-password",
		"dashboard_url": "https://mdm.example.com", "agent_host": "mdm-agent.example.com"}
	for k, v := range extra {
		b[k] = v
	}
	raw, _ := json.Marshal(b)
	return string(raw)
}

// While setup is pending everything but the wizard answers 503 setup_required.
func TestSetupGateBlocksTheAPIUntilSetupCompletes(t *testing.T) {
	h, _, _ := setupServer(t)
	for _, p := range []string{"/v1/auth/me", "/v1/devices", "/v1/agent/heartbeat", "/agent/cendoryx-agent.apk"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, p, nil))
		if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "setup_required") {
			t.Fatalf("%s = %d %s", p, rr.Code, rr.Body.String())
		}
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/setup", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"required":true`) {
		t.Fatalf("status = %d %s", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code == http.StatusServiceUnavailable && strings.Contains(rr.Body.String(), "setup_required") {
		t.Fatal("the health probe is gated")
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/version", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"0.2.0-setup-test"`) {
		t.Fatalf("/v1/version = %d %s", rr.Code, rr.Body.String())
	}
}

// A wrong code is refused and creates nothing; bad input is refused before the code is
// spent; the right code completes setup once, saves the network settings, and opens the API.
func TestSetupCompletesOnceWithTheRightCode(t *testing.T) {
	h, fs, be := setupServer(t)
	if rr := setupPost(h, "/v1/setup/verify", `{"code":"WRONG-CODE"}`); rr.Code != http.StatusForbidden {
		t.Fatalf("verify wrong = %d", rr.Code)
	}
	if rr := setupPost(h, "/v1/setup/verify", `{"code":"abcde fghij klmno pqrst"}`); rr.Code != http.StatusOK {
		t.Fatalf("verify right (typed loosely) = %d %s", rr.Code, rr.Body.String())
	}
	if rr := setupPost(h, "/v1/setup/complete", completeBody("WRONG", nil)); rr.Code != http.StatusForbidden || fs.calls != 0 {
		t.Fatalf("complete wrong code = %d calls=%d", rr.Code, fs.calls)
	}
	for name, extra := range map[string]map[string]any{
		"short password": {"password": "short"},
		"bad zone":       {"time_zone": "Mars/Base"},
		"bad email":      {"admin_email": "not-an-email"},
		"bad url":        {"dashboard_url": "ftp://x"},
		"bad mode":       {"device_mode": "kiosk"},
		"bad totp":       {"totp_secret": "JBSWY3DPEHPK3PXP", "totp_code": "000000"},
		"unknown field":  {"tenant_id": "x"},
	} {
		if rr := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, extra)); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, rr.Code, rr.Body.String())
		}
	}
	if fs.calls != 0 {
		t.Fatalf("invalid input reached the store %d times", fs.calls)
	}
	secret, _ := auth.NewTOTPSecret()
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	rr := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, map[string]any{"totp_secret": secret, "totp_code": code}))
	if rr.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", rr.Code, rr.Body.String())
	}
	if fs.got.AdminEmail != "it@sinarlogam.example" || fs.got.DeviceMode != "dedicated" || fs.got.TOTPSecret != secret ||
		!strings.HasPrefix(fs.got.PasswordHash, "$argon2id$") {
		t.Fatalf("store got %+v", fs.got)
	}
	if !strings.Contains(string(be.rows[settings.KeyDashboardURL]), "mdm.example.com") || !strings.Contains(string(be.rows[settings.KeyAgentHost]), "mdm-agent") {
		t.Fatalf("network settings not saved: %v", be.rows)
	}
	if be.lastAudit.TenantID != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("settings audit tenant = %s", be.lastAudit.TenantID)
	}
	if len(be.rows[identity.KeyInstanceID]) == 0 {
		t.Fatalf("expected setup completion to initialize instance identity: %v", be.rows)
	}
	// Closed for good, and the API is open.
	if rr := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, nil)); rr.Code != http.StatusGone {
		t.Fatalf("second run = %d", rr.Code)
	}
	me := httptest.NewRecorder()
	h.ServeHTTP(me, httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil))
	if me.Code != http.StatusUnauthorized {
		t.Fatalf("after setup /v1/auth/me = %d, want 401 (sign in)", me.Code)
	}
}

// The admin step proves the authenticator before the wizard moves on: the route needs the
// setup code, shares the setup limiter, never echoes or logs the secret, and closes with setup.
func TestSetupVerifiesTheAuthenticatorCodeEarly(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	h, fs, _ := setupServer(t)
	secret, _ := auth.NewTOTPSecret()
	step := uint64(time.Now().Unix() / 30)
	good, _ := auth.TOTPCode(secret, step)
	expired, _ := auth.TOTPCode(secret, step-10)
	body := func(setupCode, totpCode string) string {
		return `{"code":"` + setupCode + `","totp_secret":"` + secret + `","totp_code":"` + totpCode + `"}`
	}

	if rr := setupPost(h, "/v1/setup/totp/verify", body("WRONG-CODE", good)); rr.Code != http.StatusForbidden {
		t.Fatalf("wrong setup code = %d %s", rr.Code, rr.Body.String())
	}
	rr := setupPost(h, "/v1/setup/totp/verify", body(testSetupCode, expired))
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"totp_invalid"`) || strings.Contains(rr.Body.String(), secret) {
		t.Fatalf("expired code = %d %s", rr.Code, rr.Body.String())
	}
	rr = setupPost(h, "/v1/setup/totp/verify", body(testSetupCode, good))
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), secret) {
		t.Fatalf("right code = %d %s", rr.Code, rr.Body.String())
	}
	rr = setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, map[string]any{"totp_secret": secret, "totp_code": expired}))
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `"totp_invalid"`) || fs.calls != 0 {
		t.Fatalf("complete with an expired code = %d calls=%d %s", rr.Code, fs.calls, rr.Body.String())
	}
	if rr := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, map[string]any{"totp_secret": secret, "totp_code": good})); rr.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", rr.Code, rr.Body.String())
	}
	if rr := setupPost(h, "/v1/setup/totp/verify", body(testSetupCode, good)); rr.Code != http.StatusGone {
		t.Fatalf("after setup = %d, want 410", rr.Code)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("the authenticator secret reached the log: %s", logs.String())
	}

	limited, _, _ := setupServer(t)
	for i := 0; ; i++ {
		rr := setupPost(limited, "/v1/setup/totp/verify", body("WRONG-CODE", good))
		if rr.Code == http.StatusTooManyRequests {
			break
		}
		if i > 100 {
			t.Fatalf("wrong setup codes are never throttled: %d", rr.Code)
		}
	}
}

// The wizard's writes need the dashboard origin like every other write.
func TestSetupWritesRequireTheOrigin(t *testing.T) {
	h, _, _ := setupServer(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/setup/complete", strings.NewReader(completeBody(testSetupCode, nil)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d", rr.Code)
	}
}

func TestSetupStatusIncludesLANHostOnlyWhenPending(t *testing.T) {
	fs := &fakeSetup{pending: true, code: SetupCodeHash(testSetupCode)}
	be := &settingsBackend{rows: map[string][]byte{}}
	svc := settings.New(be, nil, settings.Defaults())
	fa := newFakeAuth(t, testPassword, "", "owner")
	h := New(Options{
		Auth:             fa,
		Devices:          &fakeReader{},
		Enrollment:       &fakeEnrollment{},
		Now:              time.Now,
		InstanceSettings: svc,
		AllowedOrigins:   []string{"http://localhost:5173"},
		LoginLimiter:     ratelimit.New(50, 50),
		Setup:            NewSetupGate(fs, true),
		ListenAddr:       "0.0.0.0:18080",
		AgentListenAddr:  "0.0.0.0:18443",
	})

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/setup", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/setup = %d %s", rr.Code, rr.Body.String())
	}
	var pending map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &pending); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if pending["required"] != true || len(pending) != 1 {
		t.Fatalf("GET /v1/setup while pending must only return {required:true}, got %s", rr.Body.String())
	}

	// Wrong setup code must fail 403 and never disclose suggested_agent_host or ports.
	badVerify := setupPost(h, "/v1/setup/verify", `{"code":"WRONG-CODE"}`)
	if badVerify.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/setup/verify wrong code = %d %s", badVerify.Code, badVerify.Body.String())
	}
	if strings.Contains(badVerify.Body.String(), "suggested_agent_host") || strings.Contains(badVerify.Body.String(), "agent_port") {
		t.Fatalf("wrong setup code leaked host/ports: %s", badVerify.Body.String())
	}

	// K3: inside a container the only addresses are its own, so nothing is suggested.
	orig := inContainer
	t.Cleanup(func() { inContainer = orig })
	inContainer = func() bool { return true }
	if got := setupPost(h, "/v1/setup/verify", `{"code":"`+testSetupCode+`"}`); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), `"suggested_agent_host":""`) {
		t.Fatalf("container verify = %d %s", got.Code, got.Body.String())
	}
	inContainer = func() bool { return false }

	// Valid setup code returns suggested_agent_host, agent_port, and dashboard_port.
	okVerify := setupPost(h, "/v1/setup/verify", `{"code":"`+testSetupCode+`"}`)
	if okVerify.Code != http.StatusOK {
		t.Fatalf("POST /v1/setup/verify valid code = %d %s", okVerify.Code, okVerify.Body.String())
	}
	var verified map[string]any
	if err := json.Unmarshal(okVerify.Body.Bytes(), &verified); err != nil {
		t.Fatalf("unmarshal verify: %v", err)
	}
	if verified["status"] != "valid" {
		t.Fatalf("verify status = %v, want valid", verified["status"])
	}
	if verified["agent_port"] != float64(18443) || verified["dashboard_port"] != float64(18080) {
		t.Fatalf("unexpected verify ports: %+v", verified)
	}
	suggested, hasSuggested := verified["suggested_agent_host"].(string)
	if !hasSuggested {
		t.Fatalf("expected suggested_agent_host key in verify response, got %+v", verified)
	}
	if suggested != "" {
		if !strings.HasSuffix(suggested, ":18443") || isLocalOrUnspecifiedHost(splitHostOptionalPort(suggested)) {
			t.Fatalf("invalid suggested_agent_host %q", suggested)
		}
	}

	// Complete setup and confirm GET /v1/setup no longer exposes anything and /v1/setup/verify returns 410.
	if done := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, nil)); done.Code != http.StatusCreated {
		t.Fatalf("complete = %d %s", done.Code, done.Body.String())
	}
	rrAfter := httptest.NewRecorder()
	h.ServeHTTP(rrAfter, httptest.NewRequest(http.MethodGet, "/v1/setup", nil))
	if rrAfter.Code != http.StatusOK {
		t.Fatalf("GET /v1/setup after = %d %s", rrAfter.Code, rrAfter.Body.String())
	}
	var after map[string]any
	if err := json.Unmarshal(rrAfter.Body.Bytes(), &after); err != nil {
		t.Fatalf("unmarshal after: %v", err)
	}
	if after["required"] != false || len(after) != 1 {
		t.Fatalf("after setup must only return {required:false}, got %s", rrAfter.Body.String())
	}
	if afterVerify := setupPost(h, "/v1/setup/verify", `{"code":"`+testSetupCode+`"}`); afterVerify.Code != http.StatusGone {
		t.Fatalf("verify after complete = %d, want 410", afterVerify.Code)
	}
}

func TestSetupCompleteRejectsLocalhostAgentHost(t *testing.T) {
	for _, host := range []string{
		"localhost",
		"localhost:8443",
		"mdm.localhost:8443",
		"127.0.0.1",
		"127.0.0.1:8443",
		"::1",
		"[::1]:8443",
		"0.0.0.0",
		"0.0.0.0:8443",
		"::",
	} {
		t.Run(host, func(t *testing.T) {
			h, fs, _ := setupServer(t)
			rr := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, map[string]any{
				"dashboard_url": "http://localhost:5173",
				"agent_host":    host,
			}))
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("host %q = %d %s, want 400", host, rr.Code, rr.Body.String())
			}
			if !strings.Contains(rr.Body.String(), `"invalid_request"`) {
				t.Fatalf("host %q body = %s, want invalid_request", host, rr.Body.String())
			}
			if fs.calls != 0 {
				t.Fatalf("store called %d times for rejected host %q", fs.calls, host)
			}
		})
	}

	// Dev dashboard_url on localhost is still allowed when agent_host is a non-loopback LAN/domain host.
	h, fs, _ := setupServer(t)
	rr := setupPost(h, "/v1/setup/complete", completeBody(testSetupCode, map[string]any{
		"dashboard_url": "http://localhost:5173",
		"agent_host":    "192.168.1.50:8443",
	}))
	if rr.Code != http.StatusCreated || fs.calls != 1 {
		t.Fatalf("valid LAN agent_host with localhost dashboard_url = %d calls=%d %s", rr.Code, fs.calls, rr.Body.String())
	}
}
