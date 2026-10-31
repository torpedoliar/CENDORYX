package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

// Dev-only seed. It must run as a privileged role (superuser in docker compose) because
// partner and tenant have SELECT-only policies: tenant bootstrap is a separate audited path.
const (
	partnerID = "00000000-0000-0000-0000-000000000001"
	tenantID  = "00000000-0000-0000-0000-000000000011"
	otherID   = "00000000-0000-0000-0000-000000000012"
	siteID    = "00000000-0000-0000-0000-000000000021"
	groupID   = "00000000-0000-0000-0000-000000000031"
)

func main() {
	url := os.Getenv("CENDORYX_DATABASE_URL")
	if url == "" {
		log.Fatal("CENDORYX_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, "INSERT INTO partner (id,name) VALUES ($1,$2) ON CONFLICT (id) DO NOTHING", partnerID, "Demo Partner"); err != nil {
		log.Fatalf("partner: %v", err)
	}
	for _, t := range []struct{ id, name string }{{tenantID, "Demo Tenant A"}, {otherID, "Demo Tenant B"}} {
		if _, err := conn.Exec(ctx, "INSERT INTO tenant (id,partner_id,name) VALUES ($1,$2,$3) ON CONFLICT (id) DO NOTHING", t.id, partnerID, t.name); err != nil {
			log.Fatalf("tenant: %v", err)
		}
	}
	if _, err := conn.Exec(ctx, "INSERT INTO site (id,tenant_id,name,time_zone) VALUES ($1,$2,$3,$4) ON CONFLICT (id) DO NOTHING", siteID, tenantID, "Cikarang Plant", "Asia/Jakarta"); err != nil {
		log.Fatalf("site: %v", err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO device_group (id,tenant_id,site_id,name,device_mode) VALUES ($1,$2,$3,$4,$5) ON CONFLICT (id) DO NOTHING", groupID, tenantID, siteID, "Warehouse Scanners", "shared_login"); err != nil {
		log.Fatalf("group: %v", err)
	}

	for i, serial := range []string{"TC52000101", "TC52000102", "CT45000103", "TC21000104", "EDA52000105"} {
		id := fmt.Sprintf("00000000-0000-0000-0000-0000000001%02d", i)
		lastSeen := time.Now().Add(-time.Duration(i*7) * time.Minute)
		if _, err := conn.Exec(ctx, "INSERT INTO device (id,tenant_id,site_id,group_id,platform,serial_number,last_seen_at) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (id) DO NOTHING", id, tenantID, siteID, groupID, "android", serial, lastSeen); err != nil {
			log.Fatalf("device: %v", err)
		}
	}
	log.Printf("seeded tenant %s with 5 devices", tenantID)
}
