package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/jackc/pgx/v5/pgconn"
)

// Integration test: requires CENDORYX_TEST_DATABASE_URL pointing at a migrated database
// seeded with cmd/seed. Skipped otherwise so unit tests stay hermetic.
func TestListDevicesIsolatesTenants(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	page, err := p.ListDevices(ctx, tenantA, Filter{}, 2, "")
	if err != nil {
		t.Fatalf("list A: %v", err)
	}
	if len(page.Devices) != 2 || page.NextToken == "" {
		t.Fatalf("page A = %d devices, next=%q", len(page.Devices), page.NextToken)
	}
	for _, d := range page.Devices {
		if d.TenantID != tenantA {
			t.Fatalf("tenant leak: got %s", d.TenantID)
		}
		if d.ConnectionState == "" {
			t.Fatalf("connection state not derived")
		}
	}

	next, err := p.ListDevices(ctx, tenantA, Filter{}, 2, page.NextToken)
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(next.Devices) == 0 || next.Devices[0].ID == page.Devices[0].ID {
		t.Fatalf("pagination did not advance")
	}

	other, err := p.ListDevices(ctx, tenantB, Filter{}, 10, "")
	if err != nil {
		t.Fatalf("list B: %v", err)
	}
	if len(other.Devices) != 0 {
		t.Fatalf("tenant B saw %d devices from tenant A", len(other.Devices))
	}

	if _, err := p.ListDevices(ctx, tenantA, Filter{}, 10, "not-a-token"); err != ErrInvalidToken {
		t.Fatalf("bad token err = %v", err)
	}
	// An offset far beyond any real fleet is refused, not scanned: the API pages forward.
	if _, err := p.ListDevices(ctx, tenantA, Filter{}, 10, encodeToken(maxPageOffset+1)); err != ErrInvalidToken {
		t.Fatalf("over-cap token err = %v, want ErrInvalidToken", err)
	}
	if _, err := p.ListDevices(ctx, "short", Filter{}, 10, ""); err != ErrInvalidTenant {
		t.Fatalf("tenant validation err = %v", err)
	}
	// A malformed filter must be ignored, not turned into a SQL cast error.
	if _, err := p.ListDevices(ctx, tenantA, Filter{SiteID: "not-a-uuid"}, 10, ""); err != nil {
		t.Fatalf("malformed filter should be ignored, got %v", err)
	}

	// Verify ListDevices returns manufacturer and model when present on the device row.
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if migURL != "" {
		pMig, err := Open(ctx, migURL)
		if err != nil {
			t.Fatalf("open migrator: %v", err)
		}
		defer pMig.Close()
		devID := page.Devices[0].ID
		var prevMfr, prevModel *string
		_ = pMig.pool.QueryRow(ctx, "SELECT manufacturer, model FROM device WHERE id = $1", devID).Scan(&prevMfr, &prevModel)
		if _, err := pMig.pool.Exec(ctx, "UPDATE device SET manufacturer = 'Zebra Technologies', model = 'TC52' WHERE id = $1", devID); err != nil {
			t.Fatalf("set manufacturer/model: %v", err)
		}
		defer func() {
			_, _ = pMig.pool.Exec(ctx, "UPDATE device SET manufacturer = $2, model = $3 WHERE id = $1", devID, prevMfr, prevModel)
		}()
		checkPage, err := p.ListDevices(ctx, tenantA, Filter{}, 2, "")
		if err != nil {
			t.Fatalf("re-list A: %v", err)
		}
		var found *Device
		for i := range checkPage.Devices {
			if checkPage.Devices[i].ID == devID {
				found = &checkPage.Devices[i]
				break
			}
		}
		if found == nil || found.Manufacturer == nil || *found.Manufacturer != "Zebra Technologies" || found.Model == nil || *found.Model != "TC52" {
			t.Fatalf("ListDevices manufacturer/model = %+v", found)
		}
	}
}

