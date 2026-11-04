package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Operator write errors. Exists and InUse are operator decisions (409 at the API); a
// referenced operator cannot be deleted because shift_session history must keep pointing
// at a real row.
var (
	ErrOperatorExists   = errors.New("operator employee id already exists")
	ErrOperatorNotFound = errors.New("operator not found")
	ErrOperatorInUse    = errors.New("operator has custody history and cannot be deleted")
)

// Operator is one person who can hold a shared device (ADR 0009). pin_verifier is
// deliberately absent: the derived verifier never leaves the database, and the runtime
// role cannot even SELECT it (dev/app-role.sql).
type Operator struct {
	ID                string
	TenantID          string
	SiteID            string
	EmployeeID        string
	Name              string
	Department        *string
	PreferredLanguage *string
	Active            bool
	CreatedAt         time.Time
}

// OperatorPage carries one page of operators plus an opaque token for the next one.
type OperatorPage struct {
	Operators []Operator
	NextToken string
}

// OperatorReader reads operators; OperatorStore adds the audited writes. Kept separate so
// narrow readers need not implement the write half.
type OperatorReader interface {
	ListOperators(ctx context.Context, tenantID, siteID string, pageSize int, pageToken string) (OperatorPage, error)
}

type OperatorStore interface {
	OperatorReader
	CreateOperator(ctx context.Context, tenantID string, op Operator, actor AuditActor, now time.Time) (Operator, error)
	UpdateOperator(ctx context.Context, tenantID, operatorID string, patch OperatorPatch, actor AuditActor, now time.Time) (Operator, error)
	DeleteOperator(ctx context.Context, tenantID, operatorID string, actor AuditActor, now time.Time) error
}

// OperatorPatch is what an update may change. employee_id is deliberately absent: it is
// the key devices type at check-in, and custody pairing reads clearer as
// "deactivate the old id, create the new one" than as a silent rename of a login key.
type OperatorPatch struct {
	Name              *string
	Department        *string
	PreferredLanguage *string
	Active            *bool
}

const listOperatorsSQL = `
SELECT o.id::text, o.tenant_id::text, o.site_id::text, o.employee_id, o.name,
       o.department, o.preferred_language, o.active, o.created_at
  FROM operator o
 WHERE ($1::text = '' OR o.site_id = NULLIF($1, '')::uuid)
 ORDER BY o.employee_id, o.id
 LIMIT $2 OFFSET $3
`

// ListOperators returns one page ordered by employee id. RLS pins the tenant; the site
// filter is optional and a malformed one is ignored (same semantics as the device list).
func (p *PG) ListOperators(ctx context.Context, tenantID, siteID string, pageSize int, pageToken string) (OperatorPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return OperatorPage{}, err
	}
	if !ids.IsUUID(tenantID) {
		return OperatorPage{}, ErrInvalidTenant
	}
	if siteID != "" && !ids.IsUUID(siteID) {
		return OperatorPage{}, ErrInvalidFilter
	}
	out := OperatorPage{Operators: make([]Operator, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, listOperatorsSQL, normalizeFilter(siteID), pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o Operator
			if err := rows.Scan(&o.ID, &o.TenantID, &o.SiteID, &o.EmployeeID, &o.Name,
				&o.Department, &o.PreferredLanguage, &o.Active, &o.CreatedAt); err != nil {
				return err
			}
			out.Operators = append(out.Operators, o)
		}
		return rows.Err()
	})
	if err != nil {
		return OperatorPage{}, err
	}
	if len(out.Operators) > pageSize {
		out.Operators = out.Operators[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// CreateOperator inserts one operator and records the audit row in the same transaction.
// employee_id is unique per tenant (migration 0001); the violation surfaces as
// ErrOperatorExists so the API can answer 409.
func (p *PG) CreateOperator(ctx context.Context, tenantID string, op Operator, actor AuditActor, now time.Time) (Operator, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(op.SiteID) {
		return Operator{}, ErrInvalidFilter
	}
	tn := ids.Normalize(tenantID)
	var out Operator
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `INSERT INTO operator (id, tenant_id, site_id, employee_id, name, department, preferred_language, active)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6, $7)
			RETURNING id::text, tenant_id::text, site_id::text, employee_id, name, department, preferred_language, active, created_at`,
			tn, ids.Normalize(op.SiteID), op.EmployeeID, op.Name, op.Department, op.PreferredLanguage, op.Active)
		var created Operator
		if err := scanOperator(row, &created); err != nil {
			if isUniqueViolation(err, "operator_tenant_id_employee_id_key") {
				return ErrOperatorExists
			}
			return fmt.Errorf("create operator: %w", err)
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, "operator.create", map[string]string{
			"operator_id": created.ID, "employee_id": created.EmployeeID, "site_id": created.SiteID,
		}); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		out = created
		return nil
	})
	if err != nil {
		return Operator{}, err
	}
	return out, nil
}

