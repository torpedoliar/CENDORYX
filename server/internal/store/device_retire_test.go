package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// Device retirement (migration 0038): a retired device loses its credentials, queued
// commands and open alerts, drops out of the fleet and cannot be commanded; it may enroll
// again with a fresh token of the same site, which reactivates the same row.
func TestRetireDeviceAndReactivate(t *testing.T) {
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
	const group = "00000000-0000-0000-0000-000000000031"
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := fmt.Sprintf("retire%d", now.UnixNano())
	deviceKey := "retire:" + run
	otherSite := "6e6f7468-6572-4000-8000-" + fmt.Sprintf("%012d", now.UnixNano()%1_000_000_000_000)
	otherGroup := "6e6f7468-6572-4000-9000-" + fmt.Sprintf("%012d", now.UnixNano()%1_000_000_000_000)
	actor := AuditActor{Kind: "admin", Identifier: "retire-test@" + run}

	cleanup := func() {
		bg := context.Background()
		sub := "(SELECT id FROM device WHERE device_key = $1)"
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key = $1", deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM enrollment_token WHERE group_id IN ($1::uuid, $2::uuid) AND server_address = $3", group, otherGroup, "https://"+run)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_group WHERE id = $1::uuid", otherGroup)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM site WHERE id = $1::uuid", otherSite)
	}
	cleanup()
	defer cleanup()

	issue := func(groupID string) string {
		raw := fmt.Sprintf("%s-%d", run, time.Now().UnixNano())
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, $6)`,
			tenant, groupID, HashEnrollmentToken(raw), now.Add(-time.Minute), now.Add(time.Hour), "https://"+run); err != nil {
			t.Fatalf("issue token: %v", err)
		}
		return raw
	}
	enroll := func(raw string) (EnrolledDevice, error) {
		return pApp.EnrollDevice(ctx, raw, EnrollmentRequest{DeviceKey: deviceKey, Platform: "android", SerialNumber: "RET-" + run}, now)
	}

	tokenA := issue(group)
	first, err := enroll(tokenA)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	dev := first.DeviceID
	// A lost-response retry with the same token rotates while the device has not been seen…
	if first, err = enroll(tokenA); err != nil || !first.Rotated || first.DeviceID != dev {
		t.Fatalf("same-token retry before any heartbeat = %+v, %v; want a rotation", first, err)
	}
	// …but once the device has used its credential, a replay of the token is refused, so a
	// photographed QR plus the serial cannot take the identity over.
	if err := pApp.RecordHeartbeat(ctx, tenant, dev, Heartbeat{}, now.Add(30*time.Second)); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if _, err := enroll(tokenA); !errors.Is(err, ErrDeviceCredentialInUse) {
		t.Fatalf("same-token replay after a heartbeat = %v, want ErrDeviceCredentialInUse", err)
	}
	if _, err := pApp.AuthenticateDevice(ctx, first.Credential, now.Add(time.Minute)); err != nil {
		t.Fatalf("the refused replay must leave the live credential working: %v", err)
	}
	old, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandMessage, CommandInput{Text: "Test notice"}, run+"-sent", actor, now)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if claims, err := pApp.ClaimCommands(ctx, tenant, dev, 10, now); err != nil || len(claims) != 1 || claims[0].ID != old.ID {
		t.Fatalf("initial claim = %v, %v", claims, err)
	}
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandLock, CommandInput{}, run+"-lock", actor, now); err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary, raised_at)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'device.offline', 'warning', 'open', 'retire test', $3)`, tenant, dev, now); err != nil {
		t.Fatalf("seed alert: %v", err)
	}
	// A live device enrolling through another token is still refused: only retirement
	// opens re-enrollment.
	if _, err := enroll(issue(group)); !errors.Is(err, ErrDeviceAlreadyEnrolled) {
		t.Fatalf("enroll a live device with another token = %v, want ErrDeviceAlreadyEnrolled", err)
	}

	out, err := pApp.RetireDevice(ctx, tenant, dev, actor, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("retire: %v", err)
	}
	if out.CredentialsRevoked != 1 || out.CommandsCancelled != 2 || out.AlertsResolved != 1 || out.ShiftsClosed != 0 {
		t.Fatalf("retire report = %+v, want 1 credential, 2 commands, 1 alert, 0 shifts", out)
	}
	if _, err := pApp.AuthenticateDevice(ctx, first.Credential, now.Add(2*time.Minute)); !errors.Is(err, ErrDeviceUnauthenticated) {
		t.Fatalf("authenticate after retire = %v, want ErrDeviceUnauthenticated", err)
	}
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandLock, CommandInput{}, run+"-lock2", actor, now.Add(2*time.Minute)); !errors.Is(err, ErrDeviceRetired) {
		t.Fatalf("dispatch to retired = %v, want ErrDeviceRetired", err)
	}
	if _, err := pApp.RetireDevice(ctx, tenant, dev, actor, now.Add(2*time.Minute)); !errors.Is(err, ErrDeviceRetired) {
		t.Fatalf("second retire = %v, want ErrDeviceRetired", err)
	}
	got, err := pApp.GetDevice(ctx, tenant, dev)
	if err != nil || got.RetiredAt == nil {
		t.Fatalf("detail of a retired device = %+v, %v; want retired_at set", got.RetiredAt, err)
	}
	page, err := pApp.ListDevices(ctx, tenant, Filter{GroupID: group}, 500, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, d := range page.Devices {
		if d.ID == dev {
			t.Fatal("a retired device is still in the device list")
		}
	}
	var cmdStatus string
	if err := pMig.pool.QueryRow(ctx, "SELECT status FROM command WHERE device_id = $1::uuid AND idempotency_key = $2", dev, run+"-lock").Scan(&cmdStatus); err != nil || cmdStatus != "cancelled" {
		t.Fatalf("queued command after retire = %q, %v; want cancelled", cmdStatus, err)
	}
	var audits int
	if err := pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE device_id = $1::uuid AND action = 'device.retire' AND actor_identifier = $2", dev, actor.Identifier).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("device.retire audit rows = %d, %v; want 1", audits, err)
	}

	// The spent token cannot bring it back; a fresh one of the same site can.
	if _, err := enroll(tokenA); !errors.Is(err, ErrEnrollmentExhausted) {
		t.Fatalf("reactivate with the spent token = %v, want ErrEnrollmentExhausted", err)
	}
	back, err := enroll(issue(group))
	if err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	if back.DeviceID != dev {
		t.Fatalf("reactivation created device %s, want the same row %s", back.DeviceID, dev)
	}
	afterLease := now.Add(ClaimLease + time.Minute)
	if claims, err := pApp.ClaimCommands(ctx, tenant, dev, 10, afterLease); err != nil || len(claims) != 0 {
		t.Fatalf("old commands after reactivation = %v, %v", claims, err)
	}
	if _, err := pApp.AcknowledgeCommand(ctx, tenant, dev, old.ID, "succeeded", "", afterLease); !errors.Is(err, ErrCommandConflict) {
		t.Fatalf("late acknowledgement = %v, want ErrCommandConflict", err)
	}
	fresh, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandMessage, CommandInput{Text: "New enrollment"}, run+"-fresh", actor, afterLease)
	if err != nil {
		t.Fatal(err)
	}
	if claims, err := pApp.ClaimCommands(ctx, tenant, dev, 10, afterLease); err != nil || len(claims) != 1 || claims[0].ID != fresh.ID {
		t.Fatalf("fresh claims = %v, %v", claims, err)
	}
	if _, err := pApp.AuthenticateDevice(ctx, back.Credential, now.Add(3*time.Minute)); err != nil {
		t.Fatalf("authenticate after reactivation: %v", err)
	}
	if got, err := pApp.GetDevice(ctx, tenant, dev); err != nil || got.RetiredAt != nil {
		t.Fatalf("reactivated device retired_at = %v, %v; want nil", got.RetiredAt, err)
	}

	// A token of another site cannot reactivate it: custody history is keyed by site.
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO site (id, tenant_id, name, time_zone) VALUES ($1::uuid, $2::uuid, $3, 'Asia/Jakarta')", otherSite, tenant, run); err != nil {
		t.Fatalf("seed site: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO device_group (id, tenant_id, site_id, name, device_mode) VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'dedicated')", otherGroup, tenant, otherSite, run); err != nil {
		t.Fatalf("seed group: %v", err)
	}
	if _, err := pApp.RetireDevice(ctx, tenant, dev, actor, now.Add(4*time.Minute)); err != nil {
		t.Fatalf("retire again: %v", err)
	}
	if _, err := enroll(issue(otherGroup)); !errors.Is(err, ErrDeviceSiteMismatch) {
		t.Fatalf("reactivate through another site = %v, want ErrDeviceSiteMismatch", err)
	}
}

