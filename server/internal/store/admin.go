package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

// AdminSummary is one row of a recovery listing. It never carries a password hash or a
// TOTP secret, so the listing can be shown or pasted into a ticket without leaking them.
type AdminSummary struct {
	ID          string
	Email       string
	DisplayName string
	Role        string
	Active      bool
	LockedUntil *time.Time
}

// The throttle key is SHA-256 of the normalised address (ADR 0020). Stored addresses are
// already normalised and ASCII (ADR 0021), so the database can derive the same key and a
// listing can show who is currently locked without calling into Go.
const listAdminsSQL = `SELECT u.id::text, u.email, u.display_name, u.role, u.active, t.locked_until
  FROM admin_user u
  LEFT JOIN login_throttle t ON t.key = sha256(convert_to(u.email, 'UTF8'))
 ORDER BY u.email`

func (p *PG) ListAdmins(ctx context.Context) ([]AdminSummary, error) {
	rows, err := p.pool.Query(ctx, listAdminsSQL)
	if err != nil {
		return nil, fmt.Errorf("list admins: %w", err)
	}
	defer rows.Close()
	out := make([]AdminSummary, 0, 4)
	for rows.Next() {
		var a AdminSummary
		if err := rows.Scan(&a.ID, &a.Email, &a.DisplayName, &a.Role, &a.Active, &a.LockedUntil); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetAdminPassword replaces the password hash and revokes every live session in one
// transaction. A reset that left old sessions running would keep whoever held them
// inside under the very credential that is being replaced.
func (p *PG) SetAdminPassword(ctx context.Context, adminID, passwordHash string) (int64, error) {
	return p.resetAdminCredential(ctx, adminID, "password_hash", passwordHash)
}

// SetAdminTOTPSecret replaces the second factor and revokes sessions for the same reason.
func (p *PG) SetAdminTOTPSecret(ctx context.Context, adminID, secret string) (int64, error) {
	return p.resetAdminCredential(ctx, adminID, "totp_secret", secret)
}

// resetAdminCredential updates one credential column and revokes sessions atomically. The
// column name is chosen by the caller, never by input, so it cannot be injected.
func (p *PG) resetAdminCredential(ctx context.Context, adminID, column, value string) (int64, error) {
	if !ids.IsUUID(adminID) {
		return 0, ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, "UPDATE admin_user SET "+column+" = $2 WHERE id = $1", ids.Normalize(adminID), value)
	if err != nil {
		return 0, fmt.Errorf("update %s: %w", column, err)
	}
	if tag.RowsAffected() == 0 {
		return 0, ErrAdminNotFound
	}
	revoked, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1 AND revoked_at IS NULL", ids.Normalize(adminID))
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return revoked.RowsAffected(), nil
}