// UpdateOperator applies the patch and records the audit row in the same transaction. A
// missing operator is ErrOperatorNotFound (not a silent no-op). Nil patch fields keep
// their value: the API cannot clear department/preferred_language, only replace them.
func (p *PG) UpdateOperator(ctx context.Context, tenantID, operatorID string, patch OperatorPatch, actor AuditActor, now time.Time) (Operator, error) {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(operatorID) {
		return Operator{}, ErrInvalidFilter
	}
	tn, oid := ids.Normalize(tenantID), ids.Normalize(operatorID)
	var out Operator
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		// RLS (withTenantWrite) pins the tenant; the id alone addresses the row.
		row := tx.QueryRow(ctx, `UPDATE operator
			   SET name = COALESCE($1, name),
			       department = COALESCE($2, department),
			       preferred_language = COALESCE($3, preferred_language),
			       active = COALESCE($4, active)
			 WHERE id = $5::uuid
			 RETURNING id::text, tenant_id::text, site_id::text, employee_id, name, department, preferred_language, active, created_at`,
			patch.Name, patch.Department, patch.PreferredLanguage, patch.Active, oid)
		var updated Operator
		if err := scanOperator(row, &updated); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOperatorNotFound
			}
			return fmt.Errorf("update operator: %w", err)
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, "operator.update", map[string]string{
			"operator_id": updated.ID,
		}); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		out = updated
		return nil
	})
	if err != nil {
		return Operator{}, err
	}
	return out, nil
}

// DeleteOperator removes an operator that has no custody history (shift_session rows
// reference it with ON DELETE RESTRICT) and records the audit row in the same transaction.
func (p *PG) DeleteOperator(ctx context.Context, tenantID, operatorID string, actor AuditActor, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(operatorID) {
		return ErrInvalidFilter
	}
	tn, oid := ids.Normalize(tenantID), ids.Normalize(operatorID)
	return p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		var employeeID string
		if err := tx.QueryRow(ctx, `DELETE FROM operator WHERE id = $1::uuid RETURNING employee_id`, oid).Scan(&employeeID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrOperatorNotFound
			}
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return ErrOperatorInUse
			}
			return fmt.Errorf("delete operator: %w", err)
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, "operator.delete", map[string]string{
			"operator_id": oid, "employee_id": employeeID,
		}); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		return nil
	})
}

func scanOperator(row pgx.Row, out *Operator) error {
	return row.Scan(&out.ID, &out.TenantID, &out.SiteID, &out.EmployeeID, &out.Name,
		&out.Department, &out.PreferredLanguage, &out.Active, &out.CreatedAt)
}

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

// NormalizeOperatorInput trims and bounds the agent/admin-supplied text fields the same
// way the shift pipeline does; empty becomes nil for nullable columns.
func NormalizeOperatorInput(s string, max int) *string {
	clean := strings.TrimSpace(s)
	if clean == "" {
		return nil
	}
	if runes := []rune(clean); len(runes) > max {
		clean = string(runes[:max])
	}
	return &clean
}
