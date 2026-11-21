package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

// LicenseRecord is the tenant's one live license (ADR 0008). The payload jsonb was
// signature-verified before it was stored; the server never re-signs and the runtime role
// holds no UPDATE on this table, so a compromised process cannot forge entitlement.
type LicenseRecord struct {
	TenantID         string
	InstanceID       string
	Seats            int
	Edition          string
	Term             string
	IssuedAt         time.Time
	ExpiresAt        *time.Time
	MaintenanceUntil *time.Time
	Payload          []byte // the verified canonical payload jsonb
	Signature        string
}

// LicenseState is what the dashboard's license card shows (roadmap Fase 3): entitlement
// plus how much of it the tenant already uses.
type LicenseState struct {
	Record      *LicenseRecord
	DevicesUsed int
}

// LicenseStore reads licensing state and performs seat counting. Activation is a CLI path
// under a privileged role; the runtime role can read but never write entitlement.
type LicenseStore interface {
	GetLicense(ctx context.Context, tenantID string) (*LicenseRecord, error)
	CountTenantDevices(ctx context.Context, tenantID string) (int, error)
	LicenseState(ctx context.Context, tenantID string) (LicenseState, error)
}

func (p *PG) GetLicense(ctx context.Context, tenantID string) (*LicenseRecord, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	var r LicenseRecord
	var payload []byte
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT tenant_id::text, instance_id::text, seats, edition, term, issued_at,
		       expires_at, maintenance_until, license_payload, signature
		  FROM license WHERE tenant_id = $1::uuid`, ids.Normalize(tenantID)).
			Scan(&r.TenantID, &r.InstanceID, &r.Seats, &r.Edition, &r.Term, &r.IssuedAt,
				&r.ExpiresAt, &r.MaintenanceUntil, &payload, &r.Signature)
	})
	if errors.Is(err, pgxErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read license: %w", err)
	}
	r.Payload = payload
	return &r, nil
}

func (p *PG) CountTenantDevices(ctx context.Context, tenantID string) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	var n int
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM device WHERE tenant_id = $1::uuid AND retired_at IS NULL", ids.Normalize(tenantID)).Scan(&n)
	})
	return n, err
}

// LicenseState assembles the dashboard view.
func (p *PG) LicenseState(ctx context.Context, tenantID string) (LicenseState, error) {
	rec, err := p.GetLicense(ctx, tenantID)
	if err != nil || rec == nil {
		return LicenseState{}, err
	}
	n, err := p.CountTenantDevices(ctx, tenantID)
	if err != nil {
		return LicenseState{}, err
	}
	return LicenseState{Record: rec, DevicesUsed: n}, nil
}

// ActivateLicense stores the verified license for a tenant, replacing any previous one.
// The caller MUST have verified the signature (the CLI does, against the configured public
// key); this function is deliberately not reachable from the HTTP surface. The payload is
// stored verbatim so the row can always be re-audited against its signature.
func (p *PG) ActivateLicense(ctx context.Context, tenantID string, lp license.Payload, payload []byte, signature string, now time.Time) (LicenseRecord, error) {
	if lp.Seats < 1 || !license.Editions[lp.Edition] || !license.Terms[lp.Term] {
		return LicenseRecord{}, fmt.Errorf("refusing to store an invalid payload")
	}
	var r LicenseRecord
	if err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO license (tenant_id, instance_id, seats, edition, term, issued_at, expires_at, maintenance_until, license_payload, signature, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11)
			ON CONFLICT (tenant_id) DO UPDATE SET instance_id = EXCLUDED.instance_id, seats = EXCLUDED.seats,
			    edition = EXCLUDED.edition, term = EXCLUDED.term, issued_at = EXCLUDED.issued_at,
			    expires_at = EXCLUDED.expires_at, maintenance_until = EXCLUDED.maintenance_until,
			    license_payload = EXCLUDED.license_payload, signature = EXCLUDED.signature, created_at = EXCLUDED.created_at
			RETURNING tenant_id::text, instance_id::text, seats, edition, term, issued_at, expires_at, maintenance_until, license_payload, signature`,
			ids.Normalize(tenantID), ids.Normalize(lp.InstanceID), lp.Seats, lp.Edition, lp.Term, lp.IssuedAt,
			lp.ExpiresAt, lp.MaintenanceUntil, payload, signature, now).
			Scan(&r.TenantID, &r.InstanceID, &r.Seats, &r.Edition, &r.Term, &r.IssuedAt,
				&r.ExpiresAt, &r.MaintenanceUntil, &r.Payload, &r.Signature)
	}); err != nil {
		return LicenseRecord{}, err
	}
	return r, nil
}
