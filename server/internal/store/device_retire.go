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

// ErrDeviceRetired means the device was taken out of the fleet (migration 0038): it keeps
// its history but cannot be commanded and does not authenticate.
var ErrDeviceRetired = errors.New("device is retired")

// DeviceRetirer is the optional store extension behind DELETE /v1/devices/{id}.
type DeviceRetirer interface {
	RetireDevice(ctx context.Context, tenantID, deviceID string, actor AuditActor, now time.Time) (RetiredDevice, error)
}

// RetiredDevice reports what a retirement changed, so the admin sees the blast radius.
type RetiredDevice struct {
	DeviceID           string    `json:"device_id"`
	RetiredAt          time.Time `json:"retired_at"`
	CredentialsRevoked int64     `json:"credentials_revoked"`
	ShiftsClosed       int64     `json:"shifts_closed"`
	CommandsCancelled  int64     `json:"commands_cancelled"`
	AlertsResolved     int64     `json:"alerts_resolved"`
}

// RetireDevice takes a device out of the fleet in one audited transaction: it stamps
// retired_at, revokes every live credential (the agent's next request is refused), closes an
// open shift, cancels queued commands (scrubbing a reset_password secret) and resolves open
// alerts. The row and its history stay. Retiring twice is ErrDeviceRetired; a device of
// another tenant reads as not found.
//
// The handset itself is not touched: it still runs the agent as Device Owner until someone
// factory-resets it or enrolls it again with a new token, which reactivates this same row.
func (p *PG) RetireDevice(ctx context.Context, tenantID, deviceID string, actor AuditActor, now time.Time) (RetiredDevice, error) {
	if !ids.IsUUID(tenantID) {
		return RetiredDevice{}, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return RetiredDevice{}, ErrDeviceNotFound
	}
	if strings.TrimSpace(actor.Kind) == "" || strings.TrimSpace(actor.Identifier) == "" {
		return RetiredDevice{}, errors.New("retire requires an actor")
	}
	tn, dn := ids.Normalize(tenantID), ids.Normalize(deviceID)
	now = now.UTC()
	out := RetiredDevice{DeviceID: dn}
	err := p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
		// FOR UPDATE serialises two concurrent retirements and a racing re-enrollment.
		var retiredAt *time.Time
		if err := tx.QueryRow(ctx, "SELECT retired_at FROM device WHERE id = $1 FOR UPDATE", dn).Scan(&retiredAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrDeviceNotFound
			}
			return fmt.Errorf("read device: %w", err)
		}
		if retiredAt != nil {
			return ErrDeviceRetired
		}
		if err := tx.QueryRow(ctx, "UPDATE device SET retired_at = GREATEST($2::timestamptz, enrolled_at) WHERE id = $1 RETURNING retired_at",
			dn, now).Scan(&out.RetiredAt); err != nil {
			return fmt.Errorf("retire device: %w", err)
		}
		out.RetiredAt = out.RetiredAt.UTC()
		tag, err := tx.Exec(ctx, "UPDATE device_credential SET revoked_at = GREATEST($2::timestamptz, created_at) WHERE device_id = $1 AND revoked_at IS NULL", dn, now)
		if err != nil {
			return fmt.Errorf("revoke credentials: %w", err)
		}
		out.CredentialsRevoked = tag.RowsAffected()
		tag, err = tx.Exec(ctx, `UPDATE shift_session
			   SET ended_at = GREATEST($2::timestamptz, started_at), close_reason = 'retired'
			 WHERE device_id = $1 AND ended_at IS NULL`, dn, now)
		if err != nil {
			return fmt.Errorf("close shift session: %w", err)
		}
		out.ShiftsClosed = tag.RowsAffected()
		tag, err = tx.Exec(ctx, `UPDATE command SET status = 'cancelled', cancelled_at = GREATEST($2::timestamptz, created_at),
			       payload = CASE WHEN command_type = 'reset_password' THEN '{}'::jsonb ELSE payload END
			 WHERE device_id = $1 AND status = 'queued'`, dn, now)
		if err != nil {
			return fmt.Errorf("cancel queued commands: %w", err)
		}
		out.CommandsCancelled = tag.RowsAffected()
		tag, err = tx.Exec(ctx, `UPDATE alert SET status = 'resolved', resolved_at = $2,
			       acknowledged_at = COALESCE(acknowledged_at, $2)
			 WHERE device_id = $1 AND status IN ('open', 'acknowledged')`, dn, now)
		if err != nil {
			return fmt.Errorf("resolve alerts: %w", err)
		}
		out.AlertsResolved = tag.RowsAffected()
		details := map[string]string{
			"device_id":           dn,
			"credentials_revoked": fmt.Sprint(out.CredentialsRevoked),
			"shifts_closed":       fmt.Sprint(out.ShiftsClosed),
			"commands_cancelled":  fmt.Sprint(out.CommandsCancelled),
			"alerts_resolved":     fmt.Sprint(out.AlertsResolved),
		}
		return recordAudit(ctx, tx, tn, &dn, actor, "device.retire", details)
	})
	if err != nil {
		return RetiredDevice{}, err
	}
	return out, nil
}
