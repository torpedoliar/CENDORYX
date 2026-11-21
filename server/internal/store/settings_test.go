package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// Tenant settings (T13): the per-tenant offline window and alert destinations override the
// deployment defaults, and RLS keeps one tenant's row invisible to another.
func TestTenantSettings(t *testing.T) {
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

	// Tenant B is empty in the seed, so DeriveConditionAlerts (a tenant-wide sweep) only
	// ever sees the devices this test creates. Tenant A is the RLS counterpart.
	const tenant = "00000000-0000-0000-0000-000000000012"
	const otherTenant = "00000000-0000-0000-0000-000000000011"
	actor := AuditActor{Kind: "admin", Identifier: "owner@example.com", ID: "admin-1"}
	suffix := time.Now().UnixNano()
	site := fmt.Sprintf("00000000-0000-0000-0000-%012d", suffix%1_000_000_000_000)
	group := fmt.Sprintf("00000000-0000-0000-0001-%012d", suffix%1_000_000_000_000)
	offlineSerial := fmt.Sprintf("SET-OFF-%d", suffix)
	batterySerial := fmt.Sprintf("SET-BAT-%d", suffix)
	cleanup := func() {
		bg := context.Background()
		for _, serial := range []string{offlineSerial, batterySerial} {
			_, _ = pMig.pool.Exec(bg, `DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1))`, serial)
			_, _ = pMig.pool.Exec(bg, `DELETE FROM alert WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)`, serial)
			_, _ = pMig.pool.Exec(bg, `DELETE FROM device WHERE serial_number = $1`, serial)
		}
		_, _ = pMig.pool.Exec(bg, `DELETE FROM tenant_settings WHERE tenant_id = ANY($1::uuid[])`, []string{tenant, otherTenant})
		_, _ = pMig.pool.Exec(bg, `DELETE FROM audit_event WHERE action = 'tenant.settings_update' AND tenant_id = ANY($1::uuid[])`, []string{tenant, otherTenant})
		_, _ = pMig.pool.Exec(bg, `DELETE FROM device_group WHERE id = $1::uuid`, group)
		_, _ = pMig.pool.Exec(bg, `DELETE FROM site WHERE id = $1::uuid`, site)
	}
	cleanup()
	defer cleanup()
	// Create the fixtures after the stale-row cleanup, which drops this id pair.
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1::uuid, $2::uuid, $3, 'Asia/Jakarta')`,
		site, tenant, "Settings probe site"); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'dedicated')`,
		group, tenant, site, "Settings probe group"); err != nil {
		t.Fatalf("seed group: %v", err)
	}

	threshold := 5
	email := "factory-ops@example.test"
	chat := "-100987"

	t.Run("no row means the deployment defaults", func(t *testing.T) {
		got, err := pApp.GetTenantSettings(ctx, tenant)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.OfflineThresholdMinutes != nil || got.AlertEmailTo != nil || got.AlertTelegramChatID != nil {
			t.Fatalf("unset settings = %+v, want nils", got)
		}
	})

	t.Run("the tenant threshold decides what counts as offline", func(t *testing.T) {
		var deviceID string
		if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key)
			VALUES (gen_random_uuid(), $1::uuid, $5::uuid, $2::uuid, 'android', $3, now(), now() - interval '20 minutes', $4)
			RETURNING id::text`, tenant, group, offlineSerial, "set:"+offlineSerial, site).Scan(&deviceID); err != nil {
			t.Fatalf("seed device: %v", err)
		}
		openAlert := func() bool {
			var open bool
			if err := pMig.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert WHERE device_id = $1::uuid AND type = 'device.offline')`, deviceID).Scan(&open); err != nil {
				t.Fatalf("alert probe: %v", err)
			}
			return open
		}
		// 20 minutes is inside the default 60-minute window: no alert yet.
		if _, err := pApp.DeriveConditionAlerts(ctx, tenant, time.Now().UTC()); err != nil {
			t.Fatalf("derive (default threshold): %v", err)
		}
		if openAlert() {
			t.Fatal("a device 20 minutes stale was called offline under the 60-minute default")
		}
		// With the tenant's 5-minute window the same device is offline.
		if _, err := pApp.UpsertTenantSettings(ctx, tenant, TenantSettings{OfflineThresholdMinutes: &threshold}, time.Now().UTC(), actor); err != nil {
			t.Fatalf("upsert threshold: %v", err)
		}
		if _, err := pApp.DeriveConditionAlerts(ctx, tenant, time.Now().UTC()); err != nil {
			t.Fatalf("derive (tenant threshold): %v", err)
		}
		if !openAlert() {
			t.Fatal("the 5-minute tenant threshold did not raise device.offline for a 20-minute-stale device")
		}
	})

	t.Run("upsert round-trips the row and audits it", func(t *testing.T) {
		saved, err := pApp.UpsertTenantSettings(ctx, tenant, TenantSettings{
			OfflineThresholdMinutes: &threshold, AlertEmailTo: &email, AlertTelegramChatID: &chat,
		}, time.Now().UTC(), actor)
		if err != nil {
			t.Fatalf("upsert: %v", err)
		}
		if saved.OfflineThresholdMinutes == nil || *saved.OfflineThresholdMinutes != threshold {
			t.Fatalf("saved threshold = %v", saved.OfflineThresholdMinutes)
		}
		if saved.UpdatedBy != actor.Identifier {
			t.Errorf("updated_by = %q, want %q", saved.UpdatedBy, actor.Identifier)
		}
		got, err := pApp.GetTenantSettings(ctx, tenant)
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if got.AlertEmailTo == nil || *got.AlertEmailTo != email {
			t.Errorf("email = %v", got.AlertEmailTo)
		}
		var audited bool
		if err := pMig.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_event WHERE action = 'tenant.settings_update' AND tenant_id = $1::uuid)`, tenant).Scan(&audited); err != nil {
			t.Fatalf("audit probe: %v", err)
		}
		if !audited {
			t.Error("settings update left no audit row")
		}
		// The other tenant must not see it (RLS).
		other, err := pApp.GetTenantSettings(ctx, otherTenant)
		if err != nil {
			t.Fatalf("other get: %v", err)
		}
		if other.AlertEmailTo != nil {
			t.Errorf("tenant B sees tenant A's settings: %+v", other)
		}
	})

	t.Run("tenant destinations win over the deployment default", func(t *testing.T) {
		// A battery condition alerts and enqueues one notification per channel.
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key, battery_percent, charging)
			VALUES (gen_random_uuid(), $1::uuid, $5::uuid, $2::uuid, 'android', $3, now(), now() - interval '1 minute', $4, 9, false)`,
			tenant, group, batterySerial, "set:"+batterySerial, site); err != nil {
			t.Fatalf("seed battery device: %v", err)
		}
		pApp.SetAlertDelivery(AlertDelivery{EmailTo: "fallback@example.test", TelegramChat: "fallback-chat", EmailTransport: true, TelegramTransport: true})
		defer pApp.SetAlertDelivery(AlertDelivery{})
		if _, err := pApp.DeriveConditionAlerts(ctx, tenant, time.Now().UTC()); err != nil {
			t.Fatalf("derive: %v", err)
		}
		rows, err := pMig.pool.Query(ctx, `SELECT n.channel, n.destination FROM alert_notification n
			JOIN alert a ON a.id = n.alert_id JOIN device d ON d.id = a.device_id
			WHERE d.serial_number = $1`, batterySerial)
		if err != nil {
			t.Fatalf("notification query: %v", err)
		}
		defer rows.Close()
		got := map[string]string{}
		for rows.Next() {
			var channel, destination string
			if err := rows.Scan(&channel, &destination); err != nil {
				t.Fatalf("scan: %v", err)
			}
			got[channel] = destination
		}
		if rows.Err() != nil {
			t.Fatalf("rows: %v", rows.Err())
		}
		if got["email"] != email {
			t.Errorf("email destination = %q, want the tenant's %q", got["email"], email)
		}
		if got["telegram"] != chat {
			t.Errorf("telegram destination = %q, want the tenant's %q", got["telegram"], chat)
		}
	})
}
