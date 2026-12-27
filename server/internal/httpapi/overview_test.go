package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeOverview struct {
	fakeReader
	gotTenant string
}

func (f *fakeOverview) Overview(_ context.Context, tenantID string, _ time.Time) (store.OverviewCounts, error) {
	f.gotTenant = tenantID
	return store.OverviewCounts{
		DevicesTotal: 5, DevicesOnline: 3, DevicesOffline: 2,
		AlertsOpen: 4, AlertsAcknowledged: 1, ShiftsActive: 2, AppReleases: 6,
		Sites: []store.SiteCounts{{ID: "site-1", Total: 5, Online: 3, Attention: 1}},
	}, nil
}

func overviewServer(t *testing.T, role string, reader *fakeOverview) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: reader, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

// Counts are devices.read: every role that can list devices sees the overview, and the
// tenant always comes from the session.
func TestOverviewRoleMatrixAndCounts(t *testing.T) {
	for _, role := range []string{"owner", "admin", "operator_manager", "helpdesk", "viewer"} {
		t.Run(role, func(t *testing.T) {
			reader := &fakeOverview{}
			h, cookie := overviewServer(t, role, reader)
			req := httptest.NewRequest("GET", "/v1/overview", nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("%s status=%d body=%s", role, rr.Code, rr.Body.String())
			}
			var out overviewDTO
			if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if out.DevicesTotal != 5 || out.DevicesOnline != 3 || out.DevicesOffline != 2 ||
				out.AlertsOpen != 4 || out.AlertsAcknowledged != 1 || out.ShiftsActive != 2 || out.AppReleases != 6 {
				t.Fatalf("counts = %+v", out)
			}
			if !strings.Contains(rr.Body.String(), `"sites":[{"id":"site-1","total":5,"online":3,"attention":1}]`) {
				t.Fatalf("sites = %s", rr.Body.String())
			}
			if reader.gotTenant != "00000000-0000-0000-0000-000000000011" {
				t.Fatalf("tenant = %q", reader.gotTenant)
			}
		})
	}
}

// Without a session the route refuses, like every other authenticated read.
func TestOverviewRequiresASession(t *testing.T) {
	reader := &fakeOverview{}
	h, _ := overviewServer(t, "owner", reader)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/overview", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d, want 401", rr.Code)
	}
}
