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

func usageServer(t *testing.T, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	// The usage reader rides on the custody reader for the fake; a real store implements
	// both, so one fake stands in for either.
	h := New(Options{Auth: fa, Devices: &usageReaderStub{}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

// The usage report follows the custody gate (ADR 0046): owner/admin/operator_manager read,
// viewer/helpdesk are refused — the aggregates are derived from operator holding data.
func TestCustodyUsageRoleMatrix(t *testing.T) {
	for _, tc := range []struct {
		role string
		want int
	}{{"owner", http.StatusOK}, {"admin", http.StatusOK}, {"operator_manager", http.StatusOK},
		{"helpdesk", http.StatusForbidden}, {"viewer", http.StatusForbidden}} {
		t.Run(tc.role, func(t *testing.T) {
			h, cookie := usageServer(t, tc.role)
			req := httptest.NewRequest("GET", "/v1/reports/usage?from=2026-11-01&to=2026-11-07", nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("%s status=%d want=%d body=%s", tc.role, rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}

func TestCustodyUsageRejectsBadParams(t *testing.T) {
	h, cookie := usageServer(t, "operator_manager")
	for _, tc := range []struct {
		query  string
		reason string
	}{
		{"from=not-a-date&to=2026-11-07", "bad from"},
		{"from=2026-11-01&to=2026-11-07x", "bad to"},
		{"from=2026-11-07&to=2026-11-01", "reversed range"},
		{"from=2024-01-01&to=2026-11-07", "range beyond 366 days"},
	} {
		req := httptest.NewRequest("GET", "/v1/reports/usage?"+tc.query, nil)
		req.AddCookie(cookie)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s (%s): status=%d want 400", tc.query, tc.reason, rr.Code)
		}
	}
}

// The report passes the session tenant to the reader and returns the days it built.
func TestCustodyUsagePassesSessionTenantAndRange(t *testing.T) {
	reader := &usageReaderStub{}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: "operator_manager", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: reader, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	req := httptest.NewRequest("GET", "/v1/reports/usage?from=2026-11-01&to=2026-11-02", nil)
	req.AddCookie(login.Result().Cookies()[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if reader.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("tenant = %q, want the session tenant", reader.gotTenant)
	}
	var out usageReportResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.From != "2026-11-01" || out.To != "2026-11-02" || len(out.Days) != 1 || out.Days[0].Sessions != 3 {
		t.Fatalf("report = %+v", out)
	}
}

type usageReaderStub struct {
	gotTenant string
	gotFrom   time.Time
	gotTo     time.Time
}

func (u *usageReaderStub) ListDevices(context.Context, string, store.Filter, int, string) (store.PageResult, error) {
	return store.PageResult{}, nil
}

func (u *usageReaderStub) CustodyUsage(_ context.Context, tenantID string, from, to time.Time, _ time.Time) ([]store.UsageDay, error) {
	u.gotTenant, u.gotFrom, u.gotTo = tenantID, from, to
	return []store.UsageDay{{Date: "2026-11-01", Sessions: 3, TotalSeconds: 7200, AvgSeconds: 2400}}, nil
}
