package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Organization and admin management from the dashboard (pilot plan Task 6). Everything runs
// as the runtime role inside the session tenant; foreign keys decide what may be deleted.
var (
	// ErrSiteNotFound is a site outside the tenant or gone.
	ErrSiteNotFound = errors.New("site not found")
	// ErrInUse means devices, operators, tokens or policy history still point at the row.
	ErrInUse = errors.New("still in use")
	// ErrDuplicate is a name (or address) that already exists in scope.
	ErrDuplicate = ErrBootstrapDuplicate
	// ErrLastOwner protects the tenant from locking itself out.
	ErrLastOwner = errors.New("the last active owner cannot be demoted or deactivated")
	// ErrResetInvalid is a password reset link that is unknown, used, expired or whose admin
	// was deactivated.
	ErrResetInvalid = errors.New("password reset link is not valid")
)

// orgTx is a read-write transaction in the tenant scope with the constraint errors mapped.
func (p *PG) orgTx(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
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
	if err := fn(tx); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			switch pgErr.Code {
			case "23505":
				return ErrDuplicate
			case "23503":
				return ErrInUse
			case "23514":
				return fmt.Errorf("value rejected by %s", pgErr.ConstraintName)
			}
		}
		return err
	}
	return tx.Commit(ctx)
}

// SiteChange is a PATCH on a site: nil Name/TimeZone leaves them as they are;
// ClearGeofence clears latitude/longitude/radius_m, while Geofence sets all three.
type SiteChange struct {
	Name          *string
	TimeZone      *string
	Geofence      *SiteGeofence
	ClearGeofence bool
}

// UpdateSite renames a site, changes its time zone, or sets/clears its circular geofence.
func (p *PG) UpdateSite(ctx context.Context, tenantID, siteID string, ch SiteChange, actor AuditActor) (Site, error) {
	if !ids.IsUUID(siteID) {
		return Site{}, ErrSiteNotFound
	}
	if ch.Name != nil {
		if err := validBootstrapName(*ch.Name); err != nil {
			return Site{}, err
		}
	}
	if ch.TimeZone != nil {
		if _, err := time.LoadLocation(*ch.TimeZone); err != nil || *ch.TimeZone == "" || *ch.TimeZone == "Local" {
			return Site{}, fmt.Errorf("time zone %q is not an IANA name such as Asia/Jakarta", *ch.TimeZone)
		}
	}
	if ch.Geofence != nil && ch.ClearGeofence {
		return Site{}, fmt.Errorf("cannot both set and clear geofence")
	}
	var lat, lng *float64
	var radius *int
	if ch.Geofence != nil {
		if err := ValidSiteGeofence(*ch.Geofence); err != nil {
			return Site{}, err
		}
		lat, lng, radius = &ch.Geofence.Latitude, &ch.Geofence.Longitude, &ch.Geofence.RadiusM
	}
	var out Site
	err := p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE site
			   SET name = COALESCE($2, name),
			       time_zone = COALESCE($3, time_zone),
			       latitude = CASE WHEN $4 THEN NULL WHEN $5::double precision IS NOT NULL THEN $5 ELSE latitude END,
			       longitude = CASE WHEN $4 THEN NULL WHEN $6::double precision IS NOT NULL THEN $6 ELSE longitude END,
			       radius_m = CASE WHEN $4 THEN NULL WHEN $7::integer IS NOT NULL THEN $7 ELSE radius_m END
			 WHERE id = $1::uuid
			 RETURNING id::text, name, time_zone, latitude, longitude, radius_m`,
			ids.Normalize(siteID), trimPtr(ch.Name), ch.TimeZone, ch.ClearGeofence, lat, lng, radius).
			Scan(&out.ID, &out.Name, &out.TimeZone, &out.Latitude, &out.Longitude, &out.RadiusM)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSiteNotFound
		}
		if err != nil {
			return err
		}
		details := map[string]string{"site_id": out.ID, "name": out.Name, "time_zone": out.TimeZone}
		if ch.ClearGeofence {
			details["geofence"] = "cleared"
		} else {
			appendGeofenceAudit(details, ch.Geofence)
		}
		return recordAudit(ctx, tx, ids.Normalize(tenantID), nil, actor, "site.update", details)
	})
	return out, err
}

// DeleteSite removes a site nothing points at; a site with groups, devices or operators is
// ErrInUse.
func (p *PG) DeleteSite(ctx context.Context, tenantID, siteID string, actor AuditActor) error {
	if !ids.IsUUID(siteID) {
		return ErrSiteNotFound
	}
	return p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		var name string
		err := tx.QueryRow(ctx, "DELETE FROM site WHERE id = $1::uuid RETURNING name", ids.Normalize(siteID)).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSiteNotFound
		}
		if err != nil {
			return err
		}
		return recordAudit(ctx, tx, ids.Normalize(tenantID), nil, actor, "site.delete", map[string]string{"site_id": ids.Normalize(siteID), "name": name})
	})
}

// UpdateGroup renames a group or changes its custody mode.
func (p *PG) UpdateGroup(ctx context.Context, tenantID, groupID string, name, deviceMode *string, actor AuditActor) (Group, error) {
	if !ids.IsUUID(groupID) {
		return Group{}, ErrGroupNotFound
	}
	if name != nil {
		if err := validBootstrapName(*name); err != nil {
			return Group{}, err
		}
	}
	if deviceMode != nil && !contains(DeviceModes, *deviceMode) {
		return Group{}, fmt.Errorf("device mode must be one of %s", strings.Join(DeviceModes, ", "))
	}
	var out Group
	err := p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE device_group SET name = COALESCE($2, name), device_mode = COALESCE($3, device_mode)
			WHERE id = $1::uuid RETURNING id::text, site_id::text, name, device_mode`,
			ids.Normalize(groupID), trimPtr(name), deviceMode).Scan(&out.ID, &out.SiteID, &out.Name, &out.DeviceMode)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGroupNotFound
		}
		if err != nil {
			return err
		}
		return recordAudit(ctx, tx, ids.Normalize(tenantID), nil, actor, "group.update",
			map[string]string{"group_id": out.ID, "name": out.Name, "device_mode": out.DeviceMode})
	})
	return out, err
}

