package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Agent-side errors. The agent endpoints answer them generically, like enrollment (ADR 0029).
var (
	ErrCommandResult   = errors.New("result must be succeeded or failed")
	ErrCommandConflict = errors.New("command is no longer active")
)

// Heartbeat is the presence report a device sends. Pointer fields mean "not reported", so a
// device that cannot read its battery does not overwrite the last known value.
type Heartbeat struct {
	BatteryPercent   *int
	StorageFreeBytes *int64
	AgentVersion     string
	// Hardware refresh facts (roadmap Fase 1): nil means "not reported", so an older
	// agent or a device that cannot read a fact never erases the last known value.
	OsVersion         *string
	SecurityPatch     *string
	BatteryCycleCount *int
	// Charging is the plug state the battery alert depends on (roadmap Fase 1): a docked
	// device at 10% is not an emergency. Nil = not reported; the alert stays silent.
	Charging *bool
	// AgentVersionCode is the numeric build code the self-update comparison needs (T8):
	// the server flags agent_update_required when the stable lane is newer.
	AgentVersionCode *int64
	// PolicyVersionSeen is the latest published revision the agent fetched and retained. This is NOT proof of enforcement (ADR 0038).
	PolicyVersionSeen *uint64
	// AppliedPolicyVersion, PolicyApplyState and PolicyApplyDetail are the enforcement
	// report (ADR 0041): the version whose apply completed, the progress of the newest
	// seen version, and the per-rule outcomes. AppliedPolicyVersion only ever arrives
	// after every rule reached a terminal state, per ADR 0038.
	AppliedPolicyVersion *uint64
	// ReleaseConfirmed says a device under release reported the empty policy applied
	// (ADR 0067); it revokes the credential in the same transaction.
	ReleaseConfirmed  bool
	PolicyApplyState  *string
	PolicyApplyDetail *string // a JSON object, stored verbatim into jsonb
	// Identity and network inventory (Task 19), validated by the API. Nil = not reported.
	IMEI, MEID, WifiMAC, WifiSSID, IPAddress, Carrier *string
	SignalDBM                                         *int
	// ControlAvailable (Task 23) reflects whether RemoteControlAccessibilityService is active.
	ControlAvailable *bool
	// AgentCapabilities (migration 0057) declares explicit feature tokens reported on every
	// heartbeat; absent/empty overwrites to '{}' so downgraded/legacy agents fail closed.
	AgentCapabilities []string
	// SDKInt and SupportedABIs (migration 0058, Kiosk Stage 3) are nil-safe device facts.
	SDKInt        *int
	SupportedABIs []string
	// KioskPauseRemainingMs (migration 0060) carries the remaining duration of an active
	// kiosk exit pause in milliseconds (0 = not paused; nil = older agent, leave untouched).
	KioskPauseRemainingMs *int64
}

const (
	// KioskPauseDuration is the fixed server-side duration for a kiosk exit pause.
	KioskPauseDuration = 15 * time.Minute
	// KioskPauseMaxRemaining caps heartbeat-reported remaining pause (15m + 1m clock slack).
	KioskPauseMaxRemaining = 16 * time.Minute
)

// AgentCommand is the agent's view of a queued command.
type AgentCommand struct {
	ID        string
	DeviceID  string
	Type      string
	Status    string
	Payload   map[string]any
	CreatedAt time.Time
	ExpiresAt time.Time
}

// ClaimLease is how long a delivered command is reserved before it may be redelivered. It is
// longer than a normal execution and shorter than CommandTTL, so a crashed agent loses
// seconds while a live one is never handed the same work twice.
const ClaimLease = 5 * time.Minute

