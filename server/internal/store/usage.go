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

// UsageDay is one calendar day of custody usage (in UsageTimeZone). Durations are seconds;
// an open session counts up to the query moment ("so far") — the sweeper caps any run-away
// session at 72 hours as late_offline, so a forgotten open session cannot inflate a day
// without bound.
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

// UsageZoneReader is the optional extension that names the clock the usage days use.
type UsageZoneReader interface {
	UsageTimeZone(ctx context.Context, tenantID string) (string, error)
}

// UsageTimeZone is the clock the usage report buckets days by: the sites' IANA zone when
// every site of the tenant shares one (the usual single-country fleet, e.g. Asia/Jakarta),
// else UTC. Bucketing a Jakarta plant by UTC put every shift that starts before 07:00 local
// on the previous day. A mixed-zone tenant keeps one UTC series rather than mixing day
// boundaries.
func (p *PG) UsageTimeZone(ctx context.Context, tenantID string) (string, error) {
	if !ids.IsUUID(tenantID) {
		return "", ErrInvalidTenant
	}
	zone := "UTC"
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		zone, err = usageZone(ctx, tx)
		return err
	})
	return zone, err
}

func usageZone(ctx context.Context, tx pgx.Tx) (string, error) {
	rows, err := tx.Query(ctx, "SELECT DISTINCT time_zone FROM site LIMIT 2")
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var zones []string
	for rows.Next() {
		var z string
		if err := rows.Scan(&z); err != nil {
			return "", err
		}
		zones = append(zones, z)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(zones) == 1 {
		if _, err := time.LoadLocation(zones[0]); err == nil {
			return zones[0], nil
		}
	}
	return "UTC", nil
}

// CustodyUsage aggregates shift sessions per calendar day (in UsageTimeZone) for the range
// [from, to] inclusive. Only the dates of from/to matter. RLS pins the tenant.
func (p *PG) CustodyUsage(ctx context.Context, tenantID string, from, to time.Time, now time.Time) ([]UsageDay, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	fromDay, toDay := from.Format(time.DateOnly), to.Format(time.DateOnly)
	days := make([]UsageDay, 0, 32)
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		zone, err := usageZone(ctx, tx)
		if err != nil {
			return err
		}
		// Day bounds are local midnights in the zone: [from 00:00, to+1 00:00).
		rows, err := tx.Query(ctx, `SELECT (started_at AT TIME ZONE $4)::date::text,
		       count(*),
		       COALESCE(sum(EXTRACT(EPOCH FROM (COALESCE(ended_at, $3::timestamptz) - started_at))), 0)
		  FROM shift_session
		 WHERE started_at >= ($1::date)::timestamp AT TIME ZONE $4
		   AND started_at < (($2::date) + 1)::timestamp AT TIME ZONE $4
		 GROUP BY 1 ORDER BY 1`, fromDay, toDay, now.UTC(), zone)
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
