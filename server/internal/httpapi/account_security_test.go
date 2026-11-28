package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// ADR 0051: TOTP is opt-in. An account without a secret signs in with the password alone;
// one with a secret demands a code and reports the need distinctly so the client can ask
// for it only then.
func TestLoginWithoutSecretSkipsTOTP(t *testing.T) {
	fa := newFakeAuth(t, "correct horse battery staple", "", "owner")
	now := time.Unix(1_790_000_000, 0)
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "unused", Now: func() time.Time { return now }})

	// Password-only login succeeds — no code is sent at all.
	rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("password-only login status = %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestLoginWithSecretReportsTotpRequired(t *testing.T) {
	secret, _ := auth.NewTOTPSecret()
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", secret, "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "unused", Now: func() time.Time { return now }})

	// The correct password with no code is a distinct, machine-readable answer.
	rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", "")
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing code status = %d", rr.Code)
	}
	var body statusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Status != "totp_required" {
		t.Fatalf("missing code body = %s (want totp_required)", rr.Body.String())
	}
	// A submitted wrong code remains a generic reject (no account-state leak).
	rr2 := loginReq(t, h, "owner@example.com", "correct horse battery staple", "000000")
	if rr2.Code != http.StatusUnauthorized {
		t.Fatalf("wrong code status = %d", rr2.Code)
	}
	if strings.Contains(rr2.Body.String(), "totp_required") {
		t.Fatalf("wrong code must not reveal totp_required: %s", rr2.Body.String())
	}
}

// The self-service flow: begin/confirm/disable are password-gated and mutate the account's
// second factor, revoking sessions through the store (the fake counts the calls).
func TestTwoFactorSelfServiceFlow(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: now.Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "unused", Now: func() time.Time { return now }})
	cookie := sessionCookie(t, h, fa)

	// State reflects the empty secret.
	rr := authedGet(t, h, cookie, "/v1/auth/2fa")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"two_factor_enabled":false`) {
		t.Fatalf("2fa state = %d %s", rr.Code, rr.Body.String())
	}

	// begin mints a secret after the password is confirmed.
	begin := authedPost(t, h, cookie, "/v1/auth/2fa/begin", `{"password":"correct horse battery staple"}`)
	if begin.Code != http.StatusOK {
		t.Fatalf("begin status = %d %s", begin.Code, begin.Body.String())
	}
	var bres beginTwoFactorResponse
	if err := json.Unmarshal(begin.Body.Bytes(), &bres); err != nil || bres.Secret == "" || bres.OtpauthURI == "" {
		t.Fatalf("begin body = %s", begin.Body.String())
	}

	// A wrong password for begin/disable must not reveal anything usable.
	if rr2 := authedPost(t, h, cookie, "/v1/auth/2fa/begin", `{"password":"wrong"}`); rr2.Code != http.StatusUnauthorized {
		t.Fatalf("begin wrong password = %d", rr2.Code)
	}

	// confirm verifies the code against the minted secret and stores it.
	code, _ := auth.TOTPCode(bres.Secret, uint64(now.Unix()/30))
	confirm := authedPost(t, h, cookie, "/v1/auth/2fa/confirm", `{"password":"correct horse battery staple","secret":"`+bres.Secret+`","code":"`+code+`"}`)
	if confirm.Code != http.StatusOK || fa.enableTOTPCalls != 1 {
		t.Fatalf("confirm = %d %s (enable calls %d)", confirm.Code, confirm.Body.String(), fa.enableTOTPCalls)
	}

	// Now enabled: begin must conflict.
	if rr3 := authedPost(t, h, cookie, "/v1/auth/2fa/begin", `{"password":"correct horse battery staple"}`); rr3.Code != http.StatusConflict {
		t.Fatalf("begin when enabled = %d", rr3.Code)
	}

	// disable clears it after the password check.
	disable := authedPost(t, h, cookie, "/v1/auth/2fa/disable", `{"password":"correct horse battery staple"}`)
	if disable.Code != http.StatusOK || fa.disableTOTPCalls != 1 {
		t.Fatalf("disable = %d %s (disable calls %d)", disable.Code, disable.Body.String(), fa.disableTOTPCalls)
	}
}

func sessionCookie(t *testing.T, h http.Handler, fa *fakeAuth) *http.Cookie {
	t.Helper()
	// The fixture is a no-TOTP account, so password-only login succeeds directly.
	rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("session login = %d %s", rr.Code, rr.Body.String())
	}
	if len(rr.Result().Cookies()) == 0 {
		t.Fatal("no session cookie set")
	}
	return rr.Result().Cookies()[0]
}

func authedGet(t *testing.T, h http.Handler, cookie *http.Cookie, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func authedPost(t *testing.T, h http.Handler, cookie *http.Cookie, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// Two confirms can race (two tabs, or two sessions holding the same password). The store's
// conditional write is what prevents the loser from overwriting the winner's secret; the
// handler must surface that as a conflict, not as a silent second enrollment.
func TestConfirmTwoFactorLosesTheRaceWithoutOverwriting(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: now.Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "unused", Now: func() time.Time { return now }})
	cookie := sessionCookie(t, h, fa)

	begin := authedPost(t, h, cookie, "/v1/auth/2fa/begin", `{"password":"correct horse battery staple"}`)
	var bres beginTwoFactorResponse
	if err := json.Unmarshal(begin.Body.Bytes(), &bres); err != nil || bres.Secret == "" {
		t.Fatalf("begin body = %s", begin.Body.String())
	}
	code, _ := auth.TOTPCode(bres.Secret, uint64(now.Unix()/30))

	// A competing confirm wins first.
	fa.admin.TOTPSecret = "winner-secret"
	rr := authedPost(t, h, cookie, "/v1/auth/2fa/confirm",
		`{"password":"correct horse battery staple","secret":"`+bres.Secret+`","code":"`+code+`"}`)
	if rr.Code != http.StatusConflict {
		t.Fatalf("losing confirm = %d, want 409 (body %s)", rr.Code, rr.Body.String())
	}
	if fa.admin.TOTPSecret != "winner-secret" {
		t.Fatalf("the loser overwrote the enrolled secret: %q", fa.admin.TOTPSecret)
	}
}
