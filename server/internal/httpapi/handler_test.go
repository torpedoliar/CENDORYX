package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/attestation"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeReader struct {
	gotTenant string
	gotFilter store.Filter
	gotSize   int
	gotToken  string
	page      store.PageResult
	err       error
}

func (f *fakeReader) ListDevices(ctx context.Context, tenantID string, filter store.Filter, pageSize int, token string) (store.PageResult, error) {
	f.gotTenant, f.gotFilter, f.gotSize, f.gotToken = tenantID, filter, pageSize, token
	return f.page, f.err
}

func TestAttestationStatusEnforceFailsClosedWhenListIsUnavailable(t *testing.T) {
	cache := attestation.NewStatusCache(nil)
	if checkAttestationStatus(Options{AttestationStatus: cache, AttestationStatusMode: "enforce"}, nil, "test") {
		t.Fatal("enforce must reject when no status list has loaded")
	}
}

func TestAttestationStatusWarnAllowsWhenListIsUnavailable(t *testing.T) {
	cache := attestation.NewStatusCache(nil)
	if !checkAttestationStatus(Options{AttestationStatus: cache, AttestationStatusMode: "warn"}, nil, "test") {
		t.Fatal("warn mode should allow when no status list has loaded")
	}
}

func TestAttestationStatusDisabledWithoutCache(t *testing.T) {
	if !checkAttestationStatus(Options{}, nil, "test") {
		t.Fatal("unconfigured status checking must preserve the disabled behavior")
	}
}

func TestHealthAndReadinessWithoutStore(t *testing.T) {
	h := New(Options{})
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/healthz", 200, `"status":"ok"`},
		{"GET", "/readyz", 503, `"not_ready"`},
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
				t.Errorf("body = %s, want substring %s", rr.Body.String(), tc.body)
			}
		})
	}
}

func TestListDevicesPassesConfiguredTenantAndFilters(t *testing.T) {
	const siteID = "00000000-0000-0000-0000-000000000021"
	const groupID = "00000000-0000-0000-0000-000000000031"
	seen := time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	serial := "TC5200123"
	mfr := "Zebra Technologies"
	model := "TC52"
	f := &fakeReader{page: store.PageResult{
		Devices: []store.Device{{
			ID: "00000000-0000-0000-0000-0000000000aa", TenantID: "tenant-1",
			SiteID: siteID, GroupID: groupID, Name: "TC5200123", Platform: "android",
			ConnectionState: "online", ComplianceState: "unspecified", AttentionReasons: []string{},
			LastSeenAt: &seen, SerialNumber: &serial, Manufacturer: &mfr, Model: &model,
		}},
		NextToken: "o:25",
	}}
	h := New(Options{Devices: f, TenantID: "tenant-from-config"})

	req := httptest.NewRequest("GET", "/v1/devices?page_size=5&site_id=00000000-0000-0000-0000-000000000021&group_id=00000000-0000-0000-0000-000000000031&page_token=x", nil)
	// A tenant supplied by the caller must be ignored: only server config may scope reads.
	req.Header.Set("X-Cendoryx-Tenant", "attacker-tenant")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != 200 {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if f.gotTenant != "tenant-from-config" {
		t.Errorf("tenant used = %q, want server-configured tenant", f.gotTenant)
	}
	if f.gotFilter.SiteID != siteID || f.gotFilter.GroupID != groupID {
		t.Errorf("filter = %+v", f.gotFilter)
	}
	if f.gotSize != 5 || f.gotToken != "x" {
		t.Errorf("page = %d token=%q", f.gotSize, f.gotToken)
	}
	if rr.Header().Get(DemoModeHeader) != DemoModeValue {
		t.Errorf("missing demo mode header")
	}
	var body listDevicesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Devices) != 1 || body.Devices[0].Name != "TC5200123" || body.NextPageToken != "o:25" {
		t.Errorf("body = %+v", body)
	}
	if body.Devices[0].Manufacturer == nil || *body.Devices[0].Manufacturer != mfr || body.Devices[0].Model == nil || *body.Devices[0].Model != model {
		t.Errorf("manufacturer/model = %v / %v", body.Devices[0].Manufacturer, body.Devices[0].Model)
	}
	if body.Devices[0].LastSeenAt == nil || *body.Devices[0].LastSeenAt != "2026-10-31T12:00:00Z" {
		t.Errorf("last_seen_at = %v", body.Devices[0].LastSeenAt)
	}
	if body.Devices[0].AttentionReasons == nil {
		t.Errorf("attention_reasons must be an empty array, not null")
	}
}

