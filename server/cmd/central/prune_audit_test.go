package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestPruneAuditRejectsArgvDSNAndValidatesFlags(t *testing.T) {
	secret := "postgres://admin:supersecretpw@127.0.0.1:5432/cendoryx?sslmode=disable"
	for _, args := range [][]string{
		{"--database-url", secret, "--dry-run"},
		{"-database-url", secret, "--dry-run"},
		{"--database-url=" + secret, "--dry-run"},
		{"-database-url=" + secret, "--dry-run"},
	} {
		err := runPruneAudit("", args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "rejected") {
			t.Fatalf("runPruneAudit(%v) = %v, want argv rejection", args, err)
		}
		if strings.Contains(err.Error(), "supersecretpw") {
			t.Fatalf("error leaked secret DSN: %v", err)
		}
	}

	// Minimum retention 90 days.
	if err := runPruneAudit("", []string{"--older-than-days", "89", "--dry-run"}, io.Discard); err == nil || !strings.Contains(err.Error(), ">= 90") {
		t.Fatalf("older-than-days=89 err = %v, want >= 90 error", err)
	}

	// --archive required when non-dry-run.
	if err := runPruneAudit("", []string{"--older-than-days", "365"}, io.Discard); err == nil || !strings.Contains(err.Error(), "--archive is required") {
		t.Fatalf("missing archive err = %v, want --archive required", err)
	}

	// DSN resolution from env vs --database-url-file (never printed).
	t.Setenv("CENDORYX_CENTRAL_ADMIN_DATABASE_URL", secret)
	gotEnv, err := resolvePruneAuditDSN("", "")
	if err != nil || gotEnv != secret {
		t.Fatalf("resolvePruneAuditDSN env = %q, %v", gotEnv, err)
	}

	dsnFile := filepath.Join(t.TempDir(), "admin-dsn.txt")
	if err := os.WriteFile(dsnFile, []byte("postgres://migrator:filepw@127.0.0.1:5432/cendoryx\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotFile, err := resolvePruneAuditDSN("", dsnFile)
	if err != nil || !strings.Contains(gotFile, "filepw") {
		t.Fatalf("resolvePruneAuditDSN file = %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dsnFile, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := resolvePruneAuditDSN("", dsnFile); err == nil {
			t.Fatal("expected overly permissive --database-url-file to be rejected")
		}
	}

	// Connection error must never print DSN/password.
	t.Setenv("CENDORYX_CENTRAL_ADMIN_DATABASE_URL", "postgres://admin:neverleakthispw@127.0.0.1:1/bad?sslmode=disable")
	var out bytes.Buffer
	err = runPruneAudit("", []string{"--older-than-days", "90", "--dry-run"}, &out)
	if err == nil {
		t.Fatal("expected connection failure")
	}
	if strings.Contains(err.Error(), "neverleakthispw") || strings.Contains(out.String(), "neverleakthispw") {
		t.Fatalf("connection failure leaked DSN password: err=%v out=%s", err, out.String())
	}
}

func TestRuntimeCleanupExcludesAuditLogAndPruneAuditEnforcesRoleSeparation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbURL, migratorPool := testpg.CentralDB(t, ctx, true)

	testPass := "synthetic_prune_role_pw"
	if _, err := migratorPool.Exec(ctx, fmt.Sprintf(`DO $$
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
	if _, err := migratorPool.Exec(ctx, string(roleSQL)); err != nil {
		t.Fatalf("apply license-server-role.sql: %v", err)
	}

	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("cendoryx_license", testPass)
	runtimePool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer runtimePool.Close()

	runtimeStore := licenseserver.NewPGStore(runtimePool)
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	op, err := runtimeStore.CreateOperator(ctx, licenseserver.OperatorCreate{
		Email: "prune-op@vendor.example", DisplayName: "Prune Op", Role: licenseserver.RoleViewer,
		PasswordHash: "hash",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtimeStore.CreateSession(ctx, op.ID, []byte("expired-sess"), now.Add(-25*time.Hour), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := runtimeStore.CreateSession(ctx, op.ID, []byte("live-sess"), now.Add(2*time.Hour), now); err != nil {
		t.Fatal(err)
	}
	_, _ = runtimeStore.RecordLoginFailure(ctx, []byte("old-throttle"), now.Add(-8*24*time.Hour), time.Hour)

	// Seed 2 old audit rows (>365d) and 1 recent audit row (10d).
	for _, entry := range []licenseserver.AuditEntry{
		{OccurredAt: now.Add(-400 * 24 * time.Hour), ActorType: "operator", ActorID: op.ID, ActorLabel: op.Email, Action: "old.one", TargetType: "operator", TargetID: op.ID},
		{OccurredAt: now.Add(-380 * 24 * time.Hour), ActorType: "operator", ActorID: op.ID, ActorLabel: op.Email, Action: "old.two", TargetType: "operator", TargetID: op.ID},
		{OccurredAt: now.Add(-10 * 24 * time.Hour), ActorType: "operator", ActorID: op.ID, ActorLabel: op.Email, Action: "recent.keep", TargetType: "operator", TargetID: op.ID},
	} {
		if err := runtimeStore.RecordAudit(ctx, entry); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Runtime retention cleanup (under cendoryx_license) removes sessions/throttles ONLY and keeps all 3 audit rows.
	sessDel, throtDel, err := runtimeStore.CleanupRuntimeRetention(ctx, now)
	if err != nil {
		t.Fatalf("CleanupRuntimeRetention: %v", err)
	}
	if sessDel != 1 || throtDel != 1 {
		t.Fatalf("CleanupRuntimeRetention deleted (%d, %d), want (1, 1)", sessDel, throtDel)
	}
	var countBefore int
	if err := migratorPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM license_audit_log`).Scan(&countBefore); err != nil {
		t.Fatal(err)
	}
	if countBefore != 3 {
		t.Fatalf("audit count after runtime cleanup = %d, want 3", countBefore)
	}

	// 2. Running prune-audit under runtime role cendoryx_license MUST fail with SQLSTATE 42501 and lose 0 rows.
	runtimeArchive := filepath.Join(t.TempDir(), "runtime-denied.jsonl.gz")
	err = pruneAuditWithPool(ctx, runtimePool, 365, runtimeArchive, false, now, io.Discard)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("pruneAuditWithPool as cendoryx_license = %v, want SQLSTATE 42501", err)
	}
	var countAfterDenied int
	if err := migratorPool.QueryRow(ctx, `SELECT COUNT(*)::int FROM license_audit_log`).Scan(&countAfterDenied); err != nil {
		t.Fatal(err)
	}
	if countAfterDenied != 3 {
		t.Fatalf("audit count after denied prune = %d, want 3 (zero data loss)", countAfterDenied)
	}

	// 3. Dry-run as migrator reports 2 eligible rows and creates no archive.
	var dryBuf bytes.Buffer
	dryArchive := filepath.Join(t.TempDir(), "dry.jsonl.gz")
	if err := pruneAuditWithPool(ctx, migratorPool, 365, dryArchive, true, now, &dryBuf); err != nil {
		t.Fatalf("dry-run pruneAuditWithPool: %v", err)
	}
	if !strings.Contains(dryBuf.String(), "eligible=2") {
		t.Fatalf("dry-run output = %q, want eligible=2", dryBuf.String())
	}
	if _, err := os.Stat(dryArchive); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run unexpectedly created archive")
	}

	// 3b. prune-audit must refuse to overwrite an existing archive file.
	existingArchive := filepath.Join(t.TempDir(), "existing.jsonl.gz")
	if err := os.WriteFile(existingArchive, []byte("keep-me"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := pruneAuditWithPool(ctx, migratorPool, 365, existingArchive, false, now, io.Discard); err == nil {
		t.Fatal("prune-audit overwrote an existing archive, want refusal")
	}
	if got, err := os.ReadFile(existingArchive); err != nil || string(got) != "keep-me" {
		t.Fatalf("existing archive changed: %q err=%v", got, err)
	}

	// 4. Real prune-audit as migrator archives 2 old rows to .jsonl.gz, deletes only them, and records audit.prune.
	archivePath := filepath.Join(t.TempDir(), "audit-prune.jsonl.gz")
	var outBuf bytes.Buffer
	if err := pruneAuditWithPool(ctx, migratorPool, 365, archivePath, false, now, &outBuf); err != nil {
		t.Fatalf("migrator pruneAuditWithPool: %v", err)
	}

	// Verify archive contents and SHA-256.
	archBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archBytes)
	wantSHA := hex.EncodeToString(sum[:])

	gzr, err := gzip.NewReader(bytes.NewReader(archBytes))
	if err != nil {
		t.Fatal(err)
	}
	defer gzr.Close()
	r := bufio.NewReader(gzr)
	var archivedActions []string
	var maxArchivedID int64
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var e licenseserver.AuditEntry
			if jerr := json.Unmarshal(bytes.TrimSpace(line), &e); jerr != nil {
				t.Fatal(jerr)
			}
			archivedActions = append(archivedActions, e.Action)
			if e.ID > maxArchivedID {
				maxArchivedID = e.ID
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(archivedActions) != 2 || archivedActions[0] != "old.one" || archivedActions[1] != "old.two" {
		t.Fatalf("archived actions = %v, want [old.one old.two]", archivedActions)
	}

	// Verify remaining DB rows: recent.keep + audit.prune summary.
	rows, err := migratorPool.Query(ctx, `SELECT action, actor_type, details FROM license_audit_log ORDER BY id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var remaining []string
	var sawPruneSummary bool
	for rows.Next() {
		var action, actorType string
		var detailsBytes []byte
		if err := rows.Scan(&action, &actorType, &detailsBytes); err != nil {
			t.Fatal(err)
		}
		remaining = append(remaining, action)
		if action == "audit.prune" {
			sawPruneSummary = true
			if actorType != "cli" {
				t.Fatalf("audit.prune actor_type = %q, want cli", actorType)
			}
			var d map[string]any
			if err := json.Unmarshal(detailsBytes, &d); err != nil {
				t.Fatal(err)
			}
			if int(d["deleted_count"].(float64)) != 2 || int64(d["max_id"].(float64)) != maxArchivedID || d["archive_sha256"] != wantSHA {
				t.Fatalf("unexpected audit.prune details: %s (want sha=%s max_id=%d)", string(detailsBytes), wantSHA, maxArchivedID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 || remaining[0] != "recent.keep" || !sawPruneSummary {
		t.Fatalf("remaining audit actions = %v, want [recent.keep audit.prune]", remaining)
	}
}
