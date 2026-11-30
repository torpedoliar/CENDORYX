package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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

// Bootstrapped is one row the bootstrap CLI created.
type Bootstrapped struct {
	ID   string
	Name string
}

// ErrBootstrapDuplicate means a row with that name (or address) already exists in scope.
var ErrBootstrapDuplicate = errors.New("already exists")

// AdminRoles are the roles admin_user accepts (migration 0002).
var AdminRoles = []string{"owner", "admin", "operator_manager", "helpdesk", "viewer"}

// DeviceModes are the custody modes a group accepts (ADR 0009).
var DeviceModes = []string{"dedicated", "shared_login", "shared_anonymous"}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func validBootstrapName(name string) error {
	if n := len(strings.TrimSpace(name)); n == 0 || n > 200 {
		return fmt.Errorf("name must be 1..200 characters")
	}
	return nil
}

// bootstrapTx runs fn with the tenant context set, so RLS-scoped inserts and the audit row
// land in that tenant whichever role the CLI connects with. A unique violation reads as
// ErrBootstrapDuplicate, a foreign-key or check violation as a validation error.
func (p *PG) bootstrapTx(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalidTenant
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", ids.Normalize(tenantID)); err != nil {
		return fmt.Errorf("set tenant context: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM tenant WHERE id = $1::uuid)", ids.Normalize(tenantID)).Scan(&exists); err != nil {
		return fmt.Errorf("look up tenant: %w", err)
	}
	if !exists {
		return ErrInvalidTenant
	}
	if err := fn(tx); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23505":
				return ErrBootstrapDuplicate
			case "23503":
				return fmt.Errorf("referenced row does not exist in this tenant (%s)", pgErr.ConstraintName)
			case "23514":
				return fmt.Errorf("value rejected by %s", pgErr.ConstraintName)
			}
		}
		return err
	}
	return tx.Commit(ctx)
}

// SiteGeofence is a site's circular geofence (migration 0032): center coordinates plus radius
// in meters, matching the database CHECK bounds (10m..100km).
type SiteGeofence struct {
	Latitude  float64
	Longitude float64
	RadiusM   int
}

const (
	minGeofenceRadiusM = 10
	maxGeofenceRadiusM = 100000
)

// ValidSiteGeofence checks WGS-84 bounds and the radius range enforced by migration 0032.
func ValidSiteGeofence(g SiteGeofence) error {
	if math.IsNaN(g.Latitude) || math.IsInf(g.Latitude, 0) || g.Latitude < -90 || g.Latitude > 90 {
		return fmt.Errorf("latitude must be between -90 and 90")
	}
	if math.IsNaN(g.Longitude) || math.IsInf(g.Longitude, 0) || g.Longitude < -180 || g.Longitude > 180 {
		return fmt.Errorf("longitude must be between -180 and 180")
	}
	if g.RadiusM < minGeofenceRadiusM || g.RadiusM > maxGeofenceRadiusM {
		return fmt.Errorf("radius_m must be between %d and %d", minGeofenceRadiusM, maxGeofenceRadiusM)
	}
	return nil
}

func appendGeofenceAudit(details map[string]string, fence *SiteGeofence) {
	if fence == nil {
		return
	}
	details["latitude"] = strconv.FormatFloat(fence.Latitude, 'f', -1, 64)
	details["longitude"] = strconv.FormatFloat(fence.Longitude, 'f', -1, 64)
	details["radius_m"] = strconv.Itoa(fence.RadiusM)
}

// CreateSite adds a site (a plant or warehouse) to a tenant. The time zone must be an IANA
// name: usage reports bucket shifts by the site's local day.
func (p *PG) CreateSite(ctx context.Context, tenantID, name, timeZone string, actor AuditActor) (Bootstrapped, error) {
	site, err := p.CreateSiteWithGeofence(ctx, tenantID, name, timeZone, nil, actor)
	if err != nil {
		return Bootstrapped{}, err
	}
	return Bootstrapped{ID: site.ID, Name: site.Name}, nil
}

