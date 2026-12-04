package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Outbox event upload (agent-v1 §8, ADR 0044). The server is the authority on shapes: an
// event whose payload does not match its kind is REJECTED (dropped by the agent), a replay
// is a DUPLICATE, and an out-of-order sequence is a RETRY so the agent can re-sort without
// losing anything. Everything happens in one tenant-scoped transaction that also advances
// device.event_seq, so two concurrent uploads cannot both claim the same order.
var ErrEventBatchTooLarge = errors.New("event batch exceeds the protocol limits")

// Dispositions as the agent sees them.
const (
	EventAccepted   = "ACCEPTED"
	EventDuplicate  = "DUPLICATE"
	EventRejected   = "REJECTED"
	EventRetry      = "RETRY"
	maxEventBatch   = 100
	maxEventPayload = 16 << 10 // 16 KiB per event payload
	// maxClockSkew is how far a device clock may be ahead before its event is refused
	// outright; anything above a five-minute margin (below this bound) is clamped.
	maxClockSkew = 24 * time.Hour
)

// AgentEvent is one event from the device outbox.
type AgentEvent struct {
	ClientEventID string
	Kind          string
	Sequence      int64
	Payload       []byte // a JSON object, validated per kind below
	OccurredAt    time.Time
}

// EventResult is the per-event answer, in the order the agent sent them.
type EventResult struct {
	ClientEventID string
	Disposition   string
	Reason        string
}

// lifecycleEvents is the closed set of lifecycle names the server accepts. A name outside
// it is a REJECT: the outbox is not a place for agent-chosen text to accumulate.
var lifecycleEvents = map[string]bool{
	"enrolled": true, "rekeyed": true, "outbox_overflow": true, "started": true,
	"kiosk_exit": true, "kiosk_resumed": true, "kiosk_exit_pin_failed": true,
	"kiosk_prereq_installed": true, "kiosk_prereq_failed": true,
}

