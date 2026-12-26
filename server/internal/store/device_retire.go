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

// Release states of a two-stage release (ADR 0067). "pending": the handset still has to
// report that its restrictions are gone; "done": nothing is left to wait for.
const (
	ReleasePending = "pending"
	ReleaseDone    = "done"
)

// RetiredDevice reports what a retirement changed, so the admin sees the blast radius.
type RetiredDevice struct {
	DeviceID           string    `json:"device_id"`
	RetiredAt          time.Time `json:"retired_at"`
	CredentialsRevoked int64     `json:"credentials_revoked"`
	ShiftsClosed       int64     `json:"shifts_closed"`
	CommandsCancelled  int64     `json:"commands_cancelled"`
	AlertsResolved     int64     `json:"alerts_resolved"`
	ReleaseState       string    `json:"release_state"`
}

// RetireDevice takes a device out of the fleet in one audited transaction: it stamps
// retired_at, closes an open shift, cancels queued commands (scrubbing a reset_password
// secret) and resolves open alerts. The row and its history stay. Retiring twice is
// ErrDeviceRetired; a device of another tenant reads as not found.
//
// An Android handset with a live credential is released in two stages (ADR 0067): the
// credential survives, restricted to the empty policy, until a heartbeat confirms the
// restrictions are gone. Everything else (Windows, no live credential) is revoked at once.
// The agent stays Device Owner until a factory reset or a new enrollment, which reactivates
// this same row.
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
	var out RetiredDevice
	err := p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
		var err error
		out, err = retireDeviceTx(ctx, tx, tn, dn, actor, now, "retired", "", true)
		return err
	})
	if err != nil {
		return RetiredDevice{}, err
	}
	return out, nil
}

// retireDeviceTx performs the audited retirement state transition inside an active
// tenant-scoped write transaction. Both manual retire and automatic retire-on-wipe use it;
// only the manual one may release in two stages (a wiped handset has nothing to lift).
func retireDeviceTx(ctx context.Context, tx pgx.Tx, tn, dn string, actor AuditActor, now time.Time, closeReason, auditReason string, mayRelease bool) (RetiredDevice, error) {
	out := RetiredDevice{DeviceID: dn, ReleaseState: ReleaseDone}
	// FOR UPDATE serialises two concurrent retirements and a racing re-enrollment.
	var retiredAt *time.Time
	var platform string
	if err := tx.QueryRow(ctx, "SELECT retired_at, platform FROM device WHERE id = $1 FOR UPDATE", dn).Scan(&retiredAt, &platform); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RetiredDevice{}, ErrDeviceNotFound
		}
		return RetiredDevice{}, fmt.Errorf("read device: %w", err)
	}
	if retiredAt != nil {
		return RetiredDevice{}, ErrDeviceRetired
	}
	if err := tx.QueryRow(ctx, `UPDATE device
		   SET retired_at = GREATEST($2::timestamptz, enrolled_at),
		       kiosk_paused_until = NULL
		 WHERE id = $1 RETURNING retired_at`,
		dn, now).Scan(&out.RetiredAt); err != nil {
		return RetiredDevice{}, fmt.Errorf("retire device: %w", err)
	}
	out.RetiredAt = out.RetiredAt.UTC()
	var release bool
	if mayRelease && platform == "android" {
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM device_credential WHERE device_id = $1 AND revoked_at IS NULL AND expires_at > $2)", dn, now).Scan(&release); err != nil {
			return RetiredDevice{}, fmt.Errorf("read live credential: %w", err)
		}
	}
	var err error
	if release {
		out.ReleaseState = ReleasePending
		if _, err := tx.Exec(ctx, "UPDATE device SET release_requested_at = $2 WHERE id = $1", dn, now); err != nil {
			return RetiredDevice{}, fmt.Errorf("request release: %w", err)
		}
		// Wake a held long-poll so the handset lifts its restrictions now.
		NotifySignal(tx, tn, dn, ReasonPolicyChanged)
	} else if out.CredentialsRevoked, err = revokeCredentialsTx(ctx, tx, dn, now); err != nil {
		return RetiredDevice{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE shift_session
		   SET ended_at = GREATEST($2::timestamptz, started_at), close_reason = $3
		 WHERE device_id = $1 AND ended_at IS NULL`, dn, now, closeReason)
	if err != nil {
		return RetiredDevice{}, fmt.Errorf("close shift session: %w", err)
	}
	out.ShiftsClosed = tag.RowsAffected()
	out.CommandsCancelled, err = endEnrollmentCommands(ctx, tx, dn, now)
	if err != nil {
		return RetiredDevice{}, fmt.Errorf("cancel pending commands: %w", err)
	}
	tag, err = tx.Exec(ctx, `UPDATE alert SET status = 'resolved', resolved_at = $2,
		       acknowledged_at = COALESCE(acknowledged_at, $2)
		 WHERE device_id = $1 AND status IN ('open', 'acknowledged')`, dn, now)
	if err != nil {
		return RetiredDevice{}, fmt.Errorf("resolve alerts: %w", err)
	}
	out.AlertsResolved = tag.RowsAffected()
	details := map[string]string{
		"device_id":           dn,
		"credentials_revoked": fmt.Sprint(out.CredentialsRevoked),
		"shifts_closed":       fmt.Sprint(out.ShiftsClosed),
		"commands_cancelled":  fmt.Sprint(out.CommandsCancelled),
		"alerts_resolved":     fmt.Sprint(out.AlertsResolved),
		"release_state":       out.ReleaseState,
	}
	if auditReason != "" {
		details["reason"] = auditReason
	}
	if err := recordAudit(ctx, tx, tn, &dn, actor, "device.retire", details); err != nil {
		return RetiredDevice{}, err
	}
	return out, nil
}

// revokeCredentialsTx ends every live credential of one device.
func revokeCredentialsTx(ctx context.Context, tx pgx.Tx, dn string, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, "UPDATE device_credential SET revoked_at = GREATEST($2::timestamptz, created_at) WHERE device_id = $1 AND revoked_at IS NULL", dn, now)
	if err != nil {
		return 0, fmt.Errorf("revoke credentials: %w", err)
	}
	return tag.RowsAffected(), nil
}

// confirmReleaseTx finishes a pending two-stage release: the handset reported the empty
// policy applied, so its credential ends in the same transaction. No pending release, no-op.
func confirmReleaseTx(ctx context.Context, tx pgx.Tx, tn, dn string, now time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE device SET released_at = GREATEST($2::timestamptz, release_requested_at)
		 WHERE id = $1 AND retired_at IS NOT NULL AND release_requested_at IS NOT NULL AND released_at IS NULL`, dn, now)
	if err != nil {
		return fmt.Errorf("confirm release: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	revoked, err := revokeCredentialsTx(ctx, tx, dn, now)
	if err != nil {
		return err
	}
	return recordAudit(ctx, tx, tn, &dn, AuditActor{Kind: "agent", Identifier: "device:" + dn}, "device.release",
		map[string]string{"device_id": dn, "credentials_revoked": fmt.Sprint(revoked)})
}
