package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func kioskProfileServer(t *testing.T, reader store.Reader, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: reader, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	return h, login.Result().Cookies()[0]
}

func TestKioskProfilesEndpoint(t *testing.T) {
	v := 4
	stub := &kioskProfileReaderStub{profiles: []store.KioskProfile{{
		GroupID:          "00000000-0000-0000-0000-000000000031",
		GroupName:        "Warehouse",
		DeviceCount:      5,
		PolicyID:         "00000000-0000-0000-0000-000000000041",
		PublishedVersion: &v,
		Allowlist:        []string{"id.cendoryx.agent", "com.android.chrome"},
		Layout:           json.RawMessage(`{"mode":"multi","columns":3}`),
		UpdatedAt:        time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC),
	}}}
	h, cookie := kioskProfileServer(t, stub, "viewer")

	// List all
	req := httptest.NewRequest("GET", "/v1/kiosk-profiles", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rr.Code, rr.Body.String())
	}
	var listResp struct {
		Profiles []store.KioskProfile `json:"profiles"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listResp); err != nil || len(listResp.Profiles) != 1 || listResp.Profiles[0].GroupName != "Warehouse" {
		t.Fatalf("list body = %s (%v)", rr.Body.String(), err)
	}

	// Single group_id returns single profile object directly
	req2 := httptest.NewRequest("GET", "/v1/kiosk-profiles?group_id=00000000-0000-0000-0000-000000000031", nil)
	req2.AddCookie(cookie)
	rr2 := httptest.NewRecorder()
	h.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("single status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	var single store.KioskProfile
	if err := json.Unmarshal(rr2.Body.Bytes(), &single); err != nil || single.DeviceCount != 5 || single.PolicyID == "" {
		t.Fatalf("single body = %s (%v)", rr2.Body.String(), err)
	}

	// Unknown group_id -> 404
	stub.notFound = true
	req3 := httptest.NewRequest("GET", "/v1/kiosk-profiles?group_id=00000000-0000-0000-0000-000000000099", nil)
	req3.AddCookie(cookie)
	rr3 := httptest.NewRecorder()
	h.ServeHTTP(rr3, req3)
	if rr3.Code != http.StatusNotFound {
		t.Fatalf("missing group status=%d want 404", rr3.Code)
	}

	// Unauthenticated -> 401
	rr4 := httptest.NewRecorder()
	h.ServeHTTP(rr4, httptest.NewRequest("GET", "/v1/kiosk-profiles", nil))
	if rr4.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d want 401", rr4.Code)
	}
}

type kioskProfileReaderStub struct {
	profiles []store.KioskProfile
	notFound bool
}

func (s *kioskProfileReaderStub) ListDevices(context.Context, string, store.Filter, int, string) (store.PageResult, error) {
	return store.PageResult{}, nil
}

func (s *kioskProfileReaderStub) ListKioskProfiles(_ context.Context, _ string, _ string) ([]store.KioskProfile, error) {
	if s.notFound {
		return nil, store.ErrGroupNotFound
	}
	return s.profiles, nil
}
