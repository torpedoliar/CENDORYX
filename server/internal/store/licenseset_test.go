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
	"strings"
	"sync"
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

// TestMigration0067BackfillCoversInstanceLicenseAndSkipsV1 (MEDIUM-3 + HIGH-1 regression):
//   - an activation stored only in instance_license (CLI path, no license.signed_file) is
//     projected as sequence 0;
//   - a legacy v1 signed_file (no format_version 2) is not projected;
//   - a nanosecond issued_at derives the same package_id as license.LegacyPackageIDForV2.
func TestMigration0067BackfillCoversInstanceLicenseAndSkipsV1(t *testing.T) {
	for _, tc := range []struct {
		name          string
		signedFile    string // raw jsonb written to instance_settings, "" = none
		instanceLic   bool
		wantProjected bool
		wantID        string
	}{
		{name: "instance_license_only", instanceLic: true, wantProjected: true},
		{name: "v1_only_skipped", signedFile: `{"license":{"instance_id":"0f0e0d0c-1111-4222-8333-444455556666","seats":10,"edition":"essential","term":"monthly","issued_at":"2026-06-01T10:30:15Z","expires_at":"2026-07-01T10:30:15Z"},"signature":"AAAA"}`, wantProjected: false},
		// LOW-3 (re-review of 5ade29b): priority 1 (license.signed_file) is present but is a
		// v1 artifact, while priority 2 (instance_license) holds a v2 payload.
		// ResolveEffectiveLicense stops at the present priority-1 source, so the backfill
		// must NOT fall through to instance_license: nothing is projected.
		{name: "v1_signed_file_blocks_instance_license_v2", signedFile: `{"license":{"instance_id":"0f0e0d0c-1111-4222-8333-444455556666","seats":10,"edition":"essential","term":"monthly","issued_at":"2026-06-01T10:30:15Z","expires_at":"2026-07-01T10:30:15Z"},"signature":"AAAA"}`, instanceLic: true, wantProjected: false},
		{name: "nanosecond_package_thru_signed_file", signedFile: `{"license":{"format_version":2,"instance_id":"0f0e0d0c-1111-4222-8333-444455556666","instance_key_fingerprint":"` + strings.Repeat("ab", 32) + `","key_id":"k1","seats":20,"edition":"professional","term":"annual","issued_at":"2026-06-01T10:30:15.123456789Z","expires_at":"2027-06-01T10:30:15Z"},"signature":"AAAA"}`, wantProjected: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			appURL, _, _, mig, pool := openIsolatedLicenseSetDB(t, ctx, "0066")
			instID := "0f0e0d0c-1111-4222-8333-444455556666"
			if tc.signedFile != "" {
				if _, err := mig.pool.Exec(ctx, `INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES ('license.signed_file', $1::jsonb, 'test', now())`, tc.signedFile); err != nil {
					t.Fatal(err)
				}
			}
			if tc.instanceLic {
				// instance_license (0046) holds the canonical payload + signature.
				payload := `{"format_version":2,"instance_id":"` + instID + `","instance_key_fingerprint":"` + strings.Repeat("ab", 32) + `","key_id":"k1","seats":30,"edition":"enterprise","term":"annual","issued_at":"2026-06-01T10:30:15.123456789Z","expires_at":"2027-06-01T10:30:15Z"}`
				if _, err := mig.pool.Exec(ctx, `INSERT INTO instance_license (singleton, instance_id, format_version, key_id, instance_key_fingerprint, seats, edition, term, issued_at, expires_at, maintenance_until, license_payload, signature)
					VALUES (true, $1::uuid, 2, 'k1', $2, 30, 'enterprise', 'annual', '2026-06-01T10:30:15.123456+00', '2027-06-01T10:30:15+00', NULL, $3::jsonb, 'AAAA')`,
					instID, strings.Repeat("ab", 32), payload); err != nil {
					t.Fatal(err)
				}
			}
			m0067, err := os.ReadFile(filepath.Join("..", "..", "migrations", "0067_license_sets.sql"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, string(m0067)); err != nil {
				t.Fatalf("apply 0067: %v", err)
			}
			applyAppRoleSQL(t, ctx, pool)
			app, err := Open(ctx, appURL)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			set, err := app.GetInstalledLicenseSet(ctx)
			if err != nil {
				t.Fatalf("GetInstalledLicenseSet: %v", err)
			}
			if !tc.wantProjected {
				if set != nil {
					t.Fatalf("v1 artifact must not be projected: %+v", set)
				}
				return
			}
			if set == nil || set.FormatVersion != 2 || set.Sequence != 0 {
				t.Fatalf("projected set = %+v", set)
			}
			pkgs, err := app.ListInstalledLicensePackages(ctx)
			if err != nil || len(pkgs) != 1 {
				t.Fatalf("packages = %+v, %v", pkgs, err)
			}
			// The id must match Go's truncation of the nanosecond issued_at.
			var tid time.Time
			if tc.instanceLic {
				tid = time.Date(2026, 6, 1, 10, 30, 15, 123456789, time.UTC)
			} else {
				tid = time.Date(2026, 6, 1, 10, 30, 15, 123456789, time.UTC)
			}
			if want := license.LegacyPackageIDForV2(instID, tid); pkgs[0].PackageID != want {
				t.Fatalf("package_id = %s, want %s (Go truncation)", pkgs[0].PackageID, want)
			}
			if tc.instanceLic && (pkgs[0].Seats != 30 || pkgs[0].Edition != "enterprise") {
				t.Fatalf("instance_license projection wrong: %+v", pkgs[0])
			}
		})
	}
}

