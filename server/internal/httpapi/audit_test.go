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

type fakeAudit struct {
	page      store.AuditPage
	err       error
	gotTenant string
	gotSize   int
	gotToken  string
	gotFilter store.AuditFilter
	// RecordAdminAudit: recordErr fails the write; recorded collects actions written.
	recordErr error
	recorded  []string
}

func (f *fakeAudit) ListAuditEvents(_ context.Context, tenantID string, filter store.AuditFilter, pageSize int, pageToken string) (store.AuditPage, error) {
	f.gotTenant, f.gotSize, f.gotToken, f.gotFilter = tenantID, pageSize, pageToken, filter
	return f.page, f.err
}

func auditServer(t *testing.T, au *fakeAudit, role string) (http.Handler, []*http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Audit: au, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	return h, login.Result().Cookies()
}

func TestListAuditEventsUsesSessionTenant(t *testing.T) {
	au := &fakeAudit{page: store.AuditPage{
		Events: []store.AuditEvent{{
			ID: "e1", TenantID: "00000000-0000-0000-0000-000000000011", ActorType: "admin",
			ActorIdentifier: "owner@example.com", Action: "alert.acknowledge",
			Details:    map[string]any{"alert_id": "a1", "actor_id": "admin-1"},
			OccurredAt: time.Date(2026, 11, 2, 3, 4, 5, 0, time.UTC),
		}},
		NextToken: "next",
	}}
	h, cookies := auditServer(t, au, "owner")
	req := httptest.NewRequest(http.MethodGet, "/v1/audit-events?page_size=25&page_token=abc", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if au.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("tenant = %q, want the session tenant", au.gotTenant)
	}
	if au.gotSize != 25 || au.gotToken != "abc" {
		t.Fatalf("page_size=%d token=%q, want 25/abc", au.gotSize, au.gotToken)
	}
	var body struct {
		Events []struct {
			ID         string         `json:"id"`
			Action     string         `json:"action"`
			Details    map[string]any `json:"details"`
			OccurredAt string         `json:"occurred_at"`
		} `json:"events"`
		NextPageToken string `json:"next_page_token"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 1 || body.Events[0].Action != "alert.acknowledge" {
		t.Fatalf("events = %+v", body.Events)
	}
	if body.Events[0].OccurredAt != "2026-11-02T03:04:05Z" {
		t.Fatalf("occurred_at = %q, want RFC3339 UTC", body.Events[0].OccurredAt)
	}
	if body.Events[0].Details["actor_id"] != "admin-1" {
		t.Fatalf("details lost: %+v", body.Events[0].Details)
	}
	if body.NextPageToken != "next" {
		t.Fatalf("next token = %q", body.NextPageToken)
	}
}

func TestAuditReadIsRoleGated(t *testing.T) {
	for _, tc := range []struct {
		role string
		want int
	}{
		{"owner", http.StatusOK},
		{"admin", http.StatusOK},
		{"operator_manager", http.StatusForbidden},
		{"helpdesk", http.StatusForbidden},
		{"viewer", http.StatusForbidden},
	} {
		t.Run(tc.role, func(t *testing.T) {
			au := &fakeAudit{}
			h, cookies := auditServer(t, au, tc.role)
			req := httptest.NewRequest(http.MethodGet, "/v1/audit-events", nil)
			for _, c := range cookies {
				req.AddCookie(c)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}

func TestListAuditValidatesAndHidesFailures(t *testing.T) {
	au := &fakeAudit{}
	h, cookies := auditServer(t, au, "owner")
	get := func(url string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	if rr := get("/v1/audit-events?page_size=0"); rr.Code != http.StatusBadRequest {
		t.Fatalf("page_size=0 = %d, want 400", rr.Code)
	}
	// parsePageSize clamps rather than rejects, like /v1/devices and /v1/alerts.
	if rr := get("/v1/audit-events?page_size=500"); rr.Code != http.StatusOK {
		t.Fatalf("page_size=500 = %d, want 200 (clamped)", rr.Code)
	}
	if au.gotSize != 100 {
		t.Fatalf("page_size 500 reached the store as %d, want the 100 clamp", au.gotSize)
	}
	au.err = errors.New("permission denied for table audit_event")
	rr := get("/v1/audit-events")
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("store failure = %d, want 500", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "permission denied") {
		t.Fatalf("response leaked the store error: %s", rr.Body.String())
	}
}

// RecordAdminAudit (T9) joined the interface for the file-upload audit; the fake mirrors
// the contract so the audit tests keep compiling.
func (f *fakeAudit) RecordAdminAudit(_ context.Context, _ string, _ store.AuditActor, action string, _ map[string]string, _ time.Time) error {
	if f.recordErr != nil {
		return f.recordErr
	}
	f.recorded = append(f.recorded, action)
	return nil
}

// 3-19: the filters reach the store, bad ones are refused, and names are passed through.
func TestListAuditEventsFiltersAndNames(t *testing.T) {
	au := &fakeAudit{page: store.AuditPage{Events: []store.AuditEvent{{
		ID: "e1", ActorType: "admin", ActorIdentifier: "owner@example.com", ActorName: "Budi", Action: "device.command.dispatch",
		Targets: []store.AuditTarget{{Type: "device", ID: "d1", Name: "Gudang 3"}, {Type: "group", ID: "g1"}},
	}, {ID: "e2", Action: "device.command.expire"}}}}
	h, cookies := auditServer(t, au, "owner")
	get := func(url string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	const target = "11111111-1111-1111-1111-111111111111"
	rr := get("/v1/audit-events?actor=owner%40example.com&target=" + target + "&from=2026-12-01T00:00:00%2B07:00&to=2026-12-02T00:00:00%2B07:00")
	f := au.gotFilter
	if rr.Code != http.StatusOK || f.Actor != "owner@example.com" || f.Target != target ||
		!f.From.Equal(time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC)) || !f.To.Equal(f.From.Add(24*time.Hour)) {
		t.Fatalf("code %d, filter %+v", rr.Code, f)
	}
	for _, want := range []string{`"actor_name":"Budi"`, `"targets":[{"type":"device","id":"d1","name":"Gudang 3"},{"type":"group","id":"g1"}]`, `"targets":[]`} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("missing %s in %s", want, rr.Body.String())
		}
	}
	for _, bad := range []string{"target=abc", "from=2026-12-01", "to=yesterday", "actor=%00"} {
		if rr := get("/v1/audit-events?" + bad); rr.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", bad, rr.Code)
		}
	}
}
