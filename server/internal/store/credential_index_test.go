package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every device request looks its credential up by hash before it knows the tenant, so the
// lookup needs an index that does not start with tenant_id. Upgrading from 0069 with data
// keeps the rows and turns the sequential scan into an index lookup, as the runtime role.
func TestMigration0070IndexesCredentialLookup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, _, app, _, pool := openIsolatedLicenseSetDB(t, ctx, "0069")

	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(`INSERT INTO partner (id, name) VALUES ('0f700000-0000-4000-8000-000000000001', 'p')`)
	exec(`INSERT INTO tenant (id, partner_id, name) VALUES ('0f700000-0000-4000-8000-000000000002', '0f700000-0000-4000-8000-000000000001', 't')`)
	exec(`INSERT INTO site (id, tenant_id, name, time_zone) VALUES ('0f700000-0000-4000-8000-000000000003', '0f700000-0000-4000-8000-000000000002', 's', 'UTC')`)
	exec(`INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ('0f700000-0000-4000-8000-000000000004',
		'0f700000-0000-4000-8000-000000000002', '0f700000-0000-4000-8000-000000000003', 'g', 'dedicated')`)
	exec(`WITH d AS (
		INSERT INTO device (id, tenant_id, site_id, group_id, platform, device_key, enrolled_at)
		SELECT gen_random_uuid(), '0f700000-0000-4000-8000-000000000002', '0f700000-0000-4000-8000-000000000003',
		       '0f700000-0000-4000-8000-000000000004', 'android', 'index-key:' || n, now() FROM generate_series(1, 5000) n
		RETURNING id, tenant_id, device_key)
		INSERT INTO device_credential (id, tenant_id, device_id, kind, secret_hash, expires_at)
		SELECT gen_random_uuid(), tenant_id, id, 'bearer', sha256(convert_to(device_key, 'UTF8')), now() + interval '1 day' FROM d`)
	exec(`ANALYZE device_credential`)

	// plan is the EXPLAIN ANALYZE of authenticateByHash's lookup as cendoryx_app.
	plan := func() string {
		t.Helper()
		tx, err := app.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, `SELECT set_config('app.device_credential_hash', encode(sha256('index-key:4000'), 'hex'), true)`); err != nil {
			t.Fatal(err)
		}
		rows, err := tx.Query(ctx, `EXPLAIN ANALYZE SELECT tenant_id::text, device_id::text FROM device_credential
			WHERE secret_hash = sha256('index-key:4000') AND kind = 'bearer' AND revoked_at IS NULL AND expires_at > now()`)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return strings.Join(lines, "\n")
	}
	t.Logf("before 0070:\n%s", plan())

	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "0070_*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(raw))
	}
	exec(`ANALYZE device_credential`)
	after := plan()
	t.Logf("after 0070:\n%s", after)
	if !strings.Contains(after, "device_credential_secret_hash_idx") {
		t.Fatalf("the credential lookup does not use the hash index:\n%s", after)
	}
	var kept int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM device_credential WHERE revoked_at IS NULL`).Scan(&kept); err != nil || kept != 5000 {
		t.Fatalf("credentials after the upgrade = %d, %v; want 5000", kept, err)
	}
}