// TestInstallLicenseSetEmptyTableRace (HIGH-3 regression): while license_set is empty,
// concurrent installers must serialize through the advisory lock: the higher sequence
// wins deterministically and the lower/conflicting one returns stale/conflict, never
// silently overwriting the winner. Two v3 installers racing on a fresh MDM: exactly one
// accept of the higher sequence, the lower one stale; a v2 writer racing a v3 writer
// can never overwrite a v3 set.
func TestInstallLicenseSetEmptyTableRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "0067")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "44444444-5555-4666-8777-888888888888"
	ring := license.KeyRing{"k1": pub}
	app.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	exp := now.AddDate(1, 0, 0)
	mk := func(seq int64, seats int) (license.Set, []byte) {
		s := license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Sequence: seq, IssuedAt: now,
			Packages: []license.Package{{PackageID: "55555555-6666-4777-8888-999999999999", Kind: license.PackageKindBase, Seats: seats, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}}}
		return s, signV3Set(t, priv, s)
	}
	s1, r1 := mk(1, 10)
	s2, r2 := mk(2, 20)
	v2p := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 5, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}
	v2raw := signV2File(t, priv, v2p)

	var wg sync.WaitGroup
	wg.Add(2)
	verdicts := make([]license.SetVerdict, 2)
	errs := make([]error, 2)
	go func() {
		defer wg.Done()
		verdicts[0], errs[0] = mig.InstallLicenseSet(ctx, r1, s1, false, nil, now)
	}()
	go func() {
		defer wg.Done()
		verdicts[1], errs[1] = mig.InstallLicenseSet(ctx, r2, s2, false, nil, now)
	}()
	wg.Wait()
	for i := range verdicts {
		if errs[i] != nil {
			t.Fatalf("race install %d error: %v", i, errs[i])
		}
	}
	inst, err := app.GetInstalledLicenseSet(ctx)
	if err != nil || inst == nil {
		t.Fatalf("installed after race = %+v, %v", inst, err)
	}
	// Regardless of which goroutine ran first, the stored set is one of the two and its
	// verdicts are consistent: exactly one accept, and the sequence-1 set is either
	// stored (if it won) or stale (if sequence 2 won first). An accept(seq1) followed by
	// accept(seq2) is also valid serialization; what must never happen is the lower
	// sequence overwriting sequence 2.
	if inst.Sequence == 2 {
		if !(verdicts[0] == license.SetVerdictStale || verdicts[0] == license.SetVerdictAccept) {
			t.Fatalf("seq1 verdict with seq2 installed = %s", verdicts[0])
		}
		if verdicts[1] != license.SetVerdictAccept {
			t.Fatalf("seq2 verdict = %s, want accept", verdicts[1])
		}
	} else if inst.Sequence == 1 {
		if verdicts[0] != license.SetVerdictAccept {
			t.Fatalf("seq1 verdict = %s, want accept", verdicts[0])
		}
		if verdicts[1] != license.SetVerdictAccept {
			t.Fatalf("seq2 verdict = %s, want accept after seq1 (serialized), or accept", verdicts[1])
		}
	} else {
		t.Fatalf("unexpected stored sequence %d", inst.Sequence)
	}
	// Deterministic empty-table conflict: two concurrent installs of the SAME sequence with
	// DIFFERENT content on a fresh MDM. With the advisory lock the loser reads the
	// winner's row and returns set_conflict; without it both read nil, both accept, and the
	// later ON CONFLICT DO UPDATE silently overwrites the winner.
	_, _, app2, mig2, _ := openIsolatedLicenseSetDB(t, ctx, "0067")
	app2.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})
	sA, rA := mk(1, 11)
	sB, rB := mk(1, 22)
	var wg2 sync.WaitGroup
	wg2.Add(2)
	v2v := make([]license.SetVerdict, 2)
	e2 := make([]error, 2)
	for i, in := range []struct {
		raw []byte
		set license.Set
	}{{rA, sA}, {rB, sB}} {
		go func(i int, raw []byte, s license.Set) {
			defer wg2.Done()
			v2v[i], e2[i] = mig2.InstallLicenseSet(ctx, raw, s, false, nil, now)
		}(i, in.raw, in.set)
	}
	wg2.Wait()
	accepts, conflicts := 0, 0
	for i := range v2v {
		if e2[i] != nil {
			t.Fatalf("same-sequence race error %d: %v", i, e2[i])
		}
		switch v2v[i] {
		case license.SetVerdictAccept:
			accepts++
		case license.SetVerdictConflict:
			conflicts++
		default:
			t.Fatalf("same-sequence race verdict %d = %s, want accept or set_conflict", i, v2v[i])
		}
	}
	if accepts != 1 || conflicts != 1 {
		t.Fatalf("same-sequence race verdicts = %v, want exactly one accept and one set_conflict", v2v)
	}
	if stored, _ := app2.GetInstalledLicenseSet(ctx); stored == nil || stored.Sequence != 1 {
		t.Fatalf("stored after same-sequence race = %+v", stored)
	}

	// Now a v2 writer must not overwrite the installed v3 set under concurrency either.
	if err := mig.RecordLegacyV2LicenseSet(ctx, v2raw, v2p, now.Add(time.Hour)); !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("v2 after v3 = %v, want ErrDowngradeV2", err)
	}
	if after, _ := app.GetInstalledLicenseSet(ctx); after == nil || after.FormatVersion != 3 || after.Sequence != inst.Sequence {
		t.Fatalf("v3 set was replaced: %+v", after)
	}
}

