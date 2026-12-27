package store

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// An alert closes itself once its cause is over, acknowledged or not, so the same trouble
// can raise a new one later; the closed row keeps its acknowledgement.
func TestAlertsResolveAfterAcknowledgement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "")

	const (
		tenantA = "0a000000-0000-4000-8000-000000000001"
		tenantB = "0b000000-0000-4000-8000-000000000001"
		devA    = "0a000000-0000-4000-8000-000000000004"
		devB    = "0b000000-0000-4000-8000-000000000004"
	)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO partner (id, name) VALUES ('0c000000-0000-4000-8000-000000000001', 'p')`)
	for _, x := range [][4]string{
		{tenantA, "0a000000-0000-4000-8000-000000000002", "0a000000-0000-4000-8000-000000000003", devA},
		{tenantB, "0b000000-0000-4000-8000-000000000002", "0b000000-0000-4000-8000-000000000003", devB},
	} {
		exec(`INSERT INTO tenant (id, partner_id, name) VALUES ($1, '0c000000-0000-4000-8000-000000000001', 't')`, x[0])
		exec(`INSERT INTO site (id, tenant_id, name, time_zone, latitude, longitude, radius_m) VALUES ($1, $2, 's', 'UTC', 0, 0, 100)`, x[1], x[0])
		exec(`INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1, $2, $3, 'g', 'dedicated')`, x[2], x[0], x[1])
		exec(`INSERT INTO device (id, tenant_id, site_id, group_id, platform, device_key, enrolled_at)
			VALUES ($1, $2, $3, $4, 'android', $5, now() - interval '30 days')`, x[3], x[0], x[1], x[2], x[3])
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	derive := func(tenant string) {
		t.Helper()
		if _, err := app.DeriveConditionAlerts(ctx, tenant, now); err != nil {
			t.Fatalf("derive: %v", err)
		}
	}
	// acknowledge acknowledges the single open alert of this type and returns its id.
	acknowledge := func(tenant, alertType string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM alert WHERE tenant_id = $1 AND type = $2 AND status = 'open'`,
			tenant, alertType).Scan(&id); err != nil {
			t.Fatalf("open %s: %v", alertType, err)
		}
		if _, err := app.AcknowledgeAlert(ctx, tenant, id, now, AuditActor{Kind: "admin", Identifier: "resolve-test"}); err != nil {
			t.Fatalf("acknowledge %s: %v", alertType, err)
		}
		return id
	}
	expect := func(id, want, why string) {
		t.Helper()
		var status string
		var ackKept bool
		if err := pool.QueryRow(ctx, `SELECT status, acknowledged_at IS NOT DISTINCT FROM $2 FROM alert WHERE id = $1`,
			id, now).Scan(&status, &ackKept); err != nil {
			t.Fatal(err)
		}
		if status != want || !ackKept {
			t.Errorf("%s: status = %s (want %s), acknowledgement kept = %v", why, status, want, ackKept)
		}
	}

	t.Run("device conditions", func(t *testing.T) {
		geofence := func(lat float64) {
			t.Helper()
			payload := []byte(`{"lat":0,"lng":0}`)
			if lat != 0 {
				payload = []byte(`{"lat":1,"lng":0}`)
			}
			if err := app.withTenantWrite(ctx, tenantA, func(tx pgx.Tx) error {
				return app.checkGeofence(ctx, tx, tenantA, devA, payload)
			}); err != nil {
				t.Fatalf("geofence: %v", err)
			}
		}
		broken := func() {
			exec(`UPDATE device SET last_seen_at = $2, battery_percent = 5, charging = false, storage_free_bytes = 1 WHERE id = $1`, devA, now.Add(-3*time.Hour))
			derive(tenantA)
			geofence(1)
		}
		types := []string{"device.offline", "device.battery_low", "device.storage_low", "device.geofence"}

		broken()
		ids := map[string]string{}
		for _, kind := range types {
			ids[kind] = acknowledge(tenantA, kind)
		}
		exec(`UPDATE device SET last_seen_at = $2, battery_percent = 90, storage_free_bytes = 10737418240 WHERE id = $1`, devA, now)
		geofence(0)
		derive(tenantA)
		for _, kind := range types {
			expect(ids[kind], "resolved", kind+" after recovery")
		}
		broken()
		for _, kind := range types {
			var open int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM alert WHERE device_id = $1 AND type = $2 AND status = 'open'`, devA, kind).Scan(&open); err != nil {
				t.Fatal(err)
			}
			if open != 1 {
				t.Errorf("%s broken again: open alerts = %d, want 1", kind, open)
			}
		}
	})

	t.Run("another tenant's alerts are left alone", func(t *testing.T) {
		exec(`UPDATE device SET last_seen_at = $2 WHERE id = $1`, devB, now.Add(-3*time.Hour))
		derive(tenantB)
		id := acknowledge(tenantB, "device.offline")
		exec(`UPDATE device SET last_seen_at = $2 WHERE id = $1`, devB, now)
		derive(tenantA)
		expect(id, "acknowledged", "tenant B after tenant A's sweep")
		derive(tenantB)
		expect(id, "resolved", "tenant B after its own sweep")
	})

	t.Run("refused logins close after 24 hours", func(t *testing.T) {
		insert := func(kind, status string, age time.Duration) (id string) {
			t.Helper()
			var ack *time.Time
			if status == "acknowledged" {
				ack = &now
			}
			if err := pool.QueryRow(ctx, `INSERT INTO alert (id, tenant_id, device_id, type, status, summary, raised_at, acknowledged_at)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, 'login', $5, $6) RETURNING id::text`,
				tenantA, devA, kind, status, now.Add(-age), ack).Scan(&id); err != nil {
				t.Fatal(err)
			}
			return id
		}
		old := insert("operator.unknown", "acknowledged", 25*time.Hour)
		oldOpen := insert("shift.not_shared_mode", "open", 25*time.Hour)
		fresh := insert("operator.unknown", "acknowledged", 23*time.Hour)
		derive(tenantA)
		expect(old, "resolved", "25h old, acknowledged")
		expect(oldOpen, "resolved", "25h old, open")
		expect(fresh, "acknowledged", "23h old")
	})

	t.Run("backup failure closes on the next successful backup", func(t *testing.T) {
		backup := func(status string, at time.Time) {
			t.Helper()
			run, err := app.InsertBackupRun(ctx, BackupRun{Trigger: "manual", Status: "running", StartedAt: at, Destination: "d", TriggeredBy: "t"})
			if err != nil {
				t.Fatal(err)
			}
			if err := app.FinishBackupRun(ctx, run.ID, status, "", 0, "", "", at); err != nil {
				t.Fatal(err)
			}
		}
		backup("succeeded", now.Add(-2*time.Hour))
		if err := app.RaiseBackupFailedAlert(ctx, "Backup failed", now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		a := acknowledge(tenantA, "backup.failed")
		backup("failed", now.Add(-time.Minute))
		derive(tenantA)
		expect(a, "acknowledged", "no success since the failure")
		backup("succeeded", now)
		derive(tenantA)
		expect(a, "resolved", "after a successful backup")
	})

	t.Run("unreachable license server closes on reconnect", func(t *testing.T) {
		connection := func(value string) {
			t.Helper()
			exec(`INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES ('license.connection', $1::jsonb, 't', now())
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, value)
		}
		if err := app.RaiseLicenseOfflineAlert(ctx, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		a := acknowledge(tenantA, "license.server_unreachable")
		connection(`{"unreachable":true,"last_check_in":"` + now.Add(-2*time.Hour).Format(time.RFC3339Nano) + `"}`)
		derive(tenantA)
		expect(a, "acknowledged", "still unreachable")
		connection(`{"unreachable":false,"last_check_in":"` + now.Format(time.RFC3339Nano) + `"}`)
		derive(tenantA)
		expect(a, "resolved", "after reconnect")
	})

	t.Run("license package alerts close only when the newer set fixes the package", func(t *testing.T) {
		install := func(at time.Time) {
			t.Helper()
			exec(`INSERT INTO license_set (format_version, set_id, sequence, issued_at, signed_file, installed_at)
				VALUES (3, gen_random_uuid(), 1, $1, '{}', $1)
				ON CONFLICT (singleton) DO UPDATE SET installed_at = EXCLUDED.installed_at`, at)
		}
		// packageExpires puts a base package in the installed set, expiring in that many days.
		packageExpires := func(id string, days int) {
			t.Helper()
			exec(`INSERT INTO license_package (package_id, set_sequence, kind, seats, edition, term, issued_at, expires_at)
				VALUES ($1, 1, 'base', 10, 'essential', 'annual', $2, $3)
				ON CONFLICT (package_id) DO UPDATE SET expires_at = EXCLUDED.expires_at`,
				id, now.AddDate(-1, 0, 0), now.AddDate(0, 0, days))
		}
		const (
			near      = "11111111-0000-4000-8000-000000000001"
			expired   = "22222222-0000-4000-8000-000000000002"
			renewed   = "33333333-0000-4000-8000-000000000003"
			removed   = "44444444-0000-4000-8000-000000000004"
			forfeited = "55555555-0000-4000-8000-000000000005"
		)
		// The summaries carry the short package reference the reminder writer puts there.
		alerts := []struct{ name, kind, summary string }{
			{"near", "license.package_expiring", "Paket lisensi 11111111...0001 (base) akan berakhir"},
			{"expired", "license.package_expired", "Paket lisensi 22222222...0002 (base) berakhir"},
			{"renewed", "license.package_expiring", "Paket lisensi 33333333...0003 (base) akan berakhir"},
			{"removed", "license.package_voided", "Paket lisensi 44444444...0004 (base) dicabut"},
			{"forfeited", "license.v2_grace_forfeited", "Lisensi v2 (55555555...0005, 10 seat) berakhir"},
			{"conflict", "license.set_conflict", "Set lisensi #2 ditolak"},
		}
		raised := now.Add(-time.Hour)
		install(raised) // the set that caused the alerts is stamped with the same instant
		ids := map[string]string{}
		for _, a := range alerts {
			if err := app.RaiseLicenseAlert(ctx, a.kind, "warning", a.summary, raised); err != nil {
				t.Fatal(err)
			}
			var id string
			if err := pool.QueryRow(ctx, `SELECT id::text FROM alert WHERE tenant_id = $1 AND summary = $2`, tenantA, a.summary).Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids[a.name] = id
			if _, err := app.AcknowledgeAlert(ctx, tenantA, id, now, AuditActor{Kind: "admin", Identifier: "resolve-test"}); err != nil {
				t.Fatal(err)
			}
		}
		derive(tenantA)
		for _, a := range alerts {
			expect(ids[a.name], "acknowledged", a.name+" with the same set")
		}

		install(now.Add(-time.Minute))
		packageExpires(near, 5)
		packageExpires(expired, -3)
		packageExpires(renewed, 400)
		packageExpires(forfeited, 400)
		derive(tenantA)
		expect(ids["near"], "acknowledged", "newer set, package still about to expire")
		expect(ids["expired"], "acknowledged", "newer set, package still expired")
		expect(ids["renewed"], "resolved", "package renewed")
		expect(ids["forfeited"], "resolved", "forfeited package renewed")
		expect(ids["removed"], "resolved", "package no longer in the set")
		expect(ids["conflict"], "resolved", "set conflict after a newer set")

		install(now)
		packageExpires(near, 61)
		exec(`UPDATE license_package SET term = 'perpetual', expires_at = NULL, maintenance_until = $2 WHERE package_id = $1`, expired, now)
		derive(tenantA)
		expect(ids["near"], "resolved", "package beyond the reminder window")
		expect(ids["expired"], "resolved", "package now perpetual")
	})
}
