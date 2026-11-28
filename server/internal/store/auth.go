package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrAdminNotFound = errors.New("admin not found")
	// ErrTOTPAlreadyEnabled lets a conditional enrollment lose a race without overwriting.
	ErrTOTPAlreadyEnabled = errors.New("two-factor is already enabled")
	ErrSessionInvalid     = errors.New("session not found, expired or revoked")
)

// Admin is the credential record used only during sign-in.
type Admin struct {
	ID           string
	TenantID     string
	Email        string
	DisplayName  string
	PasswordHash string
	TOTPSecret   string
	Role         string
	Active       bool
	// InstanceAdmin may change the installation's own settings (migration 0041).
	InstanceAdmin bool
}

// Session is the resolved identity attached to an authenticated request.
type Session struct {
	AdminID     string
	TenantID    string
	Email       string
	DisplayName string
	Role        string
	ExpiresAt   time.Time
	// InstanceAdmin may change the installation's own settings (migration 0041).
	InstanceAdmin bool
}

// LoginThrottle is the failure state persisted for one sign-in address. The row is
// keyed by a digest and has no link to admin_user, so an address that does not exist
// carries the same state as one that does.
type LoginThrottle struct {
	Failures    int
	LockedUntil *time.Time // nil when no lock has ever been recorded
}

// LockedAt reports whether sign-in is still refused at now.
func (t LoginThrottle) LockedAt(now time.Time) bool {
	return t.LockedUntil != nil && now.Before(*t.LockedUntil)
}

// AuthStore is the narrow interface the HTTP layer needs for sign-in and sessions.
type AuthStore interface {
	FindAdminByEmail(ctx context.Context, email string) (Admin, error)
	CreateSession(ctx context.Context, tenantID, adminID string, tokenHash []byte, expiresAt time.Time) error
	LookupSession(ctx context.Context, tokenHash []byte) (Session, error)
	RevokeSession(ctx context.Context, tokenHash []byte) error
	LoginThrottleState(ctx context.Context, key []byte) (LoginThrottle, error)
	RecordLoginFailure(ctx context.Context, key []byte, now time.Time, window time.Duration) (LoginThrottle, error)
	LockLogin(ctx context.Context, key []byte, until time.Time) error
	ClearLoginFailures(ctx context.Context, key []byte) error
	// Self-service second-factor management (ADR 0051). Both revoke live sessions, so the
	// next sign-in is the first one that meets the new posture.
	EnableAdminTOTP(ctx context.Context, adminID, secret string, actor AuditActor) (int64, error)
	DisableAdminTOTP(ctx context.Context, adminID string, actor AuditActor) (int64, error)
}

// The comparison is exact: callers pass auth.NormalizeEmail(email) and migration 0004
// constrains stored addresses to that same lowercase ASCII form. Leaving the folding
// to the database as well would mean two implementations deciding one identity, and a
// locale-aware lower() could map one account to two throttle keys (ADR 0021).
// COALESCE maps a NULL secret (2FA off, ADR 0051) to the empty string: one sentinel for
// "no second factor" for everything above this query.
const findAdminSQL = `SELECT id::text, tenant_id::text, email, display_name, password_hash, COALESCE(totp_secret, ''), role, active, instance_admin
  FROM admin_user WHERE email = $1`

// FindAdminByEmail resolves an address the caller has already normalised with
// auth.NormalizeEmail. An unnormalised address matches nothing, which fails closed:
// no account can be reached through a spelling the throttle does not also see.
func (p *PG) FindAdminByEmail(ctx context.Context, email string) (Admin, error) {
	var a Admin
	err := p.pool.QueryRow(ctx, findAdminSQL, email).Scan(&a.ID, &a.TenantID, &a.Email, &a.DisplayName, &a.PasswordHash, &a.TOTPSecret, &a.Role, &a.Active, &a.InstanceAdmin)
	if errors.Is(err, pgxErrNoRows) {
		return Admin{}, ErrAdminNotFound
	}
	if err != nil {
		return Admin{}, fmt.Errorf("find admin: %w", err)
	}
	return a, nil
}

