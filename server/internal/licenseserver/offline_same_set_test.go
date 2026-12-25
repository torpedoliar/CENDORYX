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

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Importing the set that check-in already installed must still switch to offline mode.
func TestOfflineImportOfInstalledSetStillDisconnects(t *testing.T) {
	vendorPub, vendorPriv, _ := ed25519.GenerateKey(rand.Reader)
	instPub, instPriv, fp := newInstKeys(t)
	id := identity.Identity{ID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	exp := now.Add(365 * 24 * time.Hour)
	set := license.Set{
		FormatVersion: 3, SetID: id.ID, InstanceKeyFingerprint: fp, KeyID: "vendor-1", Sequence: 7, IssuedAt: now,
		Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 15,
			Edition: "enterprise", Term: "annual", IssuedAt: now, ExpiresAt: &exp}},
	}
	canonical, _ := json.Marshal(set)
	raw, _ := json.Marshal(license.SetFile{Set: set, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(vendorPriv, canonical))})

	ctx := context.Background()
	db := newMemLifecycleSetDB()
	if v, err := db.InstallLicenseSet(ctx, raw, set, false, nil, now); err != nil || v != license.SetVerdictAccept {
		t.Fatalf("seed install = %s, %v", v, err)
	}
	db.vals[statusKey], _ = json.Marshal(Connection{URL: "https://ls.example"})
	lc := &Lifecycle{DB: db, Identity: holder, Ring: license.KeyRing{"vendor-1": vendorPub}, Version: "test", noAutoCheckIn: true}

	if err := lc.ApplyWithOptions(ctx, "import", "", "", raw, store.SettingsAudit{}, now, ApplyOptions{}); !errors.Is(err, ErrOfflineSwitchConfirmRequired) {
		t.Fatalf("import without confirm = %v", err)
	}
	if err := lc.ApplyWithOptions(ctx, "import", "", "", raw, store.SettingsAudit{}, now, ApplyOptions{ConfirmOffline: true}); err != nil {
		t.Fatal(err)
	}
	if st, err := lc.Status(ctx); err != nil || st.URL != "" {
		t.Fatalf("still connected to %q (%v) after confirming offline mode", st.URL, err)
	}
}