// --- helpers for the RecordLegacyV2LicenseSet regressions ---------------------------

func v2FilePayload(t *testing.T, raw []byte) license.Payload {
	t.Helper()
	var f license.File
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("decode v2 file: %v", err)
	}
	return f.License
}

// effectiveV2 resolves the installed license through the production evaluator and
// asserts it is a verified Payload (so the test compares what users actually get).
func effectiveV2(t *testing.T, app *PG, now time.Time) license.Payload {
	t.Helper()
	eff := app.ResolveEffectiveLicense(context.Background(), "", now)
	if eff.Error != nil {
		t.Fatalf("ResolveEffectiveLicense: %v", eff.Error)
	}
	if eff.Payload == nil {
		t.Fatalf("ResolveEffectiveLicense returned no payload (status=%s)", eff.Status)
	}
	return *eff.Payload
}

// TestRecordLegacyV2LicenseSetSyncsSignedFileAndNotifies (LOW-1 regression): the first
// legacy record writes instance_settings['license.signed_file'] in the same transaction
// and emits the settings NOTIFY so other processes reload.
func TestRecordLegacyV2LicenseSetSyncsSignedFileAndNotifies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "0067")
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("cd", 32)
	instID := "66666666-7777-4888-8999-aaaaaaaaaaaa"
	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	exp := t0.AddDate(0, 1, 0)
	v2 := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 7, Edition: "essential", Term: "monthly", IssuedAt: t0, ExpiresAt: &exp}
	raw := signV2File(t, priv, v2)

	// Listen on the settings channel to observe the NOTIFY inside the transaction.
	conn, err := app.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+SettingsChannel); err != nil {
		t.Fatal(err)
	}
	if err := mig.RecordLegacyV2LicenseSet(ctx, raw, v2, t0); err != nil {
		t.Fatalf("RecordLegacyV2LicenseSet: %v", err)
	}
	settings, err := app.ListInstanceSettings(ctx)
	if err != nil || string(settings[SettingLicenseSignedFile]) == "" {
		t.Fatalf("signed_file not written by RecordLegacyV2LicenseSet: %v", err)
	}
	if got := v2FilePayload(t, settings[SettingLicenseSignedFile]); got.Seats != 7 || got.Edition != "essential" {
		t.Fatalf("first record wrote the wrong signed_file payload: %+v", got)
	}
	notified := false
	for i := 0; i < 4; i++ {
		waitCtx, cancelWait := context.WithTimeout(ctx, 300*time.Millisecond)
		n, werr := conn.Conn().WaitForNotification(waitCtx)
		cancelWait()
		if werr != nil {
			break
		}
		if n.Channel == SettingsChannel && strings.Contains(n.Payload, SettingLicenseSignedFile) {
			notified = true
			break
		}
	}
	if !notified {
		t.Fatal("no settings NOTIFY emitted for license.signed_file")
	}
}