// validateAgentEvent applies the per-kind whitelist. Anything outside the whitelist is a
// REJECT, never a best-effort partial store: the server never stores shapes it has not
// defined (same discipline as the heartbeat apply detail, ADR 0041). Both kinds are
// re-encoded from whitelisted fields, so an extra key an agent adds never lands in jsonb.
func validateAgentEvent(e AgentEvent, now time.Time) (json.RawMessage, string) {
	if !ids.IsUUID(e.ClientEventID) {
		return nil, "client_event_id must be a UUID"
	}
	if e.Sequence < 0 {
		return nil, "sequence must be >= 0"
	}
	if len(e.Payload) > maxEventPayload {
		return nil, "payload exceeds the per-event limit"
	}
	// A device clock that is far in the future would poison every ordering that trusts
	// occurred_at; telemetry older than the agent's own 30-day outbox cap is refused too.
	// Late custody uploads are accepted by design (they are marked late), so custody uses a
	// generous 365-day backstop before refusing; telemetry remains bounded to 31 days.
	pastBound := 31 * 24 * time.Hour
	if e.Kind == "shift_login" || e.Kind == "shift_logout" {
		pastBound = 365 * 24 * time.Hour
	}
	if e.OccurredAt.IsZero() || e.OccurredAt.After(now.Add(maxClockSkew)) ||
		e.OccurredAt.Before(now.Add(-pastBound)) {
		return nil, "occurred_at is outside the accepted window"
	}
	var raw map[string]any
	if err := json.Unmarshal(e.Payload, &raw); err != nil || raw == nil {
		return nil, "payload must be a JSON object"
	}
	switch e.Kind {
	case "policy_applied":
		version, ok := raw["version"].(float64)
		if !ok || version < 1 || version != float64(int64(version)) {
			return nil, "policy_applied requires an integer version >= 1"
		}
		state, ok := raw["state"].(string)
		if !ok || (state != "applied" && state != "partial") {
			return nil, "policy_applied requires state applied|partial"
		}
		out, err := json.Marshal(map[string]any{"version": int64(version), "state": state})
		if err != nil {
			return nil, "payload encoding failed"
		}
		return out, ""
	case "agent_lifecycle":
		event, ok := raw["event"].(string)
		if !ok || !lifecycleEvents[event] {
			return nil, "agent_lifecycle requires a known event name"
		}
		clean := map[string]any{"event": event}
		if count, ok := raw["count"]; ok && count != nil {
			c, ok := count.(float64)
			if !ok || c < 1 || c != float64(int64(c)) {
				return nil, "agent_lifecycle count must be a positive integer"
			}
			clean["count"] = int64(c)
		}
		if event == "kiosk_prereq_installed" || event == "kiosk_prereq_failed" {
			if pv, ok := raw["policy_version"]; ok && pv != nil {
				v, ok := pv.(float64)
				if !ok || v < 1 || v != float64(int64(v)) {
					return nil, "agent_lifecycle policy_version must be a positive integer"
				}
				clean["policy_version"] = int64(v)
			}
			if rid, ok := raw["release_id"]; ok && rid != nil {
				s, ok := rid.(string)
				if !ok || !ids.IsUUID(s) {
					return nil, "agent_lifecycle release_id must be a UUID"
				}
				clean["release_id"] = ids.Normalize(s)
			}
			if pkg, ok := raw["package"]; ok && pkg != nil {
				s, ok := pkg.(string)
				s = strings.TrimSpace(s)
				if !ok || s == "" || len(s) > 200 {
					return nil, "agent_lifecycle package must be 1..200 characters"
				}
				clean["package"] = s
			}
			if reason, ok := raw["reason"]; ok && reason != nil {
				s, ok := reason.(string)
				if !ok {
					return nil, "agent_lifecycle reason must be a string"
				}
				s = strings.TrimSpace(s)
				if len(s) > 200 {
					s = s[:200]
				}
				if s != "" {
					clean["reason"] = s
				}
			}
		}
		out, err := json.Marshal(clean)
		if err != nil {
			return nil, "payload encoding failed"
		}
		return out, ""
	case "location":
		lat, latOk := raw["lat"].(float64)
		lng, lngOk := raw["lng"].(float64)
		if !latOk || !lngOk || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
			return nil, "location requires lat within -90..90 and lng within -180..180"
		}
		clean := map[string]any{"lat": lat, "lng": lng}
		if acc, ok := raw["accuracy_m"].(float64); ok && acc >= 0 && acc <= 100000 {
			clean["accuracy_m"] = acc
		}
		out, err := json.Marshal(clean)
		if err != nil {
			return nil, "payload encoding failed"
		}
		return out, ""
	case "shift_login":
		operator, ok := raw["operator"].(string)
		if !ok || len(operator) == 0 || len(operator) > 64 || strings.TrimSpace(operator) != operator {
			return nil, "shift_login requires an operator employee id of 1..64 characters"
		}
		out, err := json.Marshal(map[string]any{"operator": operator})
		if err != nil {
			return nil, "payload encoding failed"
		}
		return out, ""
	case "shift_logout":
		session, ok := raw["session_client_event_id"].(string)
		if !ok || !ids.IsUUID(session) {
			return nil, "shift_logout requires a session_client_event_id UUID"
		}
		out, err := json.Marshal(map[string]any{"session_client_event_id": ids.Normalize(session)})
		if err != nil {
			return nil, "payload encoding failed"
		}
		return out, ""
	default:
		return nil, "unknown event kind"
	}
}

