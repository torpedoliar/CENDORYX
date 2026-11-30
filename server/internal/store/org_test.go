package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// Task 6: as the runtime role, inside one tenant: sites and groups are created, edited and
// deleted (a group with its policy), deletion is refused while devices or tokens point at
// them, admins are created, edited, deactivated with the last-owner guard, and a one-time
// reset link sets a password exactly once. Another tenant's rows are invisible.
func TestOrgAndAdminManagementAsRuntimeRole(t *testing.T) {
	url, migrator := os.Getenv("CENDORYX_TEST_DATABASE_URL"), os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatal(err)
	}
	defer pMig.Close()
	app, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	suffix := time.Now().UnixNano()
	actor := AuditActor{Kind: "admin", Identifier: fmt.Sprintf("org-test-%d@example.com", suffix)}
	partner, err := pMig.CreatePartner(ctx, fmt.Sprintf("Org Partner %d", suffix), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	tenant, err := pMig.CreateTenant(ctx, partner.ID, "Org Tenant", actor, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	other, err := pMig.CreateTenant(ctx, partner.ID, "Other Tenant", actor, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		bg := context.Background()
		for _, tid := range []string{tenant.ID, other.ID} {
			for _, q := range []string{
				"DELETE FROM enrollment_token WHERE tenant_id = $1::uuid",
				"DELETE FROM admin_password_reset WHERE tenant_id = $1::uuid",
				"DELETE FROM admin_user WHERE tenant_id = $1::uuid",
				"DELETE FROM policy WHERE tenant_id = $1::uuid",
				"DELETE FROM device_group WHERE tenant_id = $1::uuid",
				"DELETE FROM site WHERE tenant_id = $1::uuid",
				"DELETE FROM audit_event WHERE tenant_id = $1::uuid",
				"DELETE FROM tenant WHERE id = $1::uuid",
			} {
				_, _ = pMig.pool.Exec(bg, q, tid)
			}
		}
		_, _ = pMig.pool.Exec(bg, "DELETE FROM partner WHERE id = $1::uuid", partner.ID)
	}()

	// --- sites and groups ------------------------------------------------------------------
	site, err := app.CreateSite(ctx, tenant.ID, "Cikarang", "Asia/Jakarta", actor)
	if err != nil {
		t.Fatalf("create site as runtime role: %v", err)
	}
	site2, err := app.CreateSite(ctx, tenant.ID, "Surabaya", "Asia/Jakarta", actor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.CreateSite(ctx, tenant.ID, "Cikarang", "Asia/Jakarta", actor); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate site: %v", err)
	}
	zone, name := "Asia/Makassar", "Surabaya Hub"
	if s, err := app.UpdateSite(ctx, tenant.ID, site2.ID, SiteChange{Name: &name, TimeZone: &zone}, actor); err != nil || s.Name != name || s.TimeZone != zone {
		t.Fatalf("update site = %+v, %v", s, err)
	}
	fence := SiteGeofence{Latitude: -7.2575, Longitude: 112.7521, RadiusM: 400}
	if s, err := app.UpdateSite(ctx, tenant.ID, site2.ID, SiteChange{Geofence: &fence}, actor); err != nil || s.RadiusM == nil || *s.RadiusM != 400 {
		t.Fatalf("set site geofence = %+v, %v", s, err)
	}
	if s, err := app.UpdateSite(ctx, tenant.ID, site2.ID, SiteChange{ClearGeofence: true}, actor); err != nil || s.Latitude != nil || s.Longitude != nil || s.RadiusM != nil {
		t.Fatalf("clear site geofence = %+v, %v", s, err)
	}
	if _, err := app.UpdateSite(ctx, other.ID, site2.ID, SiteChange{Name: &name}, actor); !errors.Is(err, ErrSiteNotFound) {
		t.Fatalf("another tenant updated the site: %v", err)
	}
	group, policy, err := app.CreateGroup(ctx, tenant.ID, site.ID, "Gudang", "dedicated", actor)
	if err != nil || policy.ID == "" {
		t.Fatalf("create group as runtime role: %v", err)
	}
	mode := "shared_login"
	if g, err := app.UpdateGroup(ctx, tenant.ID, group.ID, nil, &mode, actor); err != nil || g.DeviceMode != mode {
		t.Fatalf("update group = %+v, %v", g, err)
	}
	if err := app.DeleteSite(ctx, tenant.ID, site.ID, actor); !errors.Is(err, ErrInUse) {
		t.Fatalf("delete a site with a group: %v", err)
	}
	if _, err := app.IssueEnrollmentToken(ctx, tenant.ID, IssueEnrollment{GroupID: group.ID, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(fmt.Sprintf("org-%d", suffix)), ExpiresAt: time.Now().Add(time.Hour), MaxUses: 1}, time.Now(), actor); err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteGroup(ctx, tenant.ID, group.ID, actor); !errors.Is(err, ErrInUse) {
		t.Fatalf("delete a group a token points at: %v", err)
	}
	empty, _, err := app.CreateGroup(ctx, tenant.ID, site.ID, "Kosong", "dedicated", actor)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteGroup(ctx, tenant.ID, empty.ID, actor); err != nil {
		t.Fatalf("delete an empty group: %v", err)
	}
	if err := app.DeleteSite(ctx, tenant.ID, site2.ID, actor); err != nil {
		t.Fatalf("delete an empty site: %v", err)
	}

	// --- admins ----------------------------------------------------------------------------
	owner, err := app.CreateAdmin(ctx, tenant.ID, fmt.Sprintf("owner-%d@org.example", suffix), "Owner", "owner", "$argon2id$x", actor)
	if err != nil {
		t.Fatalf("create admin as runtime role: %v", err)
	}
	help, err := app.CreateAdmin(ctx, tenant.ID, fmt.Sprintf("help-%d@org.example", suffix), "Help", "helpdesk", "$argon2id$x", actor)
	if err != nil {
		t.Fatal(err)
	}
	admins, err := app.ListTenantAdmins(ctx, tenant.ID)
	if err != nil || len(admins) != 2 {
		t.Fatalf("list = %d, %v", len(admins), err)
	}
	if others, _ := app.ListTenantAdmins(ctx, other.ID); len(others) != 0 {
		t.Fatalf("another tenant sees %d admins", len(others))
	}
	demote, off := "admin", false
	if _, err := app.UpdateAdmin(ctx, tenant.ID, owner.ID, AdminChange{Role: &demote}, actor); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("demote the last owner: %v", err)
	}
	if _, err := app.UpdateAdmin(ctx, tenant.ID, owner.ID, AdminChange{Active: &off}, actor); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("deactivate the last owner: %v", err)
	}
	promote := "owner"
	if a, err := app.UpdateAdmin(ctx, tenant.ID, help.ID, AdminChange{Role: &promote}, actor); err != nil || a.Role != "owner" {
		t.Fatalf("promote = %+v, %v", a, err)
	}
	if a, err := app.UpdateAdmin(ctx, tenant.ID, owner.ID, AdminChange{Role: &demote}, actor); err != nil || a.Role != "admin" {
		t.Fatalf("demote with a second owner = %+v, %v", a, err)
	}
	if _, err := app.UpdateAdmin(ctx, other.ID, owner.ID, AdminChange{Active: &off}, actor); !errors.Is(err, ErrAdminNotFound) {
		t.Fatalf("another tenant edited the admin: %v", err)
	}

	// --- one-time reset link ---------------------------------------------------------------
	raw := sha256.Sum256([]byte(fmt.Sprintf("reset-%d", suffix)))
	if _, err := app.CreatePasswordReset(ctx, tenant.ID, owner.ID, raw[:], time.Now().Add(time.Hour), actor); err != nil {
		t.Fatalf("create reset: %v", err)
	}
	if _, err := app.UsePasswordReset(ctx, raw[:], "$argon2id$new", time.Now()); err != nil {
		t.Fatalf("use reset: %v", err)
	}
	var hash string
	_ = pMig.pool.QueryRow(ctx, "SELECT password_hash FROM admin_user WHERE id = $1", owner.ID).Scan(&hash)
	if hash != "$argon2id$new" {
		t.Fatalf("password not set: %s", hash)
	}
	if _, err := app.UsePasswordReset(ctx, raw[:], "$argon2id$again", time.Now()); !errors.Is(err, ErrResetInvalid) {
		t.Fatalf("a link used twice: %v", err)
	}
	expired := sha256.Sum256([]byte(fmt.Sprintf("expired-%d", suffix)))
	if _, err := app.CreatePasswordReset(ctx, tenant.ID, owner.ID, expired[:], time.Now().Add(time.Minute), actor); err != nil {
		t.Fatal(err)
	}
	if _, err := app.UsePasswordReset(ctx, expired[:], "$argon2id$late", time.Now().Add(2*time.Minute)); !errors.Is(err, ErrResetInvalid) {
		t.Fatalf("an expired link: %v", err)
	}
	if err := app.ResetAdminTwoFactor(ctx, tenant.ID, owner.ID, actor); err != nil {
		t.Fatalf("reset 2fa: %v", err)
	}
	var audits int
	_ = pMig.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action IN
		('site.create','site.update','site.delete','group.create','group.update','group.delete','admin.create','admin.update',
		 'admin.password_reset_link','admin.password_set','admin.totp_reset')`, tenant.ID).Scan(&audits)
	if audits < 15 {
		t.Fatalf("audit rows = %d", audits)
	}
}
