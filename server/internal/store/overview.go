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
}

// OverviewReader is the optional extension the dashboard's overview endpoint depends on.
type OverviewReader interface {
	Overview(ctx context.Context, tenantID string, now time.Time) (OverviewCounts, error)
}

// Overview counts the tenant's devices, alerts, open custody sessions and catalog entries in
// one round trip. Online is the same five-minute rule the device list shows; RLS pins the
// tenant, so the counts can never include another tenant's rows.
func (p *PG) Overview(ctx context.Context, tenantID string, now time.Time) (OverviewCounts, error) {
	if !ids.IsUUID(tenantID) {
		return OverviewCounts{}, ErrInvalidTenant
	}
	onlineCutoff := now.UTC().Add(-5 * time.Minute)
	var out OverviewCounts
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT
			   (SELECT count(*) FROM device WHERE retired_at IS NULL),
			   (SELECT count(*) FROM device WHERE retired_at IS NULL AND last_seen_at IS NOT NULL AND last_seen_at >= $1::timestamptz),
			   (SELECT count(*) FROM alert WHERE status = 'open'),
			   (SELECT count(*) FROM alert WHERE status = 'acknowledged'),
			   (SELECT count(*) FROM shift_session WHERE ended_at IS NULL),
			   (SELECT count(*) FROM apk_release)`,
			onlineCutoff).
			Scan(&out.DevicesTotal, &out.DevicesOnline, &out.AlertsOpen, &out.AlertsAcknowledged, &out.ShiftsActive, &out.AppReleases)
	})
	if err != nil {
		return OverviewCounts{}, fmt.Errorf("overview: %w", err)
	}
	out.DevicesOffline = out.DevicesTotal - out.DevicesOnline
	return out, nil
}
