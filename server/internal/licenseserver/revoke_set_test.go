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

// Revoking one license touches only that license. On a server with a v3 package set a
// license_issued (v2) row is a leftover: revoking it must not end packages or send a
// revoke. A v2 server is still revoked as a whole.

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

// A v2 row left on a v3 server (for example by the old "sync license" task) is safe to revoke.
func runRevokeOnV3Suite(t *testing.T, st revokeSetStore, now time.Time) {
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
	checkInAsMDM(t, st, instID, fp, 1, now)

	at := now.Add(time.Minute)
	if _, err := st.RevokeLicense(ctx, lic.ID, "leftover", "", "ops", at); err != nil {
		t.Fatalf("RevokeLicense: %v", err)
	}
	if latest, err := st.LatestLicenseSet(ctx, instID); err != nil || latest == nil || latest.Sequence != 1 {
		t.Fatalf("latest set after revoking a v2 row = %+v, %v; want the untouched sequence 1", latest, err)
	}
	pkgs, err := st.ListLicensePackages(ctx, instID)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		if p.EndedAt != nil {
			t.Fatalf("package %s ended by revoking a v2 row", p.ID)
		}
	}
	if got, err := st.GetInstallation(ctx, instID, at); err != nil || got.LicenseState != "valid" {
		t.Fatalf("license state = %q, %v; want valid", got.LicenseState, err)
	}
	if res := checkInAsMDM(t, st, instID, fp, 1, at); res.Revoked || len(res.License) == 0 {
		t.Fatalf("v3 check-in = revoked %v, license %d bytes; want the still-valid set", res.Revoked, len(res.License))
	}
	if res := checkInNoCaps(t, st, instID, fp, at.Add(time.Second)); res.Revoked {
		t.Fatal("legacy check-in reported revoked after revoking a v2 row on a v3 server")
	}
	if _, err := st.RevokeLicense(ctx, lic.ID, "again", "", "ops", at.Add(time.Minute)); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("second RevokeLicense = %v, want ErrAlreadyRevoked", err)
	}

	// Cancelling the whole v3 server is still possible: void its packages.
	checkInAsMDM(t, st, instID, fp, 1, at.Add(2*time.Minute))
	if _, err := st.VoidInstallationPackage(ctx, instID, pkgs[0].ID, "cancel all", VoidPackageExecRequest{ConfirmConversion: true}, authMgr.SignLicenseV3, "", "ops", at.Add(3*time.Minute)); err != nil {
		t.Fatalf("VoidInstallationPackage: %v", err)
	}
	if got, err := st.GetInstallation(ctx, instID, at.Add(3*time.Minute)); err != nil || got.LicenseState == "valid" {
		t.Fatalf("license state after voiding all packages = %q, %v; want not valid", got.LicenseState, err)
	}
	res := checkInAsMDM(t, st, instID, fp, 1, at.Add(4*time.Minute))
	var sf license.SetFile
	if err := json.Unmarshal(res.License, &sf); err != nil || len(sf.Set.Packages) != 0 || sf.Set.Sequence != 2 {
		t.Fatalf("check-in after voiding all packages = %s, %v; want the empty sequence 2 set", res.License, err)
	}
}

// A v2 server is revoked as a whole, and stays revoked until a new package is issued.
func runRevokeV2Suite(t *testing.T, st revokeSetStore, now time.Time) {
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, testBox(t), now)
	if err != nil {
		t.Fatal(err)
	}
	instID := seedInstallation(t, st, now, "RVKV2")
	inst, err := st.GetInstallation(ctx, instID, now)
	if err != nil {
		t.Fatal(err)
	}
	fp := inst.KeyFingerprint
	licExp := now.AddDate(1, 0, 0)
	lic, err := st.IssueLicense(ctx, IssuedLicense{
		InstallationID: instID, KeyID: authMgr.ActiveKeyID(), FormatVersion: 2, Seats: 10, Edition: "professional",
		Term: "annual", IssuedAt: now, ExpiresAt: &licExp, SignedFile: []byte(`{"license":{"edition":"professional"}}`),
	}, fp, "", "ops", now)
	if err != nil {
		t.Fatalf("IssueLicense: %v", err)
	}
	if _, err := st.RevokeLicense(ctx, lic.ID, "nonpayment", "", "ops", now.Add(time.Minute)); err != nil {
		t.Fatalf("RevokeLicense: %v", err)
	}
	if got, err := st.GetInstallation(ctx, instID, now.Add(time.Minute)); err != nil || got.LicenseState != "revoked" {
		t.Fatalf("license state = %q, %v; want revoked", got.LicenseState, err)
	}
	if res := checkInNoCaps(t, st, instID, fp, now.Add(2*time.Minute)); !res.Revoked {
		t.Fatal("legacy check-in after revoke did not report revoked")
	}
	if res := checkInAsMDM(t, st, instID, fp, 0, now.Add(3*time.Minute)); !res.Revoked || len(res.License) != 0 {
		t.Fatalf("v3 check-in after revoke = revoked %v, license %d bytes; want revoked with no license", res.Revoked, len(res.License))
	}

	seats, months := 10, 12
	if _, err := st.ExecuteLicenseChange(ctx, instID, LicenseChangeExecRequest{
		PlanRequest: PlanRequest{Action: "new", Seats: &seats, Edition: "essential", Term: "annual", Months: &months},
	}, authMgr.SignLicenseV3, authMgr.SignLicenseV2Payload, "", "ops", now.Add(4*time.Minute)); err != nil {
		t.Fatalf("new after revoke: %v", err)
	}
	if res := checkInAsMDM(t, st, instID, fp, 0, now.Add(5*time.Minute)); res.Revoked || len(res.License) == 0 {
		t.Fatalf("v3 check-in after new issue = revoked %v, license %d bytes; want a delivered set", res.Revoked, len(res.License))
	}
}

// checkInNoCaps reports a legacy MDM check-in (no license capability headers).
func checkInNoCaps(t *testing.T, st Store, instID, fingerprint string, now time.Time) CheckInStoreResult {
	t.Helper()
	res, err := st.RecordCheckInWithCaps(context.Background(), CheckInPayload{
		InstanceID: instID, KeyFingerprint: fingerprint, ServerVersion: "0.2.9",
	}, "10.0.0.1", nil, nil, now, nil, nil)
	if err != nil {
		t.Fatalf("legacy RecordCheckInWithCaps: %v", err)
	}
	return res
}

func TestRevokeOnV3Mem(t *testing.T) {
	runRevokeOnV3Suite(t, NewMemStore(), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

func TestRevokeOnV3PG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runRevokeOnV3Suite(t, NewPGStore(pool), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

func TestRevokeV2ServerMem(t *testing.T) {
	runRevokeV2Suite(t, NewMemStore(), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}

func TestRevokeV2ServerPG(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, pool := testpg.CentralDB(t, ctx, true)
	runRevokeV2Suite(t, NewPGStore(pool), time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC))
}
