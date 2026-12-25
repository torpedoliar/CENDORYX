package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestValidateCommand(t *testing.T) {
	long := strings.Repeat("é", MaxCommandMessageLength) // 500 characters, 1000 bytes
	cases := []struct {
		name    string
		typ     string
		in      CommandInput
		wantErr bool
	}{
		{"lock", CommandLock, CommandInput{}, false},
		{"reboot", CommandReboot, CommandInput{}, false},
		{"ring", CommandRing, CommandInput{}, false},
		{"ring rejects text", CommandRing, CommandInput{Text: "x"}, true},
		{"reset_password", CommandResetPassword, CommandInput{Password: "4821"}, false},
		{"reset_password too short", CommandResetPassword, CommandInput{Password: "123"}, true},
		{"reset_password surrounding space", CommandResetPassword, CommandInput{Password: " 4821"}, true},
		{"reset_password missing", CommandResetPassword, CommandInput{}, true},
		{"password on another type", CommandLock, CommandInput{Password: "4821"}, true},
		{"message", CommandMessage, CommandInput{Text: "Return to dock"}, false},
		{"message at limit counts characters not bytes", CommandMessage, CommandInput{Text: long}, false},
		{"message over limit", CommandMessage, CommandInput{Text: long + "x"}, true},
		{"message blank", CommandMessage, CommandInput{Text: "   "}, true},
		{"message empty", CommandMessage, CommandInput{}, true},
		{"wipe needs confirm", CommandWipe, CommandInput{}, true},
		{"wipe with confirm", CommandWipe, CommandInput{Confirm: "TC52000101"}, false},
		{"wipe with retire_on_wipe", CommandWipe, CommandInput{Confirm: "TC52000101", RetireOnWipe: true}, false},
		{"retire_on_wipe on lock", CommandLock, CommandInput{RetireOnWipe: true}, true},
		{"lock rejects text", CommandLock, CommandInput{Text: "x"}, true},
		{"message rejects confirm", CommandMessage, CommandInput{Text: "x", Confirm: "y"}, true},
		{"unknown type", "install", CommandInput{}, true},
		{"missing type", "", CommandInput{}, true},
		{"install_app needs release", CommandInstallApp, CommandInput{}, true},
		{"install_app needs resolution", CommandInstallApp, CommandInput{ReleaseID: "11111111-1111-4111-8111-111111111111"}, true},
		{"install_app with release", CommandInstallApp, CommandInput{
			ReleaseID: "11111111-1111-4111-8111-111111111111",
			Release:   &CommandRelease{Package: "com.example.app", VersionCode: 7, SHA256: strings.Repeat("a", 64), SizeBytes: 1024},
		}, false},
		{"install_app rejects text", CommandInstallApp, CommandInput{Text: "x", ReleaseID: "11111111-1111-4111-8111-111111111111",
			Release: &CommandRelease{Package: "com.example.app", VersionCode: 7, SHA256: strings.Repeat("a", 64), SizeBytes: 1024}}, true},
		{"clear_app_data valid", CommandClearAppData, CommandInput{Package: "com.symbol.datawedge"}, false},
		{"clear_app_data missing package", CommandClearAppData, CommandInput{}, true},
		{"clear_app_data blank package", CommandClearAppData, CommandInput{Package: "   "}, true},
		{"clear_app_data too long", CommandClearAppData, CommandInput{Package: strings.Repeat("a", MaxCommandPackageLength+1)}, true},
		{"clear_app_data rejects agent self", CommandClearAppData, CommandInput{Package: "id.cendoryx.agent"}, true},
		{"clear_app_data rejects agent self padded/case", CommandClearAppData, CommandInput{Package: " ID.CENDORYX.AGENT "}, true},
		{"clear_app_data rejects text", CommandClearAppData, CommandInput{Package: "com.symbol.datawedge", Text: "x"}, true},
		{"clear_app_data rejects confirm", CommandClearAppData, CommandInput{Package: "com.symbol.datawedge", Confirm: "x"}, true},
		{"remote_session valid", CommandRemoteSession, CommandInput{RemoteSession: &CommandRemoteSessionPayload{SessionID: "11111111-1111-4111-8111-111111111111", MaxIdleSeconds: 300}}, false},
		{"remote_session missing payload", CommandRemoteSession, CommandInput{}, true},
		{"remote_session invalid uuid", CommandRemoteSession, CommandInput{RemoteSession: &CommandRemoteSessionPayload{SessionID: "bad", MaxIdleSeconds: 300}}, true},
		{"remote_session idle too low", CommandRemoteSession, CommandInput{RemoteSession: &CommandRemoteSessionPayload{SessionID: "11111111-1111-4111-8111-111111111111", MaxIdleSeconds: 10}}, true},
		{"remote_session idle too high", CommandRemoteSession, CommandInput{RemoteSession: &CommandRemoteSessionPayload{SessionID: "11111111-1111-4111-8111-111111111111", MaxIdleSeconds: 3600}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ValidateCommand(c.typ, c.in)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, c.wantErr)
			}
			var ve *CommandValidationError
			if err != nil && !errors.As(err, &ve) {
				t.Fatalf("err %v is not a CommandValidationError", err)
			}
		})
	}
}

