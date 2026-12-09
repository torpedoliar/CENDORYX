package licenseserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestPGOrphanReleaseRecoveryWithAdvisoryLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	dataDir := t.TempDir()

	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	relPriv, relPubEntry, err := release.GenerateSigningKeyPair("r1")
	if err != nil {
		t.Fatal(err)
	}
	relKR, err := license.ParseKeyRing(relPubEntry)
	if err != nil {
		t.Fatal(err)
	}

	h := &testHarness{
		t:           t,
		box:         box,
		authority:   authMgr,
		now:         now,
		ownerEmail:  "pg-a7-owner@vendor.example",
		ownerPass:   "owner-secret-password-1",
		opEmail:     "pg-a7-op@vendor.example",
		opPass:      "operator-secret-password-1",
		viewerEmail: "pg-a7-viewer@vendor.example",
		viewerPass:  "viewer-secret-password-1",
	}
	passHash, _ := auth.HashPassword(h.ownerPass)
	totpSec, _ := auth.NewTOTPSecret()
	sealed, _ := box.Seal([]byte(totpSec), operatorTOTPLabel(h.ownerEmail))
	if _, err := st.CreateOperator(ctx, OperatorCreate{
		Email: h.ownerEmail, DisplayName: "Owner", Role: RoleOwner,
		PasswordHash: passHash, TOTPSecretSealed: sealed,
	}, now); err != nil {
		t.Fatal(err)
	}
	h.ownerTOTP = totpSec
	h.handler = NewHandler(Options{
		Store:           st,
		Authority:       authMgr,
		Box:             box,
		DataDir:         dataDir,
		ReleaseKeys:     relKR,
		SessionTTL:      8 * time.Hour,
		LoginPolicy:     auth.DefaultLoginPolicy,
		LoginLimiter:    ratelimit.New(50, 120),
		DownloadLimiter: ratelimit.New(50, 120),
		Now:             func() time.Time { return h.now },
	})
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// Plant orphan directory on disk without DB row.
	storageRoot := defaultReleasesDir(dataDir)
	orphanDir := filepath.Join(storageRoot, release.ProductCendoryx, "0.5.0")
	if err := os.MkdirAll(orphanDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "orphan.bin"), []byte("stale"), 0o640); err != nil {
		t.Fatal(err)
	}

	payload := []byte("pg-release-0.5.0")
	fname := "cendoryx-0.5.0-linux-amd64.tar.gz"
	sum := sha256.Sum256(payload)
	m, err := release.SignManifest(release.Manifest{
		FormatVersion: release.FormatVersion,
		Product:       release.ProductCendoryx,
		Version:       "0.5.0",
		Channel:       release.ChannelStable,
		ReleasedAt:    now.Format(time.RFC3339),
		Artifacts: []release.ArtifactSpec{{
			OS: "linux", Arch: "amd64", Variant: "online", Kind: "tar.gz",
			Filename: fname, SizeBytes: int64(len(payload)), SHA256: hex.EncodeToString(sum[:]),
		}},
	}, "r1", relPriv)
	if err != nil {
		t.Fatal(err)
	}
	rawM, _ := json.Marshal(m)
	ct, body := buildA7UploadBody(t, rawM, map[string][]byte{fname: payload})
	req := httptest.NewRequest(http.MethodPost, "/v1/releases", body)
	req.Header.Set("Content-Type", ct)
	req.AddCookie(ownerCookie)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("PG upload over orphan dir = %d %s, want 201", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(orphanDir, "orphan.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected orphan.bin removed under PG advisory lock")
	}
}

func TestPGRuntimeCleanupAsLicenseRoleExcludesAuditLog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbURL, pool := testpg.CentralDB(t, ctx, true)
	testPass := "synthetic_a7_role_pw"
	if _, err := pool.Exec(ctx, fmt.Sprintf(`DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license') THEN
    CREATE ROLE cendoryx_license LOGIN PASSWORD '%s' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;
  ELSE
    ALTER ROLE cendoryx_license PASSWORD '%s';
  END IF;
END $$;`, testPass, testPass)); err != nil {
		t.Fatalf("ensure cendoryx_license role: %v", err)
	}
	roleSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "license-server-role.sql"))
	if err != nil {
		t.Fatalf("read license-server-role.sql: %v", err)
	}
	if _, err := pool.Exec(ctx, string(roleSQL)); err != nil {
		t.Fatalf("apply license-server-role.sql: %v", err)
	}

	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("cendoryx_license", testPass)
	appPool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer appPool.Close()

	st := NewPGStore(appPool)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	op, err := st.CreateOperator(ctx, OperatorCreate{
		Email: "pg-ret@vendor.example", DisplayName: "Ret", Role: RoleViewer,
		PasswordHash: "hash",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, op.ID, []byte("pg-old-sess"), now.Add(-25*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, op.ID, []byte("pg-fresh-sess"), now.Add(2*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	_, _ = st.RecordLoginFailure(ctx, []byte("pg-stale-throt"), now.Add(-8*24*time.Hour), time.Hour)
	_, _ = st.RecordLoginFailure(ctx, []byte("pg-active-lock"), now.Add(-8*24*time.Hour), time.Hour)
	_ = st.LockLogin(ctx, []byte("pg-active-lock"), now.Add(1*time.Hour))

	if err := st.RecordAudit(ctx, AuditEntry{
		OccurredAt: now.Add(-500 * 24 * time.Hour),
		ActorType:  "operator", ActorID: op.ID, ActorLabel: op.Email,
		Action: "pg.old.audit", TargetType: "operator", TargetID: op.ID,
	}); err != nil {
		t.Fatal(err)
	}

	sessDel, throtDel, err := st.CleanupRuntimeRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRuntimeRetention as cendoryx_license: %v", err)
	}
	if sessDel != 1 || throtDel != 1 {
		t.Fatalf("deleted = (%d sessions, %d throttles), want (1, 1)", sessDel, throtDel)
	}

	var auditCount int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*)::int FROM license_audit_log WHERE action = 'pg.old.audit'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("auditCount = %d, want 1 (runtime cleanup must never touch audit log)", auditCount)
	}
}
