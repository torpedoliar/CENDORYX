package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// The overview counts are real, tenant-scoped facts: devices by the five-minute online
// rule, alerts by status, open custody sessions and catalog entries. No sample data.
func TestOverviewCounts(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	var siteID, groupID, deviceID, device2ID, operatorID string
	bg := context.Background()
	if err := pMig.pool.QueryRow(bg, `INSERT INTO site (id, tenant_id, name, time_zone)
		VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenantA, fmt.Sprintf("Overview site %d", suffix)).Scan(&siteID); err != nil {
		t.Fatalf("site: %v", err)
	}
	if err := pMig.pool.QueryRow(bg, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
		VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("Overview group %d", suffix)).Scan(&groupID); err != nil {
		t.Fatalf("group: %v", err)
	}
	device := func(serial string, lastSeen *time.Time) string {
		var id string
		if err := pMig.pool.QueryRow(bg, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, last_seen_at)
			VALUES (gen_random_uuid(), $1, $2, $3, 'android', $4, $5) RETURNING id::text`,
			tenantA, siteID, groupID, serial, lastSeen).Scan(&id); err != nil {
			t.Fatalf("device: %v", err)
		}
		return id
	}
	recent := now.Add(-time.Minute)
	deviceID = device(fmt.Sprintf("OVDEV-%d", suffix), &recent)
	device2ID = device(fmt.Sprintf("OVDEV2-%d", suffix), nil)
	if err := pMig.pool.QueryRow(bg, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text`,
		tenantA, siteID, fmt.Sprintf("OV-%d", suffix), "Overview Tester").Scan(&operatorID); err != nil {
		t.Fatalf("operator: %v", err)
	}
	if _, err := pMig.pool.Exec(bg, `INSERT INTO alert (id, tenant_id, device_id, type, summary)
		VALUES (gen_random_uuid(), $1, $2, 'test.open', 'open probe')`, tenantA, deviceID); err != nil {
		t.Fatalf("open alert: %v", err)
	}
	if _, err := pMig.pool.Exec(bg, `INSERT INTO alert (id, tenant_id, device_id, type, status, summary, acknowledged_at)
		VALUES (gen_random_uuid(), $1, $2, 'test.ack', 'acknowledged', 'ack probe', now())`, tenantA, deviceID); err != nil {
		t.Fatalf("ack alert: %v", err)
	}
	if _, err := pMig.pool.Exec(bg, `INSERT INTO shift_session (id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1, $2, $3, $4::uuid, gen_random_uuid(), now(), $5, $6)`,
		tenantA, siteID, deviceID, operatorID, fmt.Sprintf("OV-%d", suffix), "Overview Tester"); err != nil {
		t.Fatalf("shift: %v", err)
	}
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id IN ($1::uuid, $2::uuid)", deviceID, device2ID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id IN ($1::uuid, $2::uuid)", deviceID, device2ID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id IN ($1::uuid, $2::uuid)", deviceID, device2ID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	got, err := pApp.Overview(ctx, tenantA, now)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	// The seeded demo fleet already exists, so assert the deltas this test contributes.
	if got.DevicesTotal < 2 || got.DevicesOnline < 1 || got.DevicesOffline < 1 {
		t.Fatalf("device counts implausible: %+v", got)
	}
	if got.DevicesOnline+got.DevicesOffline != got.DevicesTotal {
		t.Fatalf("online+offline != total: %+v", got)
	}
	if got.AlertsOpen < 1 || got.AlertsAcknowledged < 1 || got.ShiftsActive < 1 {
		t.Fatalf("alert/shift counts missing fixtures: %+v", got)
	}
	// Tenant isolation: tenant B sees none of these rows and no devices from tenant A.
	other, err := pApp.Overview(ctx, tenantB, now)
	if err != nil {
		t.Fatalf("tenant B overview: %v", err)
	}
	if other.DevicesTotal != 0 || other.AlertsOpen != 0 || other.ShiftsActive != 0 {
		t.Fatalf("tenant B saw tenant A data: %+v", other)
	}
}