func TestIdempotencyKeyShape(t *testing.T) {
	for _, k := range []string{"a", "0b4f-uuid-like", strings.Repeat("k", 128)} {
		if !ValidIdempotencyKey(k) {
			t.Fatalf("%q should be valid", k)
		}
	}
	for _, k := range []string{"", " ", "has space", strings.Repeat("k", 129), "tab\t", "ünicode"} {
		if ValidIdempotencyKey(k) {
			t.Fatalf("%q should be invalid", k)
		}
	}
}

func TestWipeConfirmed(t *testing.T) {
	serial := "TC52000101"
	id := "00000000-0000-0000-0000-000000000100"
	if !wipeConfirmed("TC52000101", id, &serial) || !wipeConfirmed(" "+id+" ", id, &serial) ||
		!wipeConfirmed(strings.ToUpper(id), id, nil) {
		t.Fatal("serial or id should confirm")
	}
	if wipeConfirmed("tc52000101", id, &serial) {
		t.Fatal("serial comparison must be exact")
	}
	if wipeConfirmed("00000000-0000-0000-0000-000000000101", id, &serial) || wipeConfirmed("yes", id, nil) {
		t.Fatal("other values must not confirm")
	}
}

// commandFixture opens both roles. The command calls run as cendoryx_app so a missing grant
// or a broken RLS policy fails here; the migrator only seeds edge rows and cleans up.
func commandFixture(t *testing.T) (context.Context, *PG, *PG, func()) {
	t.Helper()
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	pApp, err := Open(ctx, url)
	if err != nil {
		cancel()
		t.Fatalf("open app role: %v", err)
	}
	pMig, err := Open(ctx, migrator)
	if err != nil {
		pApp.Close()
		cancel()
		t.Fatalf("open migrator: %v", err)
	}
	var user string
	if err := pApp.pool.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil || user != "cendoryx_app" {
		t.Fatalf("app connection runs as %q (%v), want cendoryx_app", user, err)
	}
	return ctx, pApp, pMig, func() { pMig.Close(); pApp.Close(); cancel() }
}

const (
	cmdTenantA = "00000000-0000-0000-0000-000000000011"
	cmdTenantB = "00000000-0000-0000-0000-000000000012"
	cmdDevice  = "00000000-0000-0000-0000-000000000100" // seeded in tenant A, serial TC52000101
	cmdSerial  = "TC52000101"
)

