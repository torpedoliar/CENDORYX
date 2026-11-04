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

type custodyReader struct {
	*fakeReader
	page      store.CustodyPage
	err       error
	gotFilter store.CustodyFilter
	gotTenant string
	gotSize   int
	gotToken  string
}

func (f *custodyReader) ListShiftSessions(_ context.Context, tenantID string, filter store.CustodyFilter, pageSize int, token string) (store.CustodyPage, error) {
	f.gotTenant, f.gotFilter, f.gotSize, f.gotToken = tenantID, filter, pageSize, token
	return f.page, f.err
}

func custodyServer(t *testing.T, cr *custodyReader, role string) (http.Handler, []*http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: cr, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	return h, login.Result().Cookies()
}

func TestListCustodySessionsUsesSessionTenantAndFilters(t *testing.T) {
	started := time.Date(2026, 11, 4, 1, 30, 0, 0, time.UTC)
	cr := &custodyReader{fakeReader: &fakeReader{}, page: store.CustodyPage{Sessions: []store.ShiftSession{{
		ID: "00000000-0000-0000-0000-000000000401", DeviceID: "00000000-0000-0000-0000-0000000000aa",
		DeviceName: "TC5200123", SiteID: "00000000-0000-0000-0000-000000000021", SiteTimeZone: "Asia/Jakarta",
		OperatorEmployeeID: "EMP-001", OperatorName: "Operator One", StartedAt: started,
	}}, NextToken: "o:25"}}
	h, cookies := custodyServer(t, cr, "operator_manager")
	req := httptest.NewRequest("GET", "/v1/custody/sessions?device_id=00000000-0000-0000-0000-0000000000aa&employee_id=EMP-001&active=true&page_size=5&page_token=x", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if cr.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Errorf("tenant used = %q, want session tenant", cr.gotTenant)
	}
	if cr.gotFilter.DeviceID != "00000000-0000-0000-0000-0000000000aa" || cr.gotFilter.EmployeeID != "EMP-001" || !cr.gotFilter.ActiveOnly {
		t.Errorf("filter = %+v", cr.gotFilter)
	}
	if cr.gotSize != 5 || cr.gotToken != "x" {
		t.Errorf("page = %d token=%q", cr.gotSize, cr.gotToken)
	}
	var resp custodySessionsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Sessions) != 1 || resp.Sessions[0].EmployeeID != "EMP-001" || resp.Sessions[0].StartedAt != "2026-11-04T01:30:00Z" {
		t.Fatalf("sessions = %+v", resp.Sessions)
	}
	// The site's IANA zone travels with every row so the dashboard renders site-local times.
	if resp.Sessions[0].SiteTimeZone != "Asia/Jakarta" {
		t.Fatalf("site_time_zone = %q", resp.Sessions[0].SiteTimeZone)
	}
	if !resp.Sessions[0].Active || resp.Sessions[0].EndedAt != nil || resp.NextPageToken != "o:25" {
		t.Fatalf("session flags = %+v next=%q", resp.Sessions[0], resp.NextPageToken)
	}
}

func TestListCustodySessionsRejectsBadParams(t *testing.T) {
	cr := &custodyReader{fakeReader: &fakeReader{}, page: store.CustodyPage{Sessions: []store.ShiftSession{}}}
	h, cookies := custodyServer(t, cr, "operator_manager")
	for _, path := range []string{
		"/v1/custody/sessions?device_id=not-a-uuid",
		"/v1/custody/sessions?employee_id=%20EMP-001",
		"/v1/custody/sessions?active=maybe",
		"/v1/custody/sessions?page_size=bogus",
	} {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 body=%s", path, rr.Code, rr.Body.String())
		}
	}
}

func TestListCustodySessionsRequiresSession(t *testing.T) {
	cr := &custodyReader{fakeReader: &fakeReader{}, page: store.CustodyPage{Sessions: []store.ShiftSession{}}}
	h, _ := custodyServer(t, cr, "operator_manager")
	// An unauthenticated request must not reach the store (the session guard runs before
	// the custody.read capability check).
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/custody/sessions", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 without a session", rr.Code)
	}
}

func TestListCustodySessionsForbiddenForViewer(t *testing.T) {
	cr := &custodyReader{fakeReader: &fakeReader{}, page: store.CustodyPage{Sessions: []store.ShiftSession{}}}
	h, cookies := custodyServer(t, cr, "viewer")
	// A viewer holds devices.read but not custody.read; custody history exposes operator
	// employee ids and names, so the read-only device role must not reach the store.
	req := httptest.NewRequest("GET", "/v1/custody/sessions", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 for a viewer", rr.Code)
	}
	if cr.gotTenant != "" {
		t.Fatalf("store was reached for a viewer (tenant=%q)", cr.gotTenant)
	}
}

func TestCustodyRouteAbsentWithoutCustodyReader(t *testing.T) {
	h := New(Options{Devices: &fakeReader{}})
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/v1/custody/sessions", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 when the store has no custody reader", rr.Code)
	}
}

// The full custody route role matrix (ADR 0046): owner/admin/operator_manager hold
// custody.read and read; viewer/helpdesk hold only devices.read and are refused at the
// route before any store call.
func TestListCustodySessionsRoleMatrix(t *testing.T) {
	started := time.Date(2026, 11, 4, 1, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		role string
		want int
	}{{"owner", http.StatusOK}, {"admin", http.StatusOK}, {"operator_manager", http.StatusOK},
		{"helpdesk", http.StatusForbidden}, {"viewer", http.StatusForbidden}} {
		t.Run(tc.role, func(t *testing.T) {
			cr := &custodyReader{fakeReader: &fakeReader{}, page: store.CustodyPage{Sessions: []store.ShiftSession{{
				ID: "00000000-0000-0000-0000-000000000401", DeviceID: "00000000-0000-0000-0000-0000000000aa",
				DeviceName: "TC5200123", SiteID: "00000000-0000-0000-0000-000000000021", SiteTimeZone: "Asia/Jakarta",
				OperatorEmployeeID: "EMP-001", OperatorName: "Operator One", StartedAt: started,
			}}}}
			h, cookies := custodyServer(t, cr, tc.role)
			req := httptest.NewRequest("GET", "/v1/custody/sessions", nil)
			req.AddCookie(cookies[0])
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("%s status=%d want=%d body=%s", tc.role, rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}
