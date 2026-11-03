package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	// Late custody uploads are accepted by design (they are marked late), so the past bound
	// is generous.
	if e.OccurredAt.IsZero() || e.OccurredAt.After(now.Add(time.Hour)) ||
		e.OccurredAt.Before(now.Add(-31*24*time.Hour)) {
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
		out, err := json.Marshal(clean)
		if err != nil {
			return nil, "payload encoding failed"
		}
		return out, ""
	default:
		return nil, "unknown event kind"
	}
}

// UploadEvents stores a batch in order. The per-event dispositions follow agent-v1 §8:
// ACCEPTED / DUPLICATE (safe to drop) / REJECTED (drop, log) / RETRY (keep, resend).
func (p *PG) UploadEvents(ctx context.Context, tenantID, deviceID string, events []AgentEvent, now time.Time) ([]EventResult, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	if !ids.IsUUID(deviceID) {
		return nil, ErrDeviceNotFound
	}
	if len(events) > maxEventBatch {
		return nil, ErrEventBatchTooLarge
	}
	results := make([]EventResult, 0, len(events))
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
			res := EventResult{ClientEventID: e.ClientEventID, Disposition: EventRetry}
			payload, why := validateAgentEvent(e, now)
			if why != "" {
				res.Disposition = EventRejected
				res.Reason = why
			} else {
				switch {
				case e.Sequence <= lastSeq:
					// Already covered (or older than anything stored): replay of an
					// accepted batch answers DUPLICATE, genuinely stale data RETRYs.
					var seen bool
					if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device_event
					            WHERE device_id = $1 AND client_event_id = $2)`,
						ids.Normalize(deviceID), ids.Normalize(e.ClientEventID)).Scan(&seen); err != nil {
						return fmt.Errorf("check event replay: %w", err)
					}
					if seen {
						res.Disposition = EventDuplicate
					} else {
						res.Disposition = EventRetry
						res.Reason = "out_of_order"
					}
				default:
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
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}