// Covers the least-privilege grants: session housekeeping needs DELETE on admin_session,
// and a missing grant must fail this test rather than only production sign-in.
func TestSessionLifecycleWithLeastPrivilegeRole(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	admin, err := p.FindAdminByEmail(ctx, "owner@sinarlogam.example")
	if err != nil {
		t.Fatalf("find admin (run cmd/seed first): %v", err)
	}
	token, hash, err := auth.NewSessionToken()
	if err != nil || token == "" {
		t.Fatalf("token: %v", err)
	}
	expires := time.Now().Add(time.Hour)
	if err := p.CreateSession(ctx, admin.TenantID, admin.ID, hash, expires); err != nil {
		t.Fatalf("create session: %v", err)
	}

	sess, err := p.LookupSession(ctx, hash)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if sess.TenantID != admin.TenantID || sess.Role != "owner" {
		t.Fatalf("session = %+v", sess)
	}

	if err := p.RevokeSession(ctx, hash); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := p.LookupSession(ctx, hash); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("revoked session still valid: %v", err)
	}
	if _, err := p.LookupSession(ctx, auth.HashToken("not-a-real-token")); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("unknown token err = %v", err)
	}
}

// Covers the sign-in throttling grants and the SQL semantics the handler relies on:
// a missing row reads as "no failures", the streak restarts after the window, a lock
// only ever extends, and a successful sign-in removes the row. A missing grant on
// login_throttle must fail this test, not only production sign-in.
func TestLoginThrottleLifecycleWithLeastPrivilegeRole(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	// A unique address keeps the test repeatable without touching real accounts.
	key := auth.EmailKey(fmt.Sprintf("throttle-test-%d@example.com", time.Now().UnixNano()))
	defer func() { _ = p.ClearLoginFailures(context.Background(), key) }()

	state, err := p.LoginThrottleState(ctx, key)
	if err != nil || state.Failures != 0 || state.LockedUntil != nil {
		t.Fatalf("empty throttle = %+v, %v", state, err)
	}

	now := time.Now().UTC().Truncate(time.Millisecond)
	for i := 1; i <= 3; i++ {
		state, err = p.RecordLoginFailure(ctx, key, now, time.Hour)
		if err != nil || state.Failures != i {
			t.Fatalf("failure %d = %+v, %v", i, state, err)
		}
	}

	// The lock extends but never shortens, even when two attempts race.
	later := now.Add(2 * time.Minute)
	for _, until := range []time.Time{now.Add(time.Minute), later, now.Add(30 * time.Second)} {
		if err := p.LockLogin(ctx, key, until); err != nil {
			t.Fatalf("lock until %v: %v", until, err)
		}
	}
	state, err = p.LoginThrottleState(ctx, key)
	if err != nil {
		t.Fatalf("read throttle: %v", err)
	}
	if state.LockedUntil == nil || !state.LockedUntil.Equal(later) {
		t.Fatalf("locked until %v, want %v", state.LockedUntil, later)
	}

	// A failure after the window starts a new streak instead of ending in a lock.
	state, err = p.RecordLoginFailure(ctx, key, now.Add(2*time.Hour), time.Hour)
	if err != nil || state.Failures != 1 {
		t.Fatalf("failure after the window = %+v, %v", state, err)
	}

	if err := p.ClearLoginFailures(ctx, key); err != nil {
		t.Fatalf("clear: %v", err)
	}
	state, err = p.LoginThrottleState(ctx, key)
	if err != nil || state.Failures != 0 {
		t.Fatalf("throttle after clear = %+v, %v", state, err)
	}
}