func TestListDevicesValidationAndErrors(t *testing.T) {
	t.Run("invalid page size", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?page_size=0", nil))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rr.Code)
		}
	})
	t.Run("page size is clamped", func(t *testing.T) {
		f := &fakeReader{}
		h := New(Options{Devices: f, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?page_size=5000", nil))
		if rr.Code != 200 || f.gotSize != maxPageSize {
			t.Fatalf("status=%d size=%d", rr.Code, f.gotSize)
		}
	})
	t.Run("bad token", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{err: store.ErrInvalidToken}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?page_token=zzz", nil))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rr.Code)
		}
	})
	t.Run("malformed filter is rejected", func(t *testing.T) {
		f := &fakeReader{}
		h := New(Options{Devices: f, TenantID: "t"})
		for _, q := range []string{"?site_id=not-a-uuid", "?site_id=00000000-0000-0000-0000-000000000021&group_id=x"} {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices"+q, nil))
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400", q, rr.Code)
			}
		}
		if f.gotTenant != "" {
			t.Fatalf("store must not be called for invalid filters")
		}
	})
	t.Run("tenant misconfiguration is not a client error", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{err: store.ErrInvalidTenant}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices", nil))
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rr.Code)
		}
		if !strings.Contains(rr.Body.String(), "tenant scope is not configured correctly") {
			t.Fatalf("body = %s", rr.Body.String())
		}
	})
	t.Run("storage failure is not leaked", func(t *testing.T) {
		h := New(Options{Devices: &fakeReader{err: errors.New("pq: password authentication failed")}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices", nil))
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rr.Code)
		}
		if strings.Contains(rr.Body.String(), "password") {
			t.Errorf("storage detail leaked: %s", rr.Body.String())
		}
	})
}

func TestCORSLimitedToLoopbackOrigins(t *testing.T) {
	h := New(Options{Devices: &fakeReader{}, TenantID: "t"})

	allowed := httptest.NewRequest("GET", "/v1/devices", nil)
	allowed.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, allowed)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("allowed origin not echoed: %q", got)
	}
	// ADR 0018 and server/README.md both say the demo endpoint allows no credentials.
	// The response must keep saying so, or a browser could attach cookies to it.
	if got := rr.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("credentials allowed for a loopback origin: %q", got)
	}

	blocked := httptest.NewRequest("GET", "/v1/devices", nil)
	blocked.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, blocked)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("non-loopback origin was allowed: %q", got)
	}

	pre := httptest.NewRequest("OPTIONS", "/v1/devices", nil)
	pre.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, pre)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("preflight from foreign origin = %d, want 403", rr.Code)
	}
}