// processShiftEvent applies one custody event INSIDE the upload transaction, so the stored
// event and the session change are atomic (ADR 0009, agent-v1 §8). A non-empty disposition
// means "do not store the event" (REJECTED for an unknown operator, RETRY when a logout
// references a login that has not arrived).
func (p *PG) processShiftEvent(ctx context.Context, tx pgx.Tx, tenantID, deviceID string, e AgentEvent, now time.Time) (string, string, error) {
	var payload map[string]any
	if err := json.Unmarshal(e.Payload, &payload); err != nil {
		return EventRejected, "payload is not an object", nil
	}
	tn, dn := ids.Normalize(tenantID), ids.Normalize(deviceID)
	switch e.Kind {
	case "shift_login":
		employeeID, _ := payload["operator"].(string)
		var operatorID, siteID, operatorEmployeeID, operatorName string
		var deviceMode string
		err := tx.QueryRow(ctx, `SELECT o.id::text, o.site_id::text, o.employee_id, o.name, g.device_mode
			  FROM operator o
			  JOIN device d ON d.tenant_id = o.tenant_id AND d.site_id = o.site_id
			  JOIN device_group g ON g.tenant_id = d.tenant_id AND g.id = d.group_id
			 WHERE d.id = $1 AND o.employee_id = $2 AND o.active`, dn, employeeID).
			Scan(&operatorID, &siteID, &operatorEmployeeID, &operatorName, &deviceMode)
		if err == nil && deviceMode != "shared_login" {
			// Named custody must not be recorded on dedicated or anonymous devices. This is
			// a configuration mismatch, not an unknown employee, so it gets its own alert
			// type rather than reusing operator.unknown (which a later unknown-employee
			// rejection still raises below).
			if aerr := p.raiseCustodyAlert(ctx, tx, tn, dn, "shift.not_shared_mode", "warning",
				"Shift login refused: device is not in shared-login mode", now.UTC()); aerr != nil {
				return "", "", fmt.Errorf("raise non-login-mode alert: %w", aerr)
			}
			return EventRejected, "unknown_operator", nil
		}
		if errors.Is(err, pgxErrNoRows) {
			// ADR 0009: an employee the server does not know cannot be stored (operator_id
			// is NOT NULL), so the event is rejected AND the admin is told about it.
			if aerr := p.raiseCustodyAlert(ctx, tx, tn, dn, "operator.unknown", "warning",
				"Shift login refused: unknown or inactive operator "+sanitizeAlertEmployeeID(employeeID), now.UTC()); aerr != nil {
				return "", "", fmt.Errorf("raise unknown-operator alert: %w", aerr)
			}
			return EventRejected, "unknown_operator", nil
		}
		if err != nil {
			return "", "", fmt.Errorf("resolve operator: %w", err)
		}
		started := e.OccurredAt.UTC()
		var latestStarted *time.Time
		if err := tx.QueryRow(ctx, `SELECT started_at FROM shift_session
			  WHERE tenant_id = $1::uuid AND ended_at IS NULL AND started_at > $2::timestamptz
			  AND (operator_id = $3::uuid OR device_id = $4::uuid)
			  ORDER BY started_at DESC LIMIT 1`, tn, started, operatorID, dn).Scan(&latestStarted); err != nil && !errors.Is(err, pgxErrNoRows) {
			return "", "", fmt.Errorf("check newer shift: %w", err)
		}
		if latestStarted != nil {
			return "", "", nil // stale offline login never replaces newer custody for the same operator/device
		}
		// One operator on one device and one operator per device (partial unique indexes of
		// 0001): close the sessions this login replaces before inserting. GREATEST keeps the
		// CHECK (ended_at >= started_at) satisfied under device clock skew.
		if _, err := tx.Exec(ctx, `UPDATE shift_session
			   SET ended_at = GREATEST($3::timestamptz, started_at), close_reason = 'replaced_on_other_device'
			 WHERE tenant_id = $1::uuid AND operator_id = $2::uuid AND ended_at IS NULL
			   AND client_event_id <> $4::uuid`, tn, operatorID, started, ids.Normalize(e.ClientEventID)); err != nil {
			return "", "", fmt.Errorf("close operator session: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE shift_session
			   SET ended_at = GREATEST($3::timestamptz, started_at), close_reason = 'replaced'
			 WHERE tenant_id = $1::uuid AND device_id = $2::uuid AND ended_at IS NULL
			   AND client_event_id <> $4::uuid`, tn, dn, started, ids.Normalize(e.ClientEventID)); err != nil {
			return "", "", fmt.Errorf("close device session: %w", err)
		}
		// The identity the session opens with is snapshotted (migration 0023): custody
		// history records who held the device at the time, so a later rename or
		// employee-id change must never rewrite it.
		if _, err := tx.Exec(ctx, `INSERT INTO shift_session
				(id, tenant_id, site_id, device_id, operator_id, client_event_id, started_at, operator_employee_id, operator_name)
				VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8)
				ON CONFLICT (tenant_id, device_id, client_event_id) DO NOTHING`,
			tn, siteID, dn, operatorID, ids.Normalize(e.ClientEventID), started, operatorEmployeeID, operatorName); err != nil {
			return "", "", fmt.Errorf("open shift session: %w", err)
		}
		return "", "", nil
	case "shift_logout":
		sessionRef, _ := payload["session_client_event_id"].(string)
		tag, err := tx.Exec(ctx, `UPDATE shift_session
			   SET ended_at = GREATEST($4::timestamptz, started_at), close_reason = 'logout'
			 WHERE tenant_id = $1::uuid AND device_id = $2::uuid AND client_event_id = $3::uuid
			   AND ended_at IS NULL`, tn, dn, ids.Normalize(sessionRef), e.OccurredAt.UTC())
		if err != nil {
			return "", "", fmt.Errorf("close shift session: %w", err)
		}
		if tag.RowsAffected() > 0 {
			return "", "", nil
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM shift_session
			   WHERE tenant_id = $1::uuid AND device_id = $2::uuid AND client_event_id = $3::uuid)`,
			tn, dn, ids.Normalize(sessionRef)).Scan(&exists); err != nil {
			return "", "", fmt.Errorf("check shift session: %w", err)
		}
		if exists {
			return "", "", nil // already closed: a replay of the same logout is harmless
		}
		var rejectedLogin bool
		// Any refused shift_login — unknown operator or validation failure — is permanent:
		// closing a session that never opened is a harmless no-op, never an infinite RETRY.
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_event
			   WHERE tenant_id = $1::uuid AND device_id = $2::uuid AND client_event_id = $3::uuid
			   AND kind = 'shift_login' AND payload ? 'rejected')`,
			tn, dn, ids.Normalize(sessionRef)).Scan(&rejectedLogin); err != nil {
			return "", "", fmt.Errorf("check rejected shift login: %w", err)
		}
		if rejectedLogin {
			return "", "", nil // rejected login is permanent: close is a harmless no-op
		}
		return EventRetry, "login_missing", nil
	}
	return "", "", nil
}

// sanitizeAlertEmployeeID makes an agent-supplied employee id safe to quote in an alert
// summary: control characters are dropped (a malformed payload must not smuggle terminal
// junk into the admin's alert list) and the text is capped at 64 runes, mirroring the
// validation bound.
func sanitizeAlertEmployeeID(raw string) string {
	clean := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	if runes := []rune(clean); len(runes) > 64 {
		clean = string(runes[:64])
	}
	return clean
}

// raiseCustodyAlert inserts an open alert unless the same device already has an open alert
// of the same type raised within the last hour: a device retrying a refused login every
// minute must not flood the admin's queue, and one open alert is all the attention an
// ongoing misconfiguration needs. Acknowledging or resolving the alert reopens the tap, and
// so does waiting an hour. Runs inside the upload transaction; a freshly raised alert also
// enqueues the configured Email/Telegram notifications (ADR 0010) in the same transaction.
func (p *PG) raiseCustodyAlert(ctx context.Context, tx pgx.Tx, tenantID, deviceID, alertType, severity, summary string, now time.Time) error {
	var open bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert
		    WHERE tenant_id = $1::uuid AND device_id = $2::uuid AND type = $3
		      AND status = 'open' AND raised_at > $4)`,
		tenantID, deviceID, alertType, now.Add(-time.Hour)).Scan(&open); err != nil {
		return fmt.Errorf("check open alert: %w", err)
	}
	if open {
		return nil
	}
	var alertID string
	if err := tx.QueryRow(ctx, `INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary, raised_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, 'open', $5, $6)
			RETURNING id::text`,
		tenantID, deviceID, alertType, severity, summary, now.UTC()).Scan(&alertID); err != nil {
		return fmt.Errorf("raise alert: %w", err)
	}
	if err := p.enqueueAlertNotifications(ctx, tx, tenantID, alertID, alertType, severity, summary, now); err != nil {
		return err
	}
	return nil
}

