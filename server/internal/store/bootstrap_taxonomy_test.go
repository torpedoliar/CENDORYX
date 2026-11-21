package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// A fresh installation must reach "first device enrolled" without SQL: partner → tenant →
// site → group (+ its policy) → admin, all from the CLI, audited into the tenant. The
// runtime role can then read what was created (since pilot Task 6 it may also manage sites,
// groups and admins; partners and tenants stay privileged).
func TestBootstrapSiteGroupAdmin(t *testing.T) {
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
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()

	suffix := time.Now().UnixNano()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("os:bootstrap-tax-%d", suffix)}
	email := fmt.Sprintf("owner-%d@bootstrap.example", suffix)
	partner, err := pMig.CreatePartner(ctx, fmt.Sprintf("Tax Partner %d", suffix), time.Now().UTC())
	if err != nil {
		t.Fatalf("create partner: %v", err)
	}
	tenant, err := pMig.CreateTenant(ctx, partner.ID, "Tax Tenant", actor, time.Now().UTC())
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	defer func() {
		bg := context.Background()
		for _, q := range []string{
			"DELETE FROM enrollment_token WHERE tenant_id = $1::uuid",
			"DELETE FROM admin_user WHERE tenant_id = $1::uuid",
			"DELETE FROM policy WHERE tenant_id = $1::uuid",
			"DELETE FROM device_group WHERE tenant_id = $1::uuid",
			"DELETE FROM site WHERE tenant_id = $1::uuid",
			"DELETE FROM audit_event WHERE tenant_id = $1::uuid",
			"DELETE FROM tenant WHERE id = $1::uuid",
		} {
			_, _ = pMig.pool.Exec(bg, q, tenant.ID)
		}
		_, _ = pMig.pool.Exec(bg, "DELETE FROM partner WHERE id = $1::uuid", partner.ID)
	}()

	if _, err := pMig.CreateSite(ctx, tenant.ID, "Cikarang", "Mars/Olympus", actor); err == nil {
		t.Fatal("a non-IANA time zone was accepted")
	}
	site, err := pMig.CreateSite(ctx, tenant.ID, "Cikarang", "Asia/Jakarta", actor)
	if err != nil {
		t.Fatalf("create site: %v", err)
	}
	if _, err := pMig.CreateSite(ctx, tenant.ID, "Cikarang", "Asia/Jakarta", actor); !errors.Is(err, ErrBootstrapDuplicate) {
		t.Fatalf("duplicate site = %v, want ErrBootstrapDuplicate", err)
	}
	if _, err := pMig.CreateSite(ctx, "00000000-0000-4000-8000-00000000dead", "X", "Asia/Jakarta", actor); !errors.Is(err, ErrInvalidTenant) {
		t.Fatalf("unknown tenant = %v, want ErrInvalidTenant", err)
	}
	if _, _, err := pMig.CreateGroup(ctx, tenant.ID, site.ID, "Scanners", "kiosk", actor); err == nil {
		t.Fatal("an unknown device mode was accepted")
	}
	group, policy, err := pMig.CreateGroup(ctx, tenant.ID, site.ID, "Scanners", "shared_login", actor)
	if err != nil {
		t.Fatalf("create group: %v", err)
	}
	if _, err := pMig.CreateAdmin(ctx, tenant.ID, email, "Owner", "root", "hash", actor); err == nil {
		t.Fatal("an unknown role was accepted")
	}
	admin, err := pMig.CreateAdmin(ctx, tenant.ID, email, "Plant Owner", "owner", "$argon2id$v=19$m=65536,t=3,p=2$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaGhhc2hoYXNoaGFzaGhhc2g", actor)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if _, err := pMig.CreateAdmin(ctx, tenant.ID, email, "Again", "admin", "hash", actor); !errors.Is(err, ErrBootstrapDuplicate) {
		t.Fatalf("duplicate admin = %v, want ErrBootstrapDuplicate", err)
	}

	// The runtime role sees the new rows: sign-in finds the admin, the dashboard can open
	// the group's policy, and an enrollment token can be issued for the group.
	found, err := pApp.FindAdminByEmail(ctx, email)
	if err != nil || found.ID != admin.ID || found.Role != "owner" || found.TOTPSecret != "" {
		t.Fatalf("app role admin lookup = %+v, %v", found, err)
	}
	if detail, err := pApp.GetPolicy(ctx, tenant.ID, policy.ID); err != nil || detail.Policy.ID != policy.ID {
		t.Fatalf("app role policy read = %+v, %v", detail.Policy.ID, err)
	}
	now := time.Now().UTC()
	exp := now.Add(time.Hour)
	if _, err := pApp.IssueEnrollmentToken(ctx, tenant.ID, IssueEnrollment{GroupID: group.ID, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(fmt.Sprintf("tax-%d", suffix)), ExpiresAt: exp, MaxUses: 1}, now, actor); err != nil {
		t.Fatalf("issue token for the new group: %v", err)
	}
	var audits int
	if err := pMig.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND actor_identifier = $2
		AND action IN ('site.create', 'group.create', 'admin.create')`, tenant.ID, actor.Identifier).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("bootstrap audit rows = %d, %v; want 3", audits, err)
	}
	// Since pilot Task 6 the runtime role manages sites, groups and admins inside a tenant,
	// but partners and tenants stay a privileged path, and it can never grant instance admin.
	if _, err := pApp.CreatePartner(ctx, "Rogue partner", time.Now().UTC()); err == nil {
		t.Fatal("the runtime role created a partner")
	}
	if _, err := pApp.pool.Exec(ctx, "UPDATE admin_user SET instance_admin = true WHERE tenant_id = $1::uuid", tenant.ID); err == nil {
		t.Fatal("the runtime role granted instance admin")
	}
}
