package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// DeviceCertificate is the persisted shape of a freshly issued mTLS client certificate
// (ADR 0032 §3, ADR 0043). CertDER is the raw DER; the fingerprint written to
// device_credential.secret_hash is SHA-256(CertDER).
type DeviceCertificate struct {
	CertDER          []byte
	SerialHex        string
	NotBefore        time.Time
	NotAfter         time.Time
	PublicKeySHA     []byte // SHA-256 SPKI, nullable
	KeySecurityLevel string // software|trusted_environment|strong_box, nullable
	Attestation      string // JSON object, nullable
}

// IssueDeviceCertificate makes the new certificate the device's only live credential: it
// revokes whatever was live (bearer or a previous cert) and inserts the cert in one
// transaction. The store itself does no cryptography — the caller signed and handed over
// the DER; it only fingerprints and persists, so the RLS/narrow-lookup invariants are
// untouched.
func (p *PG) IssueDeviceCertificate(ctx context.Context, tenantID, deviceID string, cert DeviceCertificate, now time.Time) error {
	if !ids.IsUUID(deviceID) {
		return ErrDeviceNotFound
	}
	if len(cert.CertDER) == 0 || cert.NotAfter.IsZero() {
		return errors.New("certificate DER and validity are required")
	}
	fp := sha256.Sum256(cert.CertDER)
	tn, did := ids.Normalize(tenantID), ids.Normalize(deviceID)
	return p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE device_credential SET revoked_at = $2 WHERE device_id = $1 AND revoked_at IS NULL", did, now); err != nil {
			return fmt.Errorf("revoke previous credential: %w", err)
		}
		var serial, level, attestation *string
		if cert.SerialHex != "" {
			serial = &cert.SerialHex
		}
		if cert.KeySecurityLevel != "" {
			level = &cert.KeySecurityLevel
		}
		if cert.Attestation != "" {
			attestation = &cert.Attestation
		}
		var pubSHA []byte
		if len(cert.PublicKeySHA) > 0 {
			pubSHA = cert.PublicKeySHA
		}
		var notBefore *time.Time
		if !cert.NotBefore.IsZero() {
			notBefore = &cert.NotBefore
		}
		_, err := tx.Exec(ctx, `INSERT INTO device_credential
			  (id, tenant_id, device_id, kind, secret_hash, created_at, expires_at,
			   serial_number_hex, public_key_sha256, not_before, not_after,
			   key_security_level, attestation)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'mtls-cert', $3, $4, $5,
			        $6, $7, $8, $9, $10, $11::jsonb)`,
			tn, did, fp[:], now, cert.NotAfter,
			serial, pubSHA, notBefore, cert.NotAfter, level, attestation)
		if err != nil {
			return fmt.Errorf("store certificate: %w", err)
		}
		return nil
	})
}

// CredentialSoonDays is when a certificate counts as expiring soon. Certificates live 30
// days and the agents renew with 7 (Windows) to 10 (Android) days left, so anything closer
// than this has missed its automatic renewal.
const CredentialSoonDays = 7

// CredentialExpiry summarises the tenant's live mTLS credentials for the dashboard's
// certificate health card (ADR 0045 follow-up): how many are live, how many expire within
// CredentialSoonDays, and how many are already past notAfter (a misconfiguration or a stopped
// renewal path — it should be zero).
type CredentialExpiry struct {
	Live         int
	ExpiringSoon int
	Expired      int
}

// CredentialExpirySummary computes the counts in one tenant-scoped query.
func (p *PG) CredentialExpirySummary(ctx context.Context, tenantID string) (CredentialExpiry, error) {
	if !ids.IsUUID(tenantID) {
		return CredentialExpiry{}, ErrInvalidTenant
	}
	var out CredentialExpiry
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT
		       count(*) FILTER (WHERE revoked_at IS NULL),
		       count(*) FILTER (WHERE revoked_at IS NULL AND not_after IS NOT NULL
		                         AND not_after > now() AND not_after <= now() + make_interval(days => $1)),
		       count(*) FILTER (WHERE revoked_at IS NULL AND not_after IS NOT NULL AND not_after <= now())
		  FROM device_credential WHERE kind = 'mtls-cert'
		   -- a device under release keeps a certificate that is deliberately not renewed
		   AND NOT EXISTS (SELECT 1 FROM device d WHERE d.id = device_credential.device_id AND d.retired_at IS NOT NULL)`, CredentialSoonDays).Scan(&out.Live, &out.ExpiringSoon, &out.Expired)
	})
	if err != nil {
		return CredentialExpiry{}, err
	}
	return out, nil
}
