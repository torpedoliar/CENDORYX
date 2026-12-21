package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// openIsolatedLicenseSetDB creates a private database with every MDM migration whose
// filename prefix is <= maxPrefix, plus dev/app-role.sql. Passing "0066" stops before
// the v3 license set migration so backfill behaviour can be exercised explicitly.
func openIsolatedLicenseSetDB(t *testing.T, ctx context.Context, maxPrefix string) (appURL, migURL string, app *PG, mig *PG, migPool *pgxpool.Pool) {
	t.Helper()
	appBase := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migBase := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appBase == "" || migBase == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}
	migU, err := url.Parse(migBase)
	if err != nil {
		t.Fatal(err)
	}
	appU, err := url.Parse(appBase)
	if err != nil {
		t.Fatal(err)
	}
	adminU := *migU
	adminU.Path = "/postgres"
	admin, err := pgx.Connect(ctx, adminU.String())
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	dbName := fmt.Sprintf("cendoryx_licset_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatalf("create db: %v", err)
	}
	t.Cleanup(func() {
		bg, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = admin.Exec(bg, "DROP DATABASE "+dbName+" WITH (FORCE)")
	})
	migU.Path = "/" + dbName
	appU.Path = "/" + dbName
	migPool, err = pgxpool.New(ctx, migU.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(migPool.Close)
	files, err := filepath.Glob(filepath.Join("..", "..", "migrations", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob migrations: %v", err)
	}
	sort.Strings(files)
	for _, f := range files {
		base := filepath.Base(f)
		if maxPrefix != "" && len(base) >= 4 && base[:4] > maxPrefix {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := migPool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", base, err)
		}
	}
	if maxPrefix == "" || maxPrefix >= "0067" {
		applyAppRoleSQL(t, ctx, migPool)
	}
	app, err = Open(ctx, appU.String())
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(app.Close)
	mig, err = Open(ctx, migU.String())
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	t.Cleanup(mig.Close)
	return appU.String(), migU.String(), app, mig, migPool
}

func signV3Set(t *testing.T, priv ed25519.PrivateKey, s license.Set) []byte {
	t.Helper()
	canon, err := s.CanonicalJSON()
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, canon)
	raw, err := json.Marshal(license.SetFile{Set: s, Signature: base64.StdEncoding.EncodeToString(sig)})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func signV2File(t *testing.T, priv ed25519.PrivateKey, p license.Payload) []byte {
	t.Helper()
	canon, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(license.File{License: p, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, canon))})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestMigration0067BackfillsLegacyV2Projection: an existing license.signed_file v2 is
