package httpapi

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// TestApplySignedLicenseVerifiesAgainstEmbeddedRing proves the MDM-side gate for a license
// arriving through the central task channel: a valid v2 file bound to this installation and
// signed by a trusted authority is stored, while a tampered file, a foreign key, or an older
// issuance is refused and leaves the installed license untouched.
func TestApplySignedLicenseVerifiesAgainstEmbeddedRing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pApp, _ := openIsolatedMDMDBForLicenseTest(t, ctx)

	authPub, authPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	instPub, instPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	instID := identity.Identity{ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: identity.Fingerprint(instPub)}
	holder := new(identity.Holder)
	holder.Set(instID)

	const keyID = "k-test"
	ring := license.KeyRing{keyID: authPub}
	lc := &licenseserver.Lifecycle{DB: pApp, Identity: holder, Ring: ring, Version: "test"}
	pApp.SetManagedLicenseVerifier(lc.Verify)

	now := time.Now().UTC().Truncate(time.Second)
	good := signTestV2License(t, authPriv, keyID, instID, 40, now)
	goodRaw, _ := json.Marshal(good)

	// A valid signed license is verified and stored.
	if _, err := lc.ApplySignedLicense(ctx, goodRaw, store.SettingsAudit{}, now); err != nil {
		t.Fatalf("ApplySignedLicense: %v", err)
	}
	rec, err := pApp.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 40 {
		t.Fatalf("stored license = %+v, %v", rec, err)
	}

	// Tampering breaks the signature: refused, stored license unchanged.
	var tampered license.File
	_ = json.Unmarshal(goodRaw, &tampered)
	tampered.License.Seats = 9999
	tamperedRaw, _ := json.Marshal(tampered)
	if _, err := lc.ApplySignedLicense(ctx, tamperedRaw, store.SettingsAudit{}, now); err == nil {
		t.Fatal("tampered license accepted")
	}
	if rec, _ := pApp.GetInstanceLicense(ctx); rec == nil || rec.Seats != 40 {
		t.Fatalf("tampered apply changed the stored license: %+v", rec)
	}

	// A license signed by an untrusted key is refused.
	roguePub, roguePriv, _ := ed25519.GenerateKey(nil)
	_ = roguePub
	foreign := signTestV2License(t, roguePriv, keyID, instID, 55, now.Add(time.Minute))
	foreignRaw, _ := json.Marshal(foreign)
	if _, err := lc.ApplySignedLicense(ctx, foreignRaw, store.SettingsAudit{}, now.Add(time.Minute)); err == nil {
		t.Fatal("license from an untrusted key accepted")
	}

	// An older issuance is refused by the replacement floor.
	older := signTestV2License(t, authPriv, keyID, instID, 30, now.Add(-time.Hour))
	olderRaw, _ := json.Marshal(older)
	if _, err := lc.ApplySignedLicense(ctx, olderRaw, store.SettingsAudit{}, now); err == nil || !strings.Contains(err.Error(), "older license") {
		t.Fatalf("older license = %v, want replacement-floor refusal", err)
	}

	// The connection state is never touched by a task-delivered license.
	conn, err := lc.Status(ctx)
	if err != nil || conn.URL != "" {
		t.Fatalf("connection changed by ApplySignedLicense: %+v, %v", conn, err)
	}
	_ = base64.StdEncoding
}
