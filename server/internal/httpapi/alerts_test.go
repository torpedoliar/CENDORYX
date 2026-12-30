package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeAlerts struct {
	page      store.AlertPage
	alert     store.Alert
	listErr   error
	getErr    error
	ackErr    error
	gotTenant string
	gotStatus string
	gotFilter store.AlertFilter
	gotID     string
	gotSize   int
}

func (f *fakeAlerts) ListAlerts(_ context.Context, tenantID string, filter store.AlertFilter, pageSize int, _ string) (store.AlertPage, error) {
	f.gotTenant, f.gotStatus, f.gotFilter, f.gotSize = tenantID, filter.Status, filter, pageSize
	return f.page, f.listErr
}

func (f *fakeAlerts) GetAlert(_ context.Context, tenantID, id string) (store.Alert, error) {
	f.gotTenant, f.gotID = tenantID, id
	return f.alert, f.getErr
}

func (f *fakeAlerts) AcknowledgeAlert(_ context.Context, tenantID, id string, _ time.Time, actor store.AuditActor) (store.Alert, error) {
	f.gotTenant, f.gotID = tenantID, id
	return f.alert, f.ackErr
}

func alertsServer(t *testing.T, al *fakeAlerts, role string) (http.Handler, *fakeAuth, []*http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Alerts: al, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	return h, fa, login.Result().Cookies()
}

func TestListAlertsUsesSessionTenantAndFilters(t *testing.T) {
	raised := time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC)
	al := &fakeAlerts{page: store.AlertPage{Alerts: []store.Alert{{ID: "00000000-0000-0000-0000-000000000201", TenantID: "00000000-0000-0000-0000-000000000011", Type: "offline", Severity: "critical", Status: "open", Summary: "Device went offline", RaisedAt: raised}}}}
	h, fa, cookies := alertsServer(t, al, "viewer")
	req := httptest.NewRequest("GET", "/v1/alerts?status=open&page_size=7", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if al.gotTenant != fa.session.TenantID || al.gotStatus != "open" || al.gotSize != 7 {
		t.Fatalf("tenant=%q status=%q size=%d", al.gotTenant, al.gotStatus, al.gotSize)
	}
	var body listAlertsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || len(body.Alerts) != 1 || body.Alerts[0].Summary != "Device went offline" {
		t.Fatalf("body = %s", rr.Body.String())
	}
	if body.Alerts[0].RaisedAt != "2026-10-31T10:00:00Z" {
		t.Fatalf("raised_at = %q", body.Alerts[0].RaisedAt)
	}
	// Only a server admin's session asks the store for the server's update reminders.
	if al.gotFilter.InstanceAdmin {
		t.Fatal("an ordinary session asked for server alerts")
	}
	fa.session.InstanceAdmin = true
	h.ServeHTTP(httptest.NewRecorder(), req)
	if !al.gotFilter.InstanceAdmin {
		t.Fatal("a server admin session did not ask for server alerts")
	}
}

func TestListAlertsRejectsBadStatus(t *testing.T) {
	h, _, cookies := alertsServer(t, &fakeAlerts{}, "viewer")
	req := httptest.NewRequest("GET", "/v1/alerts?status=bogus", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
}

func TestAcknowledgeAlertIsGuarded(t *testing.T) {
	acked := time.Now().UTC()
	al := &fakeAlerts{alert: store.Alert{ID: "00000000-0000-0000-0000-000000000201", TenantID: "00000000-0000-0000-0000-000000000011", Status: "acknowledged", AcknowledgedAt: &acked, RaisedAt: time.Now()}}

	t.Run("ack nows the session tenant and id", func(t *testing.T) {
		h, fa, cookies := alertsServer(t, al, "helpdesk")
		req := httptest.NewRequest("POST", "/v1/alerts/00000000-0000-0000-0000-000000000201/acknowledge", nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
		}
		if al.gotTenant != fa.session.TenantID || al.gotID != "00000000-0000-0000-0000-000000000201" {
			t.Fatalf("tenant=%q id=%q", al.gotTenant, al.gotID)
		}
	})

	t.Run("resolved is a conflict", func(t *testing.T) {
		al := &fakeAlerts{ackErr: store.ErrAlertResolved}
		h, _, cookies := alertsServer(t, al, "owner")
		req := httptest.NewRequest("POST", "/v1/alerts/00000000-0000-0000-0000-000000000201/acknowledge", nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rr.Code)
		}
	})

	t.Run("viewer may not acknowledge", func(t *testing.T) {
		h, _, cookies := alertsServer(t, &fakeAlerts{}, "viewer")
		req := httptest.NewRequest("POST", "/v1/alerts/00000000-0000-0000-0000-000000000201/acknowledge", nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rr.Code)
		}
	})

	t.Run("foreign origin is dropped before the session is even read", func(t *testing.T) {
		h, _, cookies := alertsServer(t, &fakeAlerts{}, "owner")
		req := httptest.NewRequest("POST", "/v1/alerts/00000000-0000-0000-0000-000000000201/acknowledge", nil)
		req.AddCookie(cookies[0])
		req.Header.Set("Origin", "https://evil.example")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rr.Code)
		}
	})
}

func TestWriteOriginGuard(t *testing.T) {
	al := &fakeAlerts{}
	h, _, cookies := alertsServer(t, al, "owner")
	ack := func(origin string) int {
		req := httptest.NewRequest("POST", "/v1/alerts/00000000-0000-0000-0000-000000000201/acknowledge", nil)
		req.AddCookie(cookies[0])
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := ack("https://evil.example"); code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d", code)
	}
	if code := ack("http://localhost:5173"); code != http.StatusOK {
		t.Fatalf("listed origin = %d", code)
	}
	if code := ack(""); code != http.StatusOK {
		t.Fatalf("no origin (curl) = %d", code)
	}
}

func TestAlertNotFoundAndStoreFailure(t *testing.T) {
	t.Run("missing alert is 404", func(t *testing.T) {
		h, _, cookies := alertsServer(t, &fakeAlerts{getErr: store.ErrAlertNotFound}, "viewer")
		req := httptest.NewRequest("GET", "/v1/alerts/00000000-0000-0000-0000-000000000201", nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rr.Code)
		}
	})
	t.Run("storage failure is not leaked", func(t *testing.T) {
		h, _, cookies := alertsServer(t, &fakeAlerts{listErr: errors.New("pq: permission denied for relation alert")}, "viewer")
		req := httptest.NewRequest("GET", "/v1/alerts", nil)
		req.AddCookie(cookies[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rr.Code)
		}
		if strings.Contains(rr.Body.String(), "permission denied") {
			t.Errorf("leaked storage detail: %s", rr.Body.String())
		}
	})
}
