package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

// Bootstrap is the audited privileged path that creates the first Partner/Tenant of an
// installation (open-questions B9). It lives on the CLI, not the HTTP surface: whoever can
// reach the database with a privileged role is the bootstrap channel, exactly like the
// admin recovery path (ADR 0023). A tenant creation is audited INTO the new tenant, so the
// trail starts with its own birth. A partner creation has no tenant to hang an audit row
// on (audit_event.tenant_id is NOT NULL) — the CLI invocation itself is the record.

var ErrPartnerNotFound = errors.New("partner not found")

type Partner struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

// CreatePartner mints a partner row. Used by cendoryx-admin; never reachable from HTTP.
func (p *PG) CreatePartner(ctx context.Context, name string, now time.Time) (Partner, error) {
	if len(name) == 0 || len(name) > 200 {
		return Partner{}, fmt.Errorf("partner name must be 1..200 characters")
	}
	var out Partner
	err := p.pool.QueryRow(ctx, `INSERT INTO partner (id, name, created_at) VALUES (gen_random_uuid(), $1, $2)
		RETURNING id::text, name, created_at`, name, now).Scan(&out.ID, &out.Name, &out.CreatedAt)
	if err != nil {
		return Partner{}, fmt.Errorf("create partner: %w", err)
	}
	return out, nil
}

// CreateTenant mints a tenant under a partner and writes the birth audit row inside the
// new tenant's own scope, so custody of "who ran the bootstrap" starts on day one.
func (p *PG) CreateTenant(ctx context.Context, partnerID, name string, actor AuditActor, now time.Time) (Partner, error) {
	if !ids.IsUUID(partnerID) {
		return Partner{}, ErrPartnerNotFound
	}
	if len(name) == 0 || len(name) > 200 {
		return Partner{}, fmt.Errorf("tenant name must be 1..200 characters")
	}
	var partnerName string
	if err := p.pool.QueryRow(ctx, "SELECT name FROM partner WHERE id = $1::uuid", ids.Normalize(partnerID)).Scan(&partnerName); err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return Partner{}, ErrPartnerNotFound
		}
		return Partner{}, fmt.Errorf("look up partner: %w", err)
	}
	var tenantID string
	if err := p.pool.QueryRow(ctx, "INSERT INTO tenant (id, partner_id, name, created_at) VALUES (gen_random_uuid(), $1::uuid, $2, $3) RETURNING id::text",
		ids.Normalize(partnerID), name, now).Scan(&tenantID); err != nil {
		return Partner{}, fmt.Errorf("create tenant: %w", err)
	}
	// The audit row lands in the new tenant's own trail; bootstrap runs as the privileged
	// role, so this insert does not depend on RLS context.
	if _, err := p.pool.Exec(ctx, `INSERT INTO audit_event (id, tenant_id, actor_type, actor_identifier, action, details, occurred_at)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3, 'tenant.create', $4::jsonb, $5)`,
		tenantID, actor.Kind, actor.Identifier, fmt.Sprintf(`{"name":%q,"partner_id":%q}`, name, partnerID), now); err != nil {
		return Partner{}, fmt.Errorf("audit tenant create: %w", err)
	}
	return Partner{ID: tenantID, Name: name, CreatedAt: now}, nil
}

// ListTenants returns a partner's tenants, oldest first.
func (p *PG) ListTenants(ctx context.Context, partnerID string) ([]Partner, error) {
	if !ids.IsUUID(partnerID) {
		return nil, ErrPartnerNotFound
	}
	rows, err := p.pool.Query(ctx, "SELECT id::text, name, created_at FROM tenant WHERE partner_id = $1::uuid ORDER BY created_at, id", ids.Normalize(partnerID))
	if err != nil {
		return nil, fmt.Errorf("list tenants: %w", err)
	}
	defer rows.Close()
	out := []Partner{}
	for rows.Next() {
		var r Partner
		if err := rows.Scan(&r.ID, &r.Name, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
