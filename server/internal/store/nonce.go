package store

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// NonceTTL is how long an enrollment nonce stays valid (ADR 0032 §2).
const NonceTTL = 10 * time.Minute

// ErrEnrollmentNonce means the nonce is unknown, expired, already used, or belongs to
// another token. The endpoint answers one generic refusal so its state cannot be probed.
var ErrEnrollmentNonce = errors.New("enrollment nonce is invalid or expired")

// BeginEnrollmentNonce issues a single-use 32-byte nonce bound to the token's hash. The
// agent passes it to KeyGenParameterSpec.setAttestationChallenge, so the resulting
// attestation proves this key was created for this enrollment attempt.
func (p *PG) BeginEnrollmentNonce(ctx context.Context, rawToken string, now time.Time) (string, time.Time, error) {
	if rawToken == "" {
		return "", time.Time{}, ErrEnrollmentNotFound
	}
	tokenHash := HashEnrollmentToken(rawToken)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	nonceHash := HashEnrollmentToken(nonce)
	expiresAt := now.Add(NonceTTL)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.enrollment_token_hash', $1, true)", hex.EncodeToString(tokenHash)); err != nil {
		return "", time.Time{}, fmt.Errorf("set token context: %w", err)
	}
	// The token row is readable through the redeem-select policy; it names the tenant and
	// says whether the token may still be used at all.
	var tenantID, tokenID string
	var revokedAt, tokenExpiresAt *time.Time
	if err := tx.QueryRow(ctx, `SELECT tenant_id::text, id::text, revoked_at, expires_at FROM enrollment_token WHERE token_hash = $1`, tokenHash).
		Scan(&tenantID, &tokenID, &revokedAt, &tokenExpiresAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", time.Time{}, ErrEnrollmentNotFound
		}
		return "", time.Time{}, fmt.Errorf("read token: %w", err)
	}
	if revokedAt != nil {
		return "", time.Time{}, ErrEnrollmentRevoked
	}
	if tokenExpiresAt != nil && !now.Before(*tokenExpiresAt) {
		return "", time.Time{}, ErrEnrollmentExpired
	}
	if _, err := tx.Exec(ctx, `INSERT INTO enrollment_nonce (id, tenant_id, token_id, token_hash, nonce_hash, created_at, expires_at)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6)`,
		tenantID, tokenID, tokenHash, nonceHash, now, expiresAt); err != nil {
		return "", time.Time{}, fmt.Errorf("store nonce: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", time.Time{}, err
	}
	return nonce, expiresAt, nil
}

// ConsumeEnrollmentNonce marks one nonce used. It must belong to the same token and still
// be within its 10-minute window; a second call with the same nonce fails.
func (p *PG) ConsumeEnrollmentNonce(ctx context.Context, rawToken, rawNonce string, now time.Time) error {
	if rawToken == "" || rawNonce == "" {
		return ErrEnrollmentNonce
	}
	tokenHash := HashEnrollmentToken(rawToken)
	nonceHash := HashEnrollmentToken(rawNonce)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.enrollment_nonce_hash', $1, true)", hex.EncodeToString(nonceHash)); err != nil {
		return fmt.Errorf("set nonce context: %w", err)
	}
	tag, err := tx.Exec(ctx, `UPDATE enrollment_nonce SET used_at = $2
		 WHERE nonce_hash = $1 AND token_hash = $3 AND used_at IS NULL AND expires_at > $2`,
		nonceHash, now, tokenHash)
	if err != nil {
		return fmt.Errorf("consume nonce: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrEnrollmentNonce
	}
	return tx.Commit(ctx)
}

// DeviceNonceTTL is how long a renewal nonce stays valid (ADR 0032 §2/§3, ADR 0044
// follow-up): the same ten-minute single-use discipline as the enrollment nonce.
const DeviceNonceTTL = 10 * time.Minute

// ErrDeviceNonce means the renewal nonce is unknown, expired, already used, or belongs to
// another device. One generic refusal keeps its state unprovable.
var ErrDeviceNonce = errors.New("device nonce is invalid or expired")

// BeginDeviceNonce issues a single-use 32-byte nonce for an enrolled device (the caller is
// requireDevice, so the tenant/device pair is already authenticated by its certificate).
// The agent bakes it into the RENEWED key's attestation challenge.
func (p *PG) BeginDeviceNonce(ctx context.Context, tenantID, deviceID string, now time.Time) (string, time.Time, error) {
	if !ids.IsUUID(tenantID) {
		return "", time.Time{}, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return "", time.Time{}, ErrDeviceNotFound
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	expiresAt := now.Add(DeviceNonceTTL)
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO device_nonce (id, tenant_id, device_id, nonce_hash, created_at, expires_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5)`,
			ids.Normalize(tenantID), ids.Normalize(deviceID), HashEnrollmentToken(nonce), now, expiresAt)
		if err != nil {
			return fmt.Errorf("store device nonce: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return nonce, expiresAt, nil
}

// ConsumeDeviceNonce marks one device nonce used. It must belong to the same device and
// still be inside its window; a second call with the same nonce fails.
func (p *PG) ConsumeDeviceNonce(ctx context.Context, tenantID, deviceID, rawNonce string, now time.Time) error {
	if rawNonce == "" || !ids.IsUUID(deviceID) {
		return ErrDeviceNonce
	}
	nonceHash := HashEnrollmentToken(rawNonce)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.device_nonce_hash', $1, true)", hex.EncodeToString(nonceHash)); err != nil {
		return fmt.Errorf("set device nonce context: %w", err)
	}
	tag, err := tx.Exec(ctx, `UPDATE device_nonce SET used_at = $2
		 WHERE nonce_hash = $1 AND device_id = $3::uuid AND used_at IS NULL AND expires_at > $2`,
		nonceHash, now, ids.Normalize(deviceID))
	if err != nil {
		return fmt.Errorf("consume device nonce: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrDeviceNonce
	}
	return tx.Commit(ctx)
}
