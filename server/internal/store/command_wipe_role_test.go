package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// K8: only owner and admin may wipe, whatever the entry point; helpdesk keeps its other commands.
func TestDispatchWipeNeedsOwnerOrAdmin(t *testing.T) {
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
	run := fmt.Sprintf("wiperole%d", now.UnixNano())
	var dev string
	if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, device_key, platform, serial_number)
		SELECT gen_random_uuid(), tenant_id, site_id, id, $2, 'android', $2 FROM device_group WHERE id = $1::uuid RETURNING id::text`,
		"00000000-0000-0000-0000-000000000031", run).Scan(&dev); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	defer func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id = $1::uuid", dev)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier LIKE $1", "%@"+run)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE id = $1::uuid", dev)
	}()

	for _, tc := range []struct {
		role      string
		forbidden bool
	}{{"helpdesk", true}, {"operator_manager", true}, {"viewer", true}, {"", true}, {"admin", false}, {"owner", false}} {
		actor := AuditActor{Kind: "admin", Identifier: tc.role + "@" + run, Role: tc.role}
		_, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: run}, run+"-"+tc.role, actor, now)
		if got := errors.Is(err, ErrForbidden); got != tc.forbidden || (!tc.forbidden && err != nil) {
			t.Errorf("wipe as %q = %v, forbidden want %v", tc.role, err, tc.forbidden)
		}
	}
	helpdesk := AuditActor{Kind: "admin", Identifier: "helpdesk@" + run, Role: "helpdesk"}
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandLock, CommandInput{}, run+"-lock", helpdesk, now); err != nil {
		t.Errorf("lock as helpdesk = %v", err)
	}
}
