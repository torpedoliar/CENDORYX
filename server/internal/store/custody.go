package store

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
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
	SiteTimeZone       string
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
//
// Pagination is keyset, not offset: the token carries the (started_at, id) of the last row
// on the previous page. A session that opens while the caller pages therefore cannot shift
// the window and duplicate a row — with an offset, new sessions sort to the top of "newest
// first" and push every later page down by one.
func (p *PG) ListShiftSessions(ctx context.Context, tenantID string, f CustodyFilter, pageSize int, pageToken string) (CustodyPage, error) {
	cursorStartedAt, cursorID, err := decodeCustodyToken(pageToken)
	if err != nil {
		return CustodyPage{}, err
	}
	if !ids.IsUUID(tenantID) {
		return CustodyPage{}, ErrInvalidTenant
	}
	if f.DeviceID != "" && !ids.IsUUID(f.DeviceID) {
		// A malformed device filter would otherwise reach the query as a failing ::uuid
		// cast (a 500). The HTTP handler validates first; this guards direct callers.
		return CustodyPage{}, ErrInvalidFilter
	}
	if pageSize < 1 {
		pageSize = 25
	}
	if pageSize > 100 {
		pageSize = 100
	}
	// The identity comes from the session's own snapshot (migration 0023): history shows
	// who held the device at the time, not who the operator is today. No operator join.
	// The site's IANA zone travels along so the dashboard can render times in the site's
	// local time instead of the viewer's browser zone.
	query := `SELECT s.id::text, s.device_id::text,
	       COALESCE(NULLIF(d.serial_number, ''), d.id::text), s.site_id::text, st.time_zone,
	       s.operator_employee_id, s.operator_name, s.started_at, s.ended_at, s.close_reason
	  FROM shift_session s
	  JOIN device d ON d.id = s.device_id
	  JOIN site st ON st.id = s.site_id
	 WHERE s.tenant_id = $1::uuid`
	args := []any{ids.Normalize(tenantID)}
	next := 2
	if f.DeviceID != "" {
		query += fmt.Sprintf(" AND s.device_id = $%d::uuid", next)
		args = append(args, ids.Normalize(f.DeviceID))
		next++
	}
	if f.EmployeeID != "" {
		query += fmt.Sprintf(" AND s.operator_employee_id = $%d", next)
		args = append(args, f.EmployeeID)
		next++
	}
	if f.ActiveOnly {
		query += " AND s.ended_at IS NULL"
	}
	if cursorID != "" {
		// Under ORDER BY started_at DESC, id DESC the rows "after" the cursor are exactly
		// those whose (started_at, id) compares lower in ascending tuple order.
		query += fmt.Sprintf(" AND (s.started_at, s.id) < ($%d::timestamptz, $%d::uuid)", next, next+1)
		args = append(args, cursorStartedAt, ids.Normalize(cursorID))
		next += 2
	}
	query += fmt.Sprintf(" ORDER BY s.started_at DESC, s.id DESC LIMIT $%d", next)
	args = append(args, pageSize+1)

	out := CustodyPage{Sessions: make([]ShiftSession, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s ShiftSession
			if err := rows.Scan(&s.ID, &s.DeviceID, &s.DeviceName, &s.SiteID, &s.SiteTimeZone,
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
		last := out.Sessions[pageSize-1]
		out.NextToken = encodeCustodyToken(last.StartedAt, last.ID)
	}
	return out, nil
}

// encodeCustodyToken packs the keyset cursor (started_at, id) into the opaque page token.
// Its "c:" prefix keeps it distinct from the "o:" offset tokens the other list endpoints use.
func encodeCustodyToken(startedAt time.Time, id string) string {
	payload := "c:" + strconv.FormatInt(startedAt.UnixNano(), 10) + ":" + ids.Normalize(id)
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

// decodeCustodyToken reverses encodeCustodyToken. An empty token means "first page" (no
// cursor); a malformed token is ErrInvalidToken so the handler can answer 400.
func decodeCustodyToken(token string) (time.Time, string, error) {
	if token == "" {
		return time.Time{}, "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return time.Time{}, "", ErrInvalidToken
	}
	parts := strings.Split(string(raw), ":")
	if len(parts) != 3 || parts[0] != "c" {
		return time.Time{}, "", ErrInvalidToken
	}
	nanos, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || nanos < 0 {
		return time.Time{}, "", ErrInvalidToken
	}
	if !ids.IsUUID(parts[2]) {
		return time.Time{}, "", ErrInvalidToken
	}
	return time.Unix(0, nanos).UTC(), ids.Normalize(parts[2]), nil
}