// DeleteGroup removes a group with its policy when no device or token points at it and the
// policy has no version history; otherwise ErrInUse.
func (p *PG) DeleteGroup(ctx context.Context, tenantID, groupID string, actor AuditActor) error {
	if !ids.IsUUID(groupID) {
		return ErrGroupNotFound
	}
	gid := ids.Normalize(groupID)
	return p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		var name string
		if err := tx.QueryRow(ctx, "SELECT name FROM device_group WHERE id = $1::uuid FOR UPDATE", gid).Scan(&name); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrGroupNotFound
			}
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM policy WHERE group_id = $1::uuid", gid); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM device_group WHERE id = $1::uuid", gid); err != nil {
			return err
		}
		return recordAudit(ctx, tx, ids.Normalize(tenantID), nil, actor, "group.delete", map[string]string{"group_id": gid, "name": name})
	})
}

// TenantAdmin is one admin of a tenant, as the management page shows it.
type TenantAdmin struct {
	ID          string
	Email       string
	DisplayName string
	Role        string
	Active      bool
	TwoFactor   bool
	InstanceAdm bool
	CreatedAt   time.Time
	LockedUntil *time.Time
}

const tenantAdminColumns = `u.id::text, u.email, u.display_name, u.role, u.active, u.totp_secret IS NOT NULL, u.instance_admin, u.created_at, t.locked_until`

func scanTenantAdmin(row pgx.Row) (TenantAdmin, error) {
	var a TenantAdmin
	err := row.Scan(&a.ID, &a.Email, &a.DisplayName, &a.Role, &a.Active, &a.TwoFactor, &a.InstanceAdm, &a.CreatedAt, &a.LockedUntil)
	return a, err
}