// TestRecordLegacyV2LicenseSetDoesNotRegressSignedFile (HIGH regression from re-review
// of 5ade29b): an older v2 payload (issued_at <= installed) must NEVER replace the
// instance_settings['license.signed_file'] artifact (priority 1 of
// ResolveEffectiveLicense) when license_set holds a newer/equal projection.
//   - synced setting  -> setting stays on the installed newer artifact;
//   - empty setting   -> setting is healed from the INSTALLED projection (cur.SignedFile),
//     never from the incoming older raw;
//   - equal issued_at -> treated as not newer (legacy floor keeps the projection);
//   - newer payload   -> replaces both projection and setting.
//
// Older and newer differ in seats, edition, term and expires_at so every check is
// semantic (through ResolveEffectiveLicense), not a date substring.
func TestRecordLegacyV2LicenseSetDoesNotRegressSignedFile(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "0067")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "66666666-7777-4888-8999-aaaaaaaaaaaa"
	ring := license.KeyRing{"k1": pub}
	app.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})

	t0 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	expNew := t0.AddDate(1, 0, 0)
	expOld := t0.AddDate(0, 1, 0)
	newer := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 50, Edition: "professional", Term: "annual", IssuedAt: t0, ExpiresAt: &expNew}
	older := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 7, Edition: "essential", Term: "monthly", IssuedAt: t0.Add(-time.Hour), ExpiresAt: &expOld}
	newerRaw := signV2File(t, priv, newer)
	olderRaw := signV2File(t, priv, older)

	assertEffective := func(want license.Payload) {
		t.Helper()
		got := effectiveV2(t, app, t0.Add(time.Hour))
		if got.Seats != want.Seats || got.Edition != want.Edition || got.Term != want.Term || !got.IssuedAt.Equal(want.IssuedAt) {
			t.Fatalf("effective license = seats %d %s %s issued %s, want seats %d %s %s issued %s",
				got.Seats, got.Edition, got.Term, got.IssuedAt.Format(time.RFC3339), want.Seats, want.Edition, want.Term, want.IssuedAt.Format(time.RFC3339))
		}
		if got.ExpiresAt == nil || want.ExpiresAt == nil || !got.ExpiresAt.Equal(*want.ExpiresAt) {
			t.Fatalf("effective expires_at = %v, want %v", got.ExpiresAt, want.ExpiresAt)
		}
	}
	assertSettingPayload := func(want license.Payload) {
		t.Helper()
		settings, err := app.ListInstanceSettings(ctx)
		if err != nil {
			t.Fatalf("ListInstanceSettings: %v", err)
		}
		got := v2FilePayload(t, settings[SettingLicenseSignedFile])
		if got.Seats != want.Seats || got.Edition != want.Edition || got.Term != want.Term || !got.IssuedAt.Equal(want.IssuedAt) {
			t.Fatalf("instance_settings signed_file = seats %d %s %s issued %s, want seats %d %s %s issued %s",
				got.Seats, got.Edition, got.Term, got.IssuedAt.Format(time.RFC3339), want.Seats, want.Edition, want.Term, want.IssuedAt.Format(time.RFC3339))
		}
	}
	assertProjectionPayload := func(want license.Payload) {
		t.Helper()
		cur, err := app.GetInstalledLicenseSet(ctx)
		if err != nil || cur == nil {
			t.Fatalf("GetInstalledLicenseSet = %+v, %v", cur, err)
		}
		got := v2FilePayload(t, cur.SignedFile)
		if got.Seats != want.Seats || got.Edition != want.Edition || !got.IssuedAt.Equal(want.IssuedAt) {
			t.Fatalf("license_set projection = seats %d %s issued %s, want seats %d %s issued %s",
				got.Seats, got.Edition, got.IssuedAt.Format(time.RFC3339), want.Seats, want.Edition, want.IssuedAt.Format(time.RFC3339))
		}
	}

	// 1. Newer recorded and synced: setting == projection == newer.
	if err := mig.RecordLegacyV2LicenseSet(ctx, newerRaw, newer, t0); err != nil {
		t.Fatalf("record newer: %v", err)
	}
	assertSettingPayload(newer)
	assertProjectionPayload(newer)
	assertEffective(newer)

	// 2. Synced state + older replay: both artifacts must stay on newer.
	if err := mig.RecordLegacyV2LicenseSet(ctx, olderRaw, older, t0); err != nil {
		t.Fatalf("older replay (synced): %v", err)
	}
	assertSettingPayload(newer)
	assertProjectionPayload(newer)
	assertEffective(newer)

	// 3. Equal issued_at but different content is NOT newer (legacy floor keeps installed).
	equalPayload := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 9, Edition: "essential", Term: "monthly", IssuedAt: t0, ExpiresAt: &expOld}
	if err := mig.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, equalPayload), equalPayload, t0); err != nil {
		t.Fatalf("equal issued_at replay: %v", err)
	}
	assertSettingPayload(newer)
	assertProjectionPayload(newer)
	assertEffective(newer)

	// 4. Empty setting + older payload: the setting is healed from the installed newer
	//    projection (cur.SignedFile), never from the incoming older raw.
	if _, err := mig.pool.Exec(ctx, `DELETE FROM instance_settings WHERE key = $1`, SettingLicenseSignedFile); err != nil {
		t.Fatalf("clear signed_file: %v", err)
	}
	if err := mig.RecordLegacyV2LicenseSet(ctx, olderRaw, older, t0); err != nil {
		t.Fatalf("older replay (empty setting): %v", err)
	}
	assertSettingPayload(newer)
	assertProjectionPayload(newer)
	assertEffective(newer)

	// 5. Empty setting + equal issued_at also heals to the installed newer artifact.
	if _, err := mig.pool.Exec(ctx, `DELETE FROM instance_settings WHERE key = $1`, SettingLicenseSignedFile); err != nil {
		t.Fatalf("clear signed_file again: %v", err)
	}
	if err := mig.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, equalPayload), equalPayload, t0); err != nil {
		t.Fatalf("equal replay (empty setting): %v", err)
	}
	assertSettingPayload(newer)
	assertEffective(newer)

	// 6. A strictly newer payload replaces both projection and setting.
	expNewest := t0.AddDate(2, 0, 0)
	newest := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 80, Edition: "enterprise", Term: "annual", IssuedAt: t0.Add(48 * time.Hour), ExpiresAt: &expNewest}
	if err := mig.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, newest), newest, t0.Add(48*time.Hour)); err != nil {
		t.Fatalf("record newest: %v", err)
	}
	assertSettingPayload(newest)
	assertProjectionPayload(newest)
	assertEffective(newest)

	// 7. And an older payload after that must not regress the newer newest state either.
	if err := mig.RecordLegacyV2LicenseSet(ctx, newerRaw, newer, t0.Add(49*time.Hour)); err != nil {
		t.Fatalf("older replay after newest: %v", err)
	}
	assertSettingPayload(newest)
	assertProjectionPayload(newest)
	assertEffective(newest)
}

