package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrAdminNotFound  = errors.New("admin not found")
	ErrSessionInvalid = errors.New("session not found, expired or revoked")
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
}

// Session is the resolved identity attached to an authenticated request.
type Session struct {
	AdminID     string
	TenantID    string
	Email       string
	DisplayName string
	Role        string
	ExpiresAt   time.Time
}

// AuthStore is the narrow interface the HTTP layer needs for sign-in and sessions.
type AuthStore interface {
	FindAdminByEmail(ctx context.Context, email string) (Admin, error)
	CreateSession(ctx context.Context, tenantID, adminID string, tokenHash []byte, expiresAt time.Time) error
	LookupSession(ctx context.Context, tokenHash []byte) (Session, error)
	RevokeSession(ctx context.Context, tokenHash []byte) error
}

const findAdminSQL = `SELECT id::text, tenant_id::text, email, display_name, password_hash, totp_secret, role, active
  FROM admin_user WHERE lower(email) = lower($1)`

func (p *PG) FindAdminByEmail(ctx context.Context, email string) (Admin, error) {
	var a Admin
	err := p.pool.QueryRow(ctx, findAdminSQL, email).Scan(&a.ID, &a.TenantID, &a.Email, &a.DisplayName, &a.PasswordHash, &a.TOTPSecret, &a.Role, &a.Active)
	if errors.Is(err, pgxErrNoRows) {
		return Admin{}, ErrAdminNotFound
	}
	if err != nil {
		return Admin{}, fmt.Errorf("find admin: %w", err)
	}
	return a, nil
}

func (p *PG) CreateSession(ctx context.Context, tenantID, adminID string, tokenHash []byte, expiresAt time.Time) error {
	// Cheap housekeeping keeps the table bounded without a background job.
	if _, err := p.pool.Exec(ctx, "DELETE FROM admin_session WHERE expires_at < now() - interval '7 days'"); err != nil {
		return fmt.Errorf("purge sessions: %w", err)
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
	err := p.pool.QueryRow(ctx, `SELECT u.id::text, u.tenant_id::text, u.email, u.display_name, u.role, s.expires_at
  FROM admin_session s JOIN admin_user u ON u.id = s.admin_user_id
 WHERE s.token_hash = $1 AND s.revoked_at IS NULL AND s.expires_at > now() AND u.active`, tokenHash).Scan(&s.AdminID, &s.TenantID, &s.Email, &s.DisplayName, &s.Role, &s.ExpiresAt)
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
