package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// A database read error while loading the installed v3 set must surface as an error,
// never as a panic on a nil set or a silent fallback to the v2 payload.

type failingSetReadDB struct {
	*memLifecycleSetDB
	fail bool
}

func (d *failingSetReadDB) GetInstalledLicenseSet(ctx context.Context) (*store.InstalledLicenseSet, error) {
	if d.fail {
		return nil, errors.New("transient db error")
	}
	return d.memLifecycleSetDB.GetInstalledLicenseSet(ctx)
}

func signedLifecycleSet(t *testing.T, h *testHarness, id identity.Identity, seq int64) []byte {
	t.Helper()
	exp := h.now.AddDate(1, 0, 0)
	_, raw, _, err := h.authority.SignLicenseV3(id.ID, id.Fingerprint, []license.Package{{
		PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10, Edition: "essential",
		Term: "annual", IssuedAt: h.now, ExpiresAt: &exp,
	}}, seq, h.now)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestApplySignedSetReadErrorIsReturned(t *testing.T) {
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: newUUIDString(), PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	db := &failingSetReadDB{memLifecycleSetDB: newMemLifecycleSetDB()}
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), noAutoCheckIn: true}
	raw := signedLifecycleSet(t, h, id, 1)
	if err := lc.ApplyWithOptions(context.Background(), "import", "", "", raw, store.SettingsAudit{}, h.now, ApplyOptions{ConfirmOffline: true}); err != nil {
		t.Fatalf("first import: %v", err)
	}
	db.fail = true
	if err := lc.ApplyWithOptions(context.Background(), "import", "", "", signedLifecycleSet(t, h, id, 2), store.SettingsAudit{}, h.now, ApplyOptions{ConfirmOffline: true}); err == nil || err.Error() != "transient db error" {
		t.Fatalf("import with failing set read = %v, want the db error", err)
	}
}

type failingPkgListDB struct {
	*memLifecycleSetDB
	fail bool
}

func (d *failingPkgListDB) ListInstalledLicensePackages(ctx context.Context) ([]license.Package, error) {
	if d.fail {
		return nil, errors.New("transient package read error")
	}
	return d.memLifecycleSetDB.ListInstalledLicensePackages(ctx)
}

func TestApplySignedSetPackageReadErrorIsReturned(t *testing.T) {
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: newUUIDString(), PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	db := &failingPkgListDB{memLifecycleSetDB: newMemLifecycleSetDB()}
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), noAutoCheckIn: true}
	if err := lc.ApplyWithOptions(context.Background(), "import", "", "", signedLifecycleSet(t, h, id, 1), store.SettingsAudit{}, h.now, ApplyOptions{ConfirmOffline: true}); err != nil {
		t.Fatalf("first import: %v", err)
	}
	db.fail = true
	if err := lc.ApplyWithOptions(context.Background(), "import", "", "", signedLifecycleSet(t, h, id, 2), store.SettingsAudit{}, h.now, ApplyOptions{ConfirmOffline: true}); err == nil || err.Error() != "transient package read error" {
		t.Fatalf("import with failing package read = %v, want the db error", err)
	}
}

// When the installation has a v3 set but the set cannot be read, the release
// entitlement request fails with 500 instead of silently falling back to v2.
type failingLatestSetStore struct {
	*MemStore
	fail bool
}

func (s *failingLatestSetStore) LatestLicenseSet(ctx context.Context, instID string) (*LicenseSetRecord, error) {
	if s.fail {
		return nil, errors.New("transient db error")
	}
	return s.MemStore.LatestLicenseSet(ctx, instID)
}

func TestReleaseRequestSetReadErrorIs500(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	mem := NewMemStore()
	st := &failingLatestSetStore{MemStore: mem}
	h := newTestHarnessWithStore(t, st)
	h.now = now
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	custRec := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Release Co"}, op)
	var cust Customer
	if err := json.Unmarshal(custRec.Body.Bytes(), &cust); err != nil {
		t.Fatal(err)
	}
	pub, priv, fp := newInstKeys(t)
	instID := newUUIDString()
	regCode := "CDX-REG-RELR-0001"
	if _, err := st.CreateRegistrationCode(context.Background(), RegistrationCodeCreate{
		CustomerID: cust.ID, CodeHash: sha256HexString(regCode), ExpiresAt: now.Add(time.Hour),
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RedeemRegistrationCode(context.Background(), sha256HexString(regCode), RegistrationPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "rel",
	}, "10.0.0.1", now); err != nil {
		t.Fatal(err)
	}
	// Store a v3 set so the installation's latest set format is v3.
	exp := now.AddDate(1, 0, 0)
	set := license.Set{
		FormatVersion: 3, SetID: instID, InstanceKeyFingerprint: fp, KeyID: "k1", Sequence: 1, IssuedAt: now,
		Packages: []license.Package{{PackageID: newUUIDString(), Kind: license.PackageKindBase, Seats: 10, Edition: "essential", Term: "annual", IssuedAt: now, ExpiresAt: &exp}},
	}
	if _, err := st.InsertLicenseSet(context.Background(), LicenseSetRecord{
		InstallationID: instID, Sequence: 1, KeyID: "k1", FormatVersion: 3, IssuedAt: now,
		SignedFile: signTestSet(t, priv, set), SHA256: license.SetHash(set), Reason: "issue",
	}, "", "", now); err != nil {
		t.Fatal(err)
	}

	req, err := SignInstallationReleasesRequest(InstallationReleasesPayload{
		InstanceID: instID, KeyFingerprint: fp, Product: "cendoryx", CurrentVersion: "0.3.0", Timestamp: now.Format(time.RFC3339),
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	st.fail = true
	rec := h.do(http.MethodPost, "/v1/installations/releases", req, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("release request with failing set read = %d %s, want 500", rec.Code, rec.Body.String())
	}

	// A stored set that cannot be decoded is also a 500, never a silent v2 fallback.
	st.fail = false
	if _, err := st.InsertLicenseSet(context.Background(), LicenseSetRecord{
		InstallationID: instID, Sequence: 2, KeyID: "k1", FormatVersion: 3, IssuedAt: now.Add(time.Minute),
		SignedFile: []byte(`{"set":"corrupt"}`), SHA256: "corrupt", Reason: "issue",
	}, "", "", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	rec = h.do(http.MethodPost, "/v1/installations/releases", req, nil)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("release request with undecodable set = %d %s, want 500", rec.Code, rec.Body.String())
	}
}
