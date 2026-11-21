package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// First-run setup (pilot plan Task 5, migration 0043).
var (
	// ErrSetupComplete means an admin exists: setup is closed for good.
	ErrSetupComplete = errors.New("setup is already complete")
	// ErrSetupCode is a wrong or superseded setup code.
	ErrSetupCode = errors.New("setup code is not valid")
)

// SetupInput is what the wizard creates. PasswordHash comes from auth.HashPassword;
// TOTPSecret is empty when two-factor stays off.
type SetupInput struct {
	Organization string
	SiteName     string
	TimeZone     string
	GroupName    string
	DeviceMode   string
	AdminEmail   string
	AdminName    string
	PasswordHash string
	TOTPSecret   string
}

// SetupResult names the rows the wizard created.
type SetupResult struct {
	TenantID, SiteID, GroupID, AdminID string
}

// SetupPending reports whether the installation still needs its first admin.
func (p *PG) SetupPending(ctx context.Context) (bool, error) {
	var pending bool
	err := p.pool.QueryRow(ctx, `SELECT NOT EXISTS (SELECT 1 FROM setup_state WHERE completed_at IS NOT NULL)
		AND NOT EXISTS (SELECT 1 FROM admin_user)`).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("read setup state: %w", err)
	}
	return pending, nil
}

// BeginSetupCode stores the hash of a freshly printed setup code, replacing any earlier
// one. It never reopens a completed setup.
func (p *PG) BeginSetupCode(ctx context.Context, codeHash []byte, now time.Time) error {
	if len(codeHash) != 32 {
		return errors.New("setup code hash must be a SHA-256 digest")
	}
	tag, err := p.pool.Exec(ctx, `INSERT INTO setup_state (singleton, code_hash, code_created_at) VALUES (true, $1, $2)
		ON CONFLICT (singleton) DO UPDATE SET code_hash = EXCLUDED.code_hash, code_created_at = EXCLUDED.code_created_at
		WHERE setup_state.completed_at IS NULL`, codeHash, now)
	if err != nil {
		return fmt.Errorf("store setup code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrSetupComplete
	}
	return nil
}

// CheckSetupCode tells the wizard whether a code is the current one, without spending it.
func (p *PG) CheckSetupCode(ctx context.Context, codeHash []byte) (bool, error) {
	var ok bool
	err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM setup_state
		WHERE completed_at IS NULL AND code_hash IS NOT NULL AND code_hash = $1)`, codeHash).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check setup code: %w", err)
	}
	return ok, nil
}

// CompleteSetup creates the organization, first site, group and owner in one transaction
// through cendoryx_complete_setup (SECURITY DEFINER) and closes setup.
func (p *PG) CompleteSetup(ctx context.Context, codeHash []byte, in SetupInput) (SetupResult, error) {
	var out SetupResult
	err := p.pool.QueryRow(ctx, `SELECT tenant_id::text, site_id::text, group_id::text, admin_id::text
		FROM cendoryx_complete_setup($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		codeHash, in.Organization, in.SiteName, in.TimeZone, in.GroupName, in.DeviceMode,
		in.AdminEmail, in.AdminName, in.PasswordHash, in.TOTPSecret).Scan(&out.TenantID, &out.SiteID, &out.GroupID, &out.AdminID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "CX001":
			return SetupResult{}, ErrSetupComplete
		case "CX002":
			return SetupResult{}, ErrSetupCode
		case "23514":
			return SetupResult{}, fmt.Errorf("value rejected by %s", pgErr.ConstraintName)
		}
	}
	if err != nil {
		return SetupResult{}, fmt.Errorf("complete setup: %w", err)
	}
	return out, nil
}
