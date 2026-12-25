package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The Windows agent reports every 15 minutes, so a Windows PC stays online for 20 minutes
// after a heartbeat in every place that derives the state; Android keeps its own rules.
func TestWindowsOnlineWindow(t *testing.T) {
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
	now := time.Now().UTC()
	suffix := now.UnixNano()

	settings, err := pApp.GetTenantSettings(ctx, tenant)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	setThreshold := func(minutes *int) {
		s := settings
		s.OfflineThresholdMinutes = minutes
		if _, err := pApp.UpsertTenantSettings(context.Background(), tenant, s, now, AuditActor{Kind: "cli", Identifier: "test"}); err != nil {
			t.Fatalf("set threshold: %v", err)
		}
	}
	defer setThreshold(settings.OfflineThresholdMinutes)
	five := 5
	setThreshold(&five)

	overview := func() OverviewCounts {
		o, err := pApp.Overview(ctx, tenant, now)
		if err != nil {
			t.Fatalf("overview: %v", err)
		}
		return o
	}
	pilotOnline := func() int64 {
		m, err := pApp.PilotReport(ctx, tenant, now.Add(-24*time.Hour), now, now)
		if err != nil {
			t.Fatalf("pilot report: %v", err)
		}
		return m.OnlineDevices
	}
	health := func() DeviceHealthSummary {
		h, err := pApp.InstanceHealthMetrics(ctx, now)
		if err != nil {
			t.Fatalf("health: %v", err)
		}
		return h.Devices
	}
	overviewBefore, pilotBefore, healthBefore := overview(), pilotOnline(), health()

	var ids []string
	defer func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id = ANY($1::uuid[])", ids)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = ANY($1::uuid[])", ids)
	}()
	seed := func(platform string, ago time.Duration) (string, string) {
		serial := fmt.Sprintf("WIN-ONL-%s-%d-%d", platform, int(ago.Minutes()), suffix)
		var id string
		if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key)
			VALUES (gen_random_uuid(), $1::uuid, '00000000-0000-0000-0000-000000000021', '00000000-0000-0000-0000-000000000031', $2, $3, now(), $4, $5) RETURNING id::text`,
			tenant, platform, serial, now.Add(-ago), "win-onl:"+serial).Scan(&id); err != nil {
			t.Fatalf("seed %s: %v", serial, err)
		}
		ids = append(ids, id)
		return id, serial
	}
	winAlive, winAliveSerial := seed("windows", 10*time.Minute)
	winDead, winDeadSerial := seed("windows", 25*time.Minute)
	droid, droidSerial := seed("android", 10*time.Minute)
	droidAlive, droidAliveSerial := seed("android", 2*time.Minute)

	for _, c := range []struct{ id, serial, want string }{
		{winAlive, winAliveSerial, "online"}, {winDead, winDeadSerial, "offline"},
		{droid, droidSerial, "offline"}, {droidAlive, droidAliveSerial, "online"},
	} {
		detail, err := pApp.GetDevice(ctx, tenant, c.id)
		if err != nil {
			t.Fatalf("get %s: %v", c.serial, err)
		}
		page, err := pApp.ListDevices(ctx, tenant, Filter{Query: c.serial}, 2, "")
		if err != nil || len(page.Devices) != 1 {
			t.Fatalf("list %s: %d devices, %v", c.serial, len(page.Devices), err)
		}
		if detail.ConnectionState != c.want || page.Devices[0].ConnectionState != c.want {
			t.Errorf("%s: detail %s, list %s, want %s", c.serial, detail.ConnectionState, page.Devices[0].ConnectionState, c.want)
		}
	}

	if got := overview().DevicesOnline - overviewBefore.DevicesOnline; got != 2 {
		t.Errorf("overview online grew by %d, want 2", got)
	}
	if got := pilotOnline() - pilotBefore; got != 2 {
		t.Errorf("pilot report online grew by %d, want 2", got)
	}
	after := health()
	if on, off := after.Online-healthBefore.Online, after.Offline-healthBefore.Offline; on != 2 || off != 2 {
		t.Errorf("system health grew by %d online, %d offline, want 2 and 2", on, off)
	}

	offlineAlert := func(id string) string {
		var summary string
		_ = pMig.pool.QueryRow(ctx, "SELECT summary FROM alert WHERE device_id = $1::uuid AND type = 'device.offline' AND status = 'open'", id).Scan(&summary)
		return summary
	}
	if _, err := pApp.DeriveConditionAlerts(ctx, tenant, now); err != nil {
		t.Fatalf("derive: %v", err)
	}
	if s := offlineAlert(winAlive); s != "" {
		t.Errorf("healthy Windows PC got an offline alert under a 5-minute setting: %q", s)
	}
	if s := offlineAlert(winDead); !strings.Contains(s, "threshold 20m") {
		t.Errorf("dead Windows PC alert = %q, want one with threshold 20m", s)
	}
	if s := offlineAlert(droid); !strings.Contains(s, "threshold 5m") {
		t.Errorf("Android alert = %q, want one with threshold 5m", s)
	}
	// The PC reports again, 10 minutes ago: its alert clears although the setting says 5.
	if _, err := pMig.pool.Exec(ctx, "UPDATE device SET last_seen_at = $2 WHERE id = $1::uuid", winDead, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := pApp.DeriveConditionAlerts(ctx, tenant, now); err != nil {
		t.Fatalf("derive again: %v", err)
	}
	if s := offlineAlert(winDead); s != "" {
		t.Errorf("alert did not resolve after a Windows heartbeat: %q", s)
	}
}