// ?q= reaches the store trimmed; an over-long term is refused before any query runs.
func TestListDevicesSearchParameter(t *testing.T) {
	f := &fakeReader{}
	h := New(Options{Devices: f, TenantID: "t"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?q=+TC22-0042+", nil))
	if rr.Code != 200 || f.gotFilter.Query != "TC22-0042" {
		t.Fatalf("status=%d filter=%+v", rr.Code, f.gotFilter)
	}
	f.gotFilter = store.Filter{}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices?q="+strings.Repeat("x", 65), nil))
	if rr.Code != http.StatusBadRequest || f.gotFilter.Query != "" {
		t.Fatalf("long q: status=%d filter=%+v, want 400 and no store call", rr.Code, f.gotFilter)
	}
}

func TestReadyReflectsStorePresence(t *testing.T) {
	h := New(Options{Devices: &fakeReader{}, TenantID: "t"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/readyz", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "authentication is not implemented") {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

type pingingReader struct {
	fakeReader
	err error
}

func (p *pingingReader) Ping(context.Context) error { return p.err }

// /readyz pings the database: a lost database is 503, so a monitor or load balancer sees it.
func TestReadyPingsTheDatabase(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{nil, http.StatusOK}, {errors.New("connection refused"), http.StatusServiceUnavailable}} {
		h := New(Options{Devices: &pingingReader{err: tc.err}, TenantID: "t"})
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", "/readyz", nil))
		if rr.Code != tc.want {
			t.Fatalf("ping err=%v: status=%d body=%s, want %d", tc.err, rr.Code, rr.Body.String(), tc.want)
		}
		if tc.err != nil && strings.Contains(rr.Body.String(), "connection refused") {
			t.Fatalf("readiness leaked the database error: %s", rr.Body.String())
		}
	}
}

type fakeAuth struct {
	admin          store.Admin
	adminErr       error
	session        store.Session
	sessionErr     error
	created        map[string]bool
	revoked        []string
	createdExpires time.Time

	// Sign-in throttling state, kept in memory with the same semantics as the SQL.
	throttles    map[string]store.LoginThrottle
	firstFailure map[string]time.Time
	throttleErr  error
	recordErr    error
	lockErr      error
	lookups      int
	resets       int
	adminLookups int
	// ADR 0051 transitions, tracked for the account-security tests.
	enableTOTPCalls  int
	disableTOTPCalls int
}

func newFakeAuth(t *testing.T, password, secret, role string) *fakeAuth {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	return &fakeAuth{
		admin: store.Admin{ID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
			Email: "owner@example.com", DisplayName: "Owner", PasswordHash: hash, TOTPSecret: secret, Role: role, Active: true},
		created:      map[string]bool{},
		throttles:    map[string]store.LoginThrottle{},
		firstFailure: map[string]time.Time{},
	}
}

func (f *fakeAuth) FindAdminByEmail(ctx context.Context, email string) (store.Admin, error) {
	f.adminLookups++
	if f.adminErr != nil {
		return store.Admin{}, f.adminErr
	}
	if email != auth.NormalizeEmail(f.admin.Email) {
		return store.Admin{}, store.ErrAdminNotFound
	}
	return f.admin, nil
}

func (f *fakeAuth) CreateSession(ctx context.Context, tenantID, adminID string, tokenHash []byte, expiresAt time.Time) error {
	f.created[string(tokenHash)] = true
	f.createdExpires = expiresAt
	return nil
}

func (f *fakeAuth) LookupSession(ctx context.Context, tokenHash []byte) (store.Session, error) {
	if f.sessionErr != nil {
		return store.Session{}, f.sessionErr
	}
	if f.created[string(tokenHash)] {
		return f.session, nil
	}
	return store.Session{}, store.ErrSessionInvalid
}

func (f *fakeAuth) RevokeSession(ctx context.Context, tokenHash []byte) error {
	f.revoked = append(f.revoked, string(tokenHash))
	delete(f.created, string(tokenHash))
	return nil
}

func (f *fakeAuth) LoginThrottleState(ctx context.Context, key []byte) (store.LoginThrottle, error) {
	f.lookups++
	if f.throttleErr != nil {
		return store.LoginThrottle{}, f.throttleErr
	}
	return f.throttles[string(key)], nil
}

// RecordLoginFailure mirrors recordLoginFailureSQL: a failure older than the window
// restarts the streak and the count is exact.
func (f *fakeAuth) RecordLoginFailure(ctx context.Context, key []byte, now time.Time, window time.Duration) (store.LoginThrottle, error) {
	if f.recordErr != nil {
		return store.LoginThrottle{}, f.recordErr
	}
	k := string(key)
	t, first := f.throttles[k], f.firstFailure[k]
	if first.IsZero() || !now.Before(first.Add(window)) {
		first, t.Failures = now, 0
	}
	f.firstFailure[k] = first
	t.Failures++
	f.throttles[k] = t
	return t, nil
}

// LockLogin only ever extends a lock, like the GREATEST in SQL.
func (f *fakeAuth) LockLogin(ctx context.Context, key []byte, until time.Time) error {
	if f.lockErr != nil {
		return f.lockErr
	}
	k := string(key)
	t, ok := f.throttles[k]
	if !ok {
		return nil // the address signed in meanwhile; nothing to lock
	}
	if t.LockedUntil == nil || until.After(*t.LockedUntil) {
		u := until
		t.LockedUntil = &u
	}
	f.throttles[k] = t
	return nil
}

func (f *fakeAuth) ClearLoginFailures(ctx context.Context, key []byte) error {
	f.resets++
	delete(f.throttles, string(key))
	delete(f.firstFailure, string(key))
	return nil
}

// EnableAdminTOTP / DisableAdminTOTP mirror the SQL store (ADR 0051): they flip the fake's
// secret and count the call so tests can assert the transition happened.
func (f *fakeAuth) EnableAdminTOTP(ctx context.Context, adminID, secret string, actor store.AuditActor) (int64, error) {
	// Mirrors the SQL compare-and-swap: an enrolled account is never overwritten.
	if f.admin.TOTPSecret != "" {
		return 0, store.ErrTOTPAlreadyEnabled
	}
	f.enableTOTPCalls++
	f.admin.TOTPSecret = secret
	return 1, nil
}

func (f *fakeAuth) DisableAdminTOTP(ctx context.Context, adminID string, actor store.AuditActor) (int64, error) {
	f.disableTOTPCalls++
	f.admin.TOTPSecret = ""
	return 1, nil
}

// failures reports how many failed attempts the fake has stored for an address.
func (f *fakeAuth) failures(address string) int {
	return f.throttles[string(auth.EmailKey(address))].Failures
}

func loginReq(t *testing.T, h http.Handler, email, password, code string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(loginRequest{Email: email, Password: password, TOTPCode: code})
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestLoginRequiresPasswordAndTOTP(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "unused", Now: func() time.Time { return now }})
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))

	if rr := loginReq(t, h, "owner@example.com", "wrong password", code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", rr.Code)
	}
	if rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", "000000"); rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong totp status = %d", rr.Code)
	}
	if rr := loginReq(t, h, "nobody@example.com", "correct horse battery staple", code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("unknown email status = %d", rr.Code)
	}

	rr := loginReq(t, h, "OWNER@example.com", "correct horse battery staple", code)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid login status = %d body=%s", rr.Code, rr.Body.String())
	}
	cookies := rr.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != SessionCookie || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie flags = %+v", cookies)
	}
	if !fa.createdExpires.After(now) || fa.createdExpires.After(now.Add(9*time.Hour)) {
		t.Fatalf("session expiry = %v (now %v)", fa.createdExpires, now)
	}
	var body loginResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Admin.Role != "owner" {
		t.Fatalf("body = %s", rr.Body.String())
	}
}

