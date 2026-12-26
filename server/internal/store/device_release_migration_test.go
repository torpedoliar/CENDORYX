package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Upgrading from 0068 leaves an already retired device untouched, and the runtime role may
// write the release columns for its own tenant only, granted by 0069 and by app-role.sql.
func TestMigration0069ReleaseColumns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "0068")

	const tenant = "0f690000-0000-4000-8000-000000000001"
	const other = "0f690000-0000-4000-8000-000000000002"
	const device = "0f690000-0000-4000-8000-000000000005"
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO partner (id, name) VALUES ('0f690000-0000-4000-8000-000000000003', 'p')`)
	exec(`INSERT INTO tenant (id, partner_id, name) VALUES ('` + tenant + `', '0f690000-0000-4000-8000-000000000003', 't')`)
	exec(`INSERT INTO site (id, tenant_id, name, time_zone) VALUES ('0f690000-0000-4000-8000-000000000004', '` + tenant + `', 's', 'UTC')`)
	exec(`INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ('0f690000-0000-4000-8000-000000000006', '` + tenant + `', '0f690000-0000-4000-8000-000000000004', 'g', 'dedicated')`)
	exec(`INSERT INTO device (id, tenant_id, site_id, group_id, platform, device_key, enrolled_at, retired_at)
		VALUES ('` + device + `', '` + tenant + `', '0f690000-0000-4000-8000-000000000004', '0f690000-0000-4000-8000-000000000006',
		'android', 'release:0069', now() - interval '2 days', now() - interval '1 day')`)
	var before string
	if err := pool.QueryRow(ctx, `SELECT to_jsonb(d)::text FROM device d WHERE id = $1::uuid`, device).Scan(&before); err != nil {
		t.Fatal(err)
	}

	migration, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0069_device_release.sql"))
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))

	var unchanged bool
	if err := pool.QueryRow(ctx, `SELECT to_jsonb(d) - 'release_requested_at' - 'released_at' = $2::jsonb
		AND release_requested_at IS NULL AND released_at IS NULL FROM device d WHERE id = $1::uuid`, device, before).Scan(&unchanged); err != nil {
		t.Fatal(err)
	}
	if !unchanged {
		t.Fatal("0069 changed a device that was already retired")
	}

	// RowsAffected of a release write by cendoryx_app under the given tenant; rolled back.
	update := func(asTenant string) int64 {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, asTenant); err != nil {
			t.Fatal(err)
		}
		tag, err := tx.Exec(ctx, `UPDATE device SET release_requested_at = now(), released_at = now() WHERE id = $1::uuid`, device)
		if err != nil {
			t.Fatalf("app role release write: %v", err)
		}
		return tag.RowsAffected()
	}
	check := func(source string) {
		t.Helper()
		if own, foreign := update(tenant), update(other); own != 1 || foreign != 0 {
			t.Fatalf("%s grant: own tenant rows = %d (want 1), other tenant rows = %d (want 0)", source, own, foreign)
		}
	}
	check("migration")
	exec(`REVOKE UPDATE (release_requested_at, released_at) ON public.device FROM cendoryx_app`)
	applyAppRoleSQL(t, ctx, pool)
	check("app-role.sql")
}
