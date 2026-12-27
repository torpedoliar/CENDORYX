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

type fakeNotifications struct {
	feed     store.NotificationFeed
	viewer   store.NotificationViewer
	tenant   string
	resolved bool
	reads    []store.NotificationRead
	allUpTo  time.Time
	writes   int
}

func (f *fakeNotifications) ListNotifications(_ context.Context, tenantID string, v store.NotificationViewer, resolved bool, _ time.Time) (store.NotificationFeed, error) {
	f.tenant, f.viewer, f.resolved = tenantID, v, resolved
	return f.feed, nil
}

func (f *fakeNotifications) MarkNotificationsRead(_ context.Context, tenantID string, v store.NotificationViewer, reads []store.NotificationRead, _ time.Time) error {
	f.tenant, f.viewer, f.reads, f.writes = tenantID, v, reads, f.writes+1
	return nil
}

func (f *fakeNotifications) MarkAllNotificationsRead(_ context.Context, tenantID string, v store.NotificationViewer, upTo, _ time.Time) error {
	f.tenant, f.viewer, f.allUpTo, f.writes = tenantID, v, upTo, f.writes+1
	return nil
}

var notificationNow = time.Date(2026, 12, 27, 3, 42, 10, 123456000, time.UTC)

func notificationServer(t *testing.T, fake *fakeNotifications, role string, instanceAdmin bool) (http.Handler, []*http.Cookie, string) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", InstanceAdmin: instanceAdmin,
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Notifications: fake, AllowedOrigins: []string{"http://localhost:5173"},
		TaskInstallationID: func() string { return "installation-1" },
		Now:                func() time.Time { return notificationNow }})
	code, _ := auth.TOTPCode(secret, uint64(notificationNow.Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	return h, login.Result().Cookies(), fa.session.TenantID
}

func serve(h http.Handler, method, target, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if len(cookies) > 0 {
		req.AddCookie(cookies[0])
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestNotificationsFollowTheContract(t *testing.T) {
	site, name := "s-1", "Gudang Utama"
	fake := &fakeNotifications{feed: store.NotificationFeed{Unread: 2, Groups: []store.NotificationGroup{
		{Key: "device.offline:s-1", Type: "device.offline", Category: "device", Severity: "warning", Count: 40,
			LatestAt: time.Date(2026, 12, 27, 3, 41, 0, 104233000, time.UTC), Unread: true, SiteID: &site, SiteName: &name},
	}}}
	h, cookies, tenant := notificationServer(t, fake, "viewer", false)
	rr := serve(h, "GET", "/v1/notifications", "", cookies)
	want := `{"generated_at":"2026-12-27T03:42:10.123456Z","unread":2,"truncated":false,"groups":[{"key":"device.offline:s-1","type":"device.offline","category":"device","severity":"warning","count":40,"latest_at":"2026-12-27T03:41:00.104233Z","unread":true,"site":{"id":"s-1","name":"Gudang Utama"},"subject":null}]}`
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != want {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
	if fake.tenant != tenant || fake.viewer.AdminID != "admin-1" || fake.viewer.InstallationID != "installation-1" || fake.resolved {
		t.Fatalf("tenant %q viewer %+v resolved %v", fake.tenant, fake.viewer, fake.resolved)
	}
	if rr = serve(h, "GET", "/v1/notifications?scope=resolved", "", cookies); rr.Code != http.StatusOK || !fake.resolved {
		t.Fatalf("resolved scope: %d %v", rr.Code, fake.resolved)
	}
	if rr = serve(h, "GET", "/v1/notifications?scope=all", "", cookies); rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown scope: %d", rr.Code)
	}
	if rr = serve(h, "GET", "/v1/notifications", "", nil); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", rr.Code)
	}
}

func TestNotificationViewerFollowsTheRole(t *testing.T) {
	for _, c := range []struct {
		role          string
		instanceAdmin bool
		enrollment    bool
	}{{"owner", true, true}, {"admin", false, true}, {"operator_manager", false, false}, {"helpdesk", false, false}, {"viewer", false, false}} {
		fake := &fakeNotifications{}
		h, cookies, _ := notificationServer(t, fake, c.role, c.instanceAdmin)
		if rr := serve(h, "GET", "/v1/notifications", "", cookies); rr.Code != http.StatusOK {
			t.Fatalf("%s: %d", c.role, rr.Code)
		}
		if fake.viewer.InstanceAdmin != c.instanceAdmin || fake.viewer.EnrollmentIssue != c.enrollment {
			t.Errorf("%s viewer = %+v", c.role, fake.viewer)
		}
		if rr := serve(h, "POST", "/v1/notifications/read", `{"all_up_to":"2026-12-27T03:00:00Z"}`, cookies); rr.Code != http.StatusNoContent {
			t.Errorf("%s cannot mark read: %d %s", c.role, rr.Code, rr.Body.String())
		}
	}
}

func TestMarkNotificationsRead(t *testing.T) {
	fake := &fakeNotifications{}
	h, cookies, _ := notificationServer(t, fake, "viewer", false)
	rr := serve(h, "POST", "/v1/notifications/read", `{"groups":[{"key":"device.offline:s-1","up_to":"2026-12-27T03:41:00.104233Z"}]}`, cookies)
	if rr.Code != http.StatusNoContent || len(fake.reads) != 1 || fake.reads[0].Key != "device.offline:s-1" ||
		!fake.reads[0].UpTo.Equal(time.Date(2026, 12, 27, 3, 41, 0, 104233000, time.UTC)) {
		t.Fatalf("%d %+v", rr.Code, fake.reads)
	}
	writes := fake.writes
	many := `{"groups":[` + strings.TrimSuffix(strings.Repeat(`{"key":"k","up_to":"2026-12-27T03:00:00Z"},`, 101), ",") + `]}`
	for _, body := range []string{
		``, `{}`, `[]`, `{"groups":[]}`, many,
		`{"groups":[{"key":"","up_to":"2026-12-27T03:00:00Z"}]}`,
		`{"groups":[{"key":"` + strings.Repeat("k", 161) + `","up_to":"2026-12-27T03:00:00Z"}]}`,
		`{"groups":[{"key":"k","up_to":"yesterday"}]}`,
		`{"all_up_to":"nope"}`,
		`{"all_up_to":"2026-12-27T03:00:00Z","groups":[{"key":"k","up_to":"2026-12-27T03:00:00Z"}]}`,
	} {
		if rr := serve(h, "POST", "/v1/notifications/read", body, cookies); rr.Code != http.StatusBadRequest {
			t.Errorf("body %.60q: status %d, want 400", body, rr.Code)
		}
	}
	req := httptest.NewRequest("POST", "/v1/notifications/read", strings.NewReader(`{"all_up_to":"2026-12-27T03:00:00Z"}`))
	req.AddCookie(cookies[0])
	req.Header.Set("Origin", "https://evil.example")
	cross := httptest.NewRecorder()
	h.ServeHTTP(cross, req)
	if cross.Code != http.StatusForbidden || fake.writes != writes {
		t.Fatalf("cross-site write: %d, writes %d -> %d", cross.Code, writes, fake.writes)
	}
}

func TestAlertsHideTheEmployeeNumberWithoutCustodyRead(t *testing.T) {
	alert := store.Alert{ID: "00000000-0000-0000-0000-000000000201", Type: "operator.unknown", Status: "open",
		Summary: "Shift login refused: unknown or inactive operator EMP-7731", RaisedAt: time.Now()}
	for role, sees := range map[string]bool{"owner": true, "admin": true, "operator_manager": true, "helpdesk": false, "viewer": false} {
		al := &fakeAlerts{page: store.AlertPage{Alerts: []store.Alert{alert}}, alert: alert}
		h, _, cookies := alertsServer(t, al, role)
		requests := []string{"GET /v1/alerts", "GET /v1/alerts/" + alert.ID}
		if auth.Role(role).Can(auth.CapAlertsAck) {
			requests = append(requests, "POST /v1/alerts/"+alert.ID+"/acknowledge")
		}
		for _, r := range requests {
			method, target, _ := strings.Cut(r, " ")
			rr := serve(h, method, target, "", cookies)
			if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "EMP-7731") != sees {
				t.Errorf("%s %s: status %d, employee number visible = %v, want %v", role, r, rr.Code, !sees, sees)
			}
		}
	}
}

func TestListAlertsFiltersByTypeAndSite(t *testing.T) {
	device, site, siteName := "HP-1", "00000000-0000-0000-0000-000000000021", "Gudang Utama"
	al := &fakeAlerts{page: store.AlertPage{Alerts: []store.Alert{{Type: "device.offline", RaisedAt: time.Now(),
		DeviceName: &device, SiteID: &site, SiteName: &siteName}}}}
	h, _, cookies := alertsServer(t, al, "viewer")
	rr := serve(h, "GET", "/v1/alerts?type=device.offline&site_id="+site, "", cookies)
	var body listAlertsResponse
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &body) != nil || al.gotFilter.Type != "device.offline" || al.gotFilter.SiteID != site {
		t.Fatalf("%d %s filter %+v", rr.Code, rr.Body.String(), al.gotFilter)
	}
	for _, want := range []string{`"device_name":"HP-1"`, `"site_id":"` + site + `"`, `"site_name":"Gudang Utama"`} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Errorf("missing %s in %s", want, rr.Body.String())
		}
	}
	if rr = serve(h, "GET", "/v1/alerts?site_id=not-a-uuid", "", cookies); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad site_id: %d", rr.Code)
	}
}