// Migration 0004 makes the stored address the identity. Two layers are checked: the
// constraint exists and says what ADR 0021 claims (readable by the runtime role), and
// — when a migrator URL is supplied — writes that violate it are actually rejected with
// check_violation. Asserting "some error" would also pass on a permission error, which
// would prove nothing.
func TestAdminEmailConstraintIsEnforced(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	var definition string
	err = p.pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conname = 'admin_user_email_normalised'`).Scan(&definition)
	if err != nil {
		t.Fatalf("constraint definition (is migration 0004 applied?): %v", err)
	}
	for _, want := range []string{"email = lower(email)", "^[a-z0-9._%+-]+@[a-z0-9.-]+\\.[a-z]{2,}"} {
		if !strings.Contains(definition, want) {
			t.Fatalf("constraint does not contain %q: %s", want, definition)
		}
	}

	if _, err := p.FindAdminByEmail(ctx, "Owner@Sinarlogam.Example"); !errors.Is(err, ErrAdminNotFound) {
		t.Fatalf("lookup of an unnormalised address = %v, want ErrAdminNotFound", err)
	}
	admin, err := p.FindAdminByEmail(ctx, "owner@sinarlogam.example")
	if err != nil {
		t.Fatalf("lookup of the seeded address (run cmd/seed first): %v", err)
	}
	if admin.Email != "owner@sinarlogam.example" {
		t.Fatalf("email = %q", admin.Email)
	}

	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if migrator == "" {
		t.Skip("set CENDORYX_TEST_MIGRATOR_URL to prove the constraint rejects writes")
	}
	m, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer m.Close()
	const tenant = "00000000-0000-0000-0000-000000000011"
	for _, email := range []string{"Owner@Example.com", " owner@example.com", "josé@example.com", "owner@example"} {
		_, err := m.pool.Exec(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
			VALUES (gen_random_uuid(), $1, $2, 'probe', 'x', 'x', 'viewer')`, tenant, email)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "admin_user_email_normalised" {
			t.Fatalf("%q: err = %v, want check_violation on admin_user_email_normalised", email, err)
		}
	}
}

