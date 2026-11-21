package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// Migration 0039: license and tenant_settings are tenant-isolated for the runtime role.
// Without a tenant context nothing is visible, another tenant's context sees nothing, and
// the owning tenant still reads its own row (no behaviour change for the real paths).
func TestLicenseAndSettingsAreTenantIsolated(t *testing.T) {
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

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	// Make sure tenant A owns a settings row; restore whatever was there afterwards.
	var had bool
	_ = pMig.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM tenant_settings WHERE tenant_id = $1::uuid)", tenantA).Scan(&had)
	if !had {
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO tenant_settings (tenant_id, offline_threshold_minutes, updated_by, updated_at) VALUES ($1::uuid, 60, 'rls-test', now())`, tenantA); err != nil {
			t.Fatalf("seed settings: %v", err)
		}
		defer func() {
			_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM tenant_settings WHERE tenant_id = $1::uuid", tenantA)
		}()
	}

	count := func(table, tenant string) int {
		t.Helper()
		var n int
		tx, err := pApp.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if tenant != "" {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenant); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize()).Scan(&n); err != nil {
			t.Fatalf("count %s as %q: %v", table, tenant, err)
		}
		return n
	}
	if n := count("tenant_settings", ""); n != 0 {
		t.Fatalf("runtime role without tenant context sees %d tenant_settings rows, want 0", n)
	}
	if n := count("tenant_settings", tenantB); n != 0 {
		t.Fatalf("tenant B sees %d tenant_settings rows of others, want 0", n)
	}
	if n := count("tenant_settings", tenantA); n != 1 {
		t.Fatalf("tenant A sees %d of its own tenant_settings rows, want 1", n)
	}
	if n := count("license", ""); n != 0 {
		t.Fatalf("runtime role without tenant context sees %d license rows, want 0", n)
	}
	// The real read path still works for the owner.
	if _, err := pApp.GetTenantSettings(ctx, tenantA); err != nil {
		t.Fatalf("GetTenantSettings for the owner: %v", err)
	}
}
