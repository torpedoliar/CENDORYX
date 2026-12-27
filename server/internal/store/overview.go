package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// OverviewCounts is the landing page's real state, counted inside one tenant-scoped
// transaction: no sample data and no animation — a dashboard figure is a fact.
type OverviewCounts struct {
	DevicesTotal       int64
	DevicesOnline      int64
	DevicesOffline     int64
	AlertsOpen         int64
	AlertsAcknowledged int64
	ShiftsActive       int64
	AppReleases        int64
	Sites              []SiteCounts
}

// SiteCounts is one location's share of the fleet; a location with no phones has no entry.
// Attention is the number of its phones with at least one open alert.
type SiteCounts struct {
	ID        string `json:"id"`
	Total     int64  `json:"total"`
	Online    int64  `json:"online"`
	Attention int64  `json:"attention"`
}

// OverviewReader is the optional extension the dashboard's overview endpoint depends on.
type OverviewReader interface {
	Overview(ctx context.Context, tenantID string, now time.Time) (OverviewCounts, error)
}

// Overview counts the tenant's devices (also per location), alerts, open custody sessions and
// catalog entries in one transaction. Online is the same per-platform rule the device list shows; RLS pins the
// tenant, so the counts can never include another tenant's rows.
func (p *PG) Overview(ctx context.Context, tenantID string, now time.Time) (OverviewCounts, error) {
	if !ids.IsUUID(tenantID) {
		return OverviewCounts{}, ErrInvalidTenant
	}
	var out OverviewCounts
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT
			   (SELECT count(*) FROM device WHERE retired_at IS NULL),
			   (SELECT count(*) FROM device d WHERE d.retired_at IS NULL AND d.last_seen_at IS NOT NULL AND d.last_seen_at >= $1::timestamptz - `+onlineWindowSQL+`),
			   (SELECT count(*) FROM alert WHERE status = 'open'),
			   (SELECT count(*) FROM alert WHERE status = 'acknowledged'),
			   (SELECT count(*) FROM shift_session WHERE ended_at IS NULL),
			   (SELECT count(*) FROM apk_release)`,
			now.UTC()).
			Scan(&out.DevicesTotal, &out.DevicesOnline, &out.AlertsOpen, &out.AlertsAcknowledged, &out.ShiftsActive, &out.AppReleases); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT d.site_id::text, count(*),
			   count(*) FILTER (WHERE d.last_seen_at IS NOT NULL AND d.last_seen_at >= $1::timestamptz - `+onlineWindowSQL+`),
			   count(a.device_id)
			  FROM device d
			  LEFT JOIN (SELECT DISTINCT device_id FROM alert WHERE status = 'open') a ON a.device_id = d.id
			 WHERE d.retired_at IS NULL
			 GROUP BY d.site_id
			 ORDER BY d.site_id`, now.UTC())
		if err != nil {
			return err
		}
		out.Sites, err = pgx.CollectRows(rows, pgx.RowToStructByPos[SiteCounts])
		return err
	})
	if err != nil {
		return OverviewCounts{}, fmt.Errorf("overview: %w", err)
	}
	out.DevicesOffline = out.DevicesTotal - out.DevicesOnline
	return out, nil
}
