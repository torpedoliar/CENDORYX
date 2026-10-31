package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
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
	if _, err := p.ListDevices(ctx, "short", Filter{}, 10, ""); err != ErrInvalidTenant {
		t.Fatalf("tenant validation err = %v", err)
	}
	// A malformed filter must be ignored, not turned into a SQL cast error.
	if _, err := p.ListDevices(ctx, tenantA, Filter{SiteID: "not-a-uuid"}, 10, ""); err != nil {
		t.Fatalf("malformed filter should be ignored, got %v", err)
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

	state, err := p.LoginThrottle(ctx, key)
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
	state, err = p.LoginThrottle(ctx, key)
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
	state, err = p.LoginThrottle(ctx, key)
	if err != nil || state.Failures != 0 {
		t.Fatalf("throttle after clear = %+v, %v", state, err)
	}
}

// Migration 0004 makes the stored address the identity. A row that is not already
// lowercase ASCII must be rejected here rather than silently becoming unreachable at
// sign-in, and the lookup must then be exact.
func TestAdminEmailIsStoredNormalised(t *testing.T) {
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

	const tenant = "00000000-0000-0000-0000-000000000011"
	for _, email := range []string{"Owner@Example.com", " owner@example.com", "josé@example.com", "owner@example"} {
		_, err := p.pool.Exec(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
			VALUES (gen_random_uuid(), $1, $2, 'probe', 'x', 'x', 'viewer')`, tenant, email)
		if err == nil {
			t.Fatalf("database accepted the non-normalised address %q", email)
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
}