func TestSessionGatesDevicesAndUsesSessionTenant(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "viewer")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "viewer", ExpiresAt: now.Add(time.Hour)}
	reader := &fakeReader{}
	h := New(Options{Auth: fa, Devices: reader, TenantID: "config-tenant", Now: func() time.Time { return now }})

	// No cookie
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/devices", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", rr.Code)
	}

	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	login := loginReq(t, h, "owner@example.com", "correct horse battery staple", code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	sessCookie := login.Result().Cookies()[0]

	req := httptest.NewRequest("GET", "/v1/devices?page_size=5", nil)
	req.AddCookie(sessCookie)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("authorised status = %d body=%s", rr.Code, rr.Body.String())
	}
	if reader.gotTenant != fa.session.TenantID {
		t.Fatalf("tenant used = %q, want session tenant", reader.gotTenant)
	}
	if rr.Header().Get(DemoModeHeader) != "" {
		t.Fatalf("authenticated response must not claim demo mode")
	}

	// Logout revokes the session token.
	lo := httptest.NewRequest("POST", "/v1/auth/logout", nil)
	lo.AddCookie(sessCookie)
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, lo)
	if rr.Code != http.StatusNoContent || len(fa.revoked) != 1 {
		t.Fatalf("logout status=%d revoked=%d", rr.Code, len(fa.revoked))
	}
}

func TestInactiveAdminCannotSignIn(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "owner")
	fa.admin.Active = false
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t", Now: func() time.Time { return now }})
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	if rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", code); rr.Code != http.StatusUnauthorized {
		t.Fatalf("inactive admin status = %d", rr.Code)
	}
}

