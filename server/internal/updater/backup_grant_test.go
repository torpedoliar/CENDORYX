package updater

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/release"
)

// The dashboard updater adds tables without running the installer, so the role the in-app
// backup signs in with must still be able to dump the database after an update and a rollback.
func TestBackupRoleReadsAfterNativeUpdatePG(t *testing.T) {
	adminURL := os.Getenv("CENDORYX_TEST_PG_ADMIN_URL")
	if adminURL == "" {
		adminURL = os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	}
	if adminURL == "" {
		t.Skip("CENDORYX_TEST_PG_ADMIN_URL not set")
	}
	ctx := context.Background()

	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	db := fmt.Sprintf("backup_grant_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(ctx, "DROP DATABASE "+db+" WITH (FORCE)") })
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + db

	migDir := t.TempDir()
	if err := syncMigrationSQL(filepath.Join("..", "..", "migrations"), migDir); err != nil {
		t.Fatal(err)
	}
	e := &Engine{cfg: Config{
		Product:       release.ProductCendoryx,
		DatabaseURL:   u.String(),
		MigrationsDir: migDir,
		AppRoleSQL:    filepath.Join("..", "..", "dev", "app-role.sql"),
		PgBinDir:      os.Getenv("CENDORYX_TEST_PG_BIN"),
	}}
	update := func() {
		t.Helper()
		if _, err := e.applyMigrations(ctx, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	update()

	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	// What the installer (migrate.sh) does once: grants on the objects that exist then.
	if _, err := pool.Exec(ctx, `
		DO $$ BEGIN
		  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_backup') THEN
		    CREATE ROLE cendoryx_backup NOLOGIN BYPASSRLS;
		  END IF;
		END $$;
		GRANT USAGE ON SCHEMA public, cendoryx_deploy TO cendoryx_backup;
		GRANT SELECT ON ALL TABLES IN SCHEMA public, cendoryx_deploy TO cendoryx_backup;
		GRANT SELECT ON ALL SEQUENCES IN SCHEMA public, cendoryx_deploy TO cendoryx_backup`); err != nil {
		t.Fatal(err)
	}

	dumpAsBackup := func(when string) {
		t.Helper()
		out, err := exec.Command(e.pgTool("pg_dump"), "--role=cendoryx_backup", "-Fc",
			"-f", filepath.Join(t.TempDir(), "b.dump"), "-d", u.String()).CombinedOutput()
		if err != nil {
			t.Fatalf("backup role cannot dump %s: %v: %s", when, err, out)
		}
	}
	dumpAsBackup("after install")

	probe := "CREATE TABLE public.backup_probe (id bigserial PRIMARY KEY);"
	if err := os.WriteFile(filepath.Join(migDir, "9999_backup_probe.sql"), []byte(probe), 0o600); err != nil {
		t.Fatal(err)
	}
	update()
	dumpAsBackup("after update")

	var writes bool
	if err := pool.QueryRow(ctx, `SELECT
		has_table_privilege('cendoryx_backup', 'public.backup_probe', 'INSERT, UPDATE, DELETE, TRUNCATE')
		OR has_sequence_privilege('cendoryx_backup', 'public.backup_probe_id_seq', 'USAGE, UPDATE')`).Scan(&writes); err != nil {
		t.Fatal(err)
	}
	if writes {
		t.Fatal("backup role must stay read-only")
	}

	// Rollback restores the pre-update dump into recreated schemas.
	dump := filepath.Join(t.TempDir(), "pre.dump")
	if err := e.pgDump(ctx, dump); err != nil {
		t.Fatal(err)
	}
	if err := e.pgRestore(ctx, dump); err != nil {
		t.Fatal(err)
	}
	dumpAsBackup("after rollback")
}