func TestDispatchCommandIsIdempotentAndAudited(t *testing.T) {
	ctx, pApp, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-%d", time.Now().UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: run + "@example.com", ID: "00000000-0000-0000-0000-0000000000a1"}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	count := func(q string, args ...any) int {
		var n int
		if err := pMig.pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	rows := func() int { return count("SELECT count(*) FROM command WHERE idempotency_key = $1", run+"-msg") }
	audits := func(action string) int {
		return count("SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = $2", actor.Identifier, action)
	}

	now := time.Now().UTC()
	first, created, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandMessage, CommandInput{Text: "Please return to dock 3"}, run+"-msg", actor, now)
	if err != nil || !created {
		t.Fatalf("dispatch: created=%v err=%v (a missing INSERT grant on command fails here)", created, err)
	}
	if first.Status != "queued" || first.DeviceID != cmdDevice || first.Payload["text"] != "Please return to dock 3" ||
		first.CreatedByIdentifier != actor.Identifier || first.CreatedByAdminID == nil || *first.CreatedByAdminID != actor.ID ||
		!first.ExpiresAt.After(first.CreatedAt) {
		t.Fatalf("unexpected first command: %+v", first)
	}
	again, created, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandMessage, CommandInput{Text: "Please return to dock 3"}, run+"-msg", actor, now.Add(time.Second))
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("replay: id=%s created=%v err=%v, want the original %s", again.ID, created, err, first.ID)
	}
	if got := rows(); got != 1 {
		t.Fatalf("command rows = %d, want 1 after replay", got)
	}
	if got := audits("device.command.dispatch"); got != 1 {
		t.Fatalf("dispatch audit rows = %d, want exactly 1 after replay", got)
	}
	var auditDevice, auditCommand, auditActorID string
	if err := pMig.pool.QueryRow(ctx, "SELECT device_id::text, details->>'command_id', details->>'actor_id' FROM audit_event WHERE actor_identifier = $1 AND action = 'device.command.dispatch'", actor.Identifier).
		Scan(&auditDevice, &auditCommand, &auditActorID); err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if auditDevice != cmdDevice || auditCommand != first.ID || auditActorID != actor.ID {
		t.Fatalf("audit device=%s command=%s actor=%s", auditDevice, auditCommand, auditActorID)
	}

	// Same key, different request: refused, not silently answered with the first command.
	if _, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandLock, CommandInput{}, run+"-msg", actor, now); !errors.Is(err, ErrIdempotencyKeyReused) {
		t.Fatalf("key reuse err = %v, want ErrIdempotencyKeyReused", err)
	}
	if got := rows(); got != 1 {
		t.Fatalf("command rows = %d after key reuse, want 1", got)
	}

	// Listing shows it, newest first, and pages.
	if _, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandLock, CommandInput{}, run+"-lock", actor, now.Add(2*time.Second)); err != nil {
		t.Fatalf("dispatch lock: %v", err)
	}
	page, err := pApp.ListCommands(ctx, cmdTenantA, cmdDevice, 1, "")
	if err != nil || len(page.Commands) != 1 || page.NextToken == "" || page.Commands[0].IdempotencyKey != run+"-lock" {
		t.Fatalf("list page 1: %+v err=%v", page, err)
	}
	page2, err := pApp.ListCommands(ctx, cmdTenantA, cmdDevice, 1, page.NextToken)
	if err != nil || len(page2.Commands) != 1 || page2.Commands[0].ID != first.ID {
		t.Fatalf("list page 2: %+v err=%v", page2, err)
	}
}

func TestWipeRequiresMatchingConfirmation(t *testing.T) {
	ctx, pApp, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-wipe-%d", time.Now().UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: run + "@example.com", Role: "owner"}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	now := time.Now().UTC()
	for _, wrong := range []string{"TC52000102", "00000000-0000-0000-0000-000000000101", "tc52000101", "yes"} {
		if _, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandWipe, CommandInput{Confirm: wrong}, run+"-bad", actor, now); !errors.Is(err, ErrWipeConfirmMismatch) {
			t.Fatalf("confirm %q err = %v, want ErrWipeConfirmMismatch", wrong, err)
		}
	}
	var n int
	_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM command WHERE idempotency_key LIKE $1", run+"%").Scan(&n)
	if n != 0 {
		t.Fatalf("a mismatched wipe left %d rows", n)
	}
	_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE actor_identifier = $1", actor.Identifier).Scan(&n)
	if n != 0 {
		t.Fatalf("a mismatched wipe left %d audit rows", n)
	}
	bySerial, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandWipe, CommandInput{Confirm: cmdSerial}, run+"-serial", actor, now)
	if err != nil || bySerial.Type != CommandWipe || len(bySerial.Payload) != 0 {
		t.Fatalf("wipe by serial: %+v %v", bySerial, err)
	}
	if _, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandWipe, CommandInput{Confirm: strings.ToUpper(cmdDevice)}, run+"-id", actor, now); err != nil {
		t.Fatalf("wipe by id: %v", err)
	}
}

