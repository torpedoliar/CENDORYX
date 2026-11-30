package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeOrg struct {
	resetHash  []byte
	resetUsed  bool
	lastOwner  bool
	gotChange  store.AdminChange
	gotAdmin   string
	gotSite    string
	inUse      bool
	created    []string
	newPwdHash string
}

func (f *fakeOrg) CreateSiteWithGeofence(_ context.Context, _, name, tz string, fence *store.SiteGeofence, _ store.AuditActor) (store.Site, error) {
	f.created = append(f.created, "site:"+name)
	s := store.Site{ID: "00000000-0000-0000-0000-00000000c001", Name: name, TimeZone: tz}
	if fence != nil {
		lat, lon, rad := fence.Latitude, fence.Longitude, fence.RadiusM
		s.Latitude, s.Longitude, s.RadiusM = &lat, &lon, &rad
	}
	return s, nil
}
func (f *fakeOrg) UpdateSite(_ context.Context, _, id string, ch store.SiteChange, _ store.AuditActor) (store.Site, error) {
	f.gotSite = id
	name := "Site"
	if ch.Name != nil {
		name = *ch.Name
	}
	s := store.Site{ID: id, Name: name, TimeZone: "Asia/Jakarta"}
	if ch.Geofence != nil {
		lat, lon, rad := ch.Geofence.Latitude, ch.Geofence.Longitude, ch.Geofence.RadiusM
		s.Latitude, s.Longitude, s.RadiusM = &lat, &lon, &rad
	}
	return s, nil
}
func (f *fakeOrg) DeleteSite(context.Context, string, string, store.AuditActor) error {
	if f.inUse {
		return store.ErrInUse
	}
	return nil
}
func (f *fakeOrg) CreateGroup(_ context.Context, _, _, name, _ string, _ store.AuditActor) (store.Bootstrapped, store.Bootstrapped, error) {
	f.created = append(f.created, "group:"+name)
	return store.Bootstrapped{ID: testGroupID, Name: name}, store.Bootstrapped{ID: "p", Name: name + " policy"}, nil
}
func (f *fakeOrg) UpdateGroup(_ context.Context, _, id string, name, mode *string, _ store.AuditActor) (store.Group, error) {
	return store.Group{ID: id, Name: "g", DeviceMode: *mode}, nil
}
func (f *fakeOrg) DeleteGroup(context.Context, string, string, store.AuditActor) error { return nil }
func (f *fakeOrg) ListTenantAdmins(context.Context, string) ([]store.TenantAdmin, error) {
	return []store.TenantAdmin{{ID: "a1", Email: "owner@example.com", Role: "owner", Active: true, TwoFactor: true}}, nil
}
func (f *fakeOrg) CreateAdmin(_ context.Context, _, email, _, role, hash string, _ store.AuditActor) (store.Bootstrapped, error) {
	if !strings.HasPrefix(hash, "$argon2id$") {
		return store.Bootstrapped{}, store.ErrInUse
	}
	f.created = append(f.created, "admin:"+email+":"+role)
	return store.Bootstrapped{ID: "00000000-0000-0000-0000-0000000000b2", Name: email}, nil
}
func (f *fakeOrg) UpdateAdmin(_ context.Context, _, id string, ch store.AdminChange, _ store.AuditActor) (store.TenantAdmin, error) {
	f.gotAdmin, f.gotChange = id, ch
	if f.lastOwner {
		return store.TenantAdmin{}, store.ErrLastOwner
	}
	return store.TenantAdmin{ID: id, Email: "x@example.com", Role: *ch.Role, Active: true}, nil
}
func (f *fakeOrg) ResetAdminTwoFactor(context.Context, string, string, store.AuditActor) error {
	return nil
}
func (f *fakeOrg) CreatePasswordReset(_ context.Context, _, _ string, h []byte, _ time.Time, _ store.AuditActor) (string, error) {
	f.resetHash, f.resetUsed = h, false
	return "new.admin@example.com", nil
}
func (f *fakeOrg) UsePasswordReset(_ context.Context, h []byte, hash string, _ time.Time) (string, error) {
	if f.resetUsed || !bytes.Equal(h, f.resetHash) {
		return "", store.ErrResetInvalid
	}
	f.resetUsed, f.newPwdHash = true, hash
	return "new.admin@example.com", nil
}

func orgServer(t *testing.T, role string) (http.Handler, *http.Cookie, *fakeOrg, *settings.Service) {
	t.Helper()
	secret, _ := auth.NewTOTPSecret()
	fa := newFakeAuth(t, testPassword, secret, role)
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Email: "owner@example.com",
		DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	k, _ := secretbox.NewKey()
	box, _ := secretbox.New(k)
	svc := settings.New(&settingsBackend{rows: map[string][]byte{}}, box, settings.Defaults())
	org := &fakeOrg{}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Org: org, InstanceSettings: svc, Now: time.Now,
		AllowedOrigins: []string{"http://localhost:5173"}})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	return h, login.Result().Cookies()[0], org, svc
}

const origin = "http://localhost:5173"

