package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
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

// SetAdminPassword replaces the password hash, revokes every live session and records the
// change in the audit log, all in one transaction. A reset that left old sessions running
// would keep whoever held them inside under the very credential being replaced.
func (p *PG) SetAdminPassword(ctx context.Context, adminID, passwordHash string, actor AuditActor) (int64, error) {
	return p.resetAdminCredential(ctx, adminID, "password_hash", passwordHash, "admin.password_reset", actor)
}

// SetAdminTOTPSecret replaces the second factor and revokes sessions for the same reason.
func (p *PG) SetAdminTOTPSecret(ctx context.Context, adminID, secret string, actor AuditActor) (int64, error) {
	return p.resetAdminCredential(ctx, adminID, "totp_secret", secret, "admin.totp_reset", actor)
}

// EnableAdminTOTP stores a freshly verified secret (ADR 0051) and revokes live sessions,
// so the next sign-in is the first one that demands the new factor. It only enrolls an
// account that still has no factor: two concurrent confirms (two tabs, two sessions with
// the same password) must not overwrite each other's secret between a read and a write.
func (p *PG) EnableAdminTOTP(ctx context.Context, adminID, secret string, actor AuditActor) (int64, error) {
	return p.enableAdminTOTPIfUnset(ctx, adminID, secret, actor)
}

// DisableAdminTOTP clears the second factor (NULL, not the empty string) and revokes live
// sessions: the session that switched the factor off must not outlive that decision.
func (p *PG) DisableAdminTOTP(ctx context.Context, adminID string, actor AuditActor) (int64, error) {
	if !ids.IsUUID(adminID) {
		return 0, ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tenantID, email string
	err = tx.QueryRow(ctx, "UPDATE admin_user SET totp_secret = NULL WHERE id = $1 RETURNING tenant_id::text, email", ids.Normalize(adminID)).Scan(&tenantID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrAdminNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("clear totp: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return 0, fmt.Errorf("set tenant context: %w", err)
	}
	revoked, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1 AND revoked_at IS NULL", ids.Normalize(adminID))
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	details := map[string]string{
		"target_admin_id":  ids.Normalize(adminID),
		"target_email":     email,
		"sessions_revoked": strconv.FormatInt(revoked.RowsAffected(), 10),
	}
	if err := recordAudit(ctx, tx, tenantID, nil, actor, "admin.totp_disabled", details); err != nil {
		return 0, fmt.Errorf("record audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return revoked.RowsAffected(), nil
}

// resetAdminCredential updates one credential column, revokes sessions and writes the audit
// row atomically. The column name is chosen by the caller, never by input, so it cannot be
// injected.
// enableAdminTOTPIfUnset is the compare-and-swap form: the UPDATE carries the "no factor
// yet" predicate, so the loser of a race gets ErrTOTPAlreadyEnabled instead of a write.
func (p *PG) enableAdminTOTPIfUnset(ctx context.Context, adminID, secret string, actor AuditActor) (int64, error) {
	if !ids.IsUUID(adminID) {
		return 0, ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var tenantID, email string
	err = tx.QueryRow(ctx, `UPDATE admin_user SET totp_secret = $2
		WHERE id = $1 AND (totp_secret IS NULL OR totp_secret = '')
		RETURNING tenant_id::text, email`, ids.Normalize(adminID), secret).Scan(&tenantID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the account vanished or it is already enrolled; distinguish for the caller.
		var exists bool
		if qerr := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM admin_user WHERE id = $1)", ids.Normalize(adminID)).Scan(&exists); qerr == nil && exists {
			return 0, ErrTOTPAlreadyEnabled
		}
		return 0, ErrAdminNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("enable totp: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return 0, fmt.Errorf("set tenant context: %w", err)
	}
	revoked, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1 AND revoked_at IS NULL", ids.Normalize(adminID))
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO audit_event (tenant_id, actor_type, actor_id, actor_label, action, target_type, target_id, details)
		VALUES ($1, 'admin', $2, $3, 'admin.totp_enabled', 'admin', $2, $4)`,
		tenantID, ids.Normalize(adminID), actor.Identifier,
		[]byte(`{"target_email":"`+email+`"}`)); err != nil {
		return 0, fmt.Errorf("audit totp enabled: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return revoked.RowsAffected(), nil
}

func (p *PG) resetAdminCredential(ctx context.Context, adminID, column, value, action string, actor AuditActor) (int64, error) {
	if !ids.IsUUID(adminID) {
		return 0, ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// RETURNING gives the tenant and address the audit row needs, without a second read.
	var tenantID, email string
	err = tx.QueryRow(ctx, "UPDATE admin_user SET "+column+" = $2 WHERE id = $1 RETURNING tenant_id::text, email", ids.Normalize(adminID), value).Scan(&tenantID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrAdminNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("update %s: %w", column, err)
	}
	// audit_event is FORCE row-level security, so even the privileged role must declare the
	// tenant before appending.
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return 0, fmt.Errorf("set tenant context: %w", err)
	}
	revoked, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1 AND revoked_at IS NULL", ids.Normalize(adminID))
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	details := map[string]string{
		"target_admin_id":  ids.Normalize(adminID),
		"target_email":     email,
		"sessions_revoked": strconv.FormatInt(revoked.RowsAffected(), 10),
	}
	if err := recordAudit(ctx, tx, tenantID, nil, actor, action, details); err != nil {
		return 0, fmt.Errorf("record audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return revoked.RowsAffected(), nil
}

// UnlockAdmin clears the sign-in throttle for one admin and records who did it. The
// privileged path behind cmd/admin uses this; ClearLoginFailures stays for the server's own
// successful sign-in, which is not an administrative action. A no-op unlock writes no audit
// row, matching the "transitions only" rule (ADR 0025).
func (p *PG) UnlockAdmin(ctx context.Context, adminID string, actor AuditActor) (bool, error) {
	if !ids.IsUUID(adminID) {
		return false, ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var tenantID, email string
	err = tx.QueryRow(ctx, "SELECT tenant_id::text, email FROM admin_user WHERE id = $1", ids.Normalize(adminID)).Scan(&tenantID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrAdminNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read admin: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return false, fmt.Errorf("set tenant context: %w", err)
	}
	tag, err := tx.Exec(ctx, "DELETE FROM login_throttle WHERE key = sha256(convert_to($1, 'UTF8'))", email)
	if err != nil {
		return false, fmt.Errorf("clear throttle: %w", err)
	}
	cleared := tag.RowsAffected() > 0
	if cleared {
		details := map[string]string{"target_admin_id": ids.Normalize(adminID), "target_email": email}
		if err := recordAudit(ctx, tx, tenantID, nil, actor, "admin.unlock", details); err != nil {
			return false, fmt.Errorf("record audit: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return cleared, nil
}
