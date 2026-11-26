package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// PilotMetrics holds phase-gate metrics computed for one tenant across a [from, to] window.
type PilotMetrics struct {
	TimeZone           string     `json:"time_zone,omitempty"`
	ActiveDevices      int64      `json:"active_devices"`
	OnlineDevices      int64      `json:"online_devices"`
	OnlinePct          *float64   `json:"online_pct"`
	CommandSamples     int64      `json:"command_samples"`
	CommandP95Seconds  *float64   `json:"command_p95_seconds"`
	CheckinSamples     int64      `json:"checkin_samples"`
	CheckinAvgSeconds  *float64   `json:"checkin_avg_seconds"`
	CheckinP95Seconds  *float64   `json:"checkin_p95_seconds"`
	ManualResets       int64      `json:"manual_resets"`
	ManualResetStatus  string     `json:"manual_reset_status"`
	UnclassifiedResets int64      `json:"unclassified_resets"`
	RemoteTotal        int64      `json:"remote_total"`
	RemoteConnected    int64      `json:"remote_connected"`
	RemoteSuccessPct   *float64   `json:"remote_success_pct"`
	LastBackupAt       *time.Time `json:"last_backup_at,omitempty"`
	LastBackupStatus   string     `json:"last_backup_status,omitempty"`
}

// PilotReportReader computes live phase-gate metrics for the pilot dashboard.
type PilotReportReader interface {
	PilotReport(ctx context.Context, tenantID string, from, to, now time.Time) (PilotMetrics, error)
}

// PilotReport queries the pilot phase-gate metrics for tenantID across [from, to] inclusive
// using the tenant's usage clock (sites' shared IANA zone or UTC) and the caller's query clock now.
func (p *PG) PilotReport(ctx context.Context, tenantID string, from, to, now time.Time) (PilotMetrics, error) {
	if !ids.IsUUID(tenantID) {
		return PilotMetrics{}, ErrInvalidTenant
	}
	fromDay, toDay := from.Format(time.DateOnly), to.Format(time.DateOnly)
	var out PilotMetrics
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		zone, err := usageZone(ctx, tx)
		if err != nil {
			return err
		}
		out.TimeZone = zone

		if err := tx.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE retired_at IS NULL),
			count(*) FILTER (WHERE retired_at IS NULL AND last_seen_at IS NOT NULL AND last_seen_at >= $1::timestamptz - interval '5 minutes')
			FROM device`, now.UTC()).Scan(&out.ActiveDevices, &out.OnlineDevices); err != nil {
			return err
		}
		if out.ActiveDevices > 0 {
			v := float64(out.OnlineDevices) * 100 / float64(out.ActiveDevices)
			out.OnlinePct = &v
		}

		if err := tx.QueryRow(ctx, `SELECT
			count(*),
			percentile_cont(0.95) WITHIN GROUP (ORDER BY GREATEST(0, EXTRACT(EPOCH FROM (finished_at - created_at))))
			FROM command
			WHERE finished_at IS NOT NULL
			  AND status IN ('succeeded', 'failed')
			  AND created_at >= ($1::date)::timestamp AT TIME ZONE $3
			  AND created_at < (($2::date) + 1)::timestamp AT TIME ZONE $3`,
			fromDay, toDay, zone).Scan(&out.CommandSamples, &out.CommandP95Seconds); err != nil {
			return err
		}

		if err := tx.QueryRow(ctx, `SELECT
			count(*),
			avg(GREATEST(0, EXTRACT(EPOCH FROM (created_at - started_at)))),
			percentile_cont(0.95) WITHIN GROUP (ORDER BY GREATEST(0, EXTRACT(EPOCH FROM (created_at - started_at))))
			FROM shift_session
			WHERE started_at >= ($1::date)::timestamp AT TIME ZONE $3
			  AND started_at < (($2::date) + 1)::timestamp AT TIME ZONE $3`,
			fromDay, toDay, zone).Scan(&out.CheckinSamples, &out.CheckinAvgSeconds, &out.CheckinP95Seconds); err != nil {
			return err
		}

		var reviewed bool
		if err := tx.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE classification = 'agent_bug'),
			count(*) FILTER (WHERE classification = 'unclassified'),
			EXISTS (SELECT 1 FROM pilot_reset_review WHERE from_day = $1::date AND to_day = $2::date AND time_zone = $3)
			FROM pilot_reset_incident WHERE `+pilotResetWindow,
			fromDay, toDay, zone).Scan(&out.ManualResets, &out.UnclassifiedResets, &reviewed); err != nil {
			return err
		}
		out.ManualResetStatus = "pending"
		if out.ManualResets > 0 {
			out.ManualResetStatus = "warn"
		} else if reviewed && out.UnclassifiedResets == 0 {
			out.ManualResetStatus = "pass"
		}

		if err := tx.QueryRow(ctx, `SELECT
			count(*),
			count(*) FILTER (WHERE connected_at IS NOT NULL)
			FROM remote_session
			WHERE created_at >= ($1::date)::timestamp AT TIME ZONE $3
			  AND created_at < (($2::date) + 1)::timestamp AT TIME ZONE $3`,
			fromDay, toDay, zone).Scan(&out.RemoteTotal, &out.RemoteConnected); err != nil {
			return err
		}
		if out.RemoteTotal > 0 {
			v := float64(out.RemoteConnected) * 100 / float64(out.RemoteTotal)
			out.RemoteSuccessPct = &v
		}

		var backupAt time.Time
		var backupStatus string
		err = tx.QueryRow(ctx, `SELECT started_at, status FROM backup_run ORDER BY started_at DESC LIMIT 1`).Scan(&backupAt, &backupStatus)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			out.LastBackupAt = &backupAt
			out.LastBackupStatus = backupStatus
		}
		return nil
	})
	if err != nil {
		return PilotMetrics{}, fmt.Errorf("pilot report: %w", err)
	}
	return out, nil
}
