package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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

	// Stage 3: legacy backfill once, approval/revoke audit, cross-tenant RLS refusal, and
	// immutability guard refusing to overwrite populated metadata.
	var realAdminID string
	if err := pMig.pool.QueryRow(bg, "SELECT id::text FROM admin_user WHERE tenant_id = $1::uuid LIMIT 1", tenantA).Scan(&realAdminID); err != nil {
		t.Fatalf("find admin user: %v", err)
	}
	approvalActor := AuditActor{Kind: "admin", Identifier: actor.Identifier, ID: realAdminID}
	minSDK := 26
	targetSDK := 34
	backfill := &APKReleaseMetadata{
		MinSDK:              &minSDK,
		TargetSDK:           &targetSDK,
		SupportedABIs:       []string{"arm64-v8a"},
		SigningCertSHA256:   strings.Repeat("cd", 32),
		SignatureScheme:     3,
		HasLauncherActivity: true,
	}
	// Cross-tenant approval is rejected as ErrReleaseNotFound (RLS).
	if _, err := pApp.UpdateAPKReleaseKioskApproval(ctx, tenantB, created.ID, true, backfill, approvalActor, now); !errors.Is(err, ErrReleaseNotFound) {
		t.Fatalf("cross-tenant approve err = %v, want ErrReleaseNotFound", err)
	}
	approved, err := pApp.UpdateAPKReleaseKioskApproval(ctx, tenantA, created.ID, true, backfill, approvalActor, now)
	if err != nil {
		t.Fatalf("approve release: %v", err)
	}
	if !approved.ApprovedForKiosk || approved.MinSDK == nil || *approved.MinSDK != 26 || approved.SigningCertSHA256 == nil || *approved.SigningCertSHA256 != backfill.SigningCertSHA256 {
		t.Fatalf("approved release = %+v", approved)
	}
	// Immutability guard refuses overwriting populated signing_cert_sha256 even via runtime role.
	if err := pApp.withTenantWrite(bg, tenantA, func(tx pgx.Tx) error {
		_, err := tx.Exec(bg, "UPDATE apk_release SET signing_cert_sha256 = $2 WHERE id = $1::uuid", created.ID, strings.Repeat("ef", 32))
		return err
	}); err == nil {
		t.Fatal("runtime role overwrote populated signing_cert_sha256")
	}
	// Revoking flips approved_for_kiosk back to false and records app.kiosk_revoke audit.
	revoked, err := pApp.UpdateAPKReleaseKioskApproval(ctx, tenantA, created.ID, false, nil, approvalActor, now.Add(time.Minute))
	if err != nil || revoked.ApprovedForKiosk || revoked.ApprovedAt != nil {
		t.Fatalf("revoked release = %+v, err=%v", revoked, err)
	}
	var approveAudits, revokeAudits int
	_ = pMig.pool.QueryRow(bg, `SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'app.kiosk_approve'`, actor.Identifier).Scan(&approveAudits)
	_ = pMig.pool.QueryRow(bg, `SELECT count(*) FROM audit_event WHERE actor_identifier = $1 AND action = 'app.kiosk_revoke'`, actor.Identifier).Scan(&revokeAudits)
	if approveAudits != 1 || revokeAudits != 1 {
		t.Fatalf("audit counts approve=%d revoke=%d, want 1 and 1", approveAudits, revokeAudits)
	}
}
