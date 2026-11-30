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

func pilotServer(t *testing.T, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &pilotReaderStub{}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

func TestPilotReportRoleMatrix(t *testing.T) {
	for _, tc := range []struct {
		role string
		want int
	}{{"owner", http.StatusOK}, {"admin", http.StatusOK}, {"operator_manager", http.StatusOK},
		{"helpdesk", http.StatusOK}, {"viewer", http.StatusOK}} {
		t.Run(tc.role, func(t *testing.T) {
			h, cookie := pilotServer(t, tc.role)
			req := httptest.NewRequest("GET", "/v1/reports/pilot?from=2026-11-20&to=2026-11-26", nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("%s status=%d want=%d body=%s", tc.role, rr.Code, tc.want, rr.Body.String())
			}
		})
	}
	// Unauthenticated request refused with 401.
	h, _ := pilotServer(t, "viewer")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/reports/pilot?from=2026-11-20&to=2026-11-26", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d want 401", rr.Code)
	}
}

func TestPilotReportRejectsBadParams(t *testing.T) {
	h, cookie := pilotServer(t, "owner")
	for _, query := range []string{
		"from=bad&to=2026-11-26",
		"from=2026-11-20&to=bad",
		"from=2026-11-27&to=2026-11-26",
		"from=2024-01-01&to=2026-11-26",
	} {
		req := httptest.NewRequest("GET", "/v1/reports/pilot?"+query, nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d want 400", query, rr.Code)
		}
	}
}

func TestPilotReportPassesSessionTenantAndReturnsMetrics(t *testing.T) {
	reader := &pilotReaderStub{}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: reader, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	req := httptest.NewRequest("GET", "/v1/reports/pilot?from=2026-11-20&to=2026-11-26", nil)
	req.AddCookie(login.Result().Cookies()[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if reader.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("tenant = %q, want session tenant", reader.gotTenant)
	}
	var out pilotReportResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.From != "2026-11-20" || out.To != "2026-11-26" || out.ActiveDevices != 12 || out.OnlineDevices != 12 || out.ManualResets != 0 {
		t.Fatalf("unexpected pilot report response: %+v", out)
	}
}

type pilotReaderStub struct {
	gotTenant string
}

func (p *pilotReaderStub) ListDevices(context.Context, string, store.Filter, int, string) (store.PageResult, error) {
	return store.PageResult{}, nil
}

func (p *pilotReaderStub) PilotReport(_ context.Context, tenantID string, _, _, _ time.Time) (store.PilotMetrics, error) {
	p.gotTenant = tenantID
	pct := 100.0
	p95 := 2.4
	cAvg := 0.8
	cP95 := 1.5
	rPct := 100.0
	return store.PilotMetrics{
		ActiveDevices:     12,
		OnlineDevices:     12,
		OnlinePct:         &pct,
		CommandSamples:    30,
		CommandP95Seconds: &p95,
		CheckinSamples:    15,
		CheckinAvgSeconds: &cAvg,
		CheckinP95Seconds: &cP95,
		ManualResets:      0,
		RemoteTotal:       6,
		RemoteConnected:   6,
		RemoteSuccessPct:  &rPct,
	}, nil
}

// The pilot report is tenant-scoped, but backup_run has no tenant column: reading it there
// handed every device-read role an installation-wide fact through a tenant endpoint. The
// tenant response must not carry it; the instance backup route remains the one place with
// that data (design task 16).
func TestPilotReportDoesNotExposeInstanceBackup(t *testing.T) {
	reader := &pilotReaderStub{}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: reader, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	req := httptest.NewRequest("GET", "/v1/reports/pilot?from=2026-11-20&to=2026-11-26", nil)
	req.AddCookie(login.Result().Cookies()[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	for _, field := range []string{"last_backup_at", "last_backup_status"} {
		if strings.Contains(rr.Body.String(), field) {
			t.Fatalf("the tenant pilot report still carries %s: %s", field, rr.Body.String())
		}
	}
}
