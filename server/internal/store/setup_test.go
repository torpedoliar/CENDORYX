package store

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// freshDatabase creates an empty database with every migration and the runtime role
// grants applied, and returns the runtime-role URL plus a migrator connection to it. The
// shared test database cannot serve the setup tests: it already has admins.
func freshDatabase(t *testing.T, ctx context.Context) (appURL string, mig *pgx.Conn) {
	t.Helper()
	appBase, migBase := os.Getenv("CENDORYX_TEST_DATABASE_URL"), os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appBase == "" || migBase == "" {
		t.Skip("database URLs not set")
	}
	name := fmt.Sprintf("cendoryx_setup_%d", time.Now().UnixNano())
	admin, err := pgx.Connect(ctx, migBase)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _ = admin.Exec(c, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(c)
	})
	withDB := func(raw string) string {
		u, _ := url.Parse(raw)
		u.Path = "/" + name
		return u.String()
	}
	mig, err = pgx.Connect(ctx, withDB(migBase))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mig.Close(context.Background()) })
	files, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	sort.Strings(files)
	files = append(files, filepath.Join("..", "..", "dev", "app-role.sql"))
	for _, f := range files {
		sql, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mig.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", filepath.Base(f), err)
		}
	}
	return withDB(appBase), mig
}

func codeHash(code string) []byte {
	sum := sha256.Sum256([]byte(code))
	return sum[:]
}

// From an empty database: setup is pending, a wrong code is refused without creating
// anything, the right code creates the organization, site, group, policy and an owner who
// is instance admin, and setup can never run again.
func TestSetupFromAnEmptyDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	appURL, mig := freshDatabase(t, ctx)
	app, err := Open(ctx, appURL)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	pending, err := app.SetupPending(ctx)
	if err != nil || !pending {
		t.Fatalf("pending = %v, %v", pending, err)
	}
	now := time.Now().UTC()
	if err := app.BeginSetupCode(ctx, codeHash("FIRST"), now); err != nil {
		t.Fatalf("begin: %v", err)
	}
	// A restart prints a new code; the old one stops working.
	if err := app.BeginSetupCode(ctx, codeHash("SECOND"), now); err != nil {
		t.Fatalf("begin again: %v", err)
	}
	if ok, _ := app.CheckSetupCode(ctx, codeHash("FIRST")); ok {
		t.Fatal("a superseded code still checks")
	}
	if ok, _ := app.CheckSetupCode(ctx, codeHash("SECOND")); !ok {
		t.Fatal("the current code does not check")
	}
	in := SetupInput{Organization: "PT Sinar Logam", SiteName: "Cikarang", TimeZone: "Asia/Jakarta", GroupName: "Gudang",
		DeviceMode: "dedicated", AdminEmail: "it@sinarlogam.example", AdminName: "IT Admin", PasswordHash: "$argon2id$fake", TOTPSecret: ""}
	if _, err := app.CompleteSetup(ctx, codeHash("FIRST"), in); !errors.Is(err, ErrSetupCode) {
		t.Fatalf("wrong code: %v", err)
	}
	var tenants int
	_ = mig.QueryRow(ctx, "SELECT count(*) FROM tenant").Scan(&tenants)
	if tenants != 0 {
		t.Fatalf("a refused setup created %d tenants", tenants)
	}

	res, err := app.CompleteSetup(ctx, codeHash("SECOND"), in)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	var role string
	var instanceAdmin bool
	if err := mig.QueryRow(ctx, "SELECT role, instance_admin FROM admin_user WHERE id = $1", res.AdminID).Scan(&role, &instanceAdmin); err != nil || role != "owner" || !instanceAdmin {
		t.Fatalf("admin role=%s instance_admin=%v err=%v", role, instanceAdmin, err)
	}
	var zone, mode string
	_ = mig.QueryRow(ctx, "SELECT time_zone FROM site WHERE id = $1", res.SiteID).Scan(&zone)
	_ = mig.QueryRow(ctx, "SELECT device_mode FROM device_group WHERE id = $1", res.GroupID).Scan(&mode)
	if zone != "Asia/Jakarta" || mode != "dedicated" {
		t.Fatalf("site zone=%s group mode=%s", zone, mode)
	}
	var policies, audits int
	_ = mig.QueryRow(ctx, "SELECT count(*) FROM policy WHERE group_id = $1", res.GroupID).Scan(&policies)
	_ = mig.QueryRow(ctx, "SELECT count(*) FROM audit_event WHERE tenant_id = $1 AND actor_type = 'setup'", res.TenantID).Scan(&audits)
	if policies != 1 || audits != 4 {
		t.Fatalf("policies=%d setup audit rows=%d", policies, audits)
	}
	var instanceID string
	if err := mig.QueryRow(ctx, "SELECT value #>> '{}' FROM instance_settings WHERE key = 'instance.id'").Scan(&instanceID); err != nil || len(instanceID) != 36 {
		t.Fatalf("instance id = %q, %v", instanceID, err)
	}
	// The runtime role reads the new tenant like any other.
	sites, err := app.ListSites(ctx, res.TenantID, 10, "")
	if err != nil || len(sites.Sites) != 1 {
		t.Fatalf("sites = %+v, %v", sites, err)
	}

	// Closed for good.
	if pending, _ := app.SetupPending(ctx); pending {
		t.Fatal("setup still pending after completion")
	}
	if _, err := app.CompleteSetup(ctx, codeHash("SECOND"), in); !errors.Is(err, ErrSetupComplete) {
		t.Fatalf("second run: %v", err)
	}
	if err := app.BeginSetupCode(ctx, codeHash("THIRD"), now); !errors.Is(err, ErrSetupComplete) {
		t.Fatalf("a new code after completion: %v", err)
	}
	// The runtime role still cannot create a partner or an admin directly.
	if _, err := app.pool.Exec(ctx, "INSERT INTO partner (id, name) VALUES (gen_random_uuid(), 'x')"); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("runtime partner insert: %v", err)
	}
}
