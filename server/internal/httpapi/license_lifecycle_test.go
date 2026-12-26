package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openIsolatedMDMDBForLicenseTest(t *testing.T, ctx context.Context) (*store.PG, *pgxpool.Pool) {
	t.Helper()
	appBase := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migBase := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appBase == "" || migBase == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}

	migURL, err := url.Parse(migBase)
	if err != nil {
		t.Fatalf("parse CENDORYX_TEST_MIGRATOR_URL: %v", err)
	}
	appURL, err := url.Parse(appBase)
	if err != nil {
		t.Fatalf("parse CENDORYX_TEST_DATABASE_URL: %v", err)
	}

	adminURL := *migURL
	adminURL.Path = "/postgres"
	adminURL.RawPath = ""
	admin, err := pgx.Connect(ctx, adminURL.String())
	if err != nil {
		t.Fatalf("connect admin postgres: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })

	dbName := fmt.Sprintf("cendoryx_httpapi_lic_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatalf("create isolated db: %v", err)
	}
	t.Cleanup(func() {
		bg, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = admin.Exec(bg, "DROP DATABASE "+dbName+" WITH (FORCE)")
	})

	migURL.Path = "/" + dbName
	migURL.RawPath = ""
	migPool, err := pgxpool.New(ctx, migURL.String())
	if err != nil {
		t.Fatalf("connect migrator pool: %v", err)
	}
	t.Cleanup(migPool.Close)

	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob migrations: %d %v", len(files), err)
	}
	sort.Strings(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := migPool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", filepath.Base(f), err)
		}
	}
	roleSQL, err := os.ReadFile(filepath.Join("..", "..", "dev", "app-role.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, string(roleSQL)); err != nil {
		t.Fatalf("apply app-role.sql: %v", err)
	}

	appURL.Path = "/" + dbName
	appURL.RawPath = ""
	pApp, err := store.Open(ctx, appURL.String())
	if err != nil {
		t.Fatalf("open app store: %v", err)
	}
	t.Cleanup(pApp.Close)
	return pApp, migPool
}

func signTestV2License(t *testing.T, authPriv ed25519.PrivateKey, keyID string, id identity.Identity, seats int, issuedAt time.Time) license.File {
	t.Helper()
	exp := issuedAt.Add(30 * 24 * time.Hour)
	lp := license.Payload{
		FormatVersion:          2,
		InstanceID:             id.ID,
		InstanceKeyFingerprint: id.Fingerprint,
		KeyID:                  keyID,
		Seats:                  seats,
		Edition:                "enterprise",
		Term:                   "monthly",
		IssuedAt:               issuedAt.UTC(),
		ExpiresAt:              &exp,
	}
	canonical, err := json.Marshal(lp)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(authPriv, canonical)
	return license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)}
}