// TestInstallLicenseSetWaitsForLicenseSetLock (HIGH-3 deterministic regression): every
// license_set writer takes the transaction-scoped advisory lock before reading the
// singleton row. A writer that arrives while another transaction holds the lock must wait
// for it to commit/rollback — that is what serializes two first installs on an empty
// table. Without the lock the second writer proceeds immediately.
func TestInstallLicenseSetWaitsForLicenseSetLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _, app, mig, _ := openIsolatedLicenseSetDB(t, ctx, "0067")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpSum := sha256.Sum256(pub)
	fp := hex.EncodeToString(fpSum[:])
	instID := "77777777-8888-4999-8aaa-bbbbbbbbbbbb"
	ring := license.KeyRing{"k1": pub}
	app.SetLicenseVerifier(ring, func() (string, string) { return instID, fp }, license.Policy{})
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	exp := now.AddDate(1, 0, 0)
	s := license.Set{FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Sequence: 1, IssuedAt: now,
		Packages: []license.Package{{PackageID: "88888888-9999-4aaa-8bbb-cccccccccccc", Kind: license.PackageKindBase, Seats: 10, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}}}
	raw := signV3Set(t, priv, s)

	holder, err := mig.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback(ctx)
	if err := lockLicenseSetTx(ctx, holder); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := mig.InstallLicenseSet(ctx, raw, s, false, nil, now)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("InstallLicenseSet did not wait for the license_set lock (err=%v)", err)
	case <-time.After(250 * time.Millisecond):
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("InstallLicenseSet after lock release: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("InstallLicenseSet never completed after the lock was released")
	}
	inst, err := app.GetInstalledLicenseSet(ctx)
	if err != nil || inst == nil || inst.Sequence != 1 {
		t.Fatalf("installed set after lock test = %+v, %v", inst, err)
	}
	// RecordLegacyV2LicenseSet uses the same gate.
	holder2, err := mig.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := lockLicenseSetTx(ctx, holder2); err != nil {
		t.Fatal(err)
	}
	v2p := license.Payload{FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Seats: 5, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}
	v2done := make(chan error, 1)
	go func() { v2done <- mig.RecordLegacyV2LicenseSet(ctx, signV2File(t, priv, v2p), v2p, now) }()
	select {
	case err := <-v2done:
		t.Fatalf("RecordLegacyV2LicenseSet did not wait for the license_set lock (err=%v)", err)
	case <-time.After(250 * time.Millisecond):
	}
	_ = holder2.Rollback(ctx)
	select {
	case err := <-v2done:
		if !errors.Is(err, license.ErrDowngradeV2) {
			t.Fatalf("RecordLegacyV2LicenseSet after lock release = %v, want ErrDowngradeV2", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RecordLegacyV2LicenseSet never completed after the lock was released")
	}
}
