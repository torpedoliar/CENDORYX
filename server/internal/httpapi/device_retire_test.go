package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeRetirer struct {
	*fakeDetailReader
	err      error
	calls    int
	gotActor store.AuditActor
}

func (f *fakeRetirer) RetireDevice(_ context.Context, tenantID, id string, actor store.AuditActor, now time.Time) (store.RetiredDevice, error) {
	f.calls++
	f.gotTenant, f.gotID, f.gotActor = tenantID, id, actor
	if f.err != nil {
		return store.RetiredDevice{}, f.err
	}
	return store.RetiredDevice{DeviceID: id, RetiredAt: now, CredentialsRevoked: 1}, nil
}

func retireServer(t *testing.T, f *fakeRetirer, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: f, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

func retireDo(h http.Handler, cookie *http.Cookie, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodDelete, "/v1/devices/"+detailDeviceID, nil)
	req.AddCookie(cookie)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// DELETE /v1/devices/{id} retires (migration 0038): owner and admin only, origin-guarded,
// tenant from the session, audited as the signed-in admin; not found and already retired
// map to 404 and 409.
func TestRetireDeviceRoute(t *testing.T) {
	for _, tc := range []struct {
		role  string
		err   error
		want  int
		calls int
	}{
		{"owner", nil, http.StatusOK, 1},
		{"admin", nil, http.StatusOK, 1},
		{"helpdesk", nil, http.StatusForbidden, 0},
		{"viewer", nil, http.StatusForbidden, 0},
		{"owner", store.ErrDeviceNotFound, http.StatusNotFound, 1},
		{"owner", store.ErrDeviceRetired, http.StatusConflict, 1},
	} {
		t.Run(tc.role, func(t *testing.T) {
			f := &fakeRetirer{fakeDetailReader: &fakeDetailReader{fakeReader: &fakeReader{}}, err: tc.err}
			h, cookie := retireServer(t, f, tc.role)
			rr := retireDo(h, cookie, "http://localhost:5173")
			if rr.Code != tc.want || f.calls != tc.calls {
				t.Fatalf("status=%d calls=%d, want %d/%d: %s", rr.Code, f.calls, tc.want, tc.calls, rr.Body.String())
			}
			if tc.want == http.StatusOK {
				if f.gotTenant != "00000000-0000-0000-0000-000000000011" || f.gotID != detailDeviceID || f.gotActor.Identifier != "owner@example.com" {
					t.Fatalf("store args tenant=%q id=%q actor=%+v", f.gotTenant, f.gotID, f.gotActor)
				}
				if !strings.Contains(rr.Body.String(), `"credentials_revoked":1`) {
					t.Fatalf("body = %s", rr.Body.String())
				}
			}
		})
	}
	t.Run("foreign origin", func(t *testing.T) {
		f := &fakeRetirer{fakeDetailReader: &fakeDetailReader{fakeReader: &fakeReader{}}}
		h, cookie := retireServer(t, f, "owner")
		if rr := retireDo(h, cookie, "https://evil.example"); rr.Code != http.StatusForbidden || f.calls != 0 {
			t.Fatalf("foreign origin status=%d calls=%d, want 403/0", rr.Code, f.calls)
		}
	})
}