func TestLoginRejectsMalformedBody(t *testing.T) {
	fa := newFakeAuth(t, "correct horse battery staple", "JBSWY3DPEHPK3PXP", "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t"})
	for _, body := range []string{"", "{", "{\"email\":\"a@b.c\",\"password\":\"x\",\"extra\":1}"} {
		req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(body))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("body %q status = %d, want 400", body, rr.Code)
		}
	}
}

func TestCookieIsSecureBehindTLSProxy(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "owner")
	// The header is believed only from a declared trusted proxy: httptest's peer is
	// 192.0.2.1, so the deployment declares that range.
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t", Now: func() time.Time { return now },
		Network: fakeNetwork{proxies: mustPrefixes(t, "192.0.2.0/24")}})
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	body, _ := json.Marshal(loginRequest{Email: "owner@example.com", Password: "correct horse battery staple", TOTPCode: code})
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
	req.Header.Set("X-Forwarded-Proto", "https")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if c := rr.Result().Cookies()[0]; !c.Secure {
		t.Fatal("cookie not marked Secure for a TLS-terminating proxy")
	}
}

// A peer the deployment did not declare is not a proxy: its forwarded-protocol header is
// only a claim and must not decide the Secure flag.
func TestCookieIsNotSecureFromAnUndeclaredPeer(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t", Now: func() time.Time { return now },
		Network: fakeNetwork{proxies: mustPrefixes(t, "10.9.9.0/24")}})
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	body, _ := json.Marshal(loginRequest{Email: "owner@example.com", Password: "correct horse battery staple", TOTPCode: code})
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
	req.Header.Set("X-Forwarded-Proto", "https")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if c := rr.Result().Cookies()[0]; c.Secure {
		t.Fatal("an undeclared peer talked the server into a Secure cookie")
	}
}

func mustPrefixes(t *testing.T, cidrs ...string) []netip.Prefix {
	t.Helper()
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestRoleWithoutDevicesReadIsForbidden(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "awareness")
	fa.admin.Role = "owner"
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "unknown-role", ExpiresAt: now.Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t", Now: func() time.Time { return now }})
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	login := loginReq(t, h, "owner@example.com", "correct horse battery staple", code)
	sessCookie := login.Result().Cookies()[0]
	req := httptest.NewRequest("GET", "/v1/devices", nil)
	req.AddCookie(sessCookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("unknown role status = %d", rr.Code)
	}
}

func TestMeRequiresSession(t *testing.T) {
	fa := newFakeAuth(t, "correct horse battery staple", "JBSWY3DPEHPK3PXP", "viewer")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t"})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/auth/me", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rr.Code)
	}
}

// The dashboard keeps its session in an HttpOnly cookie, so the browser must be told it
// may attach it — but only for the origins the operator listed.
func TestCredentialledCORSOnlyForListedOrigins(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, AllowedOrigins: []string{"http://localhost:5173"}})

	allowed := httptest.NewRequest("GET", "/v1/devices", nil)
	allowed.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, allowed)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("allowed origin not echoed: %q", got)
	}
	if got := rr.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("credentials not allowed for a listed origin: %q", got)
	}
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (no cookie) with readable CORS headers", rr.Code)
	}

	pre := httptest.NewRequest("OPTIONS", "/v1/auth/login", nil)
	pre.Header.Set("Origin", "http://localhost:5173")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, pre)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", rr.Code)
	}
	if got := rr.Header().Get("Access-Control-Allow-Methods"); !strings.Contains(got, "POST") {
		t.Fatalf("preflight methods = %q", got)
	}

	foreign := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader("{}"))
	foreign.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, foreign)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("foreign origin was allowed: %q", got)
	}
	if got := rr.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("foreign origin got credentials: %q", got)
	}

	foreignPre := httptest.NewRequest("OPTIONS", "/v1/auth/login", nil)
	foreignPre.Header.Set("Origin", "https://evil.example")
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, foreignPre)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("foreign preflight = %d, want 403", rr.Code)
	}
}

// Without a configured allowlist the authenticated API stays same-origin only.
func TestNoAllowlistMeansNoCrossOriginCredentials(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	h := New(Options{Auth: newFakeAuth(t, testPassword, secret, "owner"), Devices: &fakeReader{}})
	req := httptest.NewRequest("GET", "/v1/devices", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if got := rr.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("origin allowed without an allowlist: %q", got)
	}
}

