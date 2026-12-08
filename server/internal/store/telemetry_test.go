package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func openIsolatedTelemetryDB(t *testing.T, ctx context.Context) (*PG, *PG) {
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

	dbName := fmt.Sprintf("cendoryx_telemetry_%d", time.Now().UnixNano())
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
	pApp, err := Open(ctx, appURL.String())
	if err != nil {
		t.Fatalf("open app store: %v", err)
	}
	t.Cleanup(pApp.Close)

	pMig, err := Open(ctx, migURL.String())
	if err != nil {
		t.Fatalf("open migrator store: %v", err)
	}
	t.Cleanup(pMig.Close)
	return pApp, pMig
}

func TestInstallationTelemetryReflectsLicensedGraceExpired(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	pApp, pMig := openIsolatedTelemetryDB(t, ctx)

	const partnerID = "20000000-0000-4000-8000-000000000001"
	const tenantID = "20000000-0000-4000-8000-000000000011"
	const siteID = "20000000-0000-4000-8000-000000000021"
	const groupID = "20000000-0000-4000-8000-000000000031"
	const activeDevID = "20000000-0000-4000-8000-000000000041"
	const retiredDevID = "20000000-0000-4000-8000-000000000042"

	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO partner (id, name) VALUES ($1::uuid, 'Telemetry Partner')`, []any{partnerID}},
		{`INSERT INTO tenant (id, partner_id, name) VALUES ($1::uuid, $2::uuid, 'Telemetry Tenant')`, []any{tenantID, partnerID}},
		{`INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1::uuid, $2::uuid, 'Main Site', 'UTC')`, []any{siteID, tenantID}},
		{`INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1::uuid, $2::uuid, $3::uuid, 'Main Group', 'dedicated')`, []any{groupID, tenantID, siteID}},
		{`INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number) VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'android', 'TEL-ACTIVE-1')`, []any{activeDevID, tenantID, siteID, groupID}},
		{`INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, retired_at) VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, 'android', 'TEL-RETIRED-1', now())`, []any{retiredDevID, tenantID, siteID, groupID}},
	} {
		if _, err := pMig.pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed telemetry fixture: %v", err)
		}
	}

	// 1. No license -> unlicensed, active device count = 1.
	devices, state, err := pApp.InstallationTelemetry(ctx)
	if err != nil {
		t.Fatalf("InstallationTelemetry (unlicensed): %v", err)
	}
	if devices != 1 || state != "unlicensed" {
		t.Fatalf("got (%d, %q), want (1, %q)", devices, state, "unlicensed")
	}

	authPub, authPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	instPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(instPub)
	instFP := hex.EncodeToString(fpSum[:])
	const instID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const keyID = "k-tel"
	pApp.SetLicenseVerifier(license.KeyRing{keyID: authPub}, func() (string, string) {
		return instID, instFP
	}, license.Policy{})

	signPayload := func(term string, expiresAt, maintenanceUntil *time.Time) (license.Payload, []byte, string, []byte) {
		now := time.Now().UTC()
		lp := license.Payload{
			FormatVersion:          2,
			InstanceID:             instID,
			InstanceKeyFingerprint: instFP,
			KeyID:                  keyID,
			Seats:                  50,
			Edition:                "enterprise",
			Term:                   term,
			IssuedAt:               now.Add(-40 * 24 * time.Hour),
			ExpiresAt:              expiresAt,
			MaintenanceUntil:       maintenanceUntil,
		}
		canonical, err := json.Marshal(lp)
		if err != nil {
			t.Fatal(err)
		}
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(authPriv, canonical))
		fileBytes, err := json.Marshal(license.File{License: lp, Signature: sig})
		if err != nil {
			t.Fatal(err)
		}
		return lp, canonical, sig, fileBytes
	}

	now := time.Now().UTC()
	validExp := now.Add(48 * time.Hour)
	graceExp := now.Add(-2 * time.Hour)
	expiredExp := now.Add(-(license.GracePeriod + 2*time.Hour))
	maintPast := now.Add(-30 * 24 * time.Hour)

	cases := []struct {
		name             string
		term             string
		expiresAt        *time.Time
		maintenanceUntil *time.Time
		wantState        string
	}{
		{name: "active monthly", term: "monthly", expiresAt: &validExp, wantState: "licensed"},
		{name: "perpetual with past maintenance", term: "perpetual", maintenanceUntil: &maintPast, wantState: "licensed"},
		{name: "grace period", term: "monthly", expiresAt: &graceExp, wantState: "grace"},
		{name: "past grace period", term: "annual", expiresAt: &expiredExp, wantState: "expired"},
	}

	for _, tc := range cases {
		t.Run("instance_license/"+tc.name, func(t *testing.T) {
			lp, canonical, sig, _ := signPayload(tc.term, tc.expiresAt, tc.maintenanceUntil)
			if _, err := pMig.ActivateInstanceLicense(ctx, lp, canonical, sig, now); err != nil {
				t.Fatalf("ActivateInstanceLicense: %v", err)
			}
			gotDevices, gotState, err := pApp.InstallationTelemetry(ctx)
			if err != nil {
				t.Fatalf("InstallationTelemetry: %v", err)
			}
			if gotDevices != 1 || gotState != tc.wantState {
				t.Fatalf("got (%d, %q), want (1, %q)", gotDevices, gotState, tc.wantState)
			}
		})
	}

	// Also verify managed license (instance_settings['license.signed_file']) evaluates accurately.
	ring := license.KeyRing{keyID: authPub}
	pApp.SetManagedLicenseVerifier(func(raw []byte) (license.File, error) {
		return license.VerifyManagedFile(raw, ring, instID, instFP)
	})
	for _, tc := range cases {
		t.Run("managed_license/"+tc.name, func(t *testing.T) {
			_, _, _, fileBytes := signPayload(tc.term, tc.expiresAt, tc.maintenanceUntil)
			if _, err := pApp.PutInstanceSettings(ctx, map[string][]byte{"license.signed_file": fileBytes}, "telemetry:test", SettingsAudit{}, false, now); err != nil {
				t.Fatalf("PutInstanceSettings: %v", err)
			}
			gotDevices, gotState, err := pApp.InstallationTelemetry(ctx)
			if err != nil {
				t.Fatalf("InstallationTelemetry: %v", err)
			}
			if gotDevices != 1 || gotState != tc.wantState {
				t.Fatalf("got (%d, %q), want (1, %q)", gotDevices, gotState, tc.wantState)
			}
		})
	}
}
