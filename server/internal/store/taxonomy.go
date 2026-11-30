package store

import (
	"context"
	"fmt"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Tenant is the tenant the caller's session belongs to. Fase 0 has no seat or licence
// figures in the schema, so none are returned: the dashboard hides its sample quota
// instead of inventing one.
type Tenant struct {
	ID   string
	Name string
}

// Site is a physical location inside one tenant.
type Site struct {
	ID       string
	Name     string
	TimeZone string // IANA name; times are still stored as UTC instants
	// Optional circular geofence centre + radius in meters (T10): NULL until the operator draws the fence.
	Latitude  *float64
	Longitude *float64
	RadiusM   *int
}

// Group is a set of devices at one site that share a policy and an operating mode.
type Group struct {
	ID         string
	SiteID     string
	Name       string
	DeviceMode string
}

// SitePage and GroupPage carry one page plus an opaque token for the next one.
type SitePage struct {
	Sites     []Site
	NextToken string
}

type GroupPage struct {
	Groups    []Group
	NextToken string
}

// TaxonomyReader is the narrow read interface for the names behind device ids.
type TaxonomyReader interface {
	Tenant(ctx context.Context, tenantID string) (Tenant, error)
	ListSites(ctx context.Context, tenantID string, pageSize int, pageToken string) (SitePage, error)
	ListGroups(ctx context.Context, tenantID, siteID string, pageSize int, pageToken string) (GroupPage, error)
}

// withTenant runs fn inside a read-only transaction whose app.tenant_id is set, so row
// level security decides what is visible. Never pass a tenant id from the request: the
// HTTP layer takes it from the session.
func (p *PG) withTenant(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalidTenant
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", ids.Normalize(tenantID)); err != nil {
		return fmt.Errorf("set tenant context: %w", err)
	}
	return fn(tx)
}

func (p *PG) Tenant(ctx context.Context, tenantID string) (Tenant, error) {
	var t Tenant
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT id::text, name FROM tenant WHERE id = $1", ids.Normalize(tenantID)).Scan(&t.ID, &t.Name)
	})
	if err != nil {
		if err == pgxErrNoRows {
			return Tenant{}, ErrTenantNotFound
		}
		return Tenant{}, fmt.Errorf("read tenant: %w", err)
	}
	return t, nil
}

const listSitesSQL = `
SELECT id::text, name, time_zone, latitude, longitude, radius_m
  FROM site
 ORDER BY name, id
 LIMIT $1 OFFSET $2`

func (p *PG) ListSites(ctx context.Context, tenantID string, pageSize int, pageToken string) (SitePage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return SitePage{}, err
	}
	out := SitePage{Sites: make([]Site, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listSitesSQL, pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s Site
			if err := rows.Scan(&s.ID, &s.Name, &s.TimeZone, &s.Latitude, &s.Longitude, &s.RadiusM); err != nil {
				return err
			}
			out.Sites = append(out.Sites, s)
		}
		return rows.Err()
	})
	if err != nil {
		return SitePage{}, err
	}
	if len(out.Sites) > pageSize {
		out.Sites = out.Sites[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

const listGroupsSQL = `
SELECT id::text, site_id::text, name, device_mode
  FROM device_group
 WHERE ($1::text = '' OR site_id = NULLIF($1, '')::uuid)
 ORDER BY site_id, name, id
 LIMIT $2 OFFSET $3`

func (p *PG) ListGroups(ctx context.Context, tenantID, siteID string, pageSize int, pageToken string) (GroupPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return GroupPage{}, err
	}
	out := GroupPage{Groups: make([]Group, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listGroupsSQL, normalizeFilter(siteID), pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g Group
			if err := rows.Scan(&g.ID, &g.SiteID, &g.Name, &g.DeviceMode); err != nil {
				return err
			}
			out.Groups = append(out.Groups, g)
		}
		return rows.Err()
	})
	if err != nil {
		return GroupPage{}, err
	}
	if len(out.Groups) > pageSize {
		out.Groups = out.Groups[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}