// When the deployment declares an https dashboard, the forced flag wins over a client
// header: a proxy chain that rewrites X-Forwarded-Proto to "http" must not downgrade the
// session cookie (design task 7).
func TestForcedSecureCookieIgnoresAClientSuppliedScheme(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t", Now: func() time.Time { return now }, ForceSecureCookie: true})
	code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
	body, _ := json.Marshal(loginRequest{Email: "owner@example.com", Password: "correct horse battery staple", TOTPCode: code})
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
	req.Header.Set("X-Forwarded-Proto", "http")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if c := rr.Result().Cookies()[0]; !c.Secure {
		t.Fatal("a forced-Secure deployment accepted a downgrade header")
	}
}

func TestWithRequestIDSetsHeader(t *testing.T) {
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, AllowedOrigins: []string{"http://localhost:5173"}})

	req := httptest.NewRequest("GET", "/v1/devices", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	id1 := rr.Header().Get("X-Request-Id")
	if id1 == "" || !strings.HasPrefix(id1, "req_") {
		t.Fatalf("X-Request-Id = %q, want non-empty req_*", id1)
	}
	if exposed := rr.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(exposed, "X-Request-Id") {
		t.Fatalf("Access-Control-Expose-Headers = %q, want X-Request-Id", exposed)
	}

	// A second request without X-Request-Id receives a distinct generated ID.
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, httptest.NewRequest("GET", "/v1/version", nil))
	id2 := rr2.Header().Get("X-Request-Id")
	if id2 == "" || id2 == id1 {
		t.Fatalf("second X-Request-Id = %q (first=%q), want distinct non-empty", id2, id1)
	}

	// Safe caller-provided ID is preserved; unsafe input is replaced.
	validReq := httptest.NewRequest("GET", "/v1/version", nil)
	validReq.Header.Set("X-Request-Id", "proxy-trace-9a8b")
	rr3 := httptest.NewRecorder()
	h.ServeHTTP(rr3, validReq)
	if got := rr3.Header().Get("X-Request-Id"); got != "proxy-trace-9a8b" {
		t.Fatalf("preserved X-Request-Id = %q, want proxy-trace-9a8b", got)
	}

	unsafeReq := httptest.NewRequest("GET", "/v1/version", nil)
	unsafeReq.Header.Set("X-Request-Id", "bad value\nheader")
	rr4 := httptest.NewRecorder()
	h.ServeHTTP(rr4, unsafeReq)
	if got := rr4.Header().Get("X-Request-Id"); !strings.HasPrefix(got, "req_") {
		t.Fatalf("unsafe X-Request-Id was not replaced: %q", got)
	}

	// Dashboard error responses (e.g. POST /v1/auth/login 400/401) carry X-Request-Id in the
	// header and expose it via CORS, without mutating the JSON error body.
	for _, tc := range []struct {
		name string
		body string
		code int
	}{
		{"bad json 400", "{", http.StatusBadRequest},
		{"bad credentials 401", `{"email":"owner@example.com","password":"wrong-password"}`, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errReq := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(tc.body))
			errReq.Header.Set("Origin", "http://localhost:5173")
			errReq.Header.Set("Content-Type", "application/json")
			errRR := httptest.NewRecorder()
			h.ServeHTTP(errRR, errReq)
			if errRR.Code != tc.code {
				t.Fatalf("status = %d, want %d (body=%s)", errRR.Code, tc.code, errRR.Body.String())
			}
			if reqID := errRR.Header().Get("X-Request-Id"); !strings.HasPrefix(reqID, "req_") {
				t.Fatalf("X-Request-Id = %q, want req_*", reqID)
			}
			if exposed := errRR.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(exposed, "X-Request-Id") {
				t.Fatalf("Access-Control-Expose-Headers = %q, want X-Request-Id", exposed)
			}
			if strings.Contains(errRR.Body.String(), "request_id") {
				t.Fatalf("error body unexpectedly contains request_id: %s", errRR.Body.String())
			}
		})
	}
}
