package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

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
}