// ListTenantAdmins lists one tenant's admins. admin_user has no RLS, so the tenant filter is
// in the query.
func (p *PG) ListTenantAdmins(ctx context.Context, tenantID string) ([]TenantAdmin, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	rows, err := p.pool.Query(ctx, `SELECT `+tenantAdminColumns+` FROM admin_user u
		LEFT JOIN login_throttle t ON t.key = sha256(convert_to(u.email, 'UTF8'))
		WHERE u.tenant_id = $1::uuid ORDER BY u.active DESC, u.email`, ids.Normalize(tenantID))
	if err != nil {
		return nil, fmt.Errorf("list admins: %w", err)
	}
	defer rows.Close()
	out := []TenantAdmin{}
	for rows.Next() {
		a, err := scanTenantAdmin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AdminChange is a PATCH: nil leaves a field as it is.
type AdminChange struct {
	Role        *string
	DisplayName *string
	Active      *bool
}

// UpdateAdmin changes role, name or active state inside the tenant. The tenant's owners are
// locked first, so two owners demoting each other at once cannot both succeed: the last
// active owner can be neither demoted nor deactivated. A role or active change revokes the
// admin's live sessions.
func (p *PG) UpdateAdmin(ctx context.Context, tenantID, adminID string, ch AdminChange, actor AuditActor) (TenantAdmin, error) {
	if !ids.IsUUID(adminID) {
		return TenantAdmin{}, ErrAdminNotFound
	}
	if ch.Role != nil && !contains(AdminRoles, *ch.Role) {
		return TenantAdmin{}, fmt.Errorf("role must be one of %s", strings.Join(AdminRoles, ", "))
	}
	if ch.DisplayName != nil {
		if err := validBootstrapName(*ch.DisplayName); err != nil {
			return TenantAdmin{}, err
		}
	}
	tn, aid := ids.Normalize(tenantID), ids.Normalize(adminID)
	var out TenantAdmin
	err := p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT id::text FROM admin_user WHERE tenant_id = $1::uuid AND role = 'owner' AND active ORDER BY id FOR UPDATE", tn)
		if err != nil {
			return err
		}
		owners := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			owners[id] = true
		}
		rows.Close()
		var role string
		var active bool
		if err := tx.QueryRow(ctx, "SELECT role, active FROM admin_user WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE", aid, tn).Scan(&role, &active); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAdminNotFound
			}
			return err
		}
		losesOwner := owners[aid] && ((ch.Role != nil && *ch.Role != "owner") || (ch.Active != nil && !*ch.Active))
		if losesOwner && len(owners) == 1 {
			return ErrLastOwner
		}
		if _, err := tx.Exec(ctx, `UPDATE admin_user SET role = COALESCE($2, role), display_name = COALESCE($3, display_name),
			active = COALESCE($4, active) WHERE id = $1::uuid`, aid, ch.Role, trimPtr(ch.DisplayName), ch.Active); err != nil {
			return err
		}
		revoked := int64(0)
		if (ch.Role != nil && *ch.Role != role) || (ch.Active != nil && *ch.Active != active) {
			tag, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1::uuid AND revoked_at IS NULL", aid)
			if err != nil {
				return err
			}
			revoked = tag.RowsAffected()
		}
		a, err := scanTenantAdmin(tx.QueryRow(ctx, `SELECT `+tenantAdminColumns+` FROM admin_user u
			LEFT JOIN login_throttle t ON t.key = sha256(convert_to(u.email, 'UTF8')) WHERE u.id = $1::uuid`, aid))
		if err != nil {
			return err
		}
		out = a
		return recordAudit(ctx, tx, tn, nil, actor, "admin.update", map[string]string{
			"target_admin_id": aid, "target_email": a.Email, "role": a.Role, "previous_role": role,
			"active": strconv.FormatBool(a.Active), "sessions_revoked": strconv.FormatInt(revoked, 10)})
	})
	return out, err
}

