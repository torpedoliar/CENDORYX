package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestMoveDeviceGroupLifecycle(t *testing.T) {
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
	const siteA = "00000000-0000-0000-0000-000000000021"
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := fmt.Sprintf("mv%d", now.UnixNano())
	n := now.UnixNano() % 1_000_000_000_000
	groupShared := fmt.Sprintf("a0000000-0000-4000-8000-%012d", n)
	groupDedicated := fmt.Sprintf("b0000000-0000-4000-8000-%012d", n)
	otherSite := fmt.Sprintf("c0000000-0000-4000-8000-%012d", n)
	otherSiteGroup := fmt.Sprintf("d0000000-0000-4000-8000-%012d", n)
	operatorID := fmt.Sprintf("e0000000-0000-4000-8000-%012d", n)
	deviceKey := "mv:" + run
	actor := AuditActor{Kind: "admin", Identifier: "move-test@" + run}

	cleanup := func() {
		bg := context.Background()
		sub := "(SELECT id FROM device WHERE device_key = $1)"
		_, _ = pMig.pool.Exec(bg, "DELETE FROM shift_session WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key = $1", deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM operator WHERE id = $1::uuid", operatorID)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE group_id IN ($1::uuid, $2::uuid, $3::uuid)", groupShared, groupDedicated, otherSiteGroup)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id IN ($1::uuid, $2::uuid, $3::uuid)", groupShared, groupDedicated, otherSiteGroup)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1::uuid", otherSite)
	}
	cleanup()
	defer cleanup()

	if _, err := pMig.pool.Exec(ctx, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES
		($1::uuid, $2::uuid, $3::uuid, $4, 'shared_login'),
		($5::uuid, $2::uuid, $3::uuid, $6, 'dedicated')`,
		groupShared, tenant, siteA, "Shared-"+run, groupDedicated, "Dedicated-"+run); err != nil {
		t.Fatalf("seed groups: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1::uuid, $2::uuid, $3, 'Asia/Jakarta')`,
		otherSite, tenant, "Site-"+run); err != nil {
		t.Fatalf("seed other site: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES
		($1::uuid, $2::uuid, $3::uuid, $4, 'dedicated')`, otherSiteGroup, tenant, otherSite, "Other-"+run); err != nil {
		t.Fatalf("seed other group: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name, active) VALUES
		($1::uuid, $2::uuid, $3::uuid, $4, 'Move Tester', true)`, operatorID, tenant, siteA, "EMP-"+run); err != nil {
		t.Fatalf("seed operator: %v", err)
	}

	raw := fmt.Sprintf("tok-%d", now.UnixNano())
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://example.invalid')`,
		tenant, groupShared, HashEnrollmentToken(raw), now.Add(-time.Minute), now.Add(time.Hour)); err != nil {
		t.Fatalf("seed token: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{
		DeviceKey: deviceKey, Platform: "android", SerialNumber: "MV-" + run,
	}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	devID := enrolled.DeviceID

	seen := uint64(5)
	applied := uint64(5)
	state := "applied"
	detail := `{"rules":[]}`
	if err := pApp.RecordHeartbeat(ctx, tenant, devID, Heartbeat{
		PolicyVersionSeen: &seen, AppliedPolicyVersion: &applied, PolicyApplyState: &state, PolicyApplyDetail: &detail,
	}, now.Add(10*time.Second)); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO shift_session
		(id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3::uuid, $4::uuid, gen_random_uuid(), $5, $6, 'Move Tester')`,
		tenant, siteA, devID, operatorID, now, "EMP-"+run); err != nil {
		t.Fatalf("seed shift: %v", err)
	}

	// Cross-site move must fail with ErrCrossSiteMove.
	if _, err := pApp.MoveDeviceGroup(ctx, tenant, devID, otherSiteGroup, actor, now.Add(time.Minute)); !errors.Is(err, ErrCrossSiteMove) {
		t.Fatalf("cross-site move = %v, want ErrCrossSiteMove", err)
	}

	// Same-site move to dedicated group succeeds, resets policy apply state, closes shift, and records audit.
	moved, err := pApp.MoveDeviceGroup(ctx, tenant, devID, groupDedicated, actor, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("move group: %v", err)
	}
	if moved.GroupID != groupDedicated {
		t.Fatalf("moved group_id = %s, want %s", moved.GroupID, groupDedicated)
	}
	if moved.PolicyVersionSeen != nil || moved.AppliedPolicyVersion != nil || moved.PolicyApplyState != nil {
		t.Fatalf("policy state not reset: seen=%v applied=%v state=%v", moved.PolicyVersionSeen, moved.AppliedPolicyVersion, moved.PolicyApplyState)
	}
	if moved.HolderPresent || moved.CurrentShift != nil {
		t.Fatalf("shift not closed when moving to dedicated group: %+v", moved.CurrentShift)
	}
	var closeReason string
	if err := pMig.pool.QueryRow(ctx, "SELECT close_reason FROM shift_session WHERE device_id = $1::uuid", devID).Scan(&closeReason); err != nil || closeReason != "group_moved" {
		t.Fatalf("shift close_reason = %q (%v), want group_moved", closeReason, err)
	}
	var auditDetails []byte
	if err := pMig.pool.QueryRow(ctx, "SELECT details FROM audit_event WHERE device_id = $1::uuid AND action = 'device.move_group'", devID).Scan(&auditDetails); err != nil {
		t.Fatalf("query audit: %v", err)
	}
	var parsed map[string]string
	if err := json.Unmarshal(auditDetails, &parsed); err != nil || parsed["from_group_id"] != groupShared || parsed["to_group_id"] != groupDedicated {
		t.Fatalf("audit details = %s (%v)", string(auditDetails), err)
	}
}
