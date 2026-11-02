package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// AuditActor names the initiator of an audited action.
type AuditActor struct {
	Kind       string // "admin"
	Identifier string // email, the value operators recognise
}

// recordAudit appends one immutable event inside an existing transaction. The runtime role
// holds only INSERT on audit_event (no SELECT, UPDATE or DELETE) and RLS defines no update
// or delete policy, so a row, once written, can never be changed through the API. The call
// is deliberately not exported: writes must never audit from a second, separately
// committable transaction, otherwise a mutation could succeed while its trace got lost.
func recordAudit(ctx context.Context, tx pgx.Tx, tenantID string, deviceID *string, actor AuditActor, action, alertID, alertType string) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_event (id, tenant_id, device_id, actor_type, actor_identifier, action, details)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, jsonb_build_object('alert_id', $6::text, 'alert_type', $7::text))`,
		tenantID, deviceID, actor.Kind, actor.Identifier, action, alertID, alertType)
	return err
}
