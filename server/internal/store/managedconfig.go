package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/managedconfig"
	"github.com/jackc/pgx/v5"
)

func validateManagedConfigPolicy(ctx context.Context, tx pgx.Tx, policy string, rules []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(rules, &obj); err != nil {
		return err
	}
	raw, ok := obj["managed_config"]
	if !ok {
		return nil
	}
	rule, err := managedconfig.ParseRule(raw)
	if err != nil {
		return &PolicyRulesError{Reason: err.Error()}
	}
	var fields []managedconfig.Field
	var rev string
	// Snapshot replacement takes the device row lock before deleting schemas.
	// Share-lock that row first so a concurrent replacement cannot stale this validation.
	var device string
	err = tx.QueryRow(ctx, `SELECT d.id::text FROM device d JOIN policy p ON p.tenant_id=d.tenant_id AND p.group_id=d.group_id WHERE p.id=$1 AND d.id=$2 AND d.retired_at IS NULL FOR SHARE OF d`, policy, rule.DeviceID).Scan(&device)
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT schema_revision, fields FROM managed_config_schema WHERE device_id=$1 AND package_name=$2`, device, rule.Package).Scan(&rev, &fields)
	}
	if err == pgx.ErrNoRows || (err == nil && rev != rule.Revision) {
		return &PolicyRulesError{Reason: "managed_config schema unavailable or changed; reload the device schema"}
	}
	if err != nil {
		return err
	}
	if err := managedconfig.ValidateRestrictions(fields, rule.Restrictions); err != nil {
		return &PolicyRulesError{Reason: err.Error()}
	}
	return nil
}

type ManagedConfigSchema struct {
	managedconfig.Schema
	Revision string `json:"schema_revision"`
}

func (p *PG) ReplaceManagedConfigSchemas(ctx context.Context, tenant, device string, schemas []managedconfig.Schema) error {
	if !ids.IsUUID(device) {
		return ErrDeviceNotFound
	}
	if len(schemas) > managedconfig.MaxPackages {
		return fmt.Errorf("too many schemas")
	}
	revisions := make(map[string]string, len(schemas))
	for _, s := range schemas {
		if !managedconfig.ValidPackage(s.Package) || len(s.Fields) == 0 || revisions[s.Package] != "" {
			return fmt.Errorf("invalid or duplicate schema package")
		}
		rev, err := managedconfig.Revision(s.Fields)
		if err != nil {
			return err
		}
		revisions[s.Package] = rev
	}
	return p.withTenantWrite(ctx, tenant, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM device WHERE id=$1 AND retired_at IS NULL FOR UPDATE`, device).Scan(&id); err != nil {
			if err == pgx.ErrNoRows {
				return ErrDeviceNotFound
			}
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM managed_config_schema WHERE device_id=$1`, id); err != nil {
			return err
		}
		for _, s := range schemas {
			b, err := json.Marshal(s.Fields)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO managed_config_schema (tenant_id,device_id,package_name,schema_revision,fields) VALUES ($1,$2,$3,$4,$5)`, tenant, id, s.Package, revisions[s.Package], b); err != nil {
				return err
			}
		}
		return nil
	})
}

func (p *PG) ListManagedConfigSchemas(ctx context.Context, tenant, policy, device, pageToken string) ([]ManagedConfigSchema, string, error) {
	if !ids.IsUUID(policy) || !ids.IsUUID(device) {
		return nil, "", ErrPolicyNotFound
	}
	offset, err := decodeToken(pageToken)
	if err != nil {
		return nil, "", err
	}
	const size = 20
	out := make([]ManagedConfigSchema, 0, size)
	err = p.withTenant(ctx, tenant, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM policy p JOIN device d ON d.group_id=p.group_id AND d.tenant_id=p.tenant_id WHERE p.id=$1 AND d.id=$2 AND d.retired_at IS NULL)`, policy, device).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrPolicyNotFound
		}
		rows, err := tx.Query(ctx, `SELECT s.package_name,s.schema_revision,s.fields FROM managed_config_schema s JOIN device d ON d.id=s.device_id AND d.tenant_id=s.tenant_id JOIN policy p ON p.group_id=d.group_id AND p.tenant_id=d.tenant_id WHERE p.id=$1 AND d.id=$2 AND d.retired_at IS NULL ORDER BY s.package_name LIMIT $3 OFFSET $4`, policy, device, size+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s ManagedConfigSchema
			if err := rows.Scan(&s.Package, &s.Revision, &s.Fields); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, "", err
	}
	if len(out) > size {
		return out[:size], encodeToken(offset + size), nil
	}
	return out, "", nil
}