// UploadEvents stores a batch in order. The per-event dispositions follow agent-v1 §8:
// ACCEPTED / DUPLICATE (safe to drop) / REJECTED (drop, log) / RETRY (keep, resend).
// The second return value is the device's event-sequence watermark after the batch; the
// upload response carries it so an agent whose local counter fell behind (identity kept,
// counter reset) can renumber its unseen events past it (agent-v1 §8 recovery).
func (p *PG) UploadEvents(ctx context.Context, tenantID, deviceID string, events []AgentEvent, now time.Time) ([]EventResult, int64, error) {
	if !ids.IsUUID(tenantID) {
		return nil, 0, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return nil, 0, ErrDeviceNotFound
	}
	if len(events) > maxEventBatch {
		return nil, 0, ErrEventBatchTooLarge
	}
	results := make([]EventResult, 0, len(events))
	watermark := int64(0)
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		// Serialize concurrent uploads of one device on its event_seq row. The watermark
		// starts at -1 (migration 0018) because sequence 0 is a valid first event.
		var lastSeq int64
		if err := tx.QueryRow(ctx, "SELECT event_seq FROM device WHERE id = $1 FOR UPDATE", ids.Normalize(deviceID)).Scan(&lastSeq); err != nil {
			if errors.Is(err, pgxErrNoRows) {
				return ErrDeviceNotFound
			}
			return fmt.Errorf("lock device for upload: %w", err)
		}
		results = results[:0]
		for _, e := range events {
			// Clamp a device clock that is ahead by more than a margin (but within the skew
			// tolerance) to server time BEFORE validation and processing; shift sessions use
			// this value, so a wrong clock cannot open a session in the future.
			if e.OccurredAt.After(now.Add(5*time.Minute)) && !e.OccurredAt.After(now.Add(maxClockSkew)) {
				e.OccurredAt = now.UTC()
			}
			res := EventResult{ClientEventID: e.ClientEventID, Disposition: EventRetry}
			payload, why := validateAgentEvent(e, now)
			if why != "" {
				res.Disposition = EventRejected
				res.Reason = why
				// A refused shift_login must leave a receipt even when it never reached the
				// shift pipeline: a later logout that references this client_event_id would
				// otherwise RETRY login_missing forever. The receipt mirrors the
				// unknown_operator case and carries no payload data.
				if e.Kind == "shift_login" {
					if _, rerr := tx.Exec(ctx, `INSERT INTO device_event
					    (id, tenant_id, device_id, client_event_id, kind, sequence, payload, occurred_at, created_at)
					    VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8)
					    ON CONFLICT (tenant_id, device_id, client_event_id) DO NOTHING`,
						ids.Normalize(tenantID), ids.Normalize(deviceID), ids.Normalize(e.ClientEventID),
						e.Kind, e.Sequence, []byte(`{"rejected":"invalid_login"}`), e.OccurredAt.UTC(), now.UTC()); rerr != nil {
						return fmt.Errorf("store invalid-login receipt: %w", rerr)
					}
				}
			} else {
				switch {
				case e.Sequence <= lastSeq:
					// Already covered (or older than anything stored): replay of an
					// accepted batch answers DUPLICATE, genuinely stale data RETRYs.
					var seen bool
					var rejectedReason string
					if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_event
						            WHERE device_id = $1 AND client_event_id = $2),
						            COALESCE((SELECT payload->>'rejected' FROM device_event
						                WHERE device_id = $1 AND client_event_id = $2), '')`,
						ids.Normalize(deviceID), ids.Normalize(e.ClientEventID)).Scan(&seen, &rejectedReason); err != nil {
						return fmt.Errorf("check event replay: %w", err)
					}
					if seen {
						if rejectedReason != "" {
							res.Disposition = EventRejected
							res.Reason = rejectedReason
						} else {
							res.Disposition = EventDuplicate
						}
					} else {
						res.Disposition = EventRetry
						res.Reason = "out_of_order"
					}
				default:
					// Custody events change shift_session in the SAME transaction; a refusal
					// (unknown operator, logout before login) is reported without storing it.
					if e.Kind == "shift_login" || e.Kind == "shift_logout" {
						disp, why, perr := p.processShiftEvent(ctx, tx, tenantID, deviceID, e, now)
						if perr != nil {
							return fmt.Errorf("process shift event: %w", perr)
						}
						if disp != "" {
							res.Disposition = disp
							res.Reason = why
							if (disp == EventRejected && why == "unknown_operator") || (disp == EventRetry && why == "login_missing") {
								// A permanently refused or never-arriving custody event still consumes its
								// sequence. Keep a minimal receipt (not the supplied employee ID) so later
								// events are not wedged and a lost response replays idempotently. The
								// logout case prevents a permanently missing login from causing an infinite
								// RETRY loop around a rejected/missing reference.
								if _, err := tx.Exec(ctx, `INSERT INTO device_event
								    (id, tenant_id, device_id, client_event_id, kind, sequence, payload, occurred_at, created_at)
								    VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8)
								    ON CONFLICT (tenant_id, device_id, client_event_id) DO NOTHING`,
									ids.Normalize(tenantID), ids.Normalize(deviceID), ids.Normalize(e.ClientEventID),
									e.Kind, e.Sequence, []byte(`{"rejected":"`+why+`"}`), e.OccurredAt.UTC(), now.UTC()); err != nil {
									return fmt.Errorf("store rejected shift receipt: %w", err)
								}
								lastSeq = e.Sequence
							}
							break
						}
					}
					_, err := tx.Exec(ctx, `INSERT INTO device_event
					            (id, tenant_id, device_id, client_event_id, kind, sequence, payload, occurred_at, created_at)
					            VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8)
					            ON CONFLICT (tenant_id, device_id, client_event_id) DO NOTHING`,
						ids.Normalize(tenantID), ids.Normalize(deviceID), ids.Normalize(e.ClientEventID),
						e.Kind, e.Sequence, payload, e.OccurredAt.UTC(), now.UTC())
					if err != nil {
						return fmt.Errorf("store event: %w", err)
					}
					// ON CONFLICT DO NOTHING does not report whether the row landed; the
					// replay check above ran for old sequences only, so check explicitly.
					var stored bool
					if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_event
					            WHERE device_id = $1 AND client_event_id = $2)`,
						ids.Normalize(deviceID), ids.Normalize(e.ClientEventID)).Scan(&stored); err != nil {
						return fmt.Errorf("confirm event stored: %w", err)
					}
					if stored && e.Kind == "location" {
						// Geofence (T10): the server owns the fence — the site's circle —
						// and evaluates INSIDE the upload transaction, so the alert and the
						// event that triggered it are atomic.
						if gerr := p.checkGeofence(ctx, tx, tenantID, deviceID, payload); gerr != nil {
							return fmt.Errorf("geofence check: %w", gerr)
						}
					}
					if stored && e.Kind == "agent_lifecycle" {
						var ev struct {
							Event string `json:"event"`
						}
						if err := json.Unmarshal(payload, &ev); err == nil {
							switch ev.Event {
							case "kiosk_exit":
								until := e.OccurredAt.UTC().Add(15 * time.Minute)
								maxUntil := now.UTC().Add(24 * time.Hour)
								if until.After(maxUntil) {
									until = maxUntil
								}
								if _, err := tx.Exec(ctx, `UPDATE device
									   SET kiosk_paused_until = LEAST(GREATEST(COALESCE(kiosk_paused_until, '-infinity'::timestamptz), $2::timestamptz), $3::timestamptz)
									 WHERE id = $1`, ids.Normalize(deviceID), until, maxUntil); err != nil {
									return fmt.Errorf("update kiosk_paused_until on kiosk_exit: %w", err)
								}
							case "kiosk_resumed":
								if _, err := tx.Exec(ctx, `UPDATE device SET kiosk_paused_until = NULL WHERE id = $1`, ids.Normalize(deviceID)); err != nil {
									return fmt.Errorf("clear kiosk_paused_until on kiosk_resumed: %w", err)
								}
							}
						}
					}
					if stored {
						res.Disposition = EventAccepted
						lastSeq = e.Sequence
					} else {
						res.Disposition = EventDuplicate
					}
				}
			}
			results = append(results, res)
		}
		if _, err := tx.Exec(ctx, "UPDATE device SET event_seq = $1 WHERE id = $2 AND event_seq < $1",
			lastSeq, ids.Normalize(deviceID)); err != nil {
			return fmt.Errorf("advance event_seq: %w", err)
		}
		watermark = lastSeq
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return results, watermark, nil
}