// ResetAdminTwoFactor clears an admin's second factor inside the tenant (they sign in with
// the password and enroll again) and revokes their sessions.
func (p *PG) ResetAdminTwoFactor(ctx context.Context, tenantID, adminID string, actor AuditActor) error {
	if !ids.IsUUID(adminID) {
		return ErrAdminNotFound
	}
	tn, aid := ids.Normalize(tenantID), ids.Normalize(adminID)
	return p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		var email string
		err := tx.QueryRow(ctx, "UPDATE admin_user SET totp_secret = NULL WHERE id = $1::uuid AND tenant_id = $2::uuid RETURNING email", aid, tn).Scan(&email)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAdminNotFound
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1::uuid AND revoked_at IS NULL", aid)
		if err != nil {
			return err
		}
		return recordAudit(ctx, tx, tn, nil, actor, "admin.totp_reset", map[string]string{
			"target_admin_id": aid, "target_email": email, "sessions_revoked": strconv.FormatInt(tag.RowsAffected(), 10)})
	})
}

// CreatePasswordReset records a one-time link for an active admin of the tenant and returns
// the admin's address (for the email).
func (p *PG) CreatePasswordReset(ctx context.Context, tenantID, adminID string, tokenHash []byte, expires time.Time, actor AuditActor) (string, error) {
	if !ids.IsUUID(adminID) {
		return "", ErrAdminNotFound
	}
	if len(tokenHash) != 32 {
		return "", errors.New("token hash must be a SHA-256 digest")
	}
	tn, aid := ids.Normalize(tenantID), ids.Normalize(adminID)
	var email string
	err := p.orgTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT email FROM admin_user WHERE id = $1::uuid AND tenant_id = $2::uuid AND active", aid, tn).Scan(&email); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAdminNotFound
			}
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO admin_password_reset (token_hash, admin_user_id, tenant_id, created_by, expires_at)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5)`, tokenHash, aid, tn, actor.Kind+":"+actor.Identifier, expires); err != nil {
			return err
		}
		return recordAudit(ctx, tx, tn, nil, actor, "admin.password_reset_link", map[string]string{
			"target_admin_id": aid, "target_email": email, "expires_at": expires.UTC().Format(time.RFC3339)})
	})
	return email, err
}

// UsePasswordReset sets a new password from a one-time link: the link is spent, every live
// session of the admin is revoked and the sign-in lock is cleared, in one transaction.
func (p *PG) UsePasswordReset(ctx context.Context, tokenHash []byte, passwordHash string, now time.Time) (string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var aid, tenantID, email string
	err = tx.QueryRow(ctx, `SELECT r.admin_user_id::text, r.tenant_id::text, u.email FROM admin_password_reset r
		JOIN admin_user u ON u.id = r.admin_user_id
		WHERE r.token_hash = $1 AND r.used_at IS NULL AND r.expires_at > $2 AND u.active FOR UPDATE OF r`, tokenHash, now).Scan(&aid, &tenantID, &email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrResetInvalid
	}
	if err != nil {
		return "", fmt.Errorf("read reset link: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE admin_password_reset SET used_at = $2 WHERE token_hash = $1", tokenHash, now); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE admin_user SET password_hash = $2 WHERE id = $1::uuid", aid, passwordHash); err != nil {
		return "", err
	}
	tag, err := tx.Exec(ctx, "UPDATE admin_session SET revoked_at = now() WHERE admin_user_id = $1::uuid AND revoked_at IS NULL", aid)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM login_throttle WHERE key = sha256(convert_to($1, 'UTF8'))", email); err != nil {
		return "", err
	}
	if err := recordAudit(ctx, tx, tenantID, nil, AuditActor{Kind: "admin", Identifier: email, ID: aid}, "admin.password_set", map[string]string{
		"target_admin_id": aid, "via": "reset_link", "sessions_revoked": strconv.FormatInt(tag.RowsAffected(), 10)}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return email, nil
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}