func TestOnlineToOfflineRequiresConfirmAndAudits(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pApp, migPool := openIsolatedMDMDBForLicenseTest(t, ctx)

	const partnerID = "10000000-0000-4000-8000-000000000001"
	const tenantID = "10000000-0000-4000-8000-000000000011"
	const adminEmail = "inst-admin@example.test"
	const adminPass = "test-admin-password-123"

	passHash, err := auth.HashPassword(adminPass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, `INSERT INTO partner (id, name) VALUES ($1::uuid, 'Test Partner')`, partnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, `INSERT INTO tenant (id, partner_id, name) VALUES ($1::uuid, $2::uuid, 'Test Tenant')`, tenantID, partnerID); err != nil {
		t.Fatal(err)
	}
	var adminID string
	if err := migPool.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role, instance_admin)
		VALUES (gen_random_uuid(), $1::uuid, $2, 'Instance Admin', $3, NULL, 'owner', true) RETURNING id::text`,
		tenantID, adminEmail, passHash).Scan(&adminID); err != nil {
		t.Fatal(err)
	}

	authPub, authPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	instPub, instPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(instPub)
	instID := identity.Identity{
		ID:          "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		PublicKey:   instPub,
		PrivateKey:  instPriv,
		Fingerprint: hex.EncodeToString(fpSum[:]),
	}
	holder := new(identity.Holder)
	holder.Set(instID)

	const keyID = "k-test"
	ring := license.KeyRing{keyID: authPub}
	lc := &licenseserver.Lifecycle{DB: pApp, Identity: holder, Ring: ring, Version: "test"}
	pApp.SetManagedLicenseVerifier(lc.Verify)

	t0 := time.Now().UTC().Truncate(time.Second)
	t1 := t0.Add(2 * time.Minute)
	f0 := signTestV2License(t, authPriv, keyID, instID, 40, t0)
	f1 := signTestV2License(t, authPriv, keyID, instID, 75, t1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/installations/activate" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := json.Marshal(f0)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"license": json.RawMessage(raw)})
	}))
	defer srv.Close()

	now := t1
	h := New(Options{
		Auth:             pApp,
		Audit:            pApp,
		Devices:          pApp,
		License:          pApp,
		LicenseLifecycle: lc,
		LicenseKeys:      ring,
		AllowedOrigins:   []string{"http://localhost:5173"},
		Now:              func() time.Time { return now },
	})

	loginBody := fmt.Sprintf(`{"email":%q,"password":%q}`, adminEmail, adminPass)
	loginReq := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(loginBody))
	loginReq.Header.Set("Origin", "http://localhost:5173")
	loginRR := httptest.NewRecorder()
	h.ServeHTTP(loginRR, loginReq)
	if loginRR.Code != http.StatusOK || len(loginRR.Result().Cookies()) == 0 {
		t.Fatalf("login failed: %d %s", loginRR.Code, loginRR.Body.String())
	}
	cookie := loginRR.Result().Cookies()[0]

	postLicense := func(payload map[string]any) *httptest.ResponseRecorder {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/v1/instance/license", strings.NewReader(string(raw)))
		req.AddCookie(cookie)
		req.Header.Set("Origin", "http://localhost:5173")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}

	// Activate online first.
	if rr := postLicense(map[string]any{"action": "activate", "url": srv.URL, "code": "CODE-1"}); rr.Code != http.StatusNoContent {
		t.Fatalf("activate online = %d %s", rr.Code, rr.Body.String())
	}

	// Importing offline file while online without confirm_offline must return 409 offline_confirmation_required.
	rr := postLicense(map[string]any{"action": "import", "file": f1})
	if rr.Code != http.StatusConflict {
		t.Fatalf("import without confirm_offline = %d %s, want 409", rr.Code, rr.Body.String())
	}
	var resp statusResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || resp.Status != "offline_confirmation_required" {
		t.Fatalf("unexpected 409 body: %s (%v)", rr.Body.String(), err)
	}
	if st, err := lc.Status(ctx); err != nil || st.URL != srv.URL {
		t.Fatalf("connection changed unexpectedly: %+v (%v)", st, err)
	}

	// Importing the same IssuedAt while online (even with confirm_offline: true) must be rejected.
	rr = postLicense(map[string]any{"action": "import", "file": f0, "confirm_offline": true})
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("import same IssuedAt while online = %d %s, want 422", rr.Code, rr.Body.String())
	}
	if st, err := lc.Status(ctx); err != nil || st.URL != srv.URL {
		t.Fatalf("same-IssuedAt import disconnected online server: %+v (%v)", st, err)
	}

	// Importing strictly newer license with confirm_offline: true succeeds, disconnects, and audits.
	rr = postLicense(map[string]any{"action": "import", "file": f1, "confirm_offline": true})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("confirmed offline import = %d %s, want 204", rr.Code, rr.Body.String())
	}
	st, err := lc.Status(ctx)
	if err != nil || st.URL != "" {
		t.Fatalf("expected disconnected offline state, got %+v (%v)", st, err)
	}
	rec, err := pApp.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 75 {
		t.Fatalf("expected 75-seat license, got %+v (%v)", rec, err)
	}

	page, err := pApp.ListAuditEvents(ctx, tenantID, store.AuditFilter{}, 20, "")
	if err != nil {
		t.Fatalf("ListAuditEvents: %v", err)
	}
	var found *store.AuditEvent
	for i := range page.Events {
		if page.Events[i].Action == "license.mode_offline" {
			found = &page.Events[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("missing license.mode_offline audit event in %+v", page.Events)
	}
	if found.Details["previous_url"] != srv.URL || found.Details["key_id"] != keyID || found.Details["actor_id"] != adminID {
		t.Fatalf("unexpected audit details: %+v", found.Details)
	}
}

func TestLegacyManagedInvalidLicenseRecoveryEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pApp, migPool := openIsolatedMDMDBForLicenseTest(t, ctx)

	const partnerID = "10000000-0000-4000-8000-000000000001"
	const tenantID = "10000000-0000-4000-8000-000000000011"
	const adminEmail = "inst-recovery@example.test"
	const adminPass = "test-admin-password-123"

	passHash, err := auth.HashPassword(adminPass)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, `INSERT INTO partner (id, name) VALUES ($1::uuid, 'Test Partner')`, partnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, `INSERT INTO tenant (id, partner_id, name) VALUES ($1::uuid, $2::uuid, 'Test Tenant')`, tenantID, partnerID); err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role, instance_admin)
		VALUES (gen_random_uuid(), $1::uuid, $2, 'Recovery Admin', $3, NULL, 'owner', true)`,
		tenantID, adminEmail, passHash); err != nil {
		t.Fatal(err)
	}

	vendorPub, vendorPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, legacyPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	instPub, instPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(instPub)
	instID := identity.Identity{
		ID:          "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
		PublicKey:   instPub,
		PrivateKey:  instPriv,
		Fingerprint: hex.EncodeToString(fpSum[:]),
	}
	holder := new(identity.Holder)
	holder.Set(instID)

	ring := license.KeyRing{"vendor-k1": vendorPub}
	lc := &licenseserver.Lifecycle{DB: pApp, Identity: holder, Ring: ring, Version: "test"}
	pApp.SetManagedLicenseVerifier(lc.Verify)

	t0 := time.Now().UTC().Truncate(time.Second)
	t1 := t0.Add(5 * time.Minute)
	legacyFile := signTestV2License(t, legacyPriv, "legacy-custom", instID, 40, t0)
	legacyRaw, _ := json.Marshal(legacyFile)
	lastCheckIn := t0.Add(time.Minute)
	connRaw, _ := json.Marshal(licenseserver.Connection{
		URL:         "https://old-custom-ls.example",
		LastCheckIn: &lastCheckIn,
		Revoked:     true, // verify GET /v1/license keeps state="invalid" rather than overwriting with "revoked"
	})
	if _, err := migPool.Exec(ctx, `INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES
		('license.signed_file', $1::jsonb, 'legacy', $3),
		('license.connection', $2::jsonb, 'legacy', $3)`,
		string(legacyRaw), string(connRaw), t0); err != nil {
		t.Fatal(err)
	}

	h := New(Options{
		Auth:                   pApp,
		Audit:                  pApp,
		Devices:                pApp,
		Policies:               pApp,
		License:                pApp,
		LicenseLifecycle:       lc,
		LicenseKeys:            ring,
		LicenseOverrideIgnored: true,
		AllowedOrigins:         []string{"http://localhost:5173"},
		Now:                    func() time.Time { return t1 },
	})

	loginBody := fmt.Sprintf(`{"email":%q,"password":%q}`, adminEmail, adminPass)
	loginReq := httptest.NewRequest(http.MethodPost, "/v1/auth/login", strings.NewReader(loginBody))
	loginReq.Header.Set("Origin", "http://localhost:5173")
	loginRR := httptest.NewRecorder()
	h.ServeHTTP(loginRR, loginReq)
	if loginRR.Code != http.StatusOK || len(loginRR.Result().Cookies()) == 0 {
		t.Fatalf("login failed: %d %s", loginRR.Code, loginRR.Body.String())
	}
	cookie := loginRR.Result().Cookies()[0]

	// 1. GET /v1/license returns 200 state=invalid, error_reason=untrusted_key, override_ignored=true, managed=true, server_url.
	getReq := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	getReq.AddCookie(cookie)
	getRR := httptest.NewRecorder()
	h.ServeHTTP(getRR, getReq)
	if getRR.Code != http.StatusOK {
		t.Fatalf("GET /v1/license = %d %s", getRR.Code, getRR.Body.String())
	}
	var dto struct {
		Managed         bool   `json:"managed"`
		ServerURL       string `json:"server_url"`
		OverrideIgnored bool   `json:"override_ignored"`
		State           string `json:"state"`
		ErrorReason     string `json:"error_reason"`
		Seats           int    `json:"seats"`
	}
	if err := json.Unmarshal(getRR.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if !dto.Managed || !dto.OverrideIgnored || dto.State != "invalid" || dto.ErrorReason != "untrusted_key" || dto.ServerURL != "https://old-custom-ls.example" || dto.Seats != 0 {
		t.Fatalf("unexpected invalid /v1/license dto: %+v", dto)
	}

	// 2. Non-recovery mutation is blocked with 403.
	mutReq := httptest.NewRequest(http.MethodPut, "/v1/policies/00000000-0000-0000-0000-000000000001/draft", strings.NewReader(`{}`))
	mutReq.AddCookie(cookie)
	mutReq.Header.Set("Origin", "http://localhost:5173")
	mutRR := httptest.NewRecorder()
	h.ServeHTTP(mutRR, mutReq)
	if mutRR.Code != http.StatusForbidden {
		t.Fatalf("non-recovery PUT = %d %s, want 403", mutRR.Code, mutRR.Body.String())
	}

	// 3. Recovery import without confirm_offline returns 409 offline_confirmation_required.
	vendorFile := signTestV2License(t, vendorPriv, "vendor-k1", instID, 100, t1)
	postLicense := func(payload map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/v1/instance/license", strings.NewReader(string(raw)))
		req.AddCookie(cookie)
		req.Header.Set("Origin", "http://localhost:5173")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		return rr
	}
	if rr := postLicense(map[string]any{"action": "import", "file": vendorFile}); rr.Code != http.StatusConflict {
		t.Fatalf("import without confirm_offline = %d %s, want 409", rr.Code, rr.Body.String())
	}

	// 4. Recovery import with confirm_offline: true succeeds and transitions to valid.
	if rr := postLicense(map[string]any{"action": "import", "file": vendorFile, "confirm_offline": true}); rr.Code != http.StatusNoContent {
		t.Fatalf("recovery import = %d %s, want 204", rr.Code, rr.Body.String())
	}
	getRR2 := httptest.NewRecorder()
	h.ServeHTTP(getRR2, getReq)
	var dto2 struct {
		Managed         bool   `json:"managed"`
		ServerURL       string `json:"server_url"`
		OverrideIgnored bool   `json:"override_ignored"`
		State           string `json:"state"`
		ErrorReason     string `json:"error_reason"`
		Seats           int    `json:"seats"`
	}
	if err := json.Unmarshal(getRR2.Body.Bytes(), &dto2); err != nil {
		t.Fatal(err)
	}
	if dto2.State != "valid" || dto2.Seats != 100 || dto2.ErrorReason != "" || dto2.ServerURL != "" {
		t.Fatalf("expected valid 100-seat offline license after recovery, got %+v", dto2)
	}
}
