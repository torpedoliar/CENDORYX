package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AND-INV-05 regression: POST/PATCH /v1/sites accept and validate circular geofence
// (latitude, longitude, radius_m) as cendoryx_app, expose radius_m in siteDTO, enforce
// org.manage RBAC, record audit events, and clear all three fields together on null.
func TestSiteGeofenceHTTPWithPostgres(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pApp, err := store.Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app store: %v", err)
	}
	defer pApp.Close()

	migPool, err := pgxpool.New(ctx, migURL)
	if err != nil {
		t.Fatalf("open migrator pool: %v", err)
	}
	defer migPool.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	now := time.Now().UTC().Truncate(time.Second)
	suffix := now.UnixNano()
	ownerEmail := fmt.Sprintf("geo-owner-%d@example.com", suffix)
	viewerEmail := fmt.Sprintf("geo-viewer-%d@example.com", suffix)
	password := "geo-test-password-1234"
	passHash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	var ownerID, viewerID string
	if err := migPool.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
		VALUES (gen_random_uuid(), $1, $2, 'Geo Owner', $3, NULL, 'owner') RETURNING id::text`,
		tenant, ownerEmail, passHash).Scan(&ownerID); err != nil {
		t.Fatalf("insert owner: %v", err)
	}
	if err := migPool.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
		VALUES (gen_random_uuid(), $1, $2, 'Geo Viewer', $3, NULL, 'viewer') RETURNING id::text`,
		tenant, viewerEmail, passHash).Scan(&viewerID); err != nil {
		t.Fatalf("insert viewer: %v", err)
	}
	var createdSiteIDs []string
	defer func() {
		bg := context.Background()
		for _, sid := range createdSiteIDs {
			_, _ = migPool.Exec(bg, "DELETE FROM site WHERE id = $1::uuid", sid)
		}
		_, _ = migPool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = ANY($1)", []string{ownerEmail, viewerEmail})
		_, _ = migPool.Exec(bg, "DELETE FROM admin_session WHERE admin_user_id = ANY($1)", []string{ownerID, viewerID})
		_, _ = migPool.Exec(bg, "DELETE FROM admin_user WHERE id = ANY($1)", []string{ownerID, viewerID})
	}()

	const testOrigin = "http://localhost:5173"
	h := New(Options{
		Auth:           pApp,
		Devices:        pApp,
		Taxonomy:       pApp,
		Org:            pApp,
		TenantID:       tenant,
		AllowedOrigins: []string{testOrigin},
		Now:            func() time.Time { return now },
	})

	ownerLogin := loginReq(t, h, ownerEmail, password, "")
	if ownerLogin.Code != http.StatusOK || len(ownerLogin.Result().Cookies()) == 0 {
		t.Fatalf("owner login = %d %s", ownerLogin.Code, ownerLogin.Body.String())
	}
	ownerCookie := ownerLogin.Result().Cookies()[0]

	viewerLogin := loginReq(t, h, viewerEmail, password, "")
	if viewerLogin.Code != http.StatusOK || len(viewerLogin.Result().Cookies()) == 0 {
		t.Fatalf("viewer login = %d %s", viewerLogin.Code, viewerLogin.Body.String())
	}
	viewerCookie := viewerLogin.Result().Cookies()[0]

	// 1. Create a site without geofence, then set geofence via PATCH /v1/sites/{id}.
	type siteResp struct {
		ID        string   `json:"id"`
		Name      string   `json:"name"`
		TimeZone  string   `json:"time_zone"`
		Latitude  *float64 `json:"latitude,omitempty"`
		Longitude *float64 `json:"longitude,omitempty"`
		RadiusM   *int     `json:"radius_m,omitempty"`
	}
	siteName := fmt.Sprintf("GeoSite-%d", suffix)
	rr := settingsDo(h, ownerCookie, http.MethodPost, "/v1/sites", fmt.Sprintf(`{"name":%q,"time_zone":"Asia/Jakarta"}`, siteName), testOrigin)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /v1/sites = %d %s", rr.Code, rr.Body.String())
	}
	var created siteResp
	if err := json.Unmarshal(rr.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create site: %v", err)
	}
	createdSiteIDs = append(createdSiteIDs, created.ID)

	// Viewer cannot PATCH site.
	if rr := settingsDo(h, viewerCookie, http.MethodPatch, "/v1/sites/"+created.ID, `{"latitude":-6.2884,"longitude":107.1705,"radius_m":500}`, testOrigin); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer PATCH /v1/sites = %d, want 403", rr.Code)
	}

	// Validation errors return 400.
	for name, body := range map[string]string{
		"partial lat only": `{"latitude":-6.2884}`,
		"partial lat+lon":  `{"latitude":-6.2884,"longitude":107.1705}`,
		"mixed null+value": `{"latitude":null,"longitude":107.1705,"radius_m":500}`,
		"single null":      `{"latitude":null}`,
		"lat too low":      `{"latitude":-90.1,"longitude":107.1705,"radius_m":500}`,
		"lat too high":     `{"latitude":90.1,"longitude":107.1705,"radius_m":500}`,
		"lon too low":      `{"latitude":-6.2884,"longitude":-180.1,"radius_m":500}`,
		"lon too high":     `{"latitude":-6.2884,"longitude":180.1,"radius_m":500}`,
		"radius zero":      `{"latitude":-6.2884,"longitude":107.1705,"radius_m":0}`,
		"radius negative":  `{"latitude":-6.2884,"longitude":107.1705,"radius_m":-10}`,
		"radius too small": `{"latitude":-6.2884,"longitude":107.1705,"radius_m":9}`,
		"radius too large": `{"latitude":-6.2884,"longitude":107.1705,"radius_m":100001}`,
	} {
		if rr := settingsDo(h, ownerCookie, http.MethodPatch, "/v1/sites/"+created.ID, body, testOrigin); rr.Code != http.StatusBadRequest {
			t.Errorf("%s: PATCH /v1/sites = %d %s, want 400", name, rr.Code, rr.Body.String())
		}
	}

	// Valid PATCH sets latitude, longitude, radius_m.
	rr = settingsDo(h, ownerCookie, http.MethodPatch, "/v1/sites/"+created.ID, `{"latitude":-6.2884,"longitude":107.1705,"radius_m":500}`, testOrigin)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH /v1/sites = %d %s", rr.Code, rr.Body.String())
	}
	var updated siteResp
	if err := json.Unmarshal(rr.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated site: %v", err)
	}
	if updated.Latitude == nil || *updated.Latitude != -6.2884 || updated.Longitude == nil || *updated.Longitude != 107.1705 || updated.RadiusM == nil || *updated.RadiusM != 500 {
		t.Fatalf("updated siteDTO = %+v, want -6.2884, 107.1705, 500", updated)
	}

	// Rename-only PATCH preserves existing geofence.
	renamed := siteName + "-Renamed"
	rr = settingsDo(h, ownerCookie, http.MethodPatch, "/v1/sites/"+created.ID, fmt.Sprintf(`{"name":%q}`, renamed), testOrigin)
	if rr.Code != http.StatusOK {
		t.Fatalf("rename PATCH /v1/sites = %d %s", rr.Code, rr.Body.String())
	}
	var afterRename siteResp
	_ = json.Unmarshal(rr.Body.Bytes(), &afterRename)
	if afterRename.Name != renamed || afterRename.Latitude == nil || afterRename.Longitude == nil || afterRename.RadiusM == nil || *afterRename.RadiusM != 500 {
		t.Fatalf("after rename siteDTO = %+v, geofence should be preserved", afterRename)
	}

	// GET /v1/sites exposes radius_m as well as latitude & longitude.
	rr = settingsDo(h, ownerCookie, http.MethodGet, "/v1/sites?page_size=100", "", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /v1/sites = %d %s", rr.Code, rr.Body.String())
	}
	var listed struct {
		Sites []siteResp `json:"sites"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	var found *siteResp
	for i := range listed.Sites {
		if listed.Sites[i].ID == created.ID {
			found = &listed.Sites[i]
			break
		}
	}
	if found == nil || found.Latitude == nil || found.Longitude == nil || found.RadiusM == nil || *found.RadiusM != 500 {
		t.Fatalf("listed site = %+v, want geofence fields", found)
	}

	// Clearing all three together with null clears the geofence.
	rr = settingsDo(h, ownerCookie, http.MethodPatch, "/v1/sites/"+created.ID, `{"latitude":null,"longitude":null,"radius_m":null}`, testOrigin)
	if rr.Code != http.StatusOK {
		t.Fatalf("clear PATCH /v1/sites = %d %s", rr.Code, rr.Body.String())
	}
	var cleared siteResp
	_ = json.Unmarshal(rr.Body.Bytes(), &cleared)
	if cleared.Latitude != nil || cleared.Longitude != nil || cleared.RadiusM != nil {
		t.Fatalf("cleared siteDTO = %+v, want nil geofence", cleared)
	}

	// 2. POST /v1/sites can also set geofence directly (and rejects partial/invalid).
	badCreate := settingsDo(h, ownerCookie, http.MethodPost, "/v1/sites", fmt.Sprintf(`{"name":"BadGeo-%d","time_zone":"Asia/Jakarta","latitude":-6.2}`, suffix), testOrigin)
	if badCreate.Code != http.StatusBadRequest {
		t.Fatalf("partial POST /v1/sites = %d, want 400", badCreate.Code)
	}
	goodCreate := settingsDo(h, ownerCookie, http.MethodPost, "/v1/sites", fmt.Sprintf(`{"name":"GoodGeo-%d","time_zone":"Asia/Jakarta","latitude":-6.2,"longitude":106.8,"radius_m":250}`, suffix), testOrigin)
	if goodCreate.Code != http.StatusCreated {
		t.Fatalf("POST /v1/sites with geofence = %d %s", goodCreate.Code, goodCreate.Body.String())
	}
	var createdWithGeo siteResp
	_ = json.Unmarshal(goodCreate.Body.Bytes(), &createdWithGeo)
	createdSiteIDs = append(createdSiteIDs, createdWithGeo.ID)
	if createdWithGeo.Latitude == nil || *createdWithGeo.Latitude != -6.2 || createdWithGeo.Longitude == nil || *createdWithGeo.Longitude != 106.8 || createdWithGeo.RadiusM == nil || *createdWithGeo.RadiusM != 250 {
		t.Fatalf("created siteDTO = %+v, want -6.2, 106.8, 250", createdWithGeo)
	}

	// Audit trail recorded site.create and site.update events with geofence details.
	var auditCount int
	if err := migPool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action IN ('site.create', 'site.update')`, ownerEmail).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount < 5 {
		t.Fatalf("audit count = %d, want at least 5 (2 creates + 3 updates)", auditCount)
	}
}