// The ring command passes the database constraints (migration 0036) with an empty payload.
func TestDispatchRingCommand(t *testing.T) {
	ctx, pApp, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-ring-%d", time.Now().UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: run + "@example.com", Role: "owner"}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	cmd, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandRing, CommandInput{}, run+"-r", actor, time.Now().UTC())
	if err != nil || cmd.Type != CommandRing || cmd.Status != "queued" {
		t.Fatalf("dispatch ring = %+v, %v", cmd, err)
	}
}

// ADR 0054: the new password reaches the agent once and is scrubbed when the command
// finishes or is cancelled; the audit row never carries it.
func TestResetPasswordIsScrubbed(t *testing.T) {
	ctx, pApp, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-resetpw-%d", time.Now().UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: run + "@example.com", Role: "owner"}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	now := time.Now().UTC()
	cmd, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandResetPassword, CommandInput{Password: "4821"}, run+"-a", actor, now)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	var auditDetails string
	_ = pMig.pool.QueryRow(ctx, "SELECT details::text FROM audit_event WHERE actor_identifier = $1 AND action = 'device.command.dispatch'", actor.Identifier).Scan(&auditDetails)
	if auditDetails == "" || strings.Contains(auditDetails, "4821") {
		t.Fatalf("audit details = %q, must exist and never carry the password", auditDetails)
	}
	claimed, err := pApp.ClaimCommands(ctx, cmdTenantA, cmdDevice, 10, now.Add(time.Second))
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	found := false
	for _, c := range claimed {
		if c.ID == cmd.ID {
			found = true
			if c.Payload["password"] != "4821" {
				t.Fatalf("the agent did not receive the password: %v", c.Payload)
			}
		}
	}
	if !found {
		t.Fatal("reset_password was not delivered")
	}
	if _, err := pApp.AcknowledgeCommand(ctx, cmdTenantA, cmdDevice, cmd.ID, "succeeded", "", now.Add(2*time.Second)); err != nil {
		t.Fatalf("ack: %v", err)
	}
	var payload string
	_ = pMig.pool.QueryRow(ctx, "SELECT payload::text FROM command WHERE id = $1", cmd.ID).Scan(&payload)
	if payload != "{}" {
		t.Fatalf("payload after ack = %s, want {} (scrubbed)", payload)
	}
	// Replaying the same request after the scrub is still the same command, not a reused key.
	if _, created, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandResetPassword, CommandInput{Password: "4821"}, run+"-a", actor, now); err != nil || created {
		t.Fatalf("replay = created:%v err:%v, want the original", created, err)
	}
	// Cancelling a queued one scrubs too.
	c2, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandResetPassword, CommandInput{Password: "9999"}, run+"-b", actor, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pApp.CancelCommand(ctx, cmdTenantA, c2.ID, actor, now.Add(time.Second)); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	_ = pMig.pool.QueryRow(ctx, "SELECT payload::text FROM command WHERE id = $1", c2.ID).Scan(&payload)
	if payload != "{}" {
		t.Fatalf("payload after cancel = %s, want {}", payload)
	}
}