// AgentStore is the agent-facing half of the loop: presence in, work out, results back,
// doorbell staleness (ADR 0031) and the outbox upload (agent-v1 §8).
type AgentStore interface {
	RecordHeartbeat(ctx context.Context, tenantID, deviceID string, hb Heartbeat, now time.Time) error
	ClaimCommands(ctx context.Context, tenantID, deviceID string, limit int, now time.Time) ([]AgentCommand, error)
	AcknowledgeCommand(ctx context.Context, tenantID, deviceID, commandID, result, reason string, now time.Time) (AgentCommand, error)
	SignalReasons(ctx context.Context, tenantID, deviceID string, cur Cursor) ([]string, Cursor, error)
	// UploadEvents lands one batch and returns, besides the per-event dispositions, the
	// device's event-sequence watermark AFTER the batch (the highest accepted sequence).
	// The agent renumbers unseen events past it instead of retrying out_of_order forever.
	UploadEvents(ctx context.Context, tenantID, deviceID string, events []AgentEvent, now time.Time) ([]EventResult, int64, error)
	// ReplaceApps stores the device's application inventory snapshot (roadmap Fase 1);
	// ListApps reads it back for the dashboard.
	ReplaceApps(ctx context.Context, tenantID, deviceID string, apps []AppInfo, now time.Time) (int, error)
	ListApps(ctx context.Context, tenantID, deviceID string) ([]AppInfo, error)
}

// withTenantWrite is withTenant for the few paths that must change rows. Read-only remains
// the default everywhere else.
func (p *PG) withTenantWrite(ctx context.Context, tenantID string, fn func(pgx.Tx) error) error {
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
		return err
	}
	return tx.Commit(ctx)
}