// CreateSiteWithGeofence adds a site with an optional circular geofence.
func (p *PG) CreateSiteWithGeofence(ctx context.Context, tenantID, name, timeZone string, fence *SiteGeofence, actor AuditActor) (Site, error) {
	if err := validBootstrapName(name); err != nil {
		return Site{}, err
	}
	if _, err := time.LoadLocation(timeZone); err != nil || timeZone == "" || timeZone == "Local" {
		return Site{}, fmt.Errorf("time zone %q is not an IANA name such as Asia/Jakarta", timeZone)
	}
	if fence != nil {
		if err := ValidSiteGeofence(*fence); err != nil {
			return Site{}, err
		}
	}
	var lat, lng *float64
	var radius *int
	if fence != nil {
		lat, lng, radius = &fence.Latitude, &fence.Longitude, &fence.RadiusM
	}
	var out Site
	err := p.bootstrapTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO site (id, tenant_id, name, time_zone, latitude, longitude, radius_m)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3, $4, $5, $6)
			RETURNING id::text, name, time_zone, latitude, longitude, radius_m`,
			ids.Normalize(tenantID), strings.TrimSpace(name), timeZone, lat, lng, radius).
			Scan(&out.ID, &out.Name, &out.TimeZone, &out.Latitude, &out.Longitude, &out.RadiusM); err != nil {
			return err
		}
		details := map[string]string{"site_id": out.ID, "name": out.Name, "time_zone": out.TimeZone}
		appendGeofenceAudit(details, fence)
		return recordAudit(ctx, tx, ids.Normalize(tenantID), nil, actor, "site.create", details)
	})
	return out, err
}

// CreateGroup adds a device group under a site together with its (empty) policy, because
// the dashboard edits a group's policy but never creates one (one policy per group). The
// policy starts without versions; the first save in the dashboard creates draft 1.
func (p *PG) CreateGroup(ctx context.Context, tenantID, siteID, name, deviceMode string, actor AuditActor) (group, policy Bootstrapped, err error) {
	if err := validBootstrapName(name); err != nil {
		return Bootstrapped{}, Bootstrapped{}, err
	}
	if !contains(DeviceModes, deviceMode) {
		return Bootstrapped{}, Bootstrapped{}, fmt.Errorf("device mode must be one of %s", strings.Join(DeviceModes, ", "))
	}
	if !ids.IsUUID(siteID) {
		return Bootstrapped{}, Bootstrapped{}, fmt.Errorf("site id must be a UUID")
	}
	tn := ids.Normalize(tenantID)
	err = p.bootstrapTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO device_group (id, tenant_id, site_id, name, device_mode)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4) RETURNING id::text, name`,
			tn, ids.Normalize(siteID), strings.TrimSpace(name), deviceMode).Scan(&group.ID, &group.Name); err != nil {
			return err
		}
		policyName := group.Name + " policy"
		if err := tx.QueryRow(ctx, `INSERT INTO policy (id, tenant_id, group_id, name) VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3)
			RETURNING id::text, name`, tn, group.ID, policyName).Scan(&policy.ID, &policy.Name); err != nil {
			return err
		}
		return recordAudit(ctx, tx, tn, nil, actor, "group.create", map[string]string{
			"group_id": group.ID, "site_id": ids.Normalize(siteID), "name": group.Name, "device_mode": deviceMode, "policy_id": policy.ID})
	})
	return group, policy, err
}

// CreateAdmin adds a dashboard administrator. passwordHash comes from auth.HashPassword;
// two-factor starts off (migration 0035) and is turned on by the admin or `enable-2fa`.
func (p *PG) CreateAdmin(ctx context.Context, tenantID, email, displayName, role, passwordHash string, actor AuditActor) (Bootstrapped, error) {
	if !contains(AdminRoles, role) {
		return Bootstrapped{}, fmt.Errorf("role must be one of %s", strings.Join(AdminRoles, ", "))
	}
	if err := validBootstrapName(displayName); err != nil {
		return Bootstrapped{}, err
	}
	if passwordHash == "" {
		return Bootstrapped{}, errors.New("password hash is required")
	}
	tn := ids.Normalize(tenantID)
	var out Bootstrapped
	err := p.bootstrapTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
			VALUES (gen_random_uuid(), $1::uuid, $2, $3, $4, NULL, $5) RETURNING id::text, email`,
			tn, email, strings.TrimSpace(displayName), passwordHash, role).Scan(&out.ID, &out.Name); err != nil {
			return err
		}
		return recordAudit(ctx, tx, tn, nil, actor, "admin.create", map[string]string{"admin_id": out.ID, "email": out.Name, "role": role})
	})
	return out, err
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