// projected as license_set format_version=2 sequence=0 with one base package (deterministic
// package_id shared with license.LegacyPackageIDForV2), the v2 file is untouched, and
// re-running 0067 is a no-op.
func TestMigration0067BackfillsLegacyV2Projection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	appURL, _, _, mig, pool := openIsolatedLicenseSetDB(t, ctx, "0066")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "0f0e0d0c-1111-4222-8333-444455556666"
	issued := time.Date(2026, 6, 1, 10, 30, 15, 120000000, time.UTC)
	exp := issued.AddDate(0, 12, 0)
	v2 := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 50, Edition: "professional", Term: "annual", IssuedAt: issued, ExpiresAt: &exp}
	v2raw := signV2File(t, priv, v2)
	if _, err := mig.PutInstanceSettings(ctx, map[string][]byte{SettingLicenseSignedFile: v2raw}, "test", SettingsAudit{}, false, issued); err != nil {
		t.Fatal(err)
	}

	m0067, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0067_license_sets.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // idempotent re-run
		if _, err := pool.Exec(ctx, string(m0067)); err != nil {
			t.Fatalf("apply 0067 run %d: %v", i+1, err)
		}
	}
	// app-role grants are re-applied to mirror production convergence, then the runtime
	// role reconnects and reads the projection.
	applyAppRoleSQL(t, ctx, pool)
	app, err := Open(ctx, appURL)
	if err != nil {
		t.Fatalf("reopen app: %v", err)
	}
	t.Cleanup(app.Close)

	set, err := app.GetInstalledLicenseSet(ctx)
	if err != nil || set == nil {
		t.Fatalf("GetInstalledLicenseSet = %+v, %v", set, err)
	}
	if set.FormatVersion != 2 || set.Sequence != 0 || set.SetID != instID || !set.IssuedAt.Equal(issued) || string(set.SignedFile) == "" {
		t.Fatalf("backfilled set = %+v", set)
	}
	pkgs, err := app.ListInstalledLicensePackages(ctx)
	if err != nil || len(pkgs) != 1 {
		t.Fatalf("ListInstalledLicensePackages = %+v, %v", pkgs, err)
	}
	if pkgs[0].Kind != license.PackageKindBase || pkgs[0].Seats != 50 || pkgs[0].Edition != "professional" || pkgs[0].PackageID != license.LegacyPackageIDForV2(instID, issued) {
		t.Fatalf("backfilled package = %+v, want id %s", pkgs[0], license.LegacyPackageIDForV2(instID, issued))
	}
	// The v2 signed file itself is not modified and still verifies.
	raw, err := app.ListInstanceSettings(ctx)
	if err != nil || string(raw[SettingLicenseSignedFile]) == "" {
		t.Fatalf("signed_file missing after migration: %v", err)
	}
	if _, err := license.VerifyForInstallation(raw[SettingLicenseSignedFile], license.KeyRing{"k1": pub}, instID, fp); err != nil {
		t.Fatalf("stored v2 file no longer verifies: %v", err)
	}
	// Runtime role reads the projection but cannot write it.
	if _, err := app.pool.Exec(ctx, `DELETE FROM license_package`); err == nil {
		t.Fatal("runtime role modified license_package")
	}
	if _, err := app.pool.Exec(ctx, `UPDATE license_set SET sequence = 9`); err == nil {
		t.Fatal("runtime role modified license_set")
	}
}

