package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Sign-in and sign-out sit behind the origin guard: a foreign page can neither sign the
// browser into another account (login CSRF) nor force a logout.
func TestAuthRoutesRefuseForeignOrigins(t *testing.T) {
	fa := newFakeAuth(t, "correct horse battery staple", "", "owner")
	h := New(Options{Auth: fa, Devices: &fakeReader{}, TenantID: "t", AllowedOrigins: []string{"http://localhost:5173"}})
	for _, path := range []string{"/v1/auth/login", "/v1/auth/logout"} {
		req := httptest.NewRequest("POST", path, strings.NewReader(`{"email":"owner@example.com","password":"correct horse battery staple","totp_code":""}`))
		req.Header.Set("Origin", "https://evil.example")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("%s from a foreign origin = %d, want 403", path, rr.Code)
		}
	}
	if fa.adminLookups != 0 {
		t.Fatalf("a refused login still reached the account lookup")
	}
	req := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(`{"email":"owner@example.com","password":"correct horse battery staple","totp_code":""}`))
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("login from a listed origin = %d %s, want 200", rr.Code, rr.Body)
	}
}

// ADR 0025: a successful sign-in writes admin.login; without the audit row the session
// is revoked and the caller gets an error instead of an unaudited session.
func TestLoginIsAuditedAndFailsClosed(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	fa := newFakeAuth(t, "correct horse battery staple", "", "owner")
	au := &fakeAudit{}
	h := New(Options{Auth: fa, Audit: au, Devices: &fakeReader{}, TenantID: "t", Now: func() time.Time { return now }})

	if rr := loginReq(t, h, "owner@example.com", "wrong password", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d", rr.Code)
	}
	if len(au.recorded) != 0 {
		t.Fatalf("a failed sign-in was audited: %v", au.recorded)
	}
	if rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", ""); rr.Code != http.StatusOK {
		t.Fatalf("login = %d %s", rr.Code, rr.Body)
	}
	if len(au.recorded) != 1 || au.recorded[0] != "admin.login" {
		t.Fatalf("audit actions = %v, want [admin.login]", au.recorded)
	}

	au.recordErr = errors.New("audit insert failed")
	rr := loginReq(t, h, "owner@example.com", "correct horse battery staple", "")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("login with failing audit = %d, want 500", rr.Code)
	}
	if len(rr.Result().Cookies()) != 0 {
		t.Fatal("an unaudited sign-in still set a session cookie")
	}
	if len(fa.created) != 1 {
		t.Fatalf("live sessions = %d, want only the audited one", len(fa.created))
	}
}
