package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestListKioskProfilesReadsGroupPolicyAndActiveDeviceCount(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	partnerID := testUUID(t)
	tenantID := testUUID(t)
	otherTenant := testUUID(t)
	siteID := testUUID(t)
	groupID := testUUID(t)
	policyID := testUUID(t)
	now := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)

	if _, err := pMig.pool.Exec(ctx, "INSERT INTO partner (id, name) VALUES ($1, $2)", partnerID, "KioskP "+partnerID[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO tenant (id, partner_id, name) VALUES ($1, $2, 'T1'), ($3, $2, 'T2')", tenantID, partnerID, otherTenant); err != nil {
		t.Fatal(err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1, $2, 'Site K', 'Asia/Jakarta')", siteID, tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1, $2, $3, 'QC Group', 'shared_login')", groupID, tenantID, siteID); err != nil {
		t.Fatal(err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO policy (id, tenant_id, group_id, name, revision, updated_at) VALUES ($1, $2, $3, 'QC Policy', 2, $4)", policyID, tenantID, groupID, now); err != nil {
		t.Fatal(err)
	}
	pubRules := `{"kiosk":{"allowlist":["id.cendoryx.agent","com.android.chrome"]}}`
	draftRules := `{"kiosk":{"allowlist":["id.cendoryx.agent","com.android.chrome"],"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.android.chrome"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.camera"}],"layout":{"mode":"multi","columns":3,"tile":"l","wallpaper":"blueprint","header_title":"Quality Control","show_logo":true,"strip":{"operator":true,"battery":true,"wifi":false,"clock":true,"end_shift":false}}}}`
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO policy_version (id, tenant_id, policy_id, version_number, state, rules, published_at, created_at) VALUES
		($1, $2, $3, 1, 'published', $4::jsonb, $5, $5),
		($6, $2, $3, 2, 'draft', $7::jsonb, NULL, $5)`,
		testUUID(t), tenantID, policyID, pubRules, now, testUUID(t), draftRules); err != nil {
		t.Fatal(err)
	}
	// 2 active devices, 1 retired device -> device_count must be 2.
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, retired_at) VALUES
		($1, $2, $3, $4, 'android', $5, $6, NULL),
		($7, $2, $3, $4, 'android', $8, $6, NULL),
		($9, $2, $3, $4, 'android', $10, $6, $6)`,
		testUUID(t), tenantID, siteID, groupID, "K1-"+groupID[:6], now,
		testUUID(t), "K2-"+groupID[:6],
		testUUID(t), "KR-"+groupID[:6]); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM device WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM policy_version WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM policy WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM device_group WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM site WHERE tenant_id = $1", tenantID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM tenant WHERE partner_id = $1", partnerID)
		_, _ = pMig.pool.Exec(ctx, "DELETE FROM partner WHERE id = $1", partnerID)
	}()

	profiles, err := pApp.ListKioskProfiles(ctx, tenantID, "")
	if err != nil {
		t.Fatalf("ListKioskProfiles: %v", err)
	}
	if len(profiles) != 1 {
		t.Fatalf("len(profiles) = %d, want 1", len(profiles))
	}
	p := profiles[0]
	if p.GroupID != groupID || p.GroupName != "QC Group" || p.DeviceCount != 2 || p.PolicyID != policyID {
		t.Fatalf("unexpected profile summary: %+v", p)
	}
	if p.PublishedVersion == nil || *p.PublishedVersion != 1 || !p.HasDraft || p.Revision != 2 {
		t.Fatalf("unexpected policy state: %+v", p)
	}
	if len(p.Allowlist) != 2 || p.Allowlist[1] != "com.android.chrome" {
		t.Fatalf("allowlist = %v", p.Allowlist)
	}
	if len(p.Items) != 2 || p.Items[0].Type != "category" || p.Items[0].Category != "camera" || p.Items[1].Type != "package" || p.Items[1].Package != "com.android.chrome" {
		t.Fatalf("items = %+v", p.Items)
	}
	if len(p.ModelOverrides) != 1 || p.ModelOverrides[0].Manufacturer != "Zebra Technologies" || p.ModelOverrides[0].Package != "com.zebra.camera" {
		t.Fatalf("model_overrides = %+v", p.ModelOverrides)
	}
	var layout map[string]any
	if err := json.Unmarshal(p.Layout, &layout); err != nil || layout["wallpaper"] != "blueprint" {
		t.Fatalf("layout = %s (%v)", string(p.Layout), err)
	}

	// Filtering by group_id matches only that group, and foreign tenant stays isolated.
	one, err := pApp.ListKioskProfiles(ctx, tenantID, groupID)
	if err != nil || len(one) != 1 {
		t.Fatalf("filtered query failed: len=%d err=%v", len(one), err)
	}
	if _, err := pApp.ListKioskProfiles(ctx, otherTenant, groupID); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("cross-tenant group_id err = %v, want ErrGroupNotFound", err)
	}
}
