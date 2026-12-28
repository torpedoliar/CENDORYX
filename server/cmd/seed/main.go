package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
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
	policyID  = "00000000-0000-0000-0000-000000000041"
)

func ptr[T any](v T) *T { return &v }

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
	// The dashboard's live policy editor edits existing policies (creating one is not an
	// API operation yet, ADR 0029), so the dev seed ships one with a published v1.
	if _, err := conn.Exec(ctx, `INSERT INTO policy (id, tenant_id, group_id, name)
		VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING`,
		policyID, tenantID, groupID, "Warehouse baseline"); err != nil {
		log.Fatalf("policy: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO policy_version (id, tenant_id, policy_id, version_number, state, rules, published_at)
		VALUES ($1, $2, $3, 1, 'published', '{"camera": {"disabled": true}}'::jsonb, now())
		ON CONFLICT (id) DO NOTHING`,
		"00000000-0000-0000-0000-000000000042", tenantID, policyID); err != nil {
		log.Fatalf("policy version: %v", err)
	}

	for i, serial := range []string{"TC52000101", "TC52000102", "CT45000103", "TC21000104", "EDA52000105"} {
		id := fmt.Sprintf("00000000-0000-0000-0000-0000000001%02d", i)
		lastSeen := time.Now().Add(-time.Duration(i*7) * time.Minute)
		if _, err := conn.Exec(ctx, "INSERT INTO device (id,tenant_id,site_id,group_id,platform,serial_number,last_seen_at) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (id) DO NOTHING", id, tenantID, siteID, groupID, "android", serial, lastSeen); err != nil {
			log.Fatalf("device: %v", err)
		}
	}
	// A few alerts so the live API has something to list and acknowledge. The dashboard
	// may acknowledge; only the telemetry pipeline writes or resolves them.
	now := time.Now()
	alertSeed := []struct {
		id       string
		deviceID *string
		typ      string
		sev      string
		summary  string
		raised   time.Time
	}{
		{"00000000-0000-0000-0000-000000000201", ptr("00000000-0000-0000-0000-000000000104"), "device.offline", "warning", "EDA52000105 offline", now.Add(-2 * time.Minute)},
		{"00000000-0000-0000-0000-000000000202", ptr("00000000-0000-0000-0000-000000000101"), "device.battery_low", "warning", "TC52000102 battery at 9% and not charging", now.Add(-20 * time.Minute)},
		{"00000000-0000-0000-0000-000000000203", ptr("00000000-0000-0000-0000-000000000102"), "device.storage_low", "warning", "CT45000103 storage low: 400 MiB free", now.Add(-75 * time.Minute)},
	}
	// The handsets must really be in those states, or the sweeper resolves the alerts at once.
	if _, err := conn.Exec(ctx, `UPDATE device SET
		       last_seen_at = CASE WHEN id = '00000000-0000-0000-0000-000000000104' THEN now() - interval '2 hours' ELSE last_seen_at END,
		       battery_percent = CASE WHEN id = '00000000-0000-0000-0000-000000000101' THEN 9 ELSE battery_percent END,
		       charging = CASE WHEN id = '00000000-0000-0000-0000-000000000101' THEN false ELSE charging END,
		       storage_free_bytes = CASE WHEN id = '00000000-0000-0000-0000-000000000102' THEN 419430400 ELSE storage_free_bytes END
		 WHERE id IN ('00000000-0000-0000-0000-000000000101', '00000000-0000-0000-0000-000000000102', '00000000-0000-0000-0000-000000000104')`); err != nil {
		log.Fatalf("alert device state: %v", err)
	}
	for _, a := range alertSeed {
		// Reset the seed's own alerts to open on every run: the acknowledgement demo and the
		// reproducible e2e need an open alert, and a dev database should always showcase that.
		if _, err := conn.Exec(ctx, "INSERT INTO alert (id,tenant_id,device_id,type,severity,status,summary,raised_at) VALUES ($1,$2,$3,$4,$5,'open',$6,$7) ON CONFLICT (id) DO UPDATE SET device_id = EXCLUDED.device_id, type = EXCLUDED.type, severity = EXCLUDED.severity, summary = EXCLUDED.summary, status = 'open', acknowledged_at = NULL, resolved_at = NULL",
			a.id, tenantID, a.deviceID, a.typ, a.sev, a.summary, a.raised); err != nil {
			log.Fatalf("alert: %v", err)
		}
	}

	// Demo administrator. Password comes from the environment; the TOTP secret is printed
	// once so a developer can verify sign-in. Never ship this seed to production.
	// One normalisation rule for every writer of admin_user (ADR 0021).
	email := auth.NormalizeEmail(os.Getenv("CENDORYX_SEED_ADMIN_EMAIL"))
	if email == "" {
		email = "owner@sinarlogam.example"
	}
	password := os.Getenv("CENDORYX_SEED_ADMIN_PASSWORD")
	if password == "" {
		password = "dev-password-change-me"
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		log.Fatalf("admin password: %v", err)
	}
	secret := os.Getenv("CENDORYX_SEED_ADMIN_TOTP_SECRET")
	// ADR 0051: TOTP is opt-in. When the operator seeds with 2FA off, the admin signs in
	// with the password alone and can enrol a second factor from the dashboard later.
	twoFAOff := strings.EqualFold(strings.TrimSpace(os.Getenv("CENDORYX_SEED_ADMIN_2FA")), "off")
	var secretArg any = secret
	if secret == "" && !twoFAOff {
		secret, err = auth.NewTOTPSecret()
		if err != nil {
			log.Fatalf("totp secret: %v", err)
		}
		secretArg = secret
	}
	const adminID = "00000000-0000-0000-0000-0000000000a1"
	_, err = conn.Exec(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
	 VALUES ($1,$2,$3,$4,$5,$6,'owner')
	 ON CONFLICT (id) DO UPDATE SET email = EXCLUDED.email, password_hash = EXCLUDED.password_hash, totp_secret = EXCLUDED.totp_secret`,
		adminID, tenantID, email, "Rizky Yohanes", hash, secretArg)
	if err != nil {
		log.Fatalf("admin: %v", err)
	}
	if twoFAOff {
		log.Printf("seeded tenant %s with 5 devices (demo admin has no second factor)", tenantID)
		log.Printf("demo admin: %s (password from CENDORYX_SEED_ADMIN_PASSWORD; 2FA off)", email)
		return
	}
	code, err := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	if err != nil {
		log.Fatalf("totp code: %v", err)
	}
	log.Printf("seeded tenant %s with 5 devices", tenantID)
	log.Printf("demo admin: %s (password from CENDORYX_SEED_ADMIN_PASSWORD)", email)
	log.Printf("totp secret: %s  current code: %s  (dev only — rotate before any shared use)", secret, code)
}