func TestRetireOnWipeAndKioskPauseLifecycle(t *testing.T) {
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
	const group = "00000000-0000-0000-0000-000000000031"
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := fmt.Sprintf("rowp5-%d", now.UnixNano())
	deviceKey := "rowp5:" + run
	actor := AuditActor{Kind: "admin", Identifier: "p5@" + run}

	cleanup := func() {
		bg := context.Background()
		sub := "(SELECT id FROM device WHERE device_key = $1)"
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_event WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM command WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM alert WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device_credential WHERE device_id IN "+sub, deviceKey)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE device_key = $1", deviceKey)
	}
	cleanup()
	defer cleanup()

	rawTok := fmt.Sprintf("tok-%d", now.UnixNano())
	if _, err := pMig.pool.Exec(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://example.invalid')`,
		tenant, group, HashEnrollmentToken(rawTok), now.Add(-time.Minute), now.Add(time.Hour)); err != nil {
		t.Fatalf("issue token: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, rawTok, EnrollmentRequest{
		DeviceKey: deviceKey, Platform: "android", SerialNumber: "P5-" + run,
	}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	dev := enrolled.DeviceID

	// 1. Heartbeat sets kiosk_paused_until, clamped to now + 24h.
	farFuture := now.Add(72 * time.Hour).UnixMilli()
	if err := pApp.RecordHeartbeat(ctx, tenant, dev, Heartbeat{KioskPausedUntilMs: &farFuture}, now); err != nil {
		t.Fatalf("heartbeat pause: %v", err)
	}
	d, err := pApp.GetDevice(ctx, tenant, dev)
	if err != nil || d.KioskPausedUntil == nil || d.KioskPausedUntil.After(now.Add(24*time.Hour+time.Second)) {
		t.Fatalf("clamped pause = %v (%v), want <= now+24h", d.KioskPausedUntil, err)
	}

	// 2. resume_kiosk command ack succeeded clears kiosk_paused_until.
	rk, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandResumeKiosk, CommandInput{}, run+"-rk", actor, now)
	if err != nil {
		t.Fatalf("dispatch resume_kiosk: %v", err)
	}
	if _, err := pApp.ClaimCommands(ctx, tenant, dev, 5, now); err != nil {
		t.Fatalf("claim rk: %v", err)
	}
	if _, err := pApp.AcknowledgeCommand(ctx, tenant, dev, rk.ID, "succeeded", "", now.Add(time.Second)); err != nil {
		t.Fatalf("ack rk: %v", err)
	}
	d, err = pApp.GetDevice(ctx, tenant, dev)
	if err != nil || d.KioskPausedUntil != nil {
		t.Fatalf("kiosk_paused_until after resume_kiosk = %v (%v), want nil", d.KioskPausedUntil, err)
	}

	// 3. Outbox kiosk_exit sets pause and kiosk_resumed clears it.
	if _, _, err := pApp.UploadEvents(ctx, tenant, dev, []AgentEvent{{
		ClientEventID: "11111111-1111-4111-8111-111111111111", Kind: "agent_lifecycle", Sequence: 0,
		Payload: []byte(`{"event":"kiosk_exit"}`), OccurredAt: now,
	}}, now); err != nil {
		t.Fatalf("upload kiosk_exit: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.KioskPausedUntil == nil {
		t.Fatal("kiosk_paused_until after kiosk_exit = nil, want set")
	}
	if _, _, err := pApp.UploadEvents(ctx, tenant, dev, []AgentEvent{{
		ClientEventID: "22222222-2222-4222-8222-222222222222", Kind: "agent_lifecycle", Sequence: 1,
		Payload: []byte(`{"event":"kiosk_resumed"}`), OccurredAt: now.Add(2 * time.Second),
	}}, now.Add(2*time.Second)); err != nil {
		t.Fatalf("upload kiosk_resumed: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.KioskPausedUntil != nil {
		t.Fatalf("kiosk_paused_until after kiosk_resumed = %v, want nil", d.KioskPausedUntil)
	}

	// 4. wipe with retire_on_wipe=true sets flag, and ack succeeded auto-retires device.
	wipeCmd, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-wipe", actor, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("dispatch wipe: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if !d.RetireOnWipe || d.RetiredAt != nil {
		t.Fatalf("before wipe ack: retire_on_wipe=%v retired_at=%v", d.RetireOnWipe, d.RetiredAt)
	}
	if _, err := pApp.ClaimCommands(ctx, tenant, dev, 5, now.Add(6*time.Second)); err != nil {
		t.Fatalf("claim wipe: %v", err)
	}
	if _, err := pApp.AcknowledgeCommand(ctx, tenant, dev, wipeCmd.ID, "succeeded", "", now.Add(7*time.Second)); err != nil {
		t.Fatalf("ack wipe: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetiredAt == nil || d.RetireOnWipe {
		t.Fatalf("after wipe ack: retired_at=%v retire_on_wipe=%v, want retired_at!=nil & retire_on_wipe=false", d.RetiredAt, d.RetireOnWipe)
	}
}