func (p *PG) CreateSession(ctx context.Context, tenantID, adminID string, tokenHash []byte, expiresAt time.Time) error {
	// Cheap housekeeping on the rare write path keeps both tables bounded without a
	// background job. It is deliberately fatal: a missing grant must break sign-in
	// here, where the integration test sees it, instead of silently disabling it.
	if _, err := p.pool.Exec(ctx, "DELETE FROM admin_session WHERE expires_at < now() - interval '7 days'"); err != nil {
		return fmt.Errorf("purge sessions: %w", err)
	}
	if _, err := p.pool.Exec(ctx, "DELETE FROM login_throttle WHERE last_failure_at < now() - interval '24 hours'"); err != nil {
		return fmt.Errorf("purge login throttle: %w", err)
	}
	_, err := p.pool.Exec(ctx, `INSERT INTO admin_session (id, tenant_id, admin_user_id, token_hash, expires_at)
  VALUES (gen_random_uuid(), $1, $2, $3, $4)`, tenantID, adminID, tokenHash, expiresAt)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (p *PG) LookupSession(ctx context.Context, tokenHash []byte) (Session, error) {
	var s Session
	err := p.pool.QueryRow(ctx, `SELECT u.id::text, u.tenant_id::text, u.email, u.display_name, u.role, s.expires_at, u.instance_admin
  FROM admin_session s JOIN admin_user u ON u.id = s.admin_user_id
 WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now() AND u.active`, tokenHash).Scan(&s.AdminID, &s.TenantID, &s.Email, &s.DisplayName, &s.Role, &s.ExpiresAt, &s.InstanceAdmin)
	if errors.Is(err, pgxErrNoRows) {
		return Session{}, ErrSessionInvalid
	}
	if err != nil {
		return Session{}, fmt.Errorf("lookup session: %w", err)
	}
	return s, nil
}

func (p *PG) RevokeSession(ctx context.Context, tokenHash []byte) error {
	_, err := p.pool.Exec(ctx, `UPDATE admin_session SET revoked_at = now() WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

func (p *PG) LoginThrottleState(ctx context.Context, key []byte) (LoginThrottle, error) {
	var t LoginThrottle
	err := p.pool.QueryRow(ctx, "SELECT failures, locked_until FROM login_throttle WHERE key = $1", key).Scan(&t.Failures, &t.LockedUntil)
	if errors.Is(err, pgxErrNoRows) {
		return LoginThrottle{}, nil
	}
	if err != nil {
		return LoginThrottle{}, fmt.Errorf("read login throttle: %w", err)
	}
	return t, nil
}

// recordLoginFailureSQL counts one failure atomically. A failure older than the
// window restarts the streak, so an occasional typo never accumulates into a lock.
// The returned count is exact even under concurrency; the lock itself is applied
// separately by LockLogin, which keeps the whole schedule in Go where it is testable
// without a database.
const recordLoginFailureSQL = `INSERT INTO login_throttle (key, failures, first_failure_at, last_failure_at)
VALUES ($1, 1, $3, $3)
ON CONFLICT (key) DO UPDATE SET
  failures = CASE WHEN login_throttle.first_failure_at <= $3 - make_interval(secs => $2)
                  THEN 1 ELSE login_throttle.failures + 1 END,
  first_failure_at = CASE WHEN login_throttle.first_failure_at <= $3 - make_interval(secs => $2)
                           THEN $3 ELSE login_throttle.first_failure_at END,
  last_failure_at = $3
RETURNING failures, locked_until`

func (p *PG) RecordLoginFailure(ctx context.Context, key []byte, now time.Time, window time.Duration) (LoginThrottle, error) {
	var t LoginThrottle
	err := p.pool.QueryRow(ctx, recordLoginFailureSQL, key, window.Seconds(), now).Scan(&t.Failures, &t.LockedUntil)
	if err != nil {
		return LoginThrottle{}, fmt.Errorf("record login failure: %w", err)
	}
	return t, nil
}

// LockLogin extends the lock for key. GREATEST means a concurrent attempt can never
// shorten a lock, and a row that vanished because the address signed in meanwhile
// simply stays unlocked.
func (p *PG) LockLogin(ctx context.Context, key []byte, until time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE login_throttle
   SET locked_until = GREATEST(COALESCE(locked_until, $2), $2)
 WHERE key = $1`, key, until)
	if err != nil {
		return fmt.Errorf("lock login: %w", err)
	}
	return nil
}

func (p *PG) ClearLoginFailures(ctx context.Context, key []byte) error {
	if _, err := p.pool.Exec(ctx, "DELETE FROM login_throttle WHERE key = $1", key); err != nil {
		return fmt.Errorf("clear login failures: %w", err)
	}
	return nil
}
