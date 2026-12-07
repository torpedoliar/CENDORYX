package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

// LicenseRecord is the installation's live license (ADR 0008 / ADR 0059). The payload jsonb
// was signature-verified before it was stored; the server never re-signs and the runtime
// role holds no INSERT/UPDATE on license tables, so a compromised process cannot forge entitlement.
type LicenseRecord struct {
	TenantID               string
	InstanceID             string
	FormatVersion          int
	KeyID                  string
	InstanceKeyFingerprint string
	Seats                  int
	Edition                string
	Term                   string
	IssuedAt               time.Time
	ExpiresAt              *time.Time
	MaintenanceUntil       *time.Time
	Payload                []byte // the verified canonical payload jsonb
	Signature              string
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

// ErrManagedLicenseInvalid is returned when instance_settings['license.signed_file'] exists
// but fails signature, keyring, or installation-identity verification.
var ErrManagedLicenseInvalid = errors.New("managed license failed verification")

// ManagedLicenseInvalidError wraps the underlying verification error while matching
// errors.Is(err, ErrManagedLicenseInvalid) and the underlying license sentinel error.
type ManagedLicenseInvalidError struct {
	Err error
}

func (e *ManagedLicenseInvalidError) Error() string {
	if e == nil || e.Err == nil {
		return ErrManagedLicenseInvalid.Error()
	}
	return fmt.Sprintf("%s: %v", ErrManagedLicenseInvalid, e.Err)
}

func (e *ManagedLicenseInvalidError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *ManagedLicenseInvalidError) Is(target error) bool {
	return target == ErrManagedLicenseInvalid
}

// LicenseReplacementFloor carries non-entitlement monotonicity metadata from the existing
// installed license so recovery/upgrade paths can enforce anti-rollback even when an old
// managed license fails signature or key verification against embedded authority keys.
type LicenseReplacementFloor struct {
	FormatVersion int
	IssuedAt      time.Time
	Parseable     bool
}

// SetManagedLicenseVerifier is called only during startup, before serving requests.
func (p *PG) SetManagedLicenseVerifier(verify func([]byte) (license.File, error)) {
	p.managedLicenseVerifier = verify
}

func (p *PG) managedLicense(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (*LicenseRecord, error) {
	if p.managedLicenseVerifier == nil {
		return nil, nil
	}
	var raw []byte
	err := db.QueryRow(ctx, `SELECT value FROM instance_settings WHERE key = 'license.signed_file'`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := p.managedLicenseVerifier(raw)
	if err != nil {
		return nil, &ManagedLicenseInvalidError{Err: err}
	}
	lp := f.License
	payload, err := json.Marshal(lp)
	if err != nil {
		return nil, err
	}
	return &LicenseRecord{InstanceID: lp.InstanceID, FormatVersion: lp.FormatVersion, KeyID: lp.KeyID, InstanceKeyFingerprint: lp.InstanceKeyFingerprint, Seats: lp.Seats, Edition: lp.Edition, Term: lp.Term, IssuedAt: lp.IssuedAt, ExpiresAt: lp.ExpiresAt, MaintenanceUntil: lp.MaintenanceUntil, Payload: payload, Signature: f.Signature}, nil
}

// GetLicenseReplacementFloor reads non-entitlement format_version and issued_at metadata
// from instance_settings['license.signed_file'] (falling back to instance_license) without
// trusting unverified claims as entitlement or requiring signature verification to succeed.
func (p *PG) GetLicenseReplacementFloor(ctx context.Context) (*LicenseReplacementFloor, error) {
	var raw []byte
	err := p.pool.QueryRow(ctx, `SELECT value FROM instance_settings WHERE key = 'license.signed_file'`).Scan(&raw)
	hasManaged := false
	if err == nil {
		hasManaged = true
		var f license.File
		if json.Unmarshal(raw, &f) == nil && !f.License.IssuedAt.IsZero() {
			fv := f.License.FormatVersion
			if fv == 0 && f.License.InstanceID != "" {
				fv = 1
			}
			return &LicenseReplacementFloor{
				FormatVersion: fv,
				IssuedAt:      f.License.IssuedAt,
				Parseable:     true,
			}, nil
		}
	} else if !errors.Is(err, pgxErrNoRows) {
		return nil, err
	}

	var fv int
	var issuedAt time.Time
	err = p.pool.QueryRow(ctx, `SELECT format_version, issued_at FROM instance_license WHERE singleton`).Scan(&fv, &issuedAt)
	if err == nil {
		return &LicenseReplacementFloor{
			FormatVersion: fv,
			IssuedAt:      issuedAt,
			Parseable:     true,
		}, nil
	}
	if errors.Is(err, pgxErrNoRows) {
		if hasManaged {
			return &LicenseReplacementFloor{Parseable: false}, nil
		}
		return nil, nil
	}
	return nil, err
}

// GetInstanceLicense prefers a verified dashboard license, then the legacy singleton (ADR 0059).
func (p *PG) GetInstanceLicense(ctx context.Context) (*LicenseRecord, error) {
	if rec, err := p.managedLicense(ctx, p.pool); rec != nil || err != nil {
		return rec, err
	}
	var r LicenseRecord
	var payload []byte
	err := p.pool.QueryRow(ctx, `SELECT instance_id::text, format_version, key_id, instance_key_fingerprint,
	       seats, edition, term, issued_at, expires_at, maintenance_until, license_payload, signature
	  FROM instance_license WHERE singleton`).
		Scan(&r.InstanceID, &r.FormatVersion, &r.KeyID, &r.InstanceKeyFingerprint,
			&r.Seats, &r.Edition, &r.Term, &r.IssuedAt, &r.ExpiresAt, &r.MaintenanceUntil, &payload, &r.Signature)
	if errors.Is(err, pgxErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read instance license: %w", err)
	}
	r.Payload = payload
	return &r, nil
}

// GetLicense returns the active installation license (or legacy per-tenant fallback).
func (p *PG) GetLicense(ctx context.Context, tenantID string) (*LicenseRecord, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	if rec, err := p.GetInstanceLicense(ctx); err != nil || rec != nil {
		if rec != nil {
			rec.TenantID = ids.Normalize(tenantID)
		}
		return rec, err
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
	r.FormatVersion = 1
	r.Payload = payload
	return &r, nil
}

// CountInstallationDevices returns the number of active (non-retired) devices across
// every tenant in the installation using a SECURITY DEFINER helper (ADR 0059).
func (p *PG) CountInstallationDevices(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, "SELECT public.cendoryx_installation_device_count()").Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count installation devices: %w", err)
	}
	return n, nil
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

// LicenseState assembles the dashboard view with installation-wide device seat usage.
func (p *PG) LicenseState(ctx context.Context, tenantID string) (LicenseState, error) {
	rec, err := p.GetLicense(ctx, tenantID)
	if err != nil || rec == nil {
		return LicenseState{}, err
	}
	n, err := p.CountInstallationDevices(ctx)
	if err != nil {
		return LicenseState{}, err
	}
	return LicenseState{Record: rec, DevicesUsed: n}, nil
}

// ActivateInstanceLicense stores the verified v1 or v2 installation license in the singleton
// instance_license table. Callers MUST verify the signature (and v2 identity binding) first;
// the runtime role holds only SELECT on instance_license.
func (p *PG) ActivateInstanceLicense(ctx context.Context, lp license.Payload, payload []byte, signature string, now time.Time) (LicenseRecord, error) {
	if lp.Seats < 1 || !license.Editions[lp.Edition] || !license.Terms[lp.Term] || !ids.IsUUID(lp.InstanceID) {
		return LicenseRecord{}, errors.New("refusing to store an invalid payload")
	}
	fmtVer := lp.FormatVersion
	if fmtVer == 0 {
		fmtVer = 1
	}
	var r LicenseRecord
	var storedPayload []byte
	err := p.pool.QueryRow(ctx, `INSERT INTO instance_license (
			singleton, instance_id, format_version, key_id, instance_key_fingerprint,
			seats, edition, term, issued_at, expires_at, maintenance_until,
			license_payload, signature, created_at, updated_at
		) VALUES (true, $1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $13)
		ON CONFLICT (singleton) DO UPDATE SET
			instance_id = EXCLUDED.instance_id,
			format_version = EXCLUDED.format_version,
			key_id = EXCLUDED.key_id,
			instance_key_fingerprint = EXCLUDED.instance_key_fingerprint,
			seats = EXCLUDED.seats,
			edition = EXCLUDED.edition,
			term = EXCLUDED.term,
			issued_at = EXCLUDED.issued_at,
			expires_at = EXCLUDED.expires_at,
			maintenance_until = EXCLUDED.maintenance_until,
			license_payload = EXCLUDED.license_payload,
			signature = EXCLUDED.signature,
			updated_at = EXCLUDED.updated_at
		RETURNING instance_id::text, format_version, key_id, instance_key_fingerprint,
			seats, edition, term, issued_at, expires_at, maintenance_until, license_payload, signature`,
		ids.Normalize(lp.InstanceID), fmtVer, lp.KeyID, lp.InstanceKeyFingerprint,
		lp.Seats, lp.Edition, lp.Term, lp.IssuedAt, lp.ExpiresAt, lp.MaintenanceUntil,
		payload, signature, now.UTC()).
		Scan(&r.InstanceID, &r.FormatVersion, &r.KeyID, &r.InstanceKeyFingerprint,
			&r.Seats, &r.Edition, &r.Term, &r.IssuedAt, &r.ExpiresAt, &r.MaintenanceUntil, &storedPayload, &r.Signature)
	if err != nil {
		return LicenseRecord{}, err
	}
	r.Payload = storedPayload
	return r, nil
}

// ActivateLicense stores the verified license into instance_license (keeping legacy callers working).
func (p *PG) ActivateLicense(ctx context.Context, tenantID string, lp license.Payload, payload []byte, signature string, now time.Time) (LicenseRecord, error) {
	r, err := p.ActivateInstanceLicense(ctx, lp, payload, signature, now)
	if err != nil {
		return LicenseRecord{}, err
	}
	r.TenantID = ids.Normalize(tenantID)
	return r, nil
}
