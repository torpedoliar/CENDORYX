package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// UsageMaxRangeDays bounds one usage report: a year plus a leap day. Wider ranges are a
// capacity question (and an analytics question), not a dashboard one.
const UsageMaxRangeDays = 366

// UsageDay is one UTC day of custody usage. Durations are seconds; an open session counts
// up to the query moment ("so far") — the sweeper caps any run-away session at 72 hours as
// late_offline, so a forgotten open session cannot inflate a day without bound.
type UsageDay struct {
	Date         string  `json:"date"`
	Sessions     int64   `json:"sessions"`
	TotalSeconds float64 `json:"total_seconds"`
	AvgSeconds   float64 `json:"avg_seconds"`
}

// UsageReader is the optional extension the usage-report endpoint depends on. Kept
// separate from Reader so narrow readers need not implement it.
type UsageReader interface {
	CustodyUsage(ctx context.Context, tenantID string, from, to time.Time, now time.Time) ([]UsageDay, error)
}

// CustodyUsage aggregates shift sessions per UTC day for the range [from, to] (inclusive).
// The day bucket is the server's UTC calendar day: a tenant may hold sites in several time
// zones, and a single per-day series must not mix boundaries — the conservative default is
// one clock, stated here and in the API docs (open-questions.md records the deferred
// decision to re-bucket per site zone if a tenant ever needs it). RLS pins the tenant.
func (p *PG) CustodyUsage(ctx context.Context, tenantID string, from, to time.Time, now time.Time) ([]UsageDay, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	// [from 00:00, to+1 00:00) in UTC.
	from = from.UTC().Truncate(24 * time.Hour)
	to = to.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	days := make([]UsageDay, 0, 32)
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT started_at::date::text,
		       count(*),
		       COALESCE(sum(EXTRACT(EPOCH FROM (COALESCE(ended_at, $3::timestamptz) - started_at))), 0)
		  FROM shift_session
		 WHERE started_at >= $1::timestamptz AND started_at < $2::timestamptz
		 GROUP BY 1 ORDER BY 1`, from, to, now.UTC())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d UsageDay
			var total float64
			if err := rows.Scan(&d.Date, &d.Sessions, &total); err != nil {
				return err
			}
			d.TotalSeconds = total
			if d.Sessions > 0 {
				d.AvgSeconds = total / float64(d.Sessions)
			}
			days = append(days, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("custody usage: %w", err)
	}
	return days, nil
}
