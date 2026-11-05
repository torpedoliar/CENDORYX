package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The APK catalog (Fase 2): rows are tenant-scoped, a duplicate build is refused, another
// tenant can neither read nor list a release, and the upload is audited with its hash.
func TestAPKReleaseCatalog(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const tenantB = "00000000-0000-0000-0000-000000000012"
	suffix := time.Now().UnixNano()
	now := time.Now().UTC()
	actor := AuditActor{Kind: "admin", Identifier: fmt.Sprintf("app-upload-%d@example.com", suffix), ID: "00000000-0000-0000-0000-0000000000aa"}
	pkg := fmt.Sprintf("com.example.app%d", suffix)
	hash := strings.Repeat("ab", 32)
	bg := context.Background()
	defer func() {
		_, _ = pMig.pool.Exec(bg, "DELETE FROM apk_release WHERE package = $1", pkg)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}()

	created, err := pApp.CreateAPKRelease(ctx, APKRelease{
		TenantID: tenantA, Package: pkg, VersionName: "1.0.0", VersionCode: 10,
		SHA256: hash, SizeBytes: 2048, StoredName: "stored-release.apk",
	}, actor, now)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.ID == "" || created.Package != pkg || created.VersionCode != 10 || created.SHA256 != hash {
		t.Fatalf("created = %+v", created)
	}
	// The upload is audited in the same transaction.
	var audits int
	if err := pMig.pool.QueryRow(bg, `SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'app.upload'`,
		actor.Identifier).Scan(&audits); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	if audits != 1 {
		t.Fatalf("app.upload audit rows = %d, want 1", audits)
	}

	// A duplicate build (same package + version_code) is refused.
	if _, err := pApp.CreateAPKRelease(ctx, APKRelease{
		TenantID: tenantA, Package: pkg, VersionCode: 10, SHA256: hash, SizeBytes: 1, StoredName: "other.apk",
	}, actor, now); !errors.Is(err, ErrReleaseExists) {
		t.Fatalf("duplicate err = %v, want ErrReleaseExists", err)
	}

	// List and get inside the tenant.
	page, err := pApp.ListAPKReleases(ctx, tenantA, 10, "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, r := range page.Releases {
		if r.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("created release missing from the list")
	}
	got, err := pApp.GetAPKRelease(ctx, tenantA, created.ID)
	if err != nil || got.StoredName != "stored-release.apk" {
		t.Fatalf("get = %+v err=%v", got, err)
	}

	// Another tenant sees nothing: neither the list nor a direct id lookup.
	other, err := pApp.ListAPKReleases(ctx, tenantB, 10, "")
	if err != nil || len(other.Releases) != 0 {
		t.Fatalf("tenant isolation list: %+v err=%v", other, err)
	}
	if _, err := pApp.GetAPKRelease(ctx, tenantB, created.ID); !errors.Is(err, ErrReleaseNotFound) {
		t.Fatalf("tenant isolation get err = %v, want ErrReleaseNotFound", err)
	}
	// Malformed ids are not found, not a 500.
	if _, err := pApp.GetAPKRelease(ctx, tenantA, "not-a-uuid"); !errors.Is(err, ErrReleaseNotFound) {
		t.Fatalf("malformed id err = %v, want ErrReleaseNotFound", err)
	}
}