// TestInstallLicenseSetTransitionAndAntiReplay: installing v3 over a legacy v2 (in grace)
// forfeits the grace immediately; replays are idempotent, conflicts and stale sets are
// rejected without touching the installed set, and a later v2 file is refused.
func TestInstallLicenseSetTransitionAndAntiReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "0067")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "11111111-2222-4333-8444-555555555555"
	ring := license.KeyRing{"k1": pub}
	app.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})

	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	exp := t0.AddDate(0, 1, 0)
	v2 := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 50, Edition: "enterprise", Term: "monthly", IssuedAt: t0, ExpiresAt: &exp}
	v2raw := signV2File(t, priv, v2)
	if _, err := mig.PutInstanceSettings(ctx, map[string][]byte{SettingLicenseSignedFile: v2raw}, "test", SettingsAudit{}, false, t0); err != nil {
		t.Fatal(err)
	}
	if err := mig.RecordLegacyV2LicenseSet(ctx, v2raw, v2, t0); err != nil {
		t.Fatalf("RecordLegacyV2LicenseSet: %v", err)
	}
	inGrace := exp.Add(3 * 24 * time.Hour)
	// Legacy v2 behaviour while only the v2 projection exists: grace is honoured.
	if eff := app.ResolveEffectiveLicense(ctx, "", inGrace); eff.Status != LicenseStatusGrace {
		t.Fatalf("v2 in grace status = %s, want grace", eff.Status)
	}
	// An older v2 issued_at does not replace the legacy projection.
	older := v2
	older.IssuedAt = t0.Add(-time.Hour)
	if err := mig.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, older), older, t0); err != nil {
		t.Fatalf("older v2 record: %v", err)
	}
	if cur, _ := app.GetInstalledLicenseSet(ctx); cur == nil || !cur.IssuedAt.Equal(t0) {
		t.Fatalf("older v2 replaced projection: %+v", cur)
	}

	// T21: direct v2 -> v3 conversion at grace time: base keeps expires_at -> expired now.
	set := license.SetFromLegacyPayload(v2, 1, inGrace, "k1")
	raw := signV3Set(t, priv, set)
	verified, err := license.VerifySetForInstallation(raw, ring, instID, fp, inGrace)
	if err != nil {
		t.Fatalf("verify v3: %v", err)
	}
	forfeit := license.LegacyGraceForfeitedUntil(v2, inGrace)
	if forfeit == nil {
		t.Fatal("expected grace forfeited at t0+1month+3d")
	}
	verdict, err := mig.InstallLicenseSet(ctx, raw, verified, true, forfeit, inGrace)
	if err != nil || verdict != license.SetVerdictAccept {
		t.Fatalf("InstallLicenseSet = %s, %v", verdict, err)
	}
	inst, err := app.GetInstalledLicenseSet(ctx)
	if err != nil || inst == nil {
		t.Fatalf("installed set: %+v, %v", inst, err)
	}
	if inst.FormatVersion != 3 || inst.Sequence != 1 || !inst.ConvertedFromV2 || inst.GraceForfeitedUntil == nil || !inst.GraceForfeitedUntil.Equal(exp.Add(license.GracePeriod)) || inst.CanonicalSHA256 != license.SetHash(set) {
		t.Fatalf("installed projection = %+v", inst)
	}
	// After the conversion the v3 set is expired at the same instant (no grace, no active rights).
	agg := license.AggregateSet(verified, inGrace)
	if agg.State != license.StateExpired || agg.SeatsTotal != 0 || !agg.WriteBlocked(0) {
		t.Fatalf("converted aggregate = %+v", agg)
	}

	// T8: idempotent re-delivery of the identical set.
	verdict, err = mig.InstallLicenseSet(ctx, raw, verified, true, forfeit, inGrace.Add(time.Hour))
	if err != nil || verdict != license.SetVerdictIdempotent {
		t.Fatalf("replay = %s, %v", verdict, err)
	}
	if again, _ := app.GetInstalledLicenseSet(ctx); !again.InstalledAt.Equal(inst.InstalledAt) {
		t.Fatal("idempotent replay rewrote the installed set")
	}
	// T9: same sequence, different content -> set_conflict, installed set untouched.
	conflict := verified
	conflict.Packages = []license.Package{license.LegacyV2Package(v2)}
	conflict.Packages[0].Seats = 999
	conflictRaw := signV3Set(t, priv, conflict)
	if v, err := mig.InstallLicenseSet(ctx, conflictRaw, conflict, false, nil, inGrace); err != nil || v != license.SetVerdictConflict {
		t.Fatalf("conflict = %s, %v", v, err)
	}
	// T10: older sequence -> stale_set.
	if v, err := mig.InstallLicenseSet(ctx, raw, verified, false, nil, inGrace); err != nil || v != license.SetVerdictIdempotent {
		t.Fatalf("re-install seq1 = %s, %v", v, err)
	}
	// Newer sequence accepted (renew extends base): valid again.
	baseRenewed := verified.Packages[0]
	baseRenewed.IssuedAt = inGrace
	newExp := inGrace.AddDate(0, 1, 0)
	baseRenewed.ExpiresAt = &newExp
	set2 := license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Sequence: 2, IssuedAt: inGrace, Packages: []license.Package{baseRenewed}}
	raw2 := signV3Set(t, priv, set2)
	ver2, err := license.VerifySetForInstallation(raw2, ring, instID, fp, inGrace)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := mig.InstallLicenseSet(ctx, raw2, ver2, false, nil, inGrace); err != nil || v != license.SetVerdictAccept {
		t.Fatalf("renew install = %s, %v", v, err)
	}
	agg2 := license.AggregateSet(ver2, inGrace)
	if agg2.State != license.StateValid || agg2.SeatsTotal != 50 || agg2.Payload(ver2).Seats != 50 {
		t.Fatalf("renewed v3 aggregate = %+v", agg2)
	}
	// Replay of the now-old sequence 1 is stale after sequence 2 is installed.
	if v, err := mig.InstallLicenseSet(ctx, raw, verified, false, nil, inGrace); err != nil || v != license.SetVerdictStale {
		t.Fatalf("stale seq1 after seq2 = %s, %v", v, err)
	}
	// Downgrade v3 -> v2 refused, both through the projection helper and the installer.
	if err := mig.RecordLegacyV2LicenseSet(ctx, v2raw, v2, inGrace); !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("v2 after v3 = %v, want ErrDowngradeV2", err)
	}
}

