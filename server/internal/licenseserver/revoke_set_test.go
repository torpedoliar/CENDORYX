package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// Revoking a v3 artifact must not leave the old set as the latest one: the MDM keeps
// receiving it, "new" is refused with base_already_exists and renew revives revoked
// seats. The revoke issues an empty sequence+1 set (reason "revoke") instead.

type revokeSetStore interface {
	Store
	InsertLicenseSet(ctx context.Context, rec LicenseSetRecord, actorID, actorLabel string, now time.Time) (LicenseSetRecord, error)
	LatestLicenseSet(ctx context.Context, instID string) (*LicenseSetRecord, error)
	UpsertLicensePackage(ctx context.Context, p LicensePackageRecord, now time.Time) (LicensePackageRecord, error)
	ListLicensePackages(ctx context.Context, instID string) ([]LicensePackageRecord, error)
}

// revokeFixture seeds a v3 installation with one stored set (sequence 1) and one active
// base package, returning the installation id and the issued v2 row that backs it.
func revokeFixture(t *testing.T, st revokeSetStore, now time.Time, label string) (string, IssuedLicense) {
	t.Helper()
	ctx := context.Background()
	if keys, _ := st.ListAuthorityKeys(ctx); len(keys) == 0 {
		_ = st.CreateAuthorityKey(ctx, AuthorityKeyRecord{KeyID: "k1", PublicKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), PrivateKeySealed: "sealed", Active: true, State: KeyStateActive, CreatedAt: now})
	}
	instID := seedInstallation(t, st, now, label)
	inst, err := st.GetInstallation(ctx, instID, now)
	if err != nil {
		t.Fatal(err)
	}
	licExp := now.AddDate(1, 0, 0)
	lic, err := st.IssueLicense(ctx, IssuedLicense{
		InstallationID: instID, KeyID: "k1", FormatVersion: 2, Seats: 10, Edition: "professional",
		Term: "annual", IssuedAt: now, ExpiresAt: &licExp, SignedFile: []byte(`{"license":{"edition":"professional"}}`),
	}, inst.KeyFingerprint, "", "ops", now)
	if err != nil {
		t.Fatalf("IssueLicense: %v", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	exp := now.AddDate(1, 0, 0)
	base := license.Package{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &exp}
	set := license.Set{
		FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: inst.KeyFingerprint, KeyID: "k1",
		Sequence: 1, IssuedAt: now, Packages: []license.Package{base},
	}
	setRec, err := st.InsertLicenseSet(ctx, LicenseSetRecord{
		InstallationID: instID, Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now,
		SignedFile: signTestSet(t, priv, set), SHA256: license.SetHash(set), Reason: "issue",
	}, "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertLicensePackage(ctx, PackageFromSet(instID, base, setRec.ID, now), now); err != nil {
		t.Fatal(err)
	}
	return instID, lic
}

// checkInAsMDM reports a v3-capable MDM that has installed the given set sequence.
func checkInAsMDM(t *testing.T, st Store, instID, fingerprint string, installed int64, now time.Time) CheckInStoreResult {
	t.Helper()
	res, err := st.RecordCheckInWithCaps(context.Background(), CheckInPayload{
		InstanceID: instID, KeyFingerprint: fingerprint, ServerVersion: "0.3.0",
	}, "10.0.0.1", nil, &VerifiedLicenseCaps{LicenseFormats: []int{3}, SupportsV3: true, InstalledSequence: installed}, now, nil, nil)
	if err != nil {
		t.Fatalf("RecordCheckInWithCaps: %v", err)
	}
	return res
}

func runRevokeSetSuite(t *testing.T, st revokeSetStore, now time.Time) {
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	instID, lic := revokeFixture(t, st, now, "RVK1")
	inst, err := st.GetInstallation(ctx, instID, now)
	if err != nil {
		t.Fatal(err)
	}
	fp := inst.KeyFingerprint

	if res := checkInAsMDM(t, st, instID, fp, 1, now); res.Revoked || len(res.License) == 0 {
		t.Fatalf("pre-revoke check-in = revoked %v, license %d bytes; want the sequence-1 set", res.Revoked, len(res.License))
	}

	if _, err := st.RevokeLicense(ctx, lic.ID, "nonpayment", authMgr.SignLicenseV3, "", "ops", now.Add(time.Minute)); err != nil {
		t.Fatalf("RevokeLicense: %v", err)
	}

	latest, err := st.LatestLicenseSet(ctx, instID)
	if err != nil || latest == nil {
		t.Fatalf("LatestLicenseSet = %+v, %v", latest, err)
	}
	if latest.Sequence != 2 || latest.Reason != "revoke" || latest.FormatVersion != license.SetFormatVersion {
		t.Fatalf("latest set after revoke = seq %d reason %q fmt %d, want seq 2 reason revoke fmt 3", latest.Sequence, latest.Reason, latest.FormatVersion)
	}
	var sf license.SetFile
	if err := json.Unmarshal(latest.SignedFile, &sf); err != nil {
		t.Fatal(err)
	}
	if len(sf.Set.Packages) != 0 {
		t.Fatalf("revoke set must be empty, got %d packages", len(sf.Set.Packages))
	}
	pkgs, err := st.ListLicensePackages(ctx, instID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		if p.EndedAt == nil {
			t.Fatalf("package %s still active after revoke", p.ID)
		}
	}

	// Check-in after revoke reports revoked and delivers no set.
	if res := checkInAsMDM(t, st, instID, fp, 1, now.Add(2*time.Minute)); !res.Revoked || len(res.License) != 0 {
		t.Fatalf("post-revoke check-in = revoked %v, license %d bytes; want revoked with no set", res.Revoked, len(res.License))
	}

	// A fresh "new" is allowed again; renew has no active package to target.
	seats, months, addMonths := 5, 12, 1
	if _, err := st.PlanLicenseChange(ctx, instID, PlanRequest{Action: "new", Seats: &seats, Edition: "essential", Term: "annual", Months: &months}, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("new after revoke: %v", err)
	}
	_, err = st.PlanLicenseChange(ctx, instID, PlanRequest{Action: "renew", AddMonths: &addMonths}, now.Add(2*time.Minute))
	var pe *PlanError
	if !errors.As(err, &pe) || pe.Code != "base_required" {
		t.Fatalf("renew after revoke = %v, want base_required", err)
	}

	// A second revoke of the same license is still refused.
	if _, err := st.RevokeLicense(ctx, lic.ID, "again", authMgr.SignLicenseV3, "", "ops", now.Add(3*time.Minute)); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("second RevokeLicense = %v, want ErrAlreadyRevoked", err)
	}

	// Revoke after the last package was voided still leaves the installation revoked: the
	// void set alone would be delivered as an empty, non-revoked set.
	instID2, lic2 := revokeFixture(t, st, now.Add(10*time.Minute), "RVK2")
	inst2, err := st.GetInstallation(ctx, instID2, now.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// A v3-capable check-in marks the installation as v3, so the void below takes the
	// v3 path (a legacy void already revokes the issued license row).
	checkInAsMDM(t, st, instID2, inst2.KeyFingerprint, 1, now.Add(10*time.Minute))
	pkgs2, _ := st.ListLicensePackages(ctx, instID2)
	var baseID string
	for _, p := range pkgs2 {
		if p.EndedAt == nil && p.Kind == license.PackageKindBase {
			baseID = p.ID
		}
	}
	if baseID == "" {
		t.Fatal("no active base package in fixture")
	}
	if _, err := st.VoidInstallationPackage(ctx, instID2, baseID, "void all", VoidPackageExecRequest{ConfirmConversion: true}, authMgr.SignLicenseV3, "", "ops", now.Add(11*time.Minute)); err != nil {
		t.Fatalf("VoidInstallationPackage: %v", err)
	}
	if _, err := st.RevokeLicense(ctx, lic2.ID, "late revoke", authMgr.SignLicenseV3, "", "ops", now.Add(12*time.Minute)); err != nil {
		t.Fatalf("RevokeLicense after void: %v", err)
	}
	if res := checkInAsMDM(t, st, instID2, inst2.KeyFingerprint, 2, now.Add(13*time.Minute)); !res.Revoked {
		t.Fatalf("check-in after revoke post-void = revoked %v, want true", res.Revoked)
	}
}

func TestRevokeV3IssuesEmptySetMem(t *testing.T) {
	runRevokeSetSuite(t, NewMemStore(), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

func TestRevokeV3IssuesEmptySetPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runRevokeSetSuite(t, NewPGStore(pool), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}
