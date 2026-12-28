package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// wib is the clock of last resort for a message time; Indonesia has no daylight saving.
var wib = time.FixedZone("WIB", 7*3600)

// siteZone is the zone a site names, or nil when it names none this build can load.
func siteZone(name string) *time.Location {
	if name == "" {
		return nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil
	}
	return loc
}

// noticeZone is the clock for a message about no particular site (licence, backup, account):
// the zone most of the tenant's sites use.
func noticeZone(ctx context.Context, tx pgx.Tx) *time.Location {
	var name string
	if err := tx.QueryRow(ctx, "SELECT time_zone FROM site GROUP BY time_zone ORDER BY count(*) DESC, time_zone LIMIT 1").Scan(&name); err == nil {
		if loc := siteZone(name); loc != nil {
			return loc
		}
	}
	return wib
}

// NoticeLocation is noticeZone for callers outside the store.
func (p *PG) NoticeLocation(ctx context.Context, tenantID string) *time.Location {
	loc := wib
	_ = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		loc = noticeZone(ctx, tx)
		return nil
	})
	return loc
}
