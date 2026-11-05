package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// The condition-alert sweeper (roadmap Fase 1): offline past the threshold, a low battery
// that is not on charge, low storage — deduplicated per device+type and auto-resolved when
// the condition clears. The battery dedup MUST consider charging: a docked device at 10%
// is not an emergency.
func TestDeriveConditionAlerts(t *testing.T) {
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

	const tenant = "00000000-0000-0000-0000-000000000011"
	const group = "00000000-0000-0000-0000-000000000031"
	now := time.Now().UTC()
	suffix := now.UnixNano()
	offlineSerial := fmt.Sprintf("ALRT-OFF-%d", suffix)
	dockedSerial := fmt.Sprintf("ALRT-DOC-%d", suffix)
	storageSerial := fmt.Sprintf("ALRT-STG-%d", suffix)
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, `DELETE FROM alert WHERE device_id IN (SELECT id FROM device WHERE serial_number = ANY($1))`,
			[]string{offlineSerial, dockedSerial, storageSerial})
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = ANY($1)",
			[]string{offlineSerial, dockedSerial, storageSerial})
	}
	cleanup()
	defer cleanup()

	seed := func(serial string, seenAgo time.Duration, battery *int, charging *bool, storage *int64) string {
		var deviceID string
		lastSeen := "NULL"
		if seenAgo >= 0 {
			lastSeen = fmt.Sprintf("now() - interval '%d seconds'", int(seenAgo.Seconds()))
		}
		var b, c, s any
		if battery != nil {
			b = *battery
		}
		if charging != nil {
			c = *charging
		}
		if storage != nil {
			s = *storage
		}
		if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key, battery_percent, charging, storage_free_bytes)
			VALUES (gen_random_uuid(), $1::uuid, '00000000-0000-0000-0000-000000000021'::uuid, $2::uuid, 'android', $3, now(), `+lastSeen+`,
			        $4, $5, $6, $7) RETURNING id::text`,
			tenant, group, serial, "alrt:"+serial, b, c, s).Scan(&deviceID); err != nil {
			t.Fatalf("seed %s: %v", serial, err)
		}
		return deviceID
	}

	offline := seed(offlineSerial, 3*time.Hour, nil, nil, nil)
	docked := seed(dockedSerial, 2*time.Minute, func() *int { v := 9; return &v }(), func() *bool { v := true; return &v }(), nil)
	starved := seed("ALRT-BAT-"+fmt.Sprint(suffix), time.Minute, func() *int { v := 9; return &v }(), func() *bool { v := false; return &v }(), nil)
	storage := seed(storageSerial, time.Minute, nil, nil, func() *int64 { v := int64(400) << 20; return &v }())

	openAlert := func(deviceID, alertType string) bool {
		var open bool
		if err := pMig.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert WHERE device_id = $1::uuid AND type = $2 AND status = 'open')`,
			deviceID, alertType).Scan(&open); err != nil {
			t.Fatalf("open alert probe: %v", err)
		}
		return open
	}

	t.Run("offline past the threshold raises one deduplicated alert", func(t *testing.T) {
		n, err := pApp.DeriveConditionAlerts(ctx, tenant, now)
		if err != nil {
			t.Fatalf("derive: %v", err)
		}
		if !openAlert(offline, "device.offline") {
			t.Fatal("offline device has no open device.offline alert")
		}
		if n < 3 {
			t.Fatalf("raised = %d, want at least 3 (offline + battery + storage)", n)
		}
		// The summary names the device and the outage length: the dashboard never invents it.
		var summary string
		if err := pMig.pool.QueryRow(ctx, `SELECT summary FROM alert WHERE device_id = $1::uuid AND type = 'device.offline' AND status = 'open'`,
			offline).Scan(&summary); err != nil {
			t.Fatal(err)
		}
		if len(summary) == 0 || summary[0:3] != "ALR" {
			t.Fatalf("summary = %q, want it to name the device", summary)
		}
		// A second sweep deduplicates: no new rows, no notification drumbeat.
		before := countAlerts(t, pMig, tenant)
		if _, err := pApp.DeriveConditionAlerts(ctx, tenant, now); err != nil {
			t.Fatalf("derive 2: %v", err)
		}
		if countAlerts(t, pMig, tenant) != before {
			t.Fatal("second sweep raised duplicates")
		}
	})

	t.Run("a docked device at 9 percent is not an emergency", func(t *testing.T) {
		if openAlert(docked, "device.battery_low") {
			t.Fatal("charging device raised a battery alert")
		}
		if !openAlert(starved, "device.battery_low") {
			t.Fatal("unplugged low battery has no alert")
		}
		if !openAlert(storage, "device.storage_low") {
			t.Fatal("low storage has no alert")
		}
	})

	t.Run("the condition clearing resolves its alert", func(t *testing.T) {
		seen := now.Add(-30 * time.Second)
		if _, err := pMig.pool.Exec(ctx, `UPDATE device SET last_seen_at = $2 WHERE id = $1::uuid`, offline, seen); err != nil {
			t.Fatal(err)
		}
		full := 80
		if _, err := pMig.pool.Exec(ctx, `UPDATE device SET battery_percent = $2 WHERE id = $1::uuid`, starved, full); err != nil {
			t.Fatal(err)
		}
		if _, err := pApp.DeriveConditionAlerts(ctx, tenant, now); err != nil {
			t.Fatalf("derive: %v", err)
		}
		var status string
		if err := pMig.pool.QueryRow(ctx, `SELECT status FROM alert WHERE device_id = $1::uuid AND type = 'device.offline' AND resolved_at IS NOT NULL LIMIT 1`,
			offline).Scan(&status); err != nil {
			t.Fatalf("offline alert was not resolved: %v", err)
		}
		if status != "resolved" {
			t.Fatalf("status = %q, want resolved", status)
		}
		if err := pMig.pool.QueryRow(ctx, `SELECT status FROM alert WHERE device_id = $1::uuid AND type = 'device.battery_low' AND resolved_at IS NOT NULL LIMIT 1`,
			starved).Scan(&status); err != nil {
			t.Fatalf("battery alert was not resolved: %v", err)
		}
	})
}

func countAlerts(t *testing.T, p *PG, tenant string) int {
	t.Helper()
	var n int
	if err := p.pool.QueryRow(context.Background(), "SELECT count(*) FROM alert WHERE tenant_id = $1::uuid", tenant).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
