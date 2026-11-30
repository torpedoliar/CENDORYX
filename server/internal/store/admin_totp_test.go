package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Enrolling a second factor writes its audit row. That row must fit the real audit_event
// schema: a hand-written INSERT drifted onto columns that do not exist (actor_id, actor_label,
// target_type, target_id), so every server-verified 2FA enrollment failed at commit.
func TestEnableAdminTOTPRecordsAudit(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	suffix := time.Now().UnixNano()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("os:totp-test-%d", suffix)}
	partner, err := pMig.CreatePartner(ctx, fmt.Sprintf("TOTP Partner %d", suffix), time.Now().UTC())
	if err != nil {
		t.Fatalf("create partner: %v", err)
	}
	tenant, err := pMig.CreateTenant(ctx, partner.ID, "TOTP Tenant", actor, time.Now().UTC())
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	defer func() {
		bg := context.Background()
		for _, q := range []string{
			"DELETE FROM admin_session WHERE tenant_id = $1::uuid",
			"DELETE FROM admin_user WHERE tenant_id = $1::uuid",
			"DELETE FROM audit_event WHERE tenant_id = $1::uuid",
			"DELETE FROM tenant WHERE id = $1::uuid",
		} {
			_, _ = pMig.pool.Exec(bg, q, tenant.ID)
		}
		_, _ = pMig.pool.Exec(bg, "DELETE FROM partner WHERE id = $1::uuid", partner.ID)
	}()

	email := fmt.Sprintf("owner-%d@totp.example", suffix)
	admin, err := pMig.CreateAdmin(ctx, tenant.ID, email, "Owner", "owner", "$argon2id$x", actor)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if _, err := pMig.EnableAdminTOTP(ctx, admin.ID, "JBSWY3DPEHPK3PXP", actor); err != nil {
		t.Fatalf("EnableAdminTOTP: %v", err)
	}

	var details, identifier string
	if err := pMig.pool.QueryRow(ctx,
		"SELECT details::text, actor_identifier FROM audit_event WHERE tenant_id = $1::uuid AND action = 'admin.totp_enabled' ORDER BY occurred_at DESC LIMIT 1",
		tenant.ID).Scan(&details, &identifier); err != nil {
		t.Fatalf("read audit row: %v", err)
	}
	if identifier != actor.Identifier {
		t.Fatalf("audit actor_identifier = %q, want %q", identifier, actor.Identifier)
	}
	if !strings.Contains(details, email) {
		t.Fatalf("audit details do not name the target email: %s", details)
	}

	// The account now carries the factor, so a second enrollment is refused rather than
	// overwriting the secret (the compare-and-swap the function promises).
	if _, err := pMig.EnableAdminTOTP(ctx, admin.ID, "JBSWY3DPEHPK3PXQ", actor); err == nil {
		t.Fatal("a second EnableAdminTOTP overwrote an existing factor")
	}
}
