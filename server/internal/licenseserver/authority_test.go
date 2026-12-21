package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func mustBase64(b []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(b))
}

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	k, err := secretbox.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	b, err := secretbox.New(k)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAuthorityLifecycleAndSigning(t *testing.T) {
	ctx := context.Background()
	mem := NewMemStore()
	box := testBox(t)
	now := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)

	authMgr, err := LoadOrInitAuthority(ctx, mem, box, now)
	if err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}
	if got := authMgr.ActiveKeyID(); got != "k1" {
		t.Fatalf("ActiveKeyID = %q, want k1", got)
	}
	keys, err := mem.ListAuthorityKeys(ctx)
	if err != nil || len(keys) != 1 {
		t.Fatalf("ListAuthorityKeys = %d, %v", len(keys), err)
	}
	if keys[0].PrivateKeySealed == "" || strings.Contains(keys[0].PrivateKeySealed, keys[0].PublicKey) {
		t.Fatalf("private key is not properly sealed: %+v", keys[0])
	}

	// Reload with same master key keeps the same keypair.
	reloaded, err := LoadOrInitAuthority(ctx, mem, box, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("reload authority: %v", err)
	}
	if reloaded.PublicKeys()[0].PublicKey != keys[0].PublicKey {
		t.Fatal("reloaded authority key changed")
	}

	// Reload with wrong master key fails cleanly with ErrWrongKey.
	wrongBox := testBox(t)
	if _, err := LoadOrInitAuthority(ctx, mem, wrongBox, now); !errors.Is(err, secretbox.ErrWrongKey) {
		t.Fatalf("wrong master key err = %v, want secretbox.ErrWrongKey", err)
	}

	// Sign v2 annual license and verify using license.VerifyForInstallation.
	instID := "11111111-1111-4111-8111-111111111111"
	fp := strings.Repeat("a", 64)
	lf, raw, keyID, err := reloaded.SignLicenseV2(instID, fp, 50, "enterprise", "annual", 12, 0, now)
	if err != nil {
		t.Fatalf("SignLicenseV2: %v", err)
	}
	if keyID != "k1" || lf.License.FormatVersion != 2 {
		t.Fatalf("unexpected metadata keyID=%q format=%d", keyID, lf.License.FormatVersion)
	}
	got, err := license.VerifyForInstallation(raw, reloaded.KeyRing(), instID, fp)
	if err != nil {
		t.Fatalf("VerifyForInstallation: %v", err)
	}
	if got.Seats != 50 || got.Edition != "enterprise" || got.KeyID != "k1" {
		t.Fatalf("verified payload = %+v", got)
	}
	if _, err := license.VerifyForInstallation(raw, reloaded.KeyRing(), "22222222-2222-4222-8222-222222222222", fp); !errors.Is(err, license.ErrInstanceMismatch) {
		t.Fatalf("mismatch instance = %v, want ErrInstanceMismatch", err)
	}
	if _, err := license.VerifyForInstallation(raw, reloaded.KeyRing(), instID, strings.Repeat("b", 64)); !errors.Is(err, license.ErrFingerprintMismatch) {
		t.Fatalf("mismatch fingerprint = %v, want ErrFingerprintMismatch", err)
	}

	// Sign perpetual license with maintenance window.
	_, perpRaw, _, err := reloaded.SignLicenseV2(instID, fp, 100, "professional", "perpetual", 0, 18, now)
	if err != nil {
		t.Fatalf("SignLicenseV2 perpetual: %v", err)
	}
	perpPayload, err := license.VerifyForInstallation(perpRaw, reloaded.KeyRing(), instID, fp)
	if err != nil {
		t.Fatalf("VerifyForInstallation perpetual: %v", err)
	}
	if perpPayload.ExpiresAt != nil || perpPayload.MaintenanceUntil == nil {
		t.Fatalf("perpetual payload dates = exp:%v maint:%v", perpPayload.ExpiresAt, perpPayload.MaintenanceUntil)
	}

	// Rotate authority key: k2 becomes active, k1 remains trusted in KeyRing.
	k2, err := reloaded.RotateKey(ctx, now.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	if k2.KeyID != "k2" || reloaded.ActiveKeyID() != "k2" {
		t.Fatalf("rotated key = %+v, active=%q", k2, reloaded.ActiveKeyID())
	}
	_, rawK2, keyID2, err := reloaded.SignLicenseV2(instID, fp, 25, "essential", "monthly", 1, 0, now)
	if err != nil || keyID2 != "k2" {
		t.Fatalf("SignLicenseV2 after rotate: keyID=%q err=%v", keyID2, err)
	}
	if _, err := license.VerifyForInstallation(raw, reloaded.KeyRing(), instID, fp); err != nil {
		t.Fatalf("old k1 license failed after rotation: %v", err)
	}
	if _, err := license.VerifyForInstallation(rawK2, reloaded.KeyRing(), instID, fp); err != nil {
		t.Fatalf("new k2 license failed: %v", err)
	}
	_ = json.Valid(rawK2)

	// Sign v3 stacked license set with k2 and verify against KeyRing.
	exp := now.AddDate(1, 0, 0)
	pkgs := []license.Package{
		{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 25, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &exp},
		{PackageID: newUUIDString(), Kind: license.PackageKindSeats, Seats: 10, Edition: "professional", Term: "monthly", IssuedAt: now, ExpiresAt: &exp},
		{PackageID: newUUIDString(), Kind: license.PackageKindEdition, Seats: 1, Edition: "enterprise", Term: "annual", IssuedAt: now, ExpiresAt: &exp},
	}
	sf, rawV3, keyIDV3, err := reloaded.SignLicenseV3(instID, fp, pkgs, 1, now)
	if err != nil {
		t.Fatalf("SignLicenseV3: %v", err)
	}
	if keyIDV3 != "k2" || sf.Set.Sequence != 1 || sf.Set.FormatVersion != 3 {
		t.Fatalf("unexpected v3 metadata key=%q seq=%d fmt=%d", keyIDV3, sf.Set.Sequence, sf.Set.FormatVersion)
	}
	gotSet, err := license.VerifySetForInstallation(rawV3, reloaded.KeyRing(), instID, fp, now)
	if err != nil {
		t.Fatalf("VerifySetForInstallation: %v", err)
	}
	agg := license.AggregateSet(gotSet, now)
	if agg.SeatsTotal != 35 || agg.Edition != "enterprise" || agg.State != license.StateValid {
		t.Fatalf("unexpected v3 aggregate: %+v", agg)
	}
	// SignLicenseV3 supports empty package list (voiding last package) and rejects invalid packages.
	if _, rawEmpty, _, err := reloaded.SignLicenseV3(instID, fp, nil, 2, now); err != nil {
		t.Fatalf("SignLicenseV3 empty set: %v", err)
	} else if !strings.Contains(string(rawEmpty), `"packages": []`) {
		t.Fatalf("empty set must serialize packages as []: %s", string(rawEmpty))
	}
	if _, _, _, err := reloaded.SignLicenseV3(instID, fp, pkgs, 0, now); err == nil {
		t.Fatal("SignLicenseV3 sequence 0 accepted")
	}
	badEdition := []license.Package{
		{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10, Edition: "enterprise", Term: "annual", IssuedAt: now, ExpiresAt: &exp},
		{PackageID: newUUIDString(), Kind: license.PackageKindEdition, Seats: 1, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &exp},
	}
	if _, _, _, err := reloaded.SignLicenseV3(instID, fp, badEdition, 3, now); err == nil {
		t.Fatal("SignLicenseV3 accepted edition not above base")
	}
}