// Who may do what: sites and groups are org.manage (owner, admin), admins are owner only.
func TestOrgRoutesFollowTheRoleMatrix(t *testing.T) {
	site := `{"name":"Surabaya","time_zone":"Asia/Jakarta"}`
	group := `{"site_id":"00000000-0000-0000-0000-000000000021","name":"Gudang","device_mode":"dedicated"}`
	admin := `{"email":"help@example.com","display_name":"Help","role":"helpdesk"}`
	for _, tc := range []struct {
		role                string
		site, group, admins int
	}{
		{"owner", 201, 201, 201},
		{"admin", 201, 201, 403},
		{"operator_manager", 403, 403, 403},
		{"helpdesk", 403, 403, 403},
		{"viewer", 403, 403, 403},
	} {
		h, c, _, _ := orgServer(t, tc.role)
		if rr := settingsDo(h, c, "POST", "/v1/sites", site, origin); rr.Code != tc.site {
			t.Errorf("%s create site = %d, want %d", tc.role, rr.Code, tc.site)
		}
		if rr := settingsDo(h, c, "POST", "/v1/groups", group, origin); rr.Code != tc.group {
			t.Errorf("%s create group = %d, want %d", tc.role, rr.Code, tc.group)
		}
		if rr := settingsDo(h, c, "POST", "/v1/admins", admin, origin); rr.Code != tc.admins {
			t.Errorf("%s create admin = %d, want %d", tc.role, rr.Code, tc.admins)
		}
		if rr := settingsDo(h, c, "GET", "/v1/admins", "", ""); (rr.Code == 200) != (tc.admins == 201) {
			t.Errorf("%s list admins = %d", tc.role, rr.Code)
		}
	}
}

func TestOrgValidationAndConflicts(t *testing.T) {
	h, c, org, _ := orgServer(t, "owner")
	for name, tc := range map[string][2]string{
		"bad zone":  {"/v1/sites", `{"name":"X","time_zone":"Mars/Base"}`},
		"no name":   {"/v1/sites", `{"name":" ","time_zone":"Asia/Jakarta"}`},
		"bad mode":  {"/v1/groups", `{"site_id":"00000000-0000-0000-0000-000000000021","name":"G","device_mode":"kiosk"}`},
		"bad site":  {"/v1/groups", `{"site_id":"nope","name":"G"}`},
		"bad role":  {"/v1/admins", `{"email":"a@example.com","display_name":"A","role":"root"}`},
		"bad email": {"/v1/admins", `{"email":"nope","display_name":"A","role":"viewer"}`},
		"unknown":   {"/v1/sites", `{"name":"X","time_zone":"Asia/Jakarta","tenant_id":"x"}`},
	} {
		if rr := settingsDo(h, c, "POST", tc[0], tc[1], origin); rr.Code != http.StatusBadRequest {
			t.Errorf("%s = %d", name, rr.Code)
		}
	}
	org.inUse = true
	if rr := settingsDo(h, c, "DELETE", "/v1/sites/00000000-0000-0000-0000-000000000021", "", origin); rr.Code != http.StatusConflict {
		t.Fatalf("delete in-use site = %d", rr.Code)
	}
	org.lastOwner = true
	if rr := settingsDo(h, c, "PATCH", "/v1/admins/a1", `{"role":"admin"}`, origin); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "last_owner") {
		t.Fatalf("demote last owner = %d %s", rr.Code, rr.Body.String())
	}
	if rr := settingsDo(h, c, "POST", "/v1/sites", `{"name":"X","time_zone":"Asia/Jakarta"}`, "https://evil.example"); rr.Code != http.StatusForbidden {
		t.Fatalf("foreign origin = %d", rr.Code)
	}
}

// Without SMTP the invitation link is shown once; the link sets the password exactly once
// and the inviting owner never chooses it.
func TestInviteLinkWithoutSMTPSetsThePasswordOnce(t *testing.T) {
	h, c, org, _ := orgServer(t, "owner")
	rr := settingsDo(h, c, "POST", "/v1/admins", `{"email":"New.Admin@Example.com","display_name":"New Admin","role":"helpdesk"}`, origin)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create admin = %d %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Admin    tenantAdminDTO `json:"admin"`
		ResetURL string         `json:"reset_url"`
		Emailed  bool           `json:"emailed"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if out.Emailed || !strings.HasPrefix(out.ResetURL, origin+"/#/reset-password?token=") || out.Admin.Email != "new.admin@example.com" {
		t.Fatalf("invite = %+v", out)
	}
	token := strings.TrimPrefix(out.ResetURL, origin+"/#/reset-password?token=")
	if sum := sha256.Sum256([]byte(token)); !bytes.Equal(sum[:], org.resetHash) {
		t.Fatal("the store got something other than the link's hash")
	}
	use := func(tok, pwd string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/auth/password-reset", strings.NewReader(`{"token":"`+tok+`","password":"`+pwd+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	if w := use(token, "short"); w.Code != http.StatusBadRequest {
		t.Fatalf("short password = %d", w.Code)
	}
	if w := use(token, "a-brand-new-password"); w.Code != http.StatusOK || !strings.HasPrefix(org.newPwdHash, "$argon2id$") {
		t.Fatalf("set password = %d %s", w.Code, w.Body.String())
	}
	if w := use(token, "a-brand-new-password"); w.Code != http.StatusForbidden {
		t.Fatalf("second use = %d", w.Code)
	}
}

// With SMTP set, the link goes by email and is not returned.
func TestResetLinkIsEmailedWhenSMTPIsSet(t *testing.T) {
	h, c, _, svc := orgServer(t, "owner")
	addr, got := oneShotSMTP(t)
	a, f := addr, "cdx@example.test"
	if _, err := svc.Apply(context.Background(), settings.Patch{SMTPAddr: &a, SMTPFrom: &f}, "test", store.SettingsAudit{}); err != nil {
		t.Fatal(err)
	}
	rr := settingsDo(h, c, "POST", "/v1/admins/00000000-0000-0000-0000-0000000000b2/password-reset", "", origin)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "reset_url") || !strings.Contains(rr.Body.String(), `"emailed":true`) {
		t.Fatalf("reset = %d %s", rr.Code, rr.Body.String())
	}
	select {
	case data := <-got:
		if !strings.Contains(data, "To: new.admin@example.com") || !strings.Contains(data, "/#/reset-password?token=") {
			t.Fatalf("mail = %q", data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no mail")
	}
}
