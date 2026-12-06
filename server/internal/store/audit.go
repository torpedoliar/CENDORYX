package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

// AuditActor names the initiator of an audited action. Identifier is what an operator
// recognises (an email today); ID pins the immutable admin record it belongs to, so a later
// email change cannot rewrite who did what.
type AuditActor struct {
	Kind       string // "admin" or "cli"
	Identifier string // email, or the command name
	ID         string // immutable admin id when known
	Role       string // optional: admin role for store-level capability checks
}

// recordAudit appends one immutable event inside an existing transaction. The runtime role
// holds only INSERT on audit_event (no SELECT, UPDATE or DELETE) and RLS defines no update
// or delete policy, so a row, once written, can never be changed through the API. The call is
// deliberately not exported: writes must never audit from a second, separately committable
// transaction, otherwise a mutation could succeed while its trace got lost.
//
// details is marshalled in Go rather than built with jsonb_build_object, because a bare
// parameter inside that function has no inferable type (SQLSTATE 42P18) and the shape stays
// reusable by actions other than the alert acknowledge.
func recordAudit(ctx context.Context, tx pgx.Tx, tenantID string, deviceID *string, actor AuditActor, action string, details map[string]string) error {
	payload := make(map[string]string, len(details)+1)
	for k, v := range details {
		payload[k] = v
	}
	if actor.ID != "" {
		payload["actor_id"] = actor.ID
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal audit details: %w", err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO audit_event (id, tenant_id, device_id, actor_type, actor_identifier, action, details)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6::jsonb)`,
		tenantID, deviceID, actor.Kind, actor.Identifier, action, string(raw))
	return err
}

// AuditEvent is one immutable record of an administrative action.
type AuditEvent struct {
	ID              string
	TenantID        string
	DeviceID        *string
	ActorType       string
	ActorIdentifier string
	Action          string
	Details         map[string]any
	OccurredAt      time.Time
}

// AuditPage carries one page plus an opaque next token.
type AuditPage struct {
	Events    []AuditEvent
	NextToken string
}

// AuditStore is the narrow read interface for the audit trail. Writes happen inside the
// mutation they describe (recordAudit), never through a separate call.
type AuditStore interface {
	ListAuditEvents(ctx context.Context, tenantID string, pageSize int, pageToken string) (AuditPage, error)
	RecordAdminAudit(ctx context.Context, tenantID string, actor AuditActor, action string, details map[string]string, now time.Time) error
}

const auditColumns = `id::text, tenant_id::text, device_id::text, actor_type, actor_identifier, action, details, occurred_at`

// ListAuditEvents pages the trail newest first. RLS pins it to the session tenant, so a
// request can never widen the view; the composite index (tenant_id, occurred_at DESC) serves
// the predicate RLS injects.
func (p *PG) ListAuditEvents(ctx context.Context, tenantID string, pageSize int, pageToken string) (AuditPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return AuditPage{}, err
	}
	out := AuditPage{Events: make([]AuditEvent, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+auditColumns+`
		  FROM audit_event
		 ORDER BY occurred_at DESC, id DESC
		 LIMIT $1 OFFSET $2`, pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e AuditEvent
			var raw []byte
			if err := rows.Scan(&e.ID, &e.TenantID, &e.DeviceID, &e.ActorType, &e.ActorIdentifier, &e.Action, &raw, &e.OccurredAt); err != nil {
				return err
			}
			e.Details = map[string]any{}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &e.Details); err != nil {
					return fmt.Errorf("decode audit details: %w", err)
				}
			}
			out.Events = append(out.Events, e)
		}
		return rows.Err()
	})
	if err != nil {
		return AuditPage{}, err
	}
	if len(out.Events) > pageSize {
		out.Events = out.Events[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// RecordAdminAudit writes one admin action into the trail under its own transaction
// (ADR 0025). It exists for the rare admin mutation that has no other row to be atomic
// with — the file upload — where the audit IS the record of the action.
func (p *PG) RecordAdminAudit(ctx context.Context, tenantID string, actor AuditActor, action string, details map[string]string, now time.Time) error {
	if !ids.IsUUID(tenantID) {
		return ErrInvalidTenant
	}
	return p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		return recordAudit(ctx, tx, ids.Normalize(tenantID), nil, actor, action, details)
	})
}