func TestCancelCommandTransitions(t *testing.T) {
	ctx, pApp, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-cancel-%d", time.Now().UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: run + "@example.com", Role: "owner"}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	now := time.Now().UTC()
	cmd, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandReboot, CommandInput{}, run+"-q", actor, now)
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	cancelled, err := pApp.CancelCommand(ctx, cmdTenantA, cmd.ID, actor, now.Add(time.Second))
	if err != nil || cancelled.Status != "cancelled" || cancelled.CancelledAt == nil {
		t.Fatalf("cancel: %+v %v (a missing UPDATE grant fails here)", cancelled, err)
	}
	if _, err := pApp.CancelCommand(ctx, cmdTenantA, cmd.ID, actor, now.Add(2*time.Second)); !errors.Is(err, ErrCommandNotCancellable) {
		t.Fatalf("second cancel err = %v, want ErrCommandNotCancellable", err)
	}
	var n int
	_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'device.command.cancel'", actor.Identifier).Scan(&n)
	if n != 1 {
		t.Fatalf("cancel audit rows = %d, want 1", n)
	}

	// A command already handed to the agent cannot be cancelled; neither can one past expiry.
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, status, created_at, expires_at, sent_at, created_by_type, created_by_identifier) "+
		"VALUES (gen_random_uuid(), $1, $2, $3, 'lock', 'sent', now(), now() + interval '1 hour', now(), 'admin', $4)", cmdTenantA, cmdDevice, run+"-sent", actor.Identifier); err != nil {
		t.Fatalf("seed sent command: %v", err)
	}
	if _, err := pMig.pool.Exec(ctx, "INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, status, created_at, expires_at, created_by_type, created_by_identifier) "+
		"VALUES (gen_random_uuid(), $1, $2, $3, 'lock', 'queued', now() - interval '2 days', now() - interval '1 day', 'admin', $4)", cmdTenantA, cmdDevice, run+"-stale", actor.Identifier); err != nil {
		t.Fatalf("seed stale command: %v", err)
	}
	for _, suffix := range []string{"-sent", "-stale"} {
		var id string
		if err := pMig.pool.QueryRow(ctx, "SELECT id::text FROM command WHERE idempotency_key = $1", run+suffix).Scan(&id); err != nil {
			t.Fatalf("read %s: %v", suffix, err)
		}
		if _, err := pApp.CancelCommand(ctx, cmdTenantA, id, actor, time.Now().UTC()); !errors.Is(err, ErrCommandNotCancellable) {
			t.Fatalf("cancel %s err = %v, want ErrCommandNotCancellable", suffix, err)
		}
	}
	_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'device.command.cancel'", actor.Identifier).Scan(&n)
	if n != 1 {
		t.Fatalf("refused cancels wrote audit rows: %d, want still 1", n)
	}
	if _, err := pApp.CancelCommand(ctx, cmdTenantA, "00000000-0000-0000-0000-00000000c0de", actor, now); !errors.Is(err, ErrCommandNotFound) {
		t.Fatalf("unknown command err = %v", err)
	}
	// The runtime role has no DELETE on command: history cannot be erased through the API.
	if _, err := pApp.pool.Exec(ctx, "DELETE FROM command"); err == nil {
		t.Fatal("cendoryx_app can delete commands; the grant must exclude DELETE")
	}
}

