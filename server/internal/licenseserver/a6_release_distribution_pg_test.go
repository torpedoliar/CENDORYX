package licenseserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestPGStoreA6SelfUpdateReconcilesTerminalStatusAcrossRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	h := newTestHarnessWithStore(t, st)
	runStoreParitySelfUpdateReconciliation(t, st, h)

	// Verify 0009_update_run_correlation.sql is expand-only (NOT NULL with DEFAULT '').
	var dataType, isNullable, colDefault string
	if err := pool.QueryRow(ctx, `SELECT data_type, is_nullable, column_default FROM information_schema.columns
		WHERE table_name = 'license_update_run' AND column_name = 'updater_run_id'`).Scan(&dataType, &isNullable, &colDefault); err != nil {
		t.Fatalf("check updater_run_id column: %v", err)
	}
	if !strings.EqualFold(dataType, "text") || !strings.EqualFold(isNullable, "NO") || !strings.Contains(colDefault, "''") {
		t.Fatalf("updater_run_id = (%s, nullable=%s, default=%s), want (text, NO, '')", dataType, isNullable, colDefault)
	}

	// Verify N-1 binary compatibility: INSERT omitting updater_run_id succeeds with default ''.
	legacyID := newUUIDString()
	if _, err := pool.Exec(ctx, `INSERT INTO license_update_run
		(id, product, from_version, to_version, trigger, status, triggered_by, started_at)
		VALUES ($1::uuid, $2, '0.1.0', '0.2.0', 'manual', 'running', 'n-1-binary', $3)`,
		legacyID, release.ProductLicenseServer, time.Now().UTC()); err != nil {
		t.Fatalf("N-1 insert without updater_run_id failed: %v", err)
	}
	var gotUpdID string
	if err := pool.QueryRow(ctx, `SELECT updater_run_id FROM license_update_run WHERE id = $1::uuid`, legacyID).Scan(&gotUpdID); err != nil {
		t.Fatal(err)
	}
	if gotUpdID != "" {
		t.Fatalf("N-1 updater_run_id = %q, want empty string", gotUpdID)
	}
}