// AppInfo is one installed package as the agent reports it.
type AppInfo struct {
	Package           string
	VersionName       string
	VersionCode       int64
	System            bool
	Label             string
	Launchable        *bool
	Categories        []string
	DefaultCategories []string
	ReportedAt        time.Time
}

// maxInventoryApps bounds one report (protocol: a phone has a few hundred packages at most).
const maxInventoryApps = 500

// ReplaceApps stores one device's application inventory as a snapshot: the old list is
// deleted and the new one inserted in the same tenant-scoped transaction, so a half report
// never leaves a mixed list. Returns how many packages were stored.
func (p *PG) ReplaceApps(ctx context.Context, tenantID, deviceID string, apps []AppInfo, now time.Time) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return 0, ErrDeviceNotFound
	}
	if len(apps) > maxInventoryApps {
		return 0, ErrEventBatchTooLarge
	}
	tn, dn := ids.Normalize(tenantID), ids.Normalize(deviceID)
	reportedAt := now.UTC()
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM device WHERE id = $1)", dn).Scan(&exists); err != nil {
			return fmt.Errorf("check device: %w", err)
		}
		if !exists {
			return ErrDeviceNotFound
		}
		if _, err := tx.Exec(ctx, "DELETE FROM device_app WHERE device_id = $1", dn); err != nil {
			return fmt.Errorf("clear inventory: %w", err)
		}
		// One row per package: a payload that repeats a package keeps the last entry. The
		// runtime role has no UPDATE grant on this table (a report is replace, not upsert),
		// so duplicates are collapsed here instead of relying on ON CONFLICT DO UPDATE.
		seen := make(map[string]AppInfo, len(apps))
		for _, app := range apps {
			seen[app.Package] = app
		}
		for _, app := range seen {
			cats := app.Categories
			if cats == nil {
				cats = []string{}
			}
			defCats := app.DefaultCategories
			if defCats == nil {
				defCats = []string{}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO device_app
			            (id, tenant_id, device_id, package_name, version_name, version_code, is_system, reported_at, label, launchable, categories, default_categories)
			            VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, NULLIF($4, ''), $5, $6, $7, $8, $9, $10, $11)`,
				tn, dn, app.Package, app.VersionName, app.VersionCode, app.System, reportedAt, app.Label, app.Launchable, cats, defCats); err != nil {
				return fmt.Errorf("store app: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(apps), nil
}

// ListApps returns one device's inventory, package name order, tenant-scoped by RLS.
func (p *PG) ListApps(ctx context.Context, tenantID, deviceID string) ([]AppInfo, error) {
	if !ids.IsUUID(deviceID) {
		return nil, ErrDeviceNotFound
	}
	out := make([]AppInfo, 0, 64)
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT package_name, COALESCE(version_name, ''), COALESCE(version_code, 0), is_system,
		       label, launchable, categories, default_categories, reported_at
		  FROM device_app WHERE device_id = $1 ORDER BY package_name`, ids.Normalize(deviceID))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var app AppInfo
			if err := rows.Scan(&app.Package, &app.VersionName, &app.VersionCode, &app.System,
				&app.Label, &app.Launchable, &app.Categories, &app.DefaultCategories, &app.ReportedAt); err != nil {
				return err
			}
			if app.Categories == nil {
				app.Categories = []string{}
			}
			if app.DefaultCategories == nil {
				app.DefaultCategories = []string{}
			}
			out = append(out, app)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CountApps returns how many packages were last reported for a device (0 when never).