func TestCommandTenantIsolation(t *testing.T) {
	ctx, pApp, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-iso-%d", time.Now().UnixNano())
	actor := AuditActor{Kind: "admin", Identifier: run + "@example.com", Role: "owner"}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	now := time.Now().UTC()
	cmd, _, err := pApp.DispatchCommand(ctx, cmdTenantA, cmdDevice, CommandLock, CommandInput{}, run+"-a", actor, now)
	if err != nil {
		t.Fatalf("tenant A dispatch: %v", err)
	}
	// Tenant B cannot dispatch to, list, or cancel on tenant A's device: all read as not found.
	if _, _, err := pApp.DispatchCommand(ctx, cmdTenantB, cmdDevice, CommandLock, CommandInput{}, run+"-b", actor, now); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("tenant B dispatch err = %v, want ErrDeviceNotFound", err)
	}
	if _, _, err := pApp.DispatchCommand(ctx, cmdTenantB, cmdDevice, CommandWipe, CommandInput{Confirm: cmdSerial}, run+"-bw", actor, now); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("tenant B wipe err = %v, want ErrDeviceNotFound (not a confirm hint)", err)
	}
	if _, err := pApp.ListCommands(ctx, cmdTenantB, cmdDevice, 10, ""); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("tenant B list err = %v, want ErrDeviceNotFound", err)
	}
	if _, err := pApp.CancelCommand(ctx, cmdTenantB, cmd.ID, actor, now); !errors.Is(err, ErrCommandNotFound) {
		t.Fatalf("tenant B cancel err = %v, want ErrCommandNotFound", err)
	}
	// Even raw SQL as the app role under tenant B sees no tenant A command, and cannot write one.
	tx, err := pApp.beginTenantWrite(ctx, cmdTenantB)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	var n int
	_ = tx.QueryRow(ctx, "SELECT count(*) FROM command WHERE id = $1", cmd.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("tenant B sees %d tenant A commands", n)
	}
	_, insErr := tx.Exec(ctx, "INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, expires_at, created_by_type, created_by_identifier) "+
		"VALUES (gen_random_uuid(), $1, $2, $3, 'lock', now() + interval '1 hour', 'admin', 'x')", cmdTenantA, cmdDevice, run+"-raw")
	_ = tx.Rollback(ctx)
	if insErr == nil {
		t.Fatal("tenant B inserted a command for tenant A; RLS WITH CHECK must refuse it")
	}
	_ = pMig.pool.QueryRow(ctx, "SELECT count(*) FROM command WHERE idempotency_key LIKE $1 AND idempotency_key <> $2", run+"%", run+"-a").Scan(&n)
	if n != 0 {
		t.Fatalf("cross-tenant attempts left %d rows", n)
	}
	if _, _, err := pApp.DispatchCommand(ctx, cmdTenantA, "00000000-0000-0000-0000-00000000dead", CommandLock, CommandInput{}, run+"-x", actor, now); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("unknown device err = %v", err)
	}
}

// The schema refuses what the store would never write, so a future writer (the delivery
// pipeline) cannot put a row into an impossible state either.
func TestCommandSchemaConstraints(t *testing.T) {
	ctx, _, pMig, done := commandFixture(t)
	defer done()
	run := fmt.Sprintf("b-commands-ck-%d", time.Now().UnixNano())
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM command WHERE idempotency_key LIKE $1", run+"%")
	}()
	bad := []struct{ name, typ, payload, status, extra string }{
		{"unknown type", "install", "{}", "queued", ""},
		{"message without text", "message", "{}", "queued", ""},
		{"message too long", "message", fmt.Sprintf(`{"text":"%s"}`, strings.Repeat("x", 501)), "queued", ""},
		{"lock with payload", "lock", `{"text":"x"}`, "queued", ""},
		{"unknown status", "lock", "{}", "pending", ""},
		{"sent without sent_at", "lock", "{}", "sent", ""},
		{"cancelled without cancelled_at", "lock", "{}", "cancelled", ""},
		{"queued with finished_at", "lock", "{}", "queued", "finished"},
	}
	for i, c := range bad {
		finished := "NULL"
		if c.extra == "finished" {
			finished = "now()"
		}
		_, err := pMig.pool.Exec(ctx, "INSERT INTO command (id, tenant_id, device_id, idempotency_key, command_type, payload, status, expires_at, finished_at, created_by_type, created_by_identifier) "+
			"VALUES (gen_random_uuid(), $1, $2, $3, $4, $5::jsonb, $6, now() + interval '1 hour', "+finished+", 'admin', 'x')",
			cmdTenantA, cmdDevice, fmt.Sprintf("%s-%d", run, i), c.typ, c.payload, c.status)
		if err == nil {
			t.Errorf("%s: insert accepted, want a CHECK violation", c.name)
		}
	}
}
