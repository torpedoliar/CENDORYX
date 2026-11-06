package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Partner auth + tenant listing (row 7). A partner is the cross-tenant parent; its only
// HTTP capability is to enumerate the tenants it provisions. Keys are minted by the
// privileged CLI and stored as a SHA-256 hash, never raw — mirroring the admin session
// token (migration 0002). This surface is read-only: a compromised key can see names, not
// mutate provisioning.
var ErrPartnerKeyUnknown = errors.New("partner key unknown")

// PartnerKeyHash derives the stored digest of a raw bearer key (256-bit -> SHA-256).
func PartnerKeyHash(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// MintPartnerKey issues a fresh 256-bit bearer key for the partner, storing only its hash,
// and returns the raw key once. Caller must be the privileged CLI — never reachable from
// the HTTP surface.
func (p *PG) MintPartnerKey(ctx context.Context, partnerID string, now time.Time) (string, error) {
	if !ids.IsUUID(partnerID) {
		return "", ErrPartnerNotFound
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("mint key: %w", err)
	}
	key := hex.EncodeToString(raw)
	if _, err := p.pool.Exec(ctx, `INSERT INTO partner_key (id, partner_id, key_hash, created_at)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3)`,
		ids.Normalize(partnerID), PartnerKeyHash(key), now); err != nil {
		return "", fmt.Errorf("store partner key: %w", err)
	}
	return key, nil
}

// PartnerForKey resolves a live key to its partner id. A revoked or unknown key is the same
// answer to the caller: ErrPartnerKeyUnknown. It runs on a raw read without any tenant
// context (partner_key is not RLS-secured by design).
func (p *PG) PartnerForKey(ctx context.Context, keyHash []byte, now time.Time) (string, error) {
	if len(keyHash) != 32 {
		return "", ErrPartnerKeyUnknown
	}
	var partnerID string
	var revoked *time.Time
	err := p.pool.QueryRow(ctx, `SELECT partner_id::text, revoked_at
		  FROM partner_key WHERE key_hash = $1`, keyHash).Scan(&partnerID, &revoked)
	if errors.Is(err, pgxErrNoRows) {
		return "", ErrPartnerKeyUnknown
	}
	if err != nil {
		return "", fmt.Errorf("resolve partner key: %w", err)
	}
	if revoked != nil && !revoked.After(now) {
		return "", ErrPartnerKeyUnknown
	}
	return partnerID, nil
}

// PartnerTenantView is exactly what an authenticated partner may see: itself and the
// tenants it provisions, oldest first.
type PartnerTenantView struct {
	PartnerID   string
	PartnerName string
	Tenants     []Tenant
}

// PartnerStore is the read-only capability the partner surface needs.
type PartnerStore interface {
	PartnerForKey(ctx context.Context, keyHash []byte, now time.Time) (string, error)
	ListPartnerTenants(ctx context.Context, partnerID string) (PartnerTenantView, error)
}

// withPartner runs fn under the partner context GUC so RLS exposes the partner row and only
// its tenants. The tenant GUC is deliberately left unset: an empty app.tenant_id matches no
// tenant-scoped row elsewhere, so a partner connection can never read operator data.
func (p *PG) withPartner(ctx context.Context, partnerID string, fn func(pgx.Tx) error) error {
	if !ids.IsUUID(partnerID) {
		return ErrPartnerNotFound
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.partner_id', $1, true)", ids.Normalize(partnerID)); err != nil {
		return fmt.Errorf("set partner context: %w", err)
	}
	return fn(tx)
}

// ListPartnerTenants returns the partner's own row and its tenants under the partner GUC.
func (p *PG) ListPartnerTenants(ctx context.Context, partnerID string) (PartnerTenantView, error) {
	var out PartnerTenantView
	err := p.withPartner(ctx, partnerID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT id::text, name FROM partner WHERE id = $1::uuid`,
			ids.Normalize(partnerID)).Scan(&out.PartnerID, &out.PartnerName); err != nil {
			if errors.Is(err, pgxErrNoRows) {
				return ErrPartnerNotFound
			}
			return fmt.Errorf("read partner: %w", err)
		}
		rows, err := tx.Query(ctx, `SELECT id::text, name FROM tenant WHERE partner_id = $1::uuid ORDER BY created_at, id`,
			ids.Normalize(partnerID))
		if err != nil {
			return fmt.Errorf("list partner tenants: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var t Tenant
			if err := rows.Scan(&t.ID, &t.Name); err != nil {
				return err
			}
			out.Tenants = append(out.Tenants, t)
		}
		return rows.Err()
	})
	if err != nil {
		return PartnerTenantView{}, err
	}
	return out, nil
}