// TestInstallLicenseSetWithGraceAndVerificationRejectsTampering: VerifySetForInstallation
// refuses a tampered/replayed/stale projection through the public verifier, and B ahead
// (sequence reported by a restored LS) is accepted because the MDM only compares with
// its own installed sequence.
func TestInstallLicenseSetSequenceFromRestoredServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "0067")
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "22222222-3333-4444-8555-666666666666"
	ring := license.KeyRing{"k1": pub}
	app.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})
	now := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	exp := now.AddDate(1, 0, 0)
	mk := func(seq int64) (license.Set, []byte) {
		s := license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Sequence: seq, IssuedAt: now,
			Packages: []license.Package{{PackageID: "33333333-4444-4555-8666-777777777777", Kind: license.PackageKindBase, Seats: 10, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}}}
		return s, signV3Set(t, priv, s)
	}
	// First installed set has sequence 5 (e.g. LS restored from an older backup and
	// re-allocated past the MDM's reported sequence): still accepted as > 0.
	s5, raw5 := mk(5)
	v, err := mig.InstallLicenseSet(ctx, raw5, s5, false, nil, now)
	if err != nil || v != license.SetVerdictAccept {
		t.Fatalf("seq 5 install = %s, %v", v, err)
	}
	// A future issued_at set is rejected before storage.
	future := s5
	future.Sequence = 6
	future.IssuedAt = now.Add(time.Hour)
	if _, err := license.VerifySetForInstallation(signV3Set(t, priv, future), ring, instID, fp, now); !errors.Is(err, license.ErrFutureSet) {
		t.Fatalf("future set verify = %v", err)
	}
	// v2 artifact refuses downgrade after v3.
	p2 := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 10, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}
	if err := mig.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, p2), p2, now); !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("v2 downgrade after v3 = %v", err)
	}
	// Packages projection reflects the installed set (and is replaced on the next set).
	pkgs, err := app.ListInstalledLicensePackages(ctx)
	if err != nil || len(pkgs) != 1 || pkgs[0].Seats != 10 {
		t.Fatalf("projection = %+v, %v", pkgs, err)
	}
	_, raw6 := mk(6)
	ver6, err := license.VerifySetForInstallation(raw6, ring, instID, fp, now)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := mig.InstallLicenseSet(ctx, raw6, ver6, false, nil, now); err != nil || v != license.SetVerdictAccept {
		t.Fatalf("seq 6 install = %s, %v", v, err)
	}
	if got, _ := app.GetInstalledLicenseSet(ctx); got == nil || got.Sequence != 6 {
		t.Fatalf("installed sequence = %+v", got)
	}
	// ACK notice is idempotent and does not touch the signed file or sequence.
	if err := mig.AckLicenseSetNotice(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := mig.AckLicenseSetNotice(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, _ := app.GetInstalledLicenseSet(ctx)
	if after == nil || after.NoticeAckAt == nil || after.Sequence != 6 {
		t.Fatalf("after ack = %+v", after)
	}
}

func applyAppRoleSQL(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	roleSQL, err := os.ReadFile(filepath.Join("..", "..", "dev", "app-role.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(roleSQL)); err != nil {
		t.Fatalf("apply app-role.sql: %v", err)
	}
}