// RecordHeartbeat refreshes last_seen_at and whichever facts the device reported. It is what
// turns a device from offline to online in every read path.
func (p *PG) RecordHeartbeat(ctx context.Context, tenantID, deviceID string, hb Heartbeat, now time.Time) error {
	if !ids.IsUUID(deviceID) {
		return ErrDeviceNotFound
	}
	caps := hb.AgentCapabilities
	if caps == nil {
		caps = []string{}
	}
	var updatePause bool
	var pauseUntil *time.Time
	if hb.KioskPauseRemainingMs != nil {
		updatePause = true
		const maxRemainingMs = int64(KioskPauseMaxRemaining / time.Millisecond)
		ms := *hb.KioskPauseRemainingMs
		if ms > 0 {
			if ms > maxRemainingMs {
				ms = maxRemainingMs
			}
			t := now.UTC().Add(time.Duration(ms) * time.Millisecond)
			pauseUntil = &t
		}
	}
	return p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE device
			   SET last_seen_at = $2,
			       battery_percent = COALESCE($3, battery_percent),
			       storage_free_bytes = COALESCE($4, storage_free_bytes),
			       agent_version = COALESCE(NULLIF($5, ''), agent_version),
			       os_version = COALESCE(NULLIF($6, ''), os_version),
			       security_patch = COALESCE(NULLIF($7, ''), security_patch),
			       battery_cycle_count = COALESCE($8, battery_cycle_count),
			       charging = COALESCE($9, charging),
			       agent_version_code = COALESCE($10, agent_version_code),
			       policy_version_seen = COALESCE($11, policy_version_seen),
			       applied_policy_version = COALESCE($12, applied_policy_version),
			       policy_apply_state = COALESCE($13, policy_apply_state),
			       policy_apply_detail = COALESCE($14::jsonb, policy_apply_detail),
			       imei = COALESCE($15, imei),
			       meid = COALESCE($16, meid),
			       wifi_mac = COALESCE($17, wifi_mac),
			       wifi_ssid = COALESCE($18, wifi_ssid),
			       ip_address = COALESCE($19, ip_address),
			       carrier = COALESCE($20, carrier),
			       signal_dbm = COALESCE($21, signal_dbm),
			       control_available = COALESCE($22, control_available),
			       agent_capabilities = $23,
			       sdk_int = COALESCE($24, sdk_int),
			       supported_abis = COALESCE($25, supported_abis),
			       kiosk_paused_until = CASE WHEN $26 THEN $27::timestamptz ELSE kiosk_paused_until END
			 WHERE id = $1`,
			ids.Normalize(deviceID), now, hb.BatteryPercent, hb.StorageFreeBytes, hb.AgentVersion,
			hb.OsVersion, hb.SecurityPatch, hb.BatteryCycleCount, hb.Charging, hb.AgentVersionCode, hb.PolicyVersionSeen,
			hb.AppliedPolicyVersion, hb.PolicyApplyState, hb.PolicyApplyDetail,
			hb.IMEI, hb.MEID, hb.WifiMAC, hb.WifiSSID, hb.IPAddress, hb.Carrier, hb.SignalDBM, hb.ControlAvailable, caps,
			hb.SDKInt, hb.SupportedABIs, updatePause, pauseUntil)
		if err != nil {
			return fmt.Errorf("record heartbeat: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrDeviceNotFound
		}
		if err := p.failSurvivedWipesTx(ctx, tx, ids.Normalize(tenantID), ids.Normalize(deviceID), now); err != nil {
			return err
		}
		if hb.ReleaseConfirmed {
			return confirmReleaseTx(ctx, tx, ids.Normalize(tenantID), ids.Normalize(deviceID), now)
		}
		return nil
	})
}

const agentCommandColumns = `id::text, device_id::text, command_type, status, payload, created_at, expires_at`

func scanAgentCommand(row pgx.Row) (AgentCommand, error) {
	var c AgentCommand
	if err := row.Scan(&c.ID, &c.DeviceID, &c.Type, &c.Status, &c.Payload, &c.CreatedAt, &c.ExpiresAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AgentCommand{}, ErrCommandNotFound
		}
		return AgentCommand{}, err
	}
	if c.Payload == nil {
		c.Payload = map[string]any{}
	}
	return c, nil
}

// ClaimCommands hands the device its work and marks it sent in the same statement. It claims
// queued work AND work whose lease ran out, which is what makes delivery at-least-once: an
// agent that claims a command and then crashes before acknowledging it gets the same command
// again after ClaimLease. The agent must therefore be idempotent by command id (ADR 0031).
// SKIP LOCKED keeps two pollers from waiting on each other.
func (p *PG) ClaimCommands(ctx context.Context, tenantID, deviceID string, limit int, now time.Time) ([]AgentCommand, error) {
	if !ids.IsUUID(deviceID) {
		return nil, nil
	}
	out := make([]AgentCommand, 0, limit)
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		var retiredAt *time.Time
		err := tx.QueryRow(ctx, `SELECT retired_at FROM device WHERE id = $1 FOR UPDATE`, ids.Normalize(deviceID)).Scan(&retiredAt)
		if errors.Is(err, pgx.ErrNoRows) || retiredAt != nil {
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `WITH target AS (
			   SELECT id FROM command
			    WHERE device_id = $1 AND expires_at > $3
			      AND (status = 'queued' OR (status = 'sent' AND sent_at <= $3 - $4::interval))
			    ORDER BY created_at, id
			    FOR UPDATE SKIP LOCKED
			    LIMIT $2
			), updated AS (
			   UPDATE command SET status = 'sent', sent_at = $3
			    WHERE id IN (SELECT id FROM target)
			   RETURNING `+agentCommandColumns+`
			)
			SELECT id, device_id, command_type, status, payload, created_at, expires_at FROM updated ORDER BY created_at, id`,
			ids.Normalize(deviceID), limit, now, ClaimLease.String())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanAgentCommand(rows)
			if err != nil {
				return err
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AcknowledgeCommand records the result the device reports. Only an unexpired sent command
// (expires_at > now) can be acknowledged; a command that was already acknowledged as succeeded
// for the same (commandID, deviceID) is idempotent when re-acked with succeeded. Any other
// existing state (expired, past expires_at, cancelled, failed, queued) returns
// ErrCommandConflict, and an unknown or foreign command returns ErrCommandNotFound.
func (p *PG) AcknowledgeCommand(ctx context.Context, tenantID, deviceID, commandID, result, reason string, now time.Time) (AgentCommand, error) {
	if result != "succeeded" && result != "failed" {
		return AgentCommand{}, ErrCommandResult
	}
	if !ids.IsUUID(commandID) || !ids.IsUUID(deviceID) {
		return AgentCommand{}, ErrCommandNotFound
	}
	normCmd := ids.Normalize(commandID)
	normDev := ids.Normalize(deviceID)
	var failureReason string
	if result == "failed" {
		failureReason = strings.TrimSpace(reason)
	}
	var out AgentCommand
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		// Lock device FOR UPDATE before command, matching DispatchCommand and retireDeviceTx.
		var retiredAt *time.Time
		if err := tx.QueryRow(ctx, "SELECT retired_at FROM device WHERE id = $1 FOR UPDATE", normDev).Scan(&retiredAt); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrCommandNotFound
			}
			return fmt.Errorf("lock device: %w", err)
		}
		c, err := scanAgentCommand(tx.QueryRow(ctx, `UPDATE command
			   SET status = $3,
			       acknowledged_at = COALESCE(acknowledged_at, $4),
			       finished_at = $4,
			       failure_reason = NULLIF($5, '')
			 WHERE id = $1 AND device_id = $2 AND status = 'sent' AND expires_at > $4
			 RETURNING `+agentCommandColumns, normCmd, normDev, result, now, failureReason))
		if err == nil {
			if c.Type == CommandWipe && result == "succeeded" {
				// A successful wipe destroyed the operator's session along with everything
				// else on the device (ADR 0032). Close it in the same transaction, so custody
				// history does not keep a holder waiting for a logout that can never come.
				// Credentials are NOT revoked here: if retire_on_wipe is set in the command
				// payload, the sweeper retires the device after WipeRetireGracePeriod so an
				// agent that missed the 200 ack response can replay it cleanly.
				if _, err := tx.Exec(ctx, `UPDATE shift_session
					   SET ended_at = GREATEST($2::timestamptz, started_at), close_reason = 'wiped'
					 WHERE device_id = $1 AND ended_at IS NULL`, normDev, now); err != nil {
					return fmt.Errorf("close shift session on wipe: %w", err)
				}
			}
			if c.Type == CommandResumeKiosk && result == "succeeded" {
				if _, err := tx.Exec(ctx, "UPDATE device SET kiosk_paused_until = NULL WHERE id = $1", normDev); err != nil {
					return fmt.Errorf("clear kiosk_paused_until on resume_kiosk: %w", err)
				}
			}
			if c.Type == CommandResetPassword {
				// The device has the password now (or refused it): it must not outlive the
				// command in the database (ADR 0054).
				if _, err := tx.Exec(ctx, `UPDATE command SET payload = '{}'::jsonb WHERE id = $1`, c.ID); err != nil {
					return fmt.Errorf("scrub reset_password payload: %w", err)
				}
			}
			out = c
			return nil
		}
		if !errors.Is(err, ErrCommandNotFound) {
			return err
		}

		existing, err := scanAgentCommand(tx.QueryRow(ctx, `SELECT `+agentCommandColumns+`
			  FROM command
			 WHERE id = $1 AND device_id = $2`, normCmd, normDev))
		if err != nil {
			return err
		}
		if existing.Status == "succeeded" && result == "succeeded" {
			out = existing
			return nil
		}
		// The one outcome that may be taken back: the agent acks a wipe before it resets, and
		// reports here when the reset then does not happen.
		if existing.Type == CommandWipe && existing.Status == "succeeded" && result == "failed" {
			c, err := scanAgentCommand(tx.QueryRow(ctx, `UPDATE command SET status = 'failed', finished_at = $3,
				       failure_reason = $4
				 WHERE id = $1 AND device_id = $2
				   AND created_at >= (SELECT enrolled_at FROM device WHERE id = $2 AND retired_at IS NULL)
				 RETURNING `+agentCommandColumns, normCmd, normDev, now, wipeUnconfirmed+cmp.Or(failureReason, "the handset could not run the factory reset")))
			if errors.Is(err, ErrCommandNotFound) {
				return ErrCommandConflict
			}
			if err != nil {
				return err
			}
			out = c
			return p.raiseWipeFailedTx(ctx, tx, ids.Normalize(tenantID), normDev,
				"reported that the factory reset failed. Not confirmed: check the handset, then send the wipe again or release it.", now)
		}
		return ErrCommandConflict
	})
	if err != nil {
		return AgentCommand{}, err
	}
	return out, nil
}