func (p *PG) CountApps(ctx context.Context, tenantID, deviceID string) (int, error) {
	var n int
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM device_app WHERE device_id = $1", ids.Normalize(deviceID)).Scan(&n)
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// ListDeviceLocations returns a device's recorded fixes, newest first, bounded by limit
// (T10). Location events are append-only device_event rows; the dashboard mirrors the
// tail, so there is no pagination — a device reports a handful of fixes per sync pass.
// An unknown or foreign-tenant device yields an empty list, exactly like ListApps: RLS
// already hides rows it should not see.
func (p *PG) ListDeviceLocations(ctx context.Context, tenantID, deviceID string, limit int) ([]DeviceLocation, error) {
	if !ids.IsUUID(deviceID) {
		return nil, ErrDeviceNotFound
	}
	if limit < 1 || limit > 500 {
		limit = 200
	}
	out := make([]DeviceLocation, 0, 16)
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT (payload->>'lat')::float8, (payload->>'lng')::float8,
		       (payload->>'accuracy_m')::float8, occurred_at
		  FROM device_event
		 WHERE device_id = $1 AND kind = 'location'
		 ORDER BY occurred_at DESC, sequence DESC
		 LIMIT $2`, ids.Normalize(deviceID), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var loc DeviceLocation
			var accuracy *float64
			if err := rows.Scan(&loc.Lat, &loc.Lng, &accuracy, &loc.OccurredAt); err != nil {
				return err
			}
			loc.AccuracyM = accuracy
			out = append(out, loc)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
