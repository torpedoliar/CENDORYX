package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// AuditActor names the initiator of an audited action. Identifier is what an operator
// recognises (an email today); ID pins the immutable admin record it belongs to, so a later
// email change cannot rewrite who did what.
type AuditActor struct {
	Kind       string // "admin" or "cli"
	Identifier string // email, or the command name
	ID         string // immutable admin id when known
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
