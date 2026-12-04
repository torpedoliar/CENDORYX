package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// ErrCrossSiteMove is returned when moving a device to a group in another site.
// Custody history (shift_session) binds a device to its site_id, so site changes
// require retiring and re-enrolling.
var ErrCrossSiteMove = errors.New("cross-site group move is not supported")

// MoveDeviceGroup moves an active device to another group within the same site,
// resets policy apply state so the new group's policy takes effect cleanly, closes an
// active shift when leaving shared_login, records an audit event, and notifies the
// doorbell.
func (p *PG) MoveDeviceGroup(ctx context.Context, tenantID, deviceID, targetGroupID string, actor AuditActor, now time.Time) (Device, error) {
	if !ids.IsUUID(tenantID) {
		return Device{}, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return Device{}, ErrDeviceNotFound
	}
	if !ids.IsUUID(targetGroupID) {
		return Device{}, ErrGroupNotFound
	}
	if strings.TrimSpace(actor.Kind) == "" || strings.TrimSpace(actor.Identifier) == "" {
		return Device{}, errors.New("move group requires an actor")
	}
	tn, dn, gn := ids.Normalize(tenantID), ids.Normalize(deviceID), ids.Normalize(targetGroupID)
	now = now.UTC()

	err := p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
		var deviceSiteID, fromGroupID string
		var retiredAt *time.Time
		if err := tx.QueryRow(ctx, "SELECT site_id::text, group_id::text, retired_at FROM device WHERE id = $1 FOR UPDATE", dn).
			Scan(&deviceSiteID, &fromGroupID, &retiredAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrDeviceNotFound
			}
			return fmt.Errorf("read device: %w", err)
		}
		if retiredAt != nil {
			return ErrDeviceRetired
		}
		var targetSiteID, targetMode string
		if err := tx.QueryRow(ctx, "SELECT site_id::text, device_mode FROM device_group WHERE id = $1", gn).
			Scan(&targetSiteID, &targetMode); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrGroupNotFound
			}
			return fmt.Errorf("read target group: %w", err)
		}
		if targetSiteID != deviceSiteID {
			return ErrCrossSiteMove
		}
		if fromGroupID == gn {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE device
			   SET group_id = $2::uuid,
			       policy_version_seen = NULL,
			       applied_policy_version = NULL,
			       policy_apply_state = NULL,
			       policy_apply_detail = NULL
			 WHERE id = $1`, dn, gn); err != nil {
			return fmt.Errorf("update device group: %w", err)
		}
		if targetMode != "shared_login" {
			if _, err := tx.Exec(ctx, `UPDATE shift_session
				   SET ended_at = GREATEST($2::timestamptz, started_at), close_reason = 'group_moved'
				 WHERE device_id = $1 AND ended_at IS NULL`, dn, now); err != nil {
				return fmt.Errorf("close shift session on group move: %w", err)
			}
		}
		details := map[string]string{
			"device_id":     dn,
			"site_id":       deviceSiteID,
			"from_group_id": fromGroupID,
			"to_group_id":   gn,
		}
		if err := recordAudit(ctx, tx, tn, &dn, actor, "device.move_group", details); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		NotifySignal(tx, tn, dn, "group_moved")
		return nil
	})
	if err != nil {
		return Device{}, err
	}
	return p.GetDevice(ctx, tn, dn)
}
