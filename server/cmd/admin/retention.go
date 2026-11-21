package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// retentionCustody purges closed custody sessions older than the window (ADR 0010). This
// is deliberately a PRIVILEGED role's job — the runtime role cannot delete custody history
// (ADR 0025 immutability). The installers schedule it daily; the window is the one set in
// the dashboard (instance setting retention.custody_days), so nothing is configured here.
func retentionCustody(ctx context.Context, db *store.PG, args []string) {
	fs := flag.NewFlagSet("retention custody", flag.ExitOnError)
	days := fs.Int("days", 0, "retention window in days (default: the dashboard setting, else 1825)")
	tenant := fs.String("tenant", "*", "tenant uuid, or * for all")
	_ = fs.Parse(args)
	if *days == 0 {
		*days = dashboardRetentionDays(ctx, db)
	}
	if *days < 30 {
		log.Fatalf("-days must be >= 30")
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -*days)
	tenantIDs := []string{*tenant}
	if *tenant == "*" {
		ids, err := db.TenantIDs(ctx)
		if err != nil {
			log.Fatalf("list tenants: %v", err)
		}
		tenantIDs = ids
	}
	total := 0
	for _, id := range tenantIDs {
		n, err := db.SweepCustodyRetention(ctx, id, cutoff, 5000)
		if err != nil {
			log.Fatalf("sweep tenant %s: %v", id, err)
		}
		total += n
	}
	fmt.Printf("purged %d closed custody sessions older than %d days\n", total, *days)
}

// dashboardRetentionDays reads only the retention key: the CLI has no master key and must
// not need one, so it never loads the (sealed) secrets.
func dashboardRetentionDays(ctx context.Context, db *store.PG) int {
	all, err := db.ListInstanceSettings(ctx)
	if err != nil {
		log.Fatalf("read instance settings: %v", err)
	}
	if raw, ok := all[settings.KeyCustodyRetentionDy]; ok {
		var n int
		if json.Unmarshal(raw, &n) == nil && n >= 30 {
			return n
		}
	}
	return settings.Defaults().CustodyRetentionDays
}
