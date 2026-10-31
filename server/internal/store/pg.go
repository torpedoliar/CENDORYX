package store

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PG reads devices with a tenant-scoped transaction. The tenant context is set with
// SET LOCAL so pooled connections never leak one tenant's scope into another request.
type PG struct {
	pool *pgxpool.Pool
}

func Open(ctx context.Context, databaseURL string) (*PG, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 4
	cfg.ConnConfig.RuntimeParams["application_name"] = "cendoryx-read"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &PG{pool: pool}, nil
}

func (p *PG) Close() { p.pool.Close() }

func encodeToken(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o:" + strconv.Itoa(offset)))
}

func decodeToken(token string) (int, error) {
	if token == "" {
		return 0, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, ErrInvalidToken
	}
	s := string(raw)
	if len(s) < 3 || s[:2] != "o:" {
		return 0, ErrInvalidToken
	}
	n, err := strconv.Atoi(s[2:])
	if err != nil || n < 0 {
		return 0, ErrInvalidToken
	}
	return n, nil
}

// pgxErrNoRows keeps the sentinel import local to this package.
var pgxErrNoRows = pgx.ErrNoRows

const listDevicesSQL = `
SELECT d.id::text, d.tenant_id::text, d.site_id::text, d.group_id::text,
       COALESCE(NULLIF(d.serial_number, ''), d.id::text) AS name,
       d.platform,
       CASE WHEN d.last_seen_at IS NULL OR d.last_seen_at < now() - interval '5 minutes'
            THEN 'offline' ELSE 'online' END AS connection_state,
       d.last_seen_at, d.serial_number
  FROM device d
 WHERE ($1::text = '' OR d.site_id = NULLIF($1, '')::uuid)
   AND ($2::text = '' OR d.group_id = NULLIF($2, '')::uuid)
 ORDER BY d.id
 LIMIT $3 OFFSET $4
`

func (p *PG) ListDevices(ctx context.Context, tenantID string, f Filter, pageSize int, pageToken string) (PageResult, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return PageResult{}, err
	}
	if !ids.IsUUID(tenantID) {
		return PageResult{}, ErrInvalidTenant
	}
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return PageResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", ids.Normalize(tenantID)); err != nil {
		return PageResult{}, fmt.Errorf("set tenant context: %w", err)
	}
	rows, err := tx.Query(ctx, listDevicesSQL, normalizeFilter(f.SiteID), normalizeFilter(f.GroupID), pageSize+1, offset)
	if err != nil {
		return PageResult{}, err
	}
	defer rows.Close()

	out := PageResult{Devices: make([]Device, 0, pageSize)}
	for rows.Next() {
		var d Device
		if err := rows.Scan(&d.ID, &d.TenantID, &d.SiteID, &d.GroupID, &d.Name, &d.Platform,
			&d.ConnectionState, &d.LastSeenAt, &d.SerialNumber); err != nil {
			return PageResult{}, err
		}
		d.ComplianceState = "unspecified"
		d.AttentionReasons = []string{}
		out.Devices = append(out.Devices, d)
	}
	if err := rows.Err(); err != nil {
		return PageResult{}, err
	}
	if len(out.Devices) > pageSize {
		out.Devices = out.Devices[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

func normalizeFilter(v string) string {
	if !ids.IsUUID(v) {
		return ""
	}
	return ids.Normalize(v)
}
