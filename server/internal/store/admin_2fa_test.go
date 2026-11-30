package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

// Regression test for Bug #1: EnableAdminTOTP must write a valid audit_event row
// through recordAudit under both the least-privilege runtime role (POST /v1/auth/2fa/confirm)
// and the privileged migrator role (cendoryx-admin enable-2fa), revoking live sessions
// and preserving compare-and-swap protection against concurrent enrollment.
func TestEnableAdminTOTPRecordsAuditAndRevokesSessions(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pApp, err := Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()

	pMig, err := Open(ctx, migURL)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	stamp := time.Now().UnixNano()
	email := fmt.Sprintf("enable2fa-%d@example.com", stamp)
	passHash, err := auth.HashPassword("enable-2fa-password-123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}

	var adminID string
	err = pMig.pool.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
		VALUES (gen_random_uuid(), $1, $2, 'Enable 2FA Probe', $3, NULL, 'owner') RETURNING id::text`,
		tenant, email, passHash).Scan(&adminID)
	if err != nil {
		t.Fatalf("insert probe admin: %v", err)
	}
	cliIdentifier := fmt.Sprintf("cendoryx-admin:test-enable2fa-%d", stamp)
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier IN ($1, $2)", email, cliIdentifier)
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM admin_user WHERE id = $1", adminID)
	}()

	// 1. Self-service path using least-privilege runtime role (POST /v1/auth/2fa/confirm).
	_, sessHash, err := auth.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := pApp.CreateSession(ctx, tenant, adminID, sessHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	secret1, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	selfActor := AuditActor{Kind: "admin", Identifier: email, ID: adminID}
	revoked, err := pApp.EnableAdminTOTP(ctx, adminID, secret1, selfActor)
	if err != nil {
		t.Fatalf("EnableAdminTOTP (app role): %v", err)
	}
	if revoked != 1 {
		t.Fatalf("revoked = %d, want 1", revoked)
	}
	if _, err := pApp.LookupSession(ctx, sessHash); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("session survived EnableAdminTOTP: %v", err)
	}
	admin, err := pApp.FindAdminByEmail(ctx, email)
	if err != nil || admin.TOTPSecret != secret1 {
		t.Fatalf("admin after EnableAdminTOTP = %+v, err=%v (want secret %q)", admin, err, secret1)
	}

	var actorType, actorIdent string
	var rawDetails []byte
	err = pMig.pool.QueryRow(ctx, `SELECT actor_type, actor_identifier, details
		FROM audit_event
		WHERE tenant_id = $1 AND action = 'admin.totp_enabled' AND actor_identifier = $2
		ORDER BY occurred_at DESC LIMIT 1`, tenant, email).Scan(&actorType, &actorIdent, &rawDetails)
	if err != nil {
		t.Fatalf("query self-service audit_event: %v", err)
	}
	if actorType != "admin" || actorIdent != email {
		t.Fatalf("audit actor = (%q, %q), want (admin, %q)", actorType, actorIdent, email)
	}
	var details map[string]string
	if err := json.Unmarshal(rawDetails, &details); err != nil {
		t.Fatalf("unmarshal audit details %s: %v", rawDetails, err)
	}
	if details["actor_id"] != adminID || details["target_admin_id"] != adminID || details["target_email"] != email || details["sessions_revoked"] != "1" {
		t.Fatalf("unexpected self-service audit details: %+v", details)
	}

	// Compare-and-swap guard: a second enable must fail with ErrTOTPAlreadyEnabled without overwriting.
	secretDup, _ := auth.NewTOTPSecret()
	if _, err := pApp.EnableAdminTOTP(ctx, adminID, secretDup, selfActor); !errors.Is(err, ErrTOTPAlreadyEnabled) {
		t.Fatalf("duplicate EnableAdminTOTP err = %v, want ErrTOTPAlreadyEnabled", err)
	}
	if got, err := pApp.FindAdminByEmail(ctx, email); err != nil || got.TOTPSecret != secret1 {
		t.Fatalf("duplicate EnableAdminTOTP altered secret: %q (err %v)", got.TOTPSecret, err)
	}

	// 2. Disable then re-enable via CLI path (privileged role, cli actor).
	if _, err := pMig.DisableAdminTOTP(ctx, adminID, AuditActor{Kind: "cli", Identifier: cliIdentifier}); err != nil {
		t.Fatalf("DisableAdminTOTP: %v", err)
	}
	_, sessHash2, err := auth.NewSessionToken()
	if err != nil {
		t.Fatalf("session token 2: %v", err)
	}
	if err := pApp.CreateSession(ctx, tenant, adminID, sessHash2, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session 2: %v", err)
	}
	secret2, _ := auth.NewTOTPSecret()
	cliActor := AuditActor{Kind: "cli", Identifier: cliIdentifier}
	revoked, err = pMig.EnableAdminTOTP(ctx, adminID, secret2, cliActor)
	if err != nil {
		t.Fatalf("EnableAdminTOTP (cli/migrator role): %v", err)
	}
	if revoked != 1 {
		t.Fatalf("cli revoked = %d, want 1", revoked)
	}
	if _, err := pApp.LookupSession(ctx, sessHash2); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("session survived CLI EnableAdminTOTP: %v", err)
	}
	err = pMig.pool.QueryRow(ctx, `SELECT actor_type, actor_identifier, details
		FROM audit_event
		WHERE tenant_id = $1 AND action = 'admin.totp_enabled' AND actor_identifier = $2
		ORDER BY occurred_at DESC LIMIT 1`, tenant, cliIdentifier).Scan(&actorType, &actorIdent, &rawDetails)
	if err != nil {
		t.Fatalf("query CLI audit_event: %v", err)
	}
	if actorType != "cli" || actorIdent != cliIdentifier {
		t.Fatalf("CLI audit actor = (%q, %q), want (cli, %q)", actorType, actorIdent, cliIdentifier)
	}
	details = nil
	if err := json.Unmarshal(rawDetails, &details); err != nil {
		t.Fatalf("unmarshal CLI audit details %s: %v", rawDetails, err)
	}
	if details["target_admin_id"] != adminID || details["target_email"] != email || details["sessions_revoked"] != "1" {
		t.Fatalf("unexpected CLI audit details: %+v", details)
	}
}
