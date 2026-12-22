package licenseserver

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// A trial v2 license that the 0015 backfill already projected as a trial package must
// convert to v3 reusing that row's id and issued_at (with a fresh UUID it would collide
// with the partial unique index license_package_one_trial and turn the check-in into a
// 500 whenever the trial package is still active).

func TestTrialBackfillThenConvertPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	auth, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}

	instID, fp, _ := newPGSyntheticInstallationKeys(t, st, now)
	issuedAt := now.Add(-36*time.Hour + 123456789*time.Nanosecond)
	exp := issuedAt.AddDate(0, 1, 0)
	lp := license.Payload{
		FormatVersion: 2, InstanceID: instID, InstanceKeyFingerprint: fp,
		Seats: 5, Edition: "essential", Term: "monthly", IssuedAt: issuedAt, ExpiresAt: &exp,
	}
	_, raw, keyID, err := auth.SignLicenseV2Payload(lp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO license_issued
		(id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, signed_file, kind, created_at)
		VALUES ($1::uuid, $2::uuid, $3, 2, $4, $5, 'monthly', $6, $7, $8::jsonb, $9, $6)`,
		newUUIDString(), instID, keyID, 5, "essential", issuedAt, exp, string(raw), LicenseKindTrial); err != nil {
		t.Fatal(err)
	}
	// Replay the 0015 backfill (idempotent) over this pre-upgrade row.
	sqlRaw, err := os.ReadFile(filepath.Join("..", "..", "migrations-central", "0015_license_packages.sql"))
	if err != nil {
		t.Fatal(err)
	}
	migSQL := strings.ReplaceAll(strings.ReplaceAll(string(sqlRaw), "BEGIN;", ""), "COMMIT;", "")
	if _, err := pool.Exec(ctx, migSQL); err != nil {
		t.Fatalf("0015 backfill: %v", err)
	}
	pkgs, _ := st.ListLicensePackages(ctx, instID)
	if len(pkgs) != 1 || pkgs[0].Kind != license.PackageKindTrial {
		t.Fatalf("backfilled packages = %+v, want one trial", pkgs)
	}
	backfilled := pkgs[0]

	// The MDM is v3-capable and has the v2 trial installed: the check-in converts it.
	if _, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
		InstanceID: instID, KeyFingerprint: fp, ServerVersion: "0.3.0", Timestamp: now.Format(time.RFC3339),
	}, "10.0.0.2", nil, &VerifiedLicenseCaps{LicenseFormats: []int{2, license.SetFormatVersion}, SupportsV3: true}, now, auth.SignLicenseV3, auth.SignLicenseV2Payload); err != nil {
		t.Fatalf("conversion check-in: %v", err)
	}
	pkgs, _ = st.ListLicensePackages(ctx, instID)
	if len(pkgs) != 1 || pkgs[0].Kind != license.PackageKindTrial || pkgs[0].EndedAt != nil {
		t.Fatalf("packages after conversion = %+v, want the same single active trial", pkgs)
	}
	if pkgs[0].ID != backfilled.ID || !pkgs[0].IssuedAt.Equal(backfilled.IssuedAt) {
		t.Fatalf("converted trial = %s issued %v, want the backfilled row %s issued %v", pkgs[0].ID, pkgs[0].IssuedAt, backfilled.ID, backfilled.IssuedAt)
	}
	latest, err := st.LatestLicenseSet(ctx, instID)
	if err != nil || latest == nil || latest.Reason != "convert_v3" {
		t.Fatalf("latest set after conversion = %+v, %v", latest, err)
	}
}

// A trial v3 package issued before the fix carries a random UUID. When the old 0.3.0
// rollback (which did not end packages) left a v2 trial artifact behind, the next v3
// conversion must reuse the active trial row: a fresh UUID adds a second active trial
// (MemStore) or violates license_package_one_trial (PostgreSQL, 500).
func runTrialAfterHistoricalRollbackSuite(t *testing.T, st revokeSetStore, now time.Time) {
	ctx := context.Background()
	e := newOfflineSignEnv(t, st)
	e.markV3()
	if rec := e.h.do(http.MethodPost, "/v1/installations/"+e.inst+"/licenses", e.h.withOpStepUp(map[string]any{"action": "trial", "seats": 5}), e.op); rec.Code != http.StatusCreated {
		t.Fatalf("trial issue = %d %s", rec.Code, rec.Body.String())
	}
	pkgs, _ := st.ListLicensePackages(ctx, e.inst)
	if len(pkgs) != 1 || pkgs[0].Kind != license.PackageKindTrial {
		t.Fatalf("trial packages = %+v", pkgs)
	}
	original := pkgs[0]

	// Historical 0.3.0 rollback data: a v2 trial artifact in license_issued plus a
	// rollback_v2 set, written without ending the trial package.
	trialExp := now.AddDate(0, 1, 0)
	v2Trial := license.Payload{
		FormatVersion: 2, InstanceID: e.inst, InstanceKeyFingerprint: e.req.KeyFingerprint,
		Seats: 5, Edition: "essential", Term: "monthly", IssuedAt: now, ExpiresAt: &trialExp,
	}
	if _, err := st.IssueLicense(ctx, IssuedLicense{
		InstallationID: e.inst, KeyID: "k1", FormatVersion: 2, Seats: 5, Edition: "essential",
		Term: "monthly", IssuedAt: now, ExpiresAt: &trialExp, SignedFile: mustV2File(t, v2Trial), Kind: LicenseKindTrial,
	}, e.req.KeyFingerprint, "", "ops", now); err != nil {
		t.Fatalf("IssueLicense v2 trial: %v", err)
	}
	state, err := st.GetLicenseSetInstallationState(ctx, e.inst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertLicenseSet(ctx, LicenseSetRecord{
		InstallationID: e.inst, Sequence: NextSequence(state.LastSequence, nil), KeyID: "k1",
		FormatVersion: 2, IssuedAt: now, SignedFile: mustV2File(t, v2Trial),
		Reason: "rollback_v2", CreatedAt: now,
	}, "", "ops", now); err != nil {
		t.Fatalf("InsertLicenseSet rollback_v2: %v", err)
	}

	// The MDM comes back v3-capable: conversion must reuse the existing trial row.
	if _, err := st.RecordCheckInWithCaps(ctx, CheckInPayload{
		InstanceID: e.inst, KeyFingerprint: e.req.KeyFingerprint, ServerVersion: "0.3.0", Timestamp: now.Format(time.RFC3339),
	}, "10.0.0.2", nil, &VerifiedLicenseCaps{LicenseFormats: []int{2, license.SetFormatVersion}, SupportsV3: true}, now,
		e.h.authority.SignLicenseV3, e.h.authority.SignLicenseV2Payload); err != nil {
		t.Fatalf("conversion check-in after historical rollback: %v", err)
	}
	pkgs, _ = st.ListLicensePackages(ctx, e.inst)
	activeTrials := 0
	for _, p := range pkgs {
		if p.EndedAt == nil && p.Kind == license.PackageKindTrial {
			activeTrials++
			if p.ID != original.ID {
				t.Fatalf("converted trial id = %s, want the existing row %s", p.ID, original.ID)
			}
		}
	}
	if activeTrials != 1 {
		t.Fatalf("active trial packages after conversion = %d, want 1 (%+v)", activeTrials, pkgs)
	}
}

func mustV2File(t *testing.T, lp license.Payload) []byte {
	t.Helper()
	raw, err := json.Marshal(license.File{License: lp})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTrialAfterHistoricalRollbackMem(t *testing.T) {
	runTrialAfterHistoricalRollbackSuite(t, NewMemStore(), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

func TestTrialAfterHistoricalRollbackPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runTrialAfterHistoricalRollbackSuite(t, NewPGStore(pool), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

// newPGSyntheticInstallationKeys seeds an installation directly in PG and returns its
// id, key fingerprint and signing key.
func newPGSyntheticInstallationKeys(t *testing.T, st *PGStore, now time.Time) (string, string, ed25519.PrivateKey) {
	t.Helper()
	ctx := context.Background()
	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "Synth Trial"}, "", "op@example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	regCode := "CDX-REG-SYNT-" + strings.ToUpper(instID[:8]) + "-1"
	if _, err := st.CreateRegistrationCode(ctx, RegistrationCodeCreate{CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RedeemRegistrationCode(ctx, sha256HexString(regCode), RegistrationPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "synth",
	}, "10.0.0.1", now); err != nil {
		t.Fatal(err)
	}
	return instID, fp, priv
}
