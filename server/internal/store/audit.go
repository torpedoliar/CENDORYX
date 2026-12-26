package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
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
	// Filled by ListAuditEvents from rows that still exist; never stored.
	ActorName string
	Targets   []AuditTarget
}

// AuditTarget is what an event acted on. Name is empty once the thing is gone.
type AuditTarget struct {
	Type string `json:"type"` // "device", "group", "operator" or "admin"
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// AuditFilter narrows the trail; an empty field does not filter.
type AuditFilter struct {
	Actor  string    // admin id, or the recorded actor identifier (email, "device:<id>", ...)
	Target string    // id of a device, group, operator or admin
	From   time.Time // inclusive
	To     time.Time // exclusive
}

// AuditPage carries one page plus an opaque next token.
type AuditPage struct {
	Events    []AuditEvent
	NextToken string
}

// AuditStore is the narrow read interface for the audit trail. Writes happen inside the
// mutation they describe (recordAudit), never through a separate call.
type AuditStore interface {
	ListAuditEvents(ctx context.Context, tenantID string, filter AuditFilter, pageSize int, pageToken string) (AuditPage, error)
	RecordAdminAudit(ctx context.Context, tenantID string, actor AuditActor, action string, details map[string]string, now time.Time) error
}

const auditColumns = `id::text, tenant_id::text, device_id::text, actor_type, actor_identifier, action, details, occurred_at`

// ListAuditEvents pages the trail newest first. RLS pins it to the session tenant, so a
// request can never widen the view; the composite index (tenant_id, occurred_at DESC) serves
// the predicate RLS injects. The page token is the last row's position, not an offset, so
// events recorded between two pages never repeat or push out an older one.
func (p *PG) ListAuditEvents(ctx context.Context, tenantID string, filter AuditFilter, pageSize int, pageToken string) (AuditPage, error) {
	afterAt, afterID, err := decodeAuditToken(pageToken)
	if err != nil {
		return AuditPage{}, err
	}
	target := filter.Target
	if ids.IsUUID(target) {
		target = ids.Normalize(target)
	}
	optional := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	out := AuditPage{Events: make([]AuditEvent, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+auditColumns+`
		  FROM audit_event
		 WHERE ($1::text = '' OR details->>'actor_id' = $1 OR actor_identifier = $1)
		   AND ($2::text = '' OR $2 IN (device_id::text, details->>'device_id', details->>'group_id',
		        details->>'from_group_id', details->>'to_group_id', details->>'operator_id',
		        details->>'target_admin_id', details->>'admin_id'))
		   AND ($3::timestamptz IS NULL OR occurred_at >= $3)
		   AND ($4::timestamptz IS NULL OR occurred_at < $4)
		   AND ($5::timestamptz IS NULL OR (occurred_at, id) < ($5, $6::uuid))
		 ORDER BY occurred_at DESC, id DESC
		 LIMIT $7`, filter.Actor, target, optional(filter.From), optional(filter.To), optional(afterAt), afterID, pageSize+1)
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
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out.Events) > pageSize {
			out.Events = out.Events[:pageSize]
			last := out.Events[pageSize-1]
			out.NextToken = encodeAuditToken(last.OccurredAt, last.ID)
		}
		return nameAuditEvents(ctx, tx, ids.Normalize(tenantID), out.Events)
	})
	if err != nil {
		return AuditPage{}, err
	}
	return out, nil
}

func encodeAuditToken(at time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id))
}

// decodeAuditToken returns the zero time and a NULL id for the first page.
func decodeAuditToken(token string) (time.Time, *string, error) {
	if token == "" {
		return time.Time{}, nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return time.Time{}, nil, ErrInvalidToken
	}
	stamp, id, _ := strings.Cut(string(raw), "|")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || !ids.IsUUID(id) {
		return time.Time{}, nil, ErrInvalidToken
	}
	return at, &id, nil
}

// auditTargetKeys are the detail keys that point at something with a name.
var auditTargetKeys = []struct{ key, kind string }{
	{"device_id", "device"}, {"group_id", "group"}, {"from_group_id", "group"}, {"to_group_id", "group"},
	{"operator_id", "operator"}, {"target_admin_id", "admin"}, {"admin_id", "admin"},
}

// nameAuditEvents fills ActorName and Targets for one page with a single query. Names are
// read now and never written into the trail. admin_user has no RLS, so its tenant is
// filtered here.
func nameAuditEvents(ctx context.Context, tx pgx.Tx, tenantID string, events []AuditEvent) error {
	wanted := map[string][]string{}
	// ref returns the "kind:key" that the name is looked up under.
	ref := func(kind, id string) string {
		if !ids.IsUUID(id) {
			return ""
		}
		wanted[kind] = append(wanted[kind], ids.Normalize(id))
		return kind + ":" + ids.Normalize(id)
	}
	actors := make([]string, len(events))
	for i := range events {
		e := &events[i]
		if id, ok := e.Details["actor_id"].(string); ok {
			actors[i] = ref("admin", id)
		} else if e.ActorType == "admin" {
			wanted["email"] = append(wanted["email"], e.ActorIdentifier)
			actors[i] = "email:" + e.ActorIdentifier
		} else if id, ok := strings.CutPrefix(e.ActorIdentifier, "device:"); ok {
			actors[i] = ref("device", id)
		}
		e.Targets = []AuditTarget{}
		seen := map[string]bool{}
		add := func(kind, id string) {
			if key := ref(kind, id); key != "" && !seen[key] {
				seen[key] = true
				e.Targets = append(e.Targets, AuditTarget{Type: kind, ID: ids.Normalize(id)})
			}
		}
		if e.DeviceID != nil {
			add("device", *e.DeviceID)
		}
		for _, k := range auditTargetKeys {
			id, _ := e.Details[k.key].(string)
			add(k.kind, id)
		}
	}
	rows, err := tx.Query(ctx, `SELECT 'device:' || id::text, COALESCE(NULLIF(serial_number, ''), id::text), ''
		  FROM device WHERE id = ANY($1::uuid[])
		UNION ALL SELECT 'group:' || id::text, name, '' FROM device_group WHERE id = ANY($2::uuid[])
		UNION ALL SELECT 'operator:' || id::text, name, '' FROM operator WHERE id = ANY($3::uuid[])
		UNION ALL SELECT 'admin:' || id::text, display_name, email FROM admin_user
		 WHERE tenant_id = $5::uuid AND (id = ANY($4::uuid[]) OR email = ANY($6::text[]))`,
		wanted["device"], wanted["group"], wanted["operator"], wanted["admin"], tenantID, wanted["email"])
	if err != nil {
		return fmt.Errorf("read audit names: %w", err)
	}
	defer rows.Close()
	names := map[string]string{}
	for rows.Next() {
		var key, name, email string
		if err := rows.Scan(&key, &name, &email); err != nil {
			return fmt.Errorf("scan audit name: %w", err)
		}
		names[key] = name
		if email != "" {
			names["email:"+email] = name
		}
	}
	for i := range events {
		events[i].ActorName = names[actors[i]]
		for j, t := range events[i].Targets {
			events[i].Targets[j].Name = names[t.Type+":"+t.ID]
		}
	}
	return rows.Err()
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
