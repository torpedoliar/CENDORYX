package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Alert is the read model for a derived device or tenant condition. It is written by the
// backend pipeline, never by the dashboard; the dashboard may only acknowledge it.
type Alert struct {
	ID             string
	TenantID       string
	DeviceID       *string
	Type           string
	Severity       string
	Status         string
	Summary        string
	RaisedAt       time.Time
	AcknowledgedAt *time.Time
	ResolvedAt     *time.Time
}

// AlertPage carries one page plus an opaque next token.
type AlertPage struct {
	Alerts    []Alert
	NextToken string
}

// AlertStore is the narrow interface for reading and acknowledging alerts.
type AlertStore interface {
	ListAlerts(ctx context.Context, tenantID, status string, pageSize int, pageToken string) (AlertPage, error)
	GetAlert(ctx context.Context, tenantID, alertID string) (Alert, error)
	AcknowledgeAlert(ctx context.Context, tenantID, alertID string, now time.Time, actor AuditActor) (Alert, error)
}

const alertColumns = `id::text, tenant_id::text, device_id::text, type, severity, status, summary, raised_at, acknowledged_at, resolved_at`

func scanAlert(row pgx.Row) (Alert, error) {
	var a Alert
	err := row.Scan(&a.ID, &a.TenantID, &a.DeviceID, &a.Type, &a.Severity, &a.Status, &a.Summary,
		&a.RaisedAt, &a.AcknowledgedAt, &a.ResolvedAt)
	if err != nil {
		if errors.Is(err, pgxErrNoRows) {
			return Alert{}, ErrAlertNotFound
		}
		return Alert{}, err
	}
	return a, nil
}

func (p *PG) ListAlerts(ctx context.Context, tenantID, status string, pageSize int, pageToken string) (AlertPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return AlertPage{}, err
	}
	out := AlertPage{Alerts: make([]Alert, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+alertColumns+`
		  FROM alert
		 WHERE ($1::text = '' OR status = $1)
		 ORDER BY raised_at DESC, id
		 LIMIT $2 OFFSET $3`, status, pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAlert(rows)
			if err != nil {
				return err
			}
			out.Alerts = append(out.Alerts, a)
		}
		return rows.Err()
	})
	if err != nil {
		return AlertPage{}, err
	}
	if len(out.Alerts) > pageSize {
		out.Alerts = out.Alerts[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

func (p *PG) GetAlert(ctx context.Context, tenantID, alertID string) (Alert, error) {
	if !ids.IsUUID(alertID) {
		return Alert{}, ErrAlertNotFound
	}
	var alert Alert
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := scanAlert(tx.QueryRow(ctx, `SELECT `+alertColumns+` FROM alert WHERE id = $1`, ids.Normalize(alertID)))
		if err != nil {
			return err
		}
		alert = a
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrAlertNotFound) {
			return Alert{}, ErrAlertNotFound
		}
		return Alert{}, fmt.Errorf("read alert: %w", err)
	}
	return alert, nil
}

// AcknowledgeAlert moves an open alert to acknowledged. It is idempotent for an already
// acknowledged alert and errors for one that is resolved. Out of tenant scope, it reads as
// not found — RLS makes the two indistinguishable, which is the point.
// AcknowledgeAlert moves an open alert to acknowledged and records the transition in the
// audit log, atomically. An already acknowledged alert is returned unchanged with no further
// audit row, and a resolved one is refused. Out of tenant scope it reads exactly as
// "not found" — RLS makes the two indistinguishable, which is the point.
func (p *PG) AcknowledgeAlert(ctx context.Context, tenantID, alertID string, now time.Time, actor AuditActor) (Alert, error) {
	if !ids.IsUUID(tenantID) {
		return Alert{}, ErrInvalidTenant
	}
	if !ids.IsUUID(alertID) {
		return Alert{}, ErrAlertNotFound
	}
	tn, an := ids.Normalize(tenantID), ids.Normalize(alertID)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Alert{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tn); err != nil {
		return Alert{}, fmt.Errorf("set tenant context: %w", err)
	}

	// A transition flip touches only 'open' rows, so re-aching never rewrites the
	// acknowledged_at of the first flip, and the audit row is written exactly once per
	// transition — in the same transaction, so a write can never outlive its trace. Under a
	// concurrent double click, READ COMMITTED re-evaluates the WHERE after the winning lock
	// commits and the loser falls through to the re-read below.
	a, ackErr := scanAlert(tx.QueryRow(ctx, `UPDATE alert SET status = 'acknowledged', acknowledged_at = $2
	 WHERE id = $1 AND status = 'open' RETURNING `+alertColumns, an, now))
	if ackErr == nil {
		details := map[string]string{"alert_id": a.ID, "alert_type": a.Type}
		if err := recordAudit(ctx, tx, tn, a.DeviceID, actor, "alert.acknowledge", details); err != nil {
			return Alert{}, fmt.Errorf("record audit: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Alert{}, err
		}
		return a, nil
	}
	if !errors.Is(ackErr, ErrAlertNotFound) {
		return Alert{}, fmt.Errorf("acknowledge alert: %w", ackErr)
	}

	// No transition: already acknowledged (idempotent), resolved, out of scope, or gone.
	a, readErr := scanAlert(tx.QueryRow(ctx, `SELECT `+alertColumns+` FROM alert WHERE id = $1`, an))
	if readErr != nil {
		if errors.Is(readErr, ErrAlertNotFound) {
			return Alert{}, ErrAlertNotFound
		}
		return Alert{}, fmt.Errorf("read alert: %w", readErr)
	}
	switch a.Status {
	case "acknowledged":
		_ = tx.Commit(ctx) // nothing changed; nothing to audit
		return a, nil
	case "resolved":
		return Alert{}, ErrAlertResolved
	}
	// A present row outside the three statuses is impossible under the CHECK.
	return a, nil
}
