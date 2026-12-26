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
	if out.CredentialsRevoked != 0 || out.ReleaseState != ReleasePending || out.CommandsCancelled != 2 || out.AlertsResolved != 1 || out.ShiftsClosed != 0 {
		t.Fatalf("retire report = %+v, want a pending release, 2 commands, 1 alert, 0 shifts", out)
	}
	if d, err := pApp.AuthenticateDevice(ctx, first.Credential, now.Add(2*time.Minute)); err != nil || !d.Releasing {
		t.Fatalf("authenticate after retire = %+v, %v; want releasing", d, err)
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
	if _, err := pApp.AuthenticateDevice(ctx, first.Credential, now.Add(3*time.Minute)); !errors.Is(err, ErrDeviceUnauthenticated) {
		t.Fatalf("pre-retirement credential after reactivation = %v, want ErrDeviceUnauthenticated", err)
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
	actor := AuditActor{Kind: "admin", Identifier: "p5@" + run, Role: "owner"}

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

	issueFresh := func() string {
		rawTok := fmt.Sprintf("tok-%d", time.Now().UnixNano())
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO enrollment_token (id, tenant_id, group_id, token_hash, created_at, expires_at, max_uses, uses_count, server_address)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, 1, 0, 'https://example.invalid')`,
			tenant, group, HashEnrollmentToken(rawTok), now.Add(-time.Minute), now.Add(24*time.Hour)); err != nil {
			t.Fatalf("issue token: %v", err)
		}
		return rawTok
	}
	enrolled, err := pApp.EnrollDevice(ctx, issueFresh(), EnrollmentRequest{
		DeviceKey: deviceKey, Platform: "android", SerialNumber: "P5-" + run,
	}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	dev := enrolled.DeviceID
	cred := enrolled.Credential

	// 1. Heartbeat kiosk_pause_remaining_ms: clamped to [0, 16m]; 0 clears to NULL.
	hugeRemaining := int64(72 * 60 * 60 * 1000)
	if err := pApp.RecordHeartbeat(ctx, tenant, dev, Heartbeat{KioskPauseRemainingMs: &hugeRemaining}, now); err != nil {
		t.Fatalf("heartbeat pause: %v", err)
	}
	d, err := pApp.GetDevice(ctx, tenant, dev)
	if err != nil || d.KioskPausedUntil == nil || !d.KioskPausedUntil.Equal(now.Add(KioskPauseMaxRemaining)) {
		t.Fatalf("clamped pause = %v (%v), want %v", d.KioskPausedUntil, err, now.Add(KioskPauseMaxRemaining))
	}
	zeroRemaining := int64(0)
	if err := pApp.RecordHeartbeat(ctx, tenant, dev, Heartbeat{KioskPauseRemainingMs: &zeroRemaining}, now.Add(time.Second)); err != nil {
		t.Fatalf("heartbeat zero pause: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.KioskPausedUntil != nil {
		t.Fatalf("pause after 0 remaining = %v, want nil", d.KioskPausedUntil)
	}

	// 2. resume_kiosk command ack succeeded clears kiosk_paused_until.
	tenMin := int64(10 * 60 * 1000)
	if err := pApp.RecordHeartbeat(ctx, tenant, dev, Heartbeat{KioskPauseRemainingMs: &tenMin}, now.Add(2*time.Second)); err != nil {
		t.Fatalf("heartbeat 10m pause: %v", err)
	}
	rk, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandResumeKiosk, CommandInput{}, run+"-rk", actor, now)
	if err != nil {
		t.Fatalf("dispatch resume_kiosk: %v", err)
	}
	if _, err := pApp.ClaimCommands(ctx, tenant, dev, 5, now); err != nil {
		t.Fatalf("claim rk: %v", err)
	}
	if _, err := pApp.AcknowledgeCommand(ctx, tenant, dev, rk.ID, "succeeded", "", now.Add(3*time.Second)); err != nil {
		t.Fatalf("ack rk: %v", err)
	}
	d, err = pApp.GetDevice(ctx, tenant, dev)
	if err != nil || d.KioskPausedUntil != nil {
		t.Fatalf("kiosk_paused_until after resume_kiosk = %v (%v), want nil", d.KioskPausedUntil, err)
	}

	// 3. Outbox kiosk_exit uses server receive time (now + 15m), NOT device occurred_at, and kiosk_resumed clears it.
	skewedOccurredAt := now.Add(2 * time.Hour)
	serverRecv := now.Add(4 * time.Second)
	if _, _, err := pApp.UploadEvents(ctx, tenant, dev, []AgentEvent{{
		ClientEventID: "11111111-1111-4111-8111-111111111111", Kind: "agent_lifecycle", Sequence: 0,
		Payload: []byte(`{"event":"kiosk_exit"}`), OccurredAt: skewedOccurredAt,
	}}, serverRecv); err != nil {
		t.Fatalf("upload kiosk_exit: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.KioskPausedUntil == nil || !d.KioskPausedUntil.Equal(serverRecv.Add(KioskPauseDuration)) {
		t.Fatalf("kiosk_paused_until after kiosk_exit = %v, want serverRecv+15m (%v)", d.KioskPausedUntil, serverRecv.Add(KioskPauseDuration))
	}
	if _, _, err := pApp.UploadEvents(ctx, tenant, dev, []AgentEvent{{
		ClientEventID: "22222222-2222-4222-8222-222222222222", Kind: "agent_lifecycle", Sequence: 1,
		Payload: []byte(`{"event":"kiosk_resumed"}`), OccurredAt: serverRecv.Add(time.Second),
	}}, serverRecv.Add(time.Second)); err != nil {
		t.Fatalf("upload kiosk_resumed: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.KioskPausedUntil != nil {
		t.Fatalf("kiosk_paused_until after kiosk_resumed = %v, want nil", d.KioskPausedUntil)
	}

	// 4. Store-level CapDevicesRetire enforcement + idempotency key mismatch on retire_on_wipe.
	helpdesk := AuditActor{Kind: "admin", Identifier: "hd@" + run, Role: "helpdesk"}
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-hd", helpdesk, now); !errors.Is(err, ErrForbidden) {
		t.Fatalf("helpdesk retire_on_wipe err = %v, want ErrForbidden", err)
	}
	wipeCmd, created, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-wipe", actor, now.Add(5*time.Second))
	if err != nil || !created || wipeCmd.Payload["retire_on_wipe"] != true {
		t.Fatalf("dispatch wipe: created=%v cmd=%+v err=%v", created, wipeCmd, err)
	}
	if _, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: false}, run+"-wipe", actor, now.Add(5*time.Second)); !errors.Is(err, ErrIdempotencyKeyReused) {
		t.Fatalf("replay wipe with different retire_on_wipe = %v, want ErrIdempotencyKeyReused", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if !d.RetireOnWipe || d.RetiredAt != nil {
		t.Fatalf("before wipe ack: retire_on_wipe=%v retired_at=%v", d.RetireOnWipe, d.RetiredAt)
	}
	page, err := pApp.ListDevices(ctx, tenant, Filter{Query: "P5-" + run}, 10, "")
	if err != nil || len(page.Devices) != 1 || !page.Devices[0].RetireOnWipe {
		t.Fatalf("list before wipe ack = %+v err=%v, want 1 device with RetireOnWipe=true", page.Devices, err)
	}

	// 5. Ack wipe succeeded keeps credentials live during grace period; retry ack returns 200-equivalent; sweeper retires after grace period.
	if _, err := pApp.ClaimCommands(ctx, tenant, dev, 5, now.Add(6*time.Second)); err != nil {
		t.Fatalf("claim wipe: %v", err)
	}
	ackAt := now.Add(7 * time.Second)
	acked, err := pApp.AcknowledgeCommand(ctx, tenant, dev, wipeCmd.ID, "succeeded", "", ackAt)
	if err != nil || acked.Status != "succeeded" {
		t.Fatalf("ack wipe: %+v err=%v", acked, err)
	}
	if _, err := pApp.AuthenticateDevice(ctx, cred, ackAt.Add(time.Second)); err != nil {
		t.Fatalf("credential must stay valid during grace period: %v", err)
	}
	replayAck, err := pApp.AcknowledgeCommand(ctx, tenant, dev, wipeCmd.ID, "succeeded", "", ackAt.Add(2*time.Minute))
	if err != nil || replayAck.ID != wipeCmd.ID || replayAck.Status != "succeeded" {
		t.Fatalf("retry ack in grace period = %+v err=%v", replayAck, err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetiredAt != nil || !d.RetireOnWipe {
		t.Fatalf("in grace period: retired_at=%v retire_on_wipe=%v, want nil & true", d.RetiredAt, d.RetireOnWipe)
	}
	// Sweeper before grace period ends does nothing.
	if n, err := pApp.SweepRetireOnWipe(ctx, tenant, ackAt.Add(WipeRetireGracePeriod-time.Second), 100); err != nil || n != 0 {
		t.Fatalf("sweep before grace period: n=%d err=%v, want 0, nil", n, err)
	}
	// Sweeper after grace period ends auto-retires the device and revokes credentials.
	if n, err := pApp.SweepRetireOnWipe(ctx, tenant, ackAt.Add(WipeRetireGracePeriod), 100); err != nil || n != 1 {
		t.Fatalf("sweep after grace period: n=%d err=%v, want 1, nil", n, err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetiredAt == nil || d.RetireOnWipe {
		t.Fatalf("after wipe grace sweep: retired_at=%v retire_on_wipe=%v, want retired_at!=nil & retire_on_wipe=false", d.RetiredAt, d.RetireOnWipe)
	}
	if d.ReleaseState != "" {
		t.Fatalf("a wiped device started a release: %q", d.ReleaseState)
	}
	if _, err := pApp.AuthenticateDevice(ctx, cred, ackAt.Add(WipeRetireGracePeriod+time.Second)); !errors.Is(err, ErrDeviceUnauthenticated) {
		t.Fatalf("credential after wipe grace sweep = %v, want ErrDeviceUnauthenticated", err)
	}

	// 6. Reactivate device: old wipe command must NOT bleed into reactivated device; manual retire during grace period causes no sweeper error.
	reAt := ackAt.Add(WipeRetireGracePeriod + time.Minute)
	if _, err := pApp.EnrollDevice(ctx, issueFresh(), EnrollmentRequest{
		DeviceKey: deviceKey, Platform: "android", SerialNumber: "P5-" + run,
	}, reAt); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetireOnWipe || d.RetiredAt != nil {
		t.Fatalf("reactivated device must not inherit old retire_on_wipe: %+v", d)
	}
	wipe2, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-wipe2", actor, reAt.Add(time.Second))
	if err != nil {
		t.Fatalf("dispatch wipe2: %v", err)
	}
	if _, err := pApp.ClaimCommands(ctx, tenant, dev, 5, reAt.Add(2*time.Second)); err != nil {
		t.Fatalf("claim wipe2: %v", err)
	}
	ack2At := reAt.Add(3 * time.Second)
	if _, err := pApp.AcknowledgeCommand(ctx, tenant, dev, wipe2.ID, "succeeded", "", ack2At); err != nil {
		t.Fatalf("ack wipe2: %v", err)
	}
	// Manual retire during grace period.
	if _, err := pApp.RetireDevice(ctx, tenant, dev, actor, ack2At.Add(time.Minute)); err != nil {
		t.Fatalf("manual retire during grace period: %v", err)
	}
	if n, err := pApp.SweepRetireOnWipe(ctx, tenant, ack2At.Add(WipeRetireGracePeriod+time.Minute), 100); err != nil || n != 0 {
		t.Fatalf("sweep after manual retire = n=%d err=%v, want 0, nil", n, err)
	}

	// 7. Finding 3: expired wipe with retire_on_wipe does not trigger retire when plain wipe acks; cancelling one of two wipes works cleanly.
	re3At := ack2At.Add(WipeRetireGracePeriod + 2*time.Minute)
	if _, err := pApp.EnrollDevice(ctx, issueFresh(), EnrollmentRequest{
		DeviceKey: deviceKey, Platform: "android", SerialNumber: "P5-" + run,
	}, re3At); err != nil {
		t.Fatalf("reactivate 3: %v", err)
	}
	expWipe, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-exp-wipe", actor, re3At.Add(time.Second))
	if err != nil {
		t.Fatalf("dispatch expWipe: %v", err)
	}
	expAt := expWipe.ExpiresAt.Add(time.Second)
	if n, err := pApp.ExpireCommands(ctx, tenant, expAt, 100); err != nil || n < 1 {
		t.Fatalf("expire commands: n=%d err=%v", n, err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetireOnWipe {
		t.Fatal("RetireOnWipe must be false after wipe command expired")
	}
	plainWipe, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: false}, run+"-plain-wipe", actor, expAt.Add(time.Second))
	if err != nil {
		t.Fatalf("dispatch plainWipe: %v", err)
	}
	if _, err := pApp.ClaimCommands(ctx, tenant, dev, 5, expAt.Add(2*time.Second)); err != nil {
		t.Fatalf("claim plainWipe: %v", err)
	}
	plainAckAt := expAt.Add(3 * time.Second)
	if _, err := pApp.AcknowledgeCommand(ctx, tenant, dev, plainWipe.ID, "succeeded", "", plainAckAt); err != nil {
		t.Fatalf("ack plainWipe: %v", err)
	}
	if n, err := pApp.SweepRetireOnWipe(ctx, tenant, plainAckAt.Add(WipeRetireGracePeriod+time.Minute), 100); err != nil || n != 0 {
		t.Fatalf("plain wipe must not trigger auto-retire: n=%d err=%v", n, err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetiredAt != nil {
		t.Fatalf("device retired unexpectedly after plain wipe: %v", d.RetiredAt)
	}

	// Cancel one of two wipes cleanly without side effect on the remaining wipe.
	wKeepAt := plainAckAt.Add(WipeRetireGracePeriod + 2*time.Minute)
	wKeep, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-wkeep", actor, wKeepAt)
	if err != nil {
		t.Fatalf("dispatch wKeep: %v", err)
	}
	wCancel, _, err := pApp.DispatchCommand(ctx, tenant, dev, CommandWipe, CommandInput{Confirm: "P5-" + run, RetireOnWipe: true}, run+"-wcancel", actor, wKeepAt.Add(time.Second))
	if err != nil {
		t.Fatalf("dispatch wCancel: %v", err)
	}
	if _, err := pApp.CancelCommand(ctx, tenant, wCancel.ID, actor, wKeepAt.Add(2*time.Second)); err != nil {
		t.Fatalf("cancel wCancel: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if !d.RetireOnWipe {
		t.Fatal("RetireOnWipe must stay true while wKeep is still queued")
	}
	if _, err := pApp.CancelCommand(ctx, tenant, wKeep.ID, actor, wKeepAt.Add(3*time.Second)); err != nil {
		t.Fatalf("cancel wKeep: %v", err)
	}
	d, _ = pApp.GetDevice(ctx, tenant, dev)
	if d.RetireOnWipe {
		t.Fatal("RetireOnWipe must be false once both wipes are cancelled")
	}
}