// CreateSession sweeps throttle rows nobody has touched for a day, and the sweep shares
// the sign-in write path — so a missing grant breaks sign-in. This pins the sweep and
// the fresh row that must survive it.
func TestSessionCreationPurgesStaleThrottleRows(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	admin, err := p.FindAdminByEmail(ctx, "owner@sinarlogam.example")
	if err != nil {
		t.Fatalf("find admin (run cmd/seed first): %v", err)
	}

	stamp := time.Now().UnixNano()
	stale := auth.EmailKey(fmt.Sprintf("stale-%d@example.com", stamp))
	fresh := auth.EmailKey(fmt.Sprintf("fresh-%d@example.com", stamp))
	if _, err := p.pool.Exec(ctx, `INSERT INTO login_throttle (key, failures, first_failure_at, last_failure_at)
		VALUES ($1, 1, now() - interval '30 hours', now() - interval '25 hours')`, stale); err != nil {
		t.Fatalf("seed stale row: %v", err)
	}
	if _, err := p.pool.Exec(ctx, `INSERT INTO login_throttle (key, failures, first_failure_at, last_failure_at)
		VALUES ($1, 1, now(), now())`, fresh); err != nil {
		t.Fatalf("seed fresh row: %v", err)
	}
	defer func() { _ = p.ClearLoginFailures(context.Background(), fresh) }()

	_, hash, err := auth.NewSessionToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if err := p.CreateSession(ctx, admin.TenantID, admin.ID, hash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	defer func() { _ = p.RevokeSession(context.Background(), hash) }()

	if state, err := p.LoginThrottleState(ctx, stale); err != nil || state.Failures != 0 {
		t.Fatalf("stale row survived the sweep: %+v, %v", state, err)
	}
	if state, err := p.LoginThrottleState(ctx, fresh); err != nil || state.Failures != 1 {
		t.Fatalf("fresh row was swept: %+v, %v", state, err)
	}
}

// The names behind device ids are tenant data too: row level security must keep tenant B
// from reading tenant A's sites and groups, and an unknown tenant must fail closed.
func TestTaxonomyIsTenantScoped(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"

	tenant, err := p.Tenant(ctx, tenantA)
	if err != nil || tenant.Name == "" || tenant.ID != tenantA {
		t.Fatalf("tenant = %+v, %v", tenant, err)
	}

	sites, err := p.ListSites(ctx, tenantA, 10, "")
	if err != nil || len(sites.Sites) == 0 {
		t.Fatalf("sites = %+v, %v", sites, err)
	}
	for _, s := range sites.Sites {
		if s.Name == "" || s.TimeZone == "" {
			t.Fatalf("site is missing fields: %+v", s)
		}
	}

	groups, err := p.ListGroups(ctx, tenantA, "", 10, "")
	if err != nil || len(groups.Groups) == 0 {
		t.Fatalf("groups = %+v, %v", groups, err)
	}
	oneSite := sites.Sites[0].ID
	filtered, err := p.ListGroups(ctx, tenantA, oneSite, 10, "")
	if err != nil {
		t.Fatalf("filtered groups: %v", err)
	}
	for _, g := range filtered.Groups {
		if g.SiteID != oneSite {
			t.Fatalf("site filter leaked group %s from site %s", g.ID, g.SiteID)
		}
	}

	otherSites, err := p.ListSites(ctx, tenantB, 10, "")
	if err != nil {
		t.Fatalf("tenant B sites: %v", err)
	}
	if len(otherSites.Sites) != 0 {
		t.Fatalf("tenant B saw %d sites from tenant A", len(otherSites.Sites))
	}
	otherGroups, err := p.ListGroups(ctx, tenantB, "", 10, "")
	if err != nil || len(otherGroups.Groups) != 0 {
		t.Fatalf("tenant B groups = %+v, %v", otherGroups, err)
	}

	if _, err := p.ListSites(ctx, "short", 10, ""); !errors.Is(err, ErrInvalidTenant) {
		t.Fatalf("malformed tenant err = %v", err)
	}
	if _, err := p.ListSites(ctx, tenantA, 10, "not-a-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("malformed token err = %v", err)
	}
	if _, err := p.Tenant(ctx, "00000000-0000-0000-0000-0000000000ff"); !errors.Is(err, ErrTenantNotFound) {
		t.Fatalf("unknown tenant err = %v, want ErrTenantNotFound", err)
	}
}

// Recovery runs as a privileged role, so it is exercised with the migrator URL. The test
// creates its own throwaway admin: touching the seeded one would change the credentials
// every other test and the browser checks rely on.
func TestAdminRecoveryHelpers(t *testing.T) {
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if migrator == "" {
		t.Skip("CENDORYX_TEST_MIGRATOR_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer p.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	email := fmt.Sprintf("recovery-%d@example.com", time.Now().UnixNano())
	oldHash, err := auth.HashPassword("old-password-123")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	var adminID string
	err = p.pool.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
		VALUES (gen_random_uuid(), $1, $2, 'Recovery Probe', $3, 'JBSWY3DPEHPK3PXP', 'viewer') RETURNING id::text`,
		tenant, email, oldHash).Scan(&adminID)
	if err != nil {
		t.Fatalf("insert throwaway admin: %v", err)
	}
	key := auth.EmailKey(email)
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("cendoryx-admin:test-%d", time.Now().UnixNano())}
	auditCount := func(action string) int {
		var n int
		if err := p.pool.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE action = $1 AND actor_identifier = $2", action, actor.Identifier).Scan(&n); err != nil {
			t.Fatalf("count audit %s: %v", action, err)
		}
		return n
	}
	defer func() {
		_ = p.ClearLoginFailures(context.Background(), key)
		_, _ = p.pool.Exec(context.Background(), "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
		_, _ = p.pool.Exec(context.Background(), "DELETE FROM admin_user WHERE id = $1", adminID)
	}()

	lockedOrDefault := func() *time.Time {
		admins, err := p.ListAdmins(ctx)
		if err != nil {
			t.Fatalf("list admins: %v", err)
		}
		for _, a := range admins {
			if a.Email == email {
				return a.LockedUntil
			}
		}
		t.Fatalf("throwaway admin missing from the listing")
		return nil
	}
	if got := lockedOrDefault(); got != nil {
		t.Fatalf("fresh admin reported locked until %v", got)
	}

	// A lock is visible in the listing, which is how an operator finds who to unlock.
	until := time.Now().Add(10 * time.Minute)
	if _, err := p.pool.Exec(ctx, `INSERT INTO login_throttle (key, failures, first_failure_at, last_failure_at, locked_until)
		VALUES ($1, 5, now(), now(), $2)`, key, until); err != nil {
		t.Fatalf("seed lock: %v", err)
	}
	if got := lockedOrDefault(); got == nil {
		t.Fatal("lock not shown in the listing")
	}

	cleared, err := p.UnlockAdmin(ctx, adminID, actor)
	if err != nil || !cleared {
		t.Fatalf("unlock: cleared=%v err=%v", cleared, err)
	}
	if got := auditCount("admin.unlock"); got != 1 {
		t.Fatalf("unlock audit rows = %d, want 1", got)
	}
	// A no-op unlock is not a transition and must not add a trace.
	if again, err := p.UnlockAdmin(ctx, adminID, actor); err != nil || again {
		t.Fatalf("second unlock: cleared=%v err=%v (want a clean no-op)", again, err)
	}
	if got := auditCount("admin.unlock"); got != 1 {
		t.Fatalf("unlock audit rows after no-op = %d, want still 1", got)
	}
	if got := lockedOrDefault(); got != nil {
		t.Fatalf("still locked after unlock: %v", got)
	}

	// Resetting a credential must revoke live sessions and change the credential.
	_, sessionHash, err := auth.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := p.CreateSession(ctx, tenant, adminID, sessionHash, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	newHash, err := auth.HashPassword("new-password-456")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	revoked, err := p.SetAdminPassword(ctx, adminID, newHash, actor)
	if err != nil || revoked != 1 {
		t.Fatalf("set password: revoked=%d err=%v", revoked, err)
	}
	if got := auditCount("admin.password_reset"); got != 1 {
		t.Fatalf("password reset audit rows = %d, want 1", got)
	}
	if _, err := p.LookupSession(ctx, sessionHash); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("session survived the reset: %v", err)
	}
	admin, err := p.FindAdminByEmail(ctx, email)
	if err != nil {
		t.Fatalf("find admin: %v", err)
	}
	if ok, _ := auth.VerifyPassword(admin.PasswordHash, "old-password-123"); ok {
		t.Fatal("old password still verifies")
	}
	if ok, _ := auth.VerifyPassword(admin.PasswordHash, "new-password-456"); !ok {
		t.Fatal("new password does not verify")
	}

	// Same for the second factor.
	_, sessionHash2, err := auth.NewSessionToken()
	if err != nil {
		t.Fatalf("session token: %v", err)
	}
	if err := p.CreateSession(ctx, tenant, adminID, sessionHash2, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create session: %v", err)
	}
	revoked, err = p.SetAdminTOTPSecret(ctx, adminID, "MFRGGZDFMZTWQ2LK", actor)
	if err != nil || revoked != 1 {
		t.Fatalf("set totp: revoked=%d err=%v", revoked, err)
	}
	if got := auditCount("admin.totp_reset"); got != 1 {
		t.Fatalf("totp reset audit rows = %d, want 1", got)
	}
	admin, err = p.FindAdminByEmail(ctx, email)
	if err != nil || admin.TOTPSecret != "MFRGGZDFMZTWQ2LK" {
		t.Fatalf("totp secret not replaced: %+v, %v", admin, err)
	}
	if _, err := p.LookupSession(ctx, sessionHash2); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("session survived the TOTP reset: %v", err)
	}
}
