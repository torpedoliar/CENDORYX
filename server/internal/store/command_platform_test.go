package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// #42: Android app commands are refused for a Windows PC; the rest still queue.
func TestDispatchAppCommandRefusedForWindows(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := fmt.Sprintf("winapp%d", now.UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: "winapp-test@" + run}
	var dev string
	if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, device_key, platform, serial_number)
		SELECT gen_random_uuid(), tenant_id, site_id, id, $2, 'windows', $2 FROM device_group WHERE id = $1::uuid RETURNING id::text`,
		"00000000-0000-0000-0000-000000000031", run).Scan(&dev); err != nil {
		t.Fatalf("seed windows device: %v", err)
	}
	defer func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id = $1::uuid", dev)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1::uuid", dev)
	}()

	for _, typ := range []string{CommandUninstallApp, CommandClearAppData} {
		var ve *CommandValidationError
		if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, typ, CommandInput{Package: "id.gudang.scan"}, run+typ, actor, now); !errors.As(err, &ve) {
			t.Errorf("%s on windows = %v, want a validation error", typ, err)
		}
	}
	release := &CommandRelease{Package: "id.gudang.scan", VersionCode: 1, SHA256: fmt.Sprintf("%064d", 0), SizeBytes: 1}
	var ve *CommandValidationError
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandInstallApp, CommandInput{ReleaseID: "00000000-0000-4000-8000-000000000001", Release: release}, run+"i", actor, now); !errors.As(err, &ve) {
		t.Errorf("install_app on windows = %v, want a validation error", err)
	}
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandLock, CommandInput{}, run+"lock", actor, now); err != nil {
		t.Errorf("lock on windows = %v", err)
	}
}
