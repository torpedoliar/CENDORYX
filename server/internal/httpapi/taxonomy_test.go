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

type fakeTaxonomy struct {
	tenant    store.Tenant
	tenantErr error
	sites     store.SitePage
	groups    store.GroupPage
	err       error
	gotTenant string
	gotSiteID string
	gotSitesN int
	gotToken  string
}

func (f *fakeTaxonomy) Tenant(_ context.Context, tenantID string) (store.Tenant, error) {
	f.gotTenant = tenantID
	return f.tenant, f.tenantErr
}

func (f *fakeTaxonomy) ListSites(_ context.Context, tenantID string, pageSize int, token string) (store.SitePage, error) {
	f.gotTenant, f.gotSitesN, f.gotToken = tenantID, pageSize, token
	return f.sites, f.err
}

func (f *fakeTaxonomy) ListGroups(_ context.Context, tenantID, siteID string, _ int, _ string) (store.GroupPage, error) {
	f.gotTenant, f.gotSiteID = tenantID, siteID
	return f.groups, f.err
}

func taxonomyServer(t *testing.T, tax *fakeTaxonomy, role string) (http.Handler, *fakeAuth, []*http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Taxonomy: tax, TenantID: "unused"})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	return h, fa, login.Result().Cookies()
}

func TestTenantUsesTheSessionTenant(t *testing.T) {
	tax := &fakeTaxonomy{tenant: store.Tenant{ID: "00000000-0000-0000-0000-000000000011", Name: "PT Sinar Logam Industri"}}
	h, fa, cookies := taxonomyServer(t, tax, "viewer")
	req := httptest.NewRequest("GET", "/v1/tenant", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	if tax.gotTenant != fa.session.TenantID {
		t.Fatalf("tenant used = %q, want the session tenant", tax.gotTenant)
	}
	var body tenantDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Name != "PT Sinar Logam Industri" {
		t.Fatalf("body = %s", rr.Body.String())
	}
}

func TestSitesAndGroupsPassFiltersAndRejectBadInput(t *testing.T) {
	const siteID = "00000000-0000-0000-0000-000000000021"
	tax := &fakeTaxonomy{
		sites:  store.SitePage{Sites: []store.Site{{ID: siteID, Name: "Cikarang Plant 1", TimeZone: "Asia/Jakarta"}}, NextToken: "o:25"},
		groups: store.GroupPage{Groups: []store.Group{{ID: "00000000-0000-0000-0000-000000000031", SiteID: siteID, Name: "Receiving", DeviceMode: "shared_login"}}},
	}
	h, _, cookies := taxonomyServer(t, tax, "operator_manager")

	req := httptest.NewRequest("GET", "/v1/sites?page_size=5&page_token=x", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("sites status = %d body=%s", rr.Code, rr.Body.String())
	}
	if tax.gotSitesN != 5 || tax.gotToken != "x" {
		t.Fatalf("sites page = %d token = %q", tax.gotSitesN, tax.gotToken)
	}
	var sites listSitesResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &sites); err != nil || len(sites.Sites) != 1 || sites.Sites[0].TimeZone != "Asia/Jakarta" {
		t.Fatalf("sites body = %s", rr.Body.String())
	}

	greQ := httptest.NewRequest("GET", "/v1/groups?site_id="+siteID, nil)
	greQ.AddCookie(cookies[0])
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, greQ)
	if rr.Code != http.StatusOK || tax.gotSiteID != siteID {
		t.Fatalf("groups status = %d site = %q", rr.Code, tax.gotSiteID)
	}

	bad := httptest.NewRequest("GET", "/v1/groups?site_id=not-a-uuid", nil)
	bad.AddCookie(cookies[0])
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, bad)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad site_id status = %d, want 400", rr.Code)
	}

	badSize := httptest.NewRequest("GET", "/v1/sites?page_size=0", nil)
	badSize.AddCookie(cookies[0])
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, badSize)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad page_size status = %d, want 400", rr.Code)
	}
}

func TestTaxonomyRequiresSessionAndCapability(t *testing.T) {
	tax := &fakeTaxonomy{}
	h, _, cookies := taxonomyServer(t, tax, "viewer")

	anon := httptest.NewRecorder()
	h.ServeHTTP(anon, httptest.NewRequest("GET", "/v1/sites", nil))
	if anon.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d", anon.Code)
	}

	// Unknown role: fail closed even though the session is valid.
	fa := newFakeAuth(t, testPassword, "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "awareness", ExpiresAt: time.Now().Add(time.Hour)}
	h2 := New(Options{Auth: fa, Devices: &fakeReader{}, Taxonomy: tax, Now: time.Now})
	code, _ := auth.TOTPCode(fa.admin.TOTPSecret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h2, "owner@example.com", testPassword, code)
	req := httptest.NewRequest("GET", "/v1/tenant", nil)
	req.AddCookie(login.Result().Cookies()[0])
	rr := httptest.NewRecorder()
	h2.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("unknown role status = %d, want 403", rr.Code)
	}
	_ = cookies
}

func TestTaxonomyStorageFailureIsNotLeaked(t *testing.T) {
	tax := &fakeTaxonomy{tenantErr: errors.New("pq: password authentication failed")}
	h, _, cookies := taxonomyServer(t, tax, "owner")
	req := httptest.NewRequest("GET", "/v1/tenant", nil)
	req.AddCookie(cookies[0])
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rr.Code)
	}
	if strings.Contains(rr.Body.String(), "password") {
		t.Errorf("storage detail leaked: %s", rr.Body.String())
	}
}
