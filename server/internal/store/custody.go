package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// ShiftSession is one custody record: an operator holding a device between a shift_login
// and its shift_logout (ADR 0009). EndedAt nil means the shift is still open.
type ShiftSession struct {
	ID                 string
	DeviceID           string
	DeviceName         string
	SiteID             string
	OperatorEmployeeID string
	OperatorName       string
	StartedAt          time.Time
	EndedAt            *time.Time
	CloseReason        *string
}

// CustodyFilter narrows the custody history. An empty field means "no filter".
type CustodyFilter struct {
	DeviceID   string
	EmployeeID string
	ActiveOnly bool
}

// CustodyPage carries one page of custody history plus an opaque token for the next one.
type CustodyPage struct {
	Sessions  []ShiftSession
	NextToken string
}

// CustodyReader is the optional extension the live custody-history endpoint depends on.
// Kept separate from Reader so narrow test/demo readers need not implement it.
type CustodyReader interface {
	ListShiftSessions(ctx context.Context, tenantID string, f CustodyFilter, pageSize int, pageToken string) (CustodyPage, error)
}

// ListShiftSessions returns custody history newest-first inside the tenant-scoped
// transaction, so row-level security decides what is visible. The caller passes its
// session tenant; no request-supplied tenant is ever trusted.
func (p *PG) ListShiftSessions(ctx context.Context, tenantID string, f CustodyFilter, pageSize int, pageToken string) (CustodyPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return CustodyPage{}, err
	}
	if !ids.IsUUID(tenantID) {
		return CustodyPage{}, ErrInvalidTenant
	}
	if pageSize < 1 {
		pageSize = 25
	}
	if pageSize > 100 {
		pageSize = 100
	}
	query := `SELECT s.id::text, s.device_id::text,
		       COALESCE(NULLIF(d.serial_number, ''), d.id::text), s.site_id::text,
		       o.employee_id, o.name, s.started_at, s.ended_at, s.close_reason
		  FROM shift_session s
		  JOIN device d ON d.id = s.device_id
		  JOIN operator o ON o.id = s.operator_id
		 WHERE s.tenant_id = $1::uuid`
	args := []any{ids.Normalize(tenantID)}
	next := 2
	if f.DeviceID != "" {
		query += fmt.Sprintf(" AND s.device_id = $%d::uuid", next)
		args = append(args, ids.Normalize(f.DeviceID))
		next++
	}
	if f.EmployeeID != "" {
		query += fmt.Sprintf(" AND o.employee_id = $%d", next)
		args = append(args, f.EmployeeID)
		next++
	}
	if f.ActiveOnly {
		query += " AND s.ended_at IS NULL"
	}
	query += fmt.Sprintf(" ORDER BY s.started_at DESC, s.id DESC LIMIT $%d OFFSET $%d", next, next+1)
	args = append(args, pageSize+1, offset)

	out := CustodyPage{Sessions: make([]ShiftSession, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s ShiftSession
			if err := rows.Scan(&s.ID, &s.DeviceID, &s.DeviceName, &s.SiteID,
				&s.OperatorEmployeeID, &s.OperatorName, &s.StartedAt, &s.EndedAt, &s.CloseReason); err != nil {
				return err
			}
			out.Sessions = append(out.Sessions, s)
		}
		return rows.Err()
	})
	if err != nil {
		return CustodyPage{}, err
	}
	if len(out.Sessions) > pageSize {
		out.Sessions = out.Sessions[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}