func TestLicenseCapsHeadersVerification(t *testing.T) {
	pub, priv, _ := newInstKeys(t)
	pubB64 := string(mustBase64(pub))
	instID := newUUIDString()
	nowStr := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)

	// Absent headers -> nil, nil (legacy MDM).
	if got, err := VerifyLicenseCapsHeaders("", "", pubB64, instID, "n1", nowStr); err != nil || got != nil {
		t.Fatalf("absent headers = (%+v, %v), want (nil, nil)", got, err)
	}
	// One-sided header -> ErrInvalidSignature.
	if _, err := VerifyLicenseCapsHeaders("abc", "", pubB64, instID, "n1", nowStr); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("partial header = %v, want ErrInvalidSignature", err)
	}

	hdr, sig, err := SignLicenseCapsHeaders(LicenseCapsPayload{
		InstanceID:        instID,
		Nonce:             "nonce-1",
		Timestamp:         nowStr,
		LicenseFormats:    []int{2, 3},
		InstalledSequence: 4,
		InstalledSHA256:   strings.Repeat("ab", 32),
	}, priv)
	if err != nil {
		t.Fatalf("SignLicenseCapsHeaders: %v", err)
	}
	got, err := VerifyLicenseCapsHeaders(hdr, sig, pubB64, instID, "nonce-1", nowStr)
	if err != nil || got == nil || !got.SupportsV3 || got.InstalledSequence != 4 {
		t.Fatalf("VerifyLicenseCapsHeaders = (%+v, %v)", got, err)
	}
	// Binding mismatch (different nonce) -> ErrInvalidSignature.
	if _, err := VerifyLicenseCapsHeaders(hdr, sig, pubB64, instID, "nonce-2", nowStr); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("nonce mismatch = %v, want ErrInvalidSignature", err)
	}
	// Tampered signature -> ErrInvalidSignature.
	if _, err := VerifyLicenseCapsHeaders(hdr, "AAAA", pubB64, instID, "nonce-1", nowStr); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered sig = %v, want ErrInvalidSignature", err)
	}
}
