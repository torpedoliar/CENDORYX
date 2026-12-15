package central

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5"
)

// Task 13 Security finding 2: RecordRun must write a trigger value the real PostgreSQL schema
// accepts. public.update_run (migrations 0047 + 0055) only allows manual, scheduled, upload and
// rollback, so a made-up "central" trigger would fail every upgrade at the first insert.

// openTaskSecurityDB creates a private database with the MDM migrations applied and opens the
// least-privilege runtime store on it. Skips unless the migrator URL is configured.
func openTaskSecurityDB(t *testing.T) *store.PG {
	t.Helper()
	migBase := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if migBase == "" {
		t.Skip("CENDORYX_TEST_MIGRATOR_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	migURL, err := url.Parse(migBase)
	if err != nil {
		t.Fatalf("parse migrator url: %v", err)
	}
	adminURL := *migURL
	adminURL.Path, adminURL.RawPath = "/postgres", ""
	admin, err := pgx.Connect(ctx, adminURL.String())
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })

	name := fmt.Sprintf("cendoryx_central_sec_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create db: %v", err)
	}
	t.Cleanup(func() {
		bg, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = admin.Exec(bg, "DROP DATABASE "+name+" WITH (FORCE)")
	})

	migPool, err := pgx.Connect(ctx, withDB(migURL, name))
	if err != nil {
		t.Fatalf("connect migrator: %v", err)
	}
	t.Cleanup(func() { _ = migPool.Close(context.Background()) })
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("find migrations: %v", err)
	}
	sort.Strings(files)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := migPool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", filepath.Base(f), err)
		}
	}
	roleSQL, err := os.ReadFile(filepath.Join("..", "..", "dev", "app-role.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migPool.Exec(ctx, string(roleSQL)); err != nil {
		t.Fatalf("apply app-role.sql: %v", err)
	}

	// The runtime role proves the real grants, not just the schema.
	appURL := *migURL
	appURL.User = url.UserPassword("cendoryx_app", "local-development-only")
	if raw := os.Getenv("CENDORYX_TEST_DATABASE_URL"); raw != "" {
		if u, err := url.Parse(raw); err == nil {
			appURL.User = u.User
		}
	}
	p, err := store.Open(ctx, withDB(&appURL, name))
	if err != nil {
		t.Fatalf("open app store: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func withDB(u *url.URL, name string) string {
	cp := *u
	cp.Path, cp.RawPath = "/"+name, ""
	return cp.String()
}

// TestRecordRunUsesSchemaValidTrigger inserts a central upgrade run through the production
// UpdateStore (store.PG) and reads it back: the CHECK constraint on update_run.trigger must
// accept the value.
func TestRecordRunUsesSchemaValidTrigger(t *testing.T) {
	p := openTaskSecurityDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	u := &OfficialUpgrade{
		UpdateStore: p,
		Version:     func() string { return "0.2.0" },
		Now:         func() time.Time { return now },
	}
	runID, err := u.RecordRun(ctx, Task{TaskID: "11111111-1111-4111-8111-111111111111", ApprovedBy: "admin:owner@example.com"}, "")
	if err != nil {
		t.Fatalf("RecordRun against the real schema: %v", err)
	}
	runs, err := p.ListUpdateRuns(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	var found *store.UpdateRun
	for i := range runs {
		if runs[i].ID == runID {
			found = &runs[i]
		}
	}
	if found == nil {
		t.Fatalf("recorded run %s not listed", runID)
	}
	if found.Trigger != "manual" || found.Status != "running" || found.FromVersion != "0.2.0" || found.Product != release.ProductCendoryx {
		t.Fatalf("recorded run = %+v", found)
	}
	if found.TriggeredBy != "admin:owner@example.com" {
		t.Fatalf("triggered_by = %q", found.TriggeredBy)
	}

	// The async apply keeps the row running with the updater's run id; only reconciliation
	// finishes it. Nothing may mark it succeeded at apply time.
	if err := p.SetUpdaterRunID(ctx, runID, "upd-run-1", "0.3.0"); err != nil {
		t.Fatal(err)
	}
	runs, _ = p.ListUpdateRuns(ctx, 10)
	for _, r := range runs {
		if r.ID == runID && (r.Status != "running" || r.UpdaterRunID != "upd-run-1" || r.ToVersion != "0.3.0") {
			t.Fatalf("after apply = %+v", r)
		}
	}
	if err := p.FinishUpdateRun(ctx, runID, "succeeded", "0.3.0", "", "", "", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

// TestUpdateRunRejectsCentralTrigger pins the schema fact the finding is about: "central" is
// not an accepted trigger, so the adapter must never write it.
func TestUpdateRunRejectsCentralTrigger(t *testing.T) {
	p := openTaskSecurityDB(t)
	ctx := context.Background()
	_, err := p.InsertUpdateRun(ctx, store.UpdateRun{
		Product: release.ProductCendoryx, Trigger: "central", Status: "running", StartedAt: time.Now().UTC(),
	})
	if err == nil {
		t.Fatal(`update_run accepted trigger "central"`)
	}
}
