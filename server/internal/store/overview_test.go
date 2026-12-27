package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// The overview counts are real, tenant-scoped facts: devices by the 20-minute online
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
	before, err := pApp.Overview(ctx, "00000000-0000-0000-0000-000000000011", time.Now().UTC())
	if err != nil {
		t.Fatalf("baseline overview: %v", err)
	}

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
	stale := now.Add(-25 * time.Minute)
	deviceID = device(fmt.Sprintf("OVDEV-%d", suffix), &recent) // online
	device2ID = device(fmt.Sprintf("OVDEV2-%d", suffix), nil)   // never seen: offline
	staleID := device(fmt.Sprintf("OVDEV3-%d", suffix), &stale) // 10 min: offline by rule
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
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id IN ($1::uuid, $2::uuid, $3::uuid)", deviceID, device2ID, staleID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id IN ($1::uuid, $2::uuid, $3::uuid)", deviceID, device2ID, staleID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id IN ($1::uuid, $2::uuid, $3::uuid)", deviceID, device2ID, staleID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1", groupID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1", siteID)
	}()

	got, err := pApp.Overview(ctx, tenantA, now)
	if err != nil {
		t.Fatalf("overview: %v", err)
	}
	// Exact deltas against the baseline: three devices (1-minute online, 25-minute and
	// never-seen offline), one open + one acknowledged alert, one active shift, and no
	// catalog change. A wrong cutoff or a missing subquery fails here.
	if got.DevicesTotal != before.DevicesTotal+3 {
		t.Fatalf("devices total delta = %d, want +3 (before %+v after %+v)", got.DevicesTotal-before.DevicesTotal, before, got)
	}
	if got.DevicesOnline != before.DevicesOnline+1 {
		t.Fatalf("online delta = %d, want +1 (the 25-minute device is offline by rule)", got.DevicesOnline-before.DevicesOnline)
	}
	if got.DevicesOffline != before.DevicesOffline+2 {
		t.Fatalf("offline delta = %d, want +2", got.DevicesOffline-before.DevicesOffline)
	}
	if got.DevicesOnline+got.DevicesOffline != got.DevicesTotal {
		t.Fatalf("online+offline != total: %+v", got)
	}
	if got.AlertsOpen != before.AlertsOpen+1 || got.AlertsAcknowledged != before.AlertsAcknowledged+1 {
		t.Fatalf("alert deltas open=%d ack=%d", got.AlertsOpen-before.AlertsOpen, got.AlertsAcknowledged-before.AlertsAcknowledged)
	}
	if got.ShiftsActive != before.ShiftsActive+1 {
		t.Fatalf("shift delta = %d, want +1", got.ShiftsActive-before.ShiftsActive)
	}
	if got.AppReleases != before.AppReleases {
		t.Fatalf("catalog must not change: %d -> %d", before.AppReleases, got.AppReleases)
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

// The landing page's per-site figures are counted by the server: paging the fleet in the
// browser stopped at 1,000 phones and silently under-reported every site.
func TestOverviewCountsPerSiteBeyondOneThousandDevices(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "")

	scan := func(sql string, args ...any) (id string) {
		t.Helper()
		if err := mig.pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := mig.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	partner := scan(`INSERT INTO partner (id, name) VALUES (gen_random_uuid(), 'P') RETURNING id::text`)
	tenant := func(name string) string {
		return scan(`INSERT INTO tenant (id, partner_id, name) VALUES (gen_random_uuid(), $1, $2) RETURNING id::text`, partner, name)
	}
	// site creates a location with n phones, the first `online` of them seen a minute ago and
	// the rest never.
	site := func(tn, name string, n, online int) string {
		id := scan(`INSERT INTO site (id, tenant_id, name, time_zone) VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`, tn, name)
		group := scan(`INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES (gen_random_uuid(), $1, $2, $3, 'shared_login') RETURNING id::text`, tn, id, name)
		exec(`INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, last_seen_at)
			SELECT gen_random_uuid(), $1, $2, $3, 'android', $4 || '-' || g,
			       CASE WHEN g <= $6 THEN now() - interval '1 minute' END
			  FROM generate_series(1, $5::int) g`, tn, id, group, name, n, online)
		return id
	}
	tenantA, tenantB := tenant("A"), tenant("B")
	big, dark, small := site(tenantA, "big", 700, 450), site(tenantA, "dark", 500, 0), site(tenantA, "small", 101, 101)
	empty := site(tenantA, "empty", 0, 0)
	other := site(tenantB, "other", 40, 10)

	exec(`UPDATE device SET retired_at = now() WHERE serial_number = 'small-101'`)
	alert := func(tn, serial, kind, status string) {
		exec(`INSERT INTO alert (id, tenant_id, device_id, type, status, summary, acknowledged_at)
			SELECT gen_random_uuid(), $1, id, $3, $4, 'probe', CASE WHEN $4 = 'acknowledged' THEN now() END
			  FROM device WHERE tenant_id = $1 AND serial_number = $2`, tn, serial, kind, status)
	}
	alert(tenantA, "big-1", "test.one", "open")
	alert(tenantA, "big-1", "test.two", "open") // one phone, counted once
	alert(tenantA, "big-2", "test.one", "open")
	alert(tenantA, "big-3", "test.one", "acknowledged")
	alert(tenantA, "small-101", "test.one", "open") // retired phone
	alert(tenantB, "other-1", "test.one", "open")

	sites := func(tn string) (OverviewCounts, map[string]SiteCounts) {
		t.Helper()
		out, err := app.Overview(ctx, tn, time.Now().UTC())
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]SiteCounts{}
		var total int64
		for _, s := range out.Sites {
			m[s.ID] = s
			total += s.Total
		}
		if total != out.DevicesTotal {
			t.Fatalf("sites add up to %d, fleet is %d", total, out.DevicesTotal)
		}
		return out, m
	}
	out, got := sites(tenantA)
	want := map[string]SiteCounts{
		big:   {ID: big, Total: 700, Online: 450, Attention: 2},
		dark:  {ID: dark, Total: 500},
		small: {ID: small, Total: 100, Online: 100},
	}
	if out.DevicesTotal != 1300 || len(got) != len(want) {
		t.Fatalf("total=%d sites=%+v", out.DevicesTotal, got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("site = %+v, want %+v", got[id], w)
		}
	}
	if _, ok := got[empty]; ok {
		t.Fatalf("a site without phones carries no figures: %+v", got[empty])
	}
	if _, got := sites(tenantB); len(got) != 1 || got[other] != (SiteCounts{ID: other, Total: 40, Online: 10, Attention: 1}) {
		t.Fatalf("tenant B = %+v", got)
	}
}
