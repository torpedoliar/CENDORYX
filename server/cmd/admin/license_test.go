package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5"
)

func TestValidatePreDBCommandRejectsKeygenAndIssue(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"cendoryx-admin"}, false},
		{[]string{"cendoryx-admin", "license"}, false},
		{[]string{"cendoryx-admin", "license", "keygen"}, false},
		{[]string{"cendoryx-admin", "license", "issue"}, false},
		{[]string{"cendoryx-admin", "license", "activate"}, true},
		{[]string{"cendoryx-admin", "license", "activate", "-file", "lic.json"}, true},
		{[]string{"cendoryx-admin", "list"}, true},
	}
	for _, tc := range cases {
		if got := validatePreDBCommand(tc.args); got != tc.want {
			t.Errorf("validatePreDBCommand(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestResolveActivateKeyRing(t *testing.T) {
	pubEmb, _, _ := ed25519.GenerateKey(rand.Reader)
	pubDev, _, _ := ed25519.GenerateKey(rand.Reader)
	bEmb := base64.StdEncoding.EncodeToString(pubEmb)
	bDev := base64.StdEncoding.EncodeToString(pubDev)

	origEmbedded := license.EmbeddedAuthorityKeys
	t.Cleanup(func() { license.EmbeddedAuthorityKeys = origEmbedded })

	// Embedded build: rejects -public and ignores env override.
	license.EmbeddedAuthorityKeys = "emb1:" + bEmb
	if _, err := resolveActivateKeyRing("dev1:"+bDev, ""); err == nil {
		t.Fatal("expected -public to be rejected when embedded keys are present")
	}
	ring, err := resolveActivateKeyRing("", "dev1:"+bDev)
	if err != nil {
		t.Fatalf("resolveActivateKeyRing with ignored env override failed: %v", err)
	}
	if !ring["emb1"].Equal(pubEmb) || ring.Len() != 1 {
		t.Fatalf("expected only embedded key emb1, got %+v", ring)
	}

	// Dev build without embedded keys: allows -public (inline and file) and env override.
	license.EmbeddedAuthorityKeys = ""
	if _, err := resolveActivateKeyRing("", ""); err == nil {
		t.Fatal("expected error when no keys are configured")
	}
	devRing, err := resolveActivateKeyRing("dev1:"+bDev, "")
	if err != nil || !devRing["dev1"].Equal(pubDev) {
		t.Fatalf("dev inline -public failed: %v %+v", err, devRing)
	}
	pubFile := filepath.Join(t.TempDir(), "dev.pub")
	if err := os.WriteFile(pubFile, []byte("dev1:"+bDev), 0o600); err != nil {
		t.Fatal(err)
	}
	fileRing, err := resolveActivateKeyRing(pubFile, "")
	if err != nil || !fileRing["dev1"].Equal(pubDev) {
		t.Fatalf("dev file -public failed: %v %+v", err, fileRing)
	}
	envRing, err := resolveActivateKeyRing("", "dev1:"+bDev)
	if err != nil || !envRing["dev1"].Equal(pubDev) {
		t.Fatalf("dev env override failed: %v %+v", err, envRing)
	}
}

func TestParseLicenseActivateArgsReplaceManaged(t *testing.T) {
	file, pub, replace, err := parseLicenseActivateArgs([]string{"-file", "lic.json", "-replace-managed"})
	if err != nil || file != "lic.json" || pub != "" || !replace {
		t.Fatalf("got (%q, %q, %v, %v)", file, pub, replace, err)
	}
	_, _, replaceDefault, err := parseLicenseActivateArgs([]string{"-file", "lic.json"})
	if err != nil || replaceDefault {
		t.Fatalf("default replaceManaged = %v, err=%v", replaceDefault, err)
	}
}

type fakeAdminLicenseDB struct {
	pub              identity.Public
	settings         map[string][]byte
	floor            *store.LicenseReplacementFloor
	curSet           *store.InstalledLicenseSet
	putCalled        bool
	putUpdatedBy     string
	activateCalled   bool
	activatedPayload license.Payload
}

func (f *fakeAdminLicenseDB) QueryPublicIdentity(context.Context) (identity.Public, error) {
	return f.pub, nil
}
func (f *fakeAdminLicenseDB) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	out := make(map[string][]byte, len(f.settings))
	for k, v := range f.settings {
		out[k] = v
	}
	return out, nil
}
func (f *fakeAdminLicenseDB) GetInstalledLicenseSet(context.Context) (*store.InstalledLicenseSet, error) {
	return f.curSet, nil
}
func (f *fakeAdminLicenseDB) GetLicenseReplacementFloor(context.Context) (*store.LicenseReplacementFloor, error) {
	return f.floor, nil
}
func (f *fakeAdminLicenseDB) PutInstanceSettings(_ context.Context, values map[string][]byte, updatedBy string, _ store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	f.putCalled = true
	f.putUpdatedBy = updatedBy
	if f.settings == nil {
		f.settings = map[string][]byte{}
	}
	for k, v := range values {
		f.settings[k] = v
	}
	return len(values), nil
}
func (f *fakeAdminLicenseDB) ActivateInstanceLicense(_ context.Context, lp license.Payload, payload []byte, signature string, _ time.Time) (store.LicenseRecord, error) {
	f.activateCalled = true
	f.activatedPayload = lp
	fv := lp.FormatVersion
	if fv == 0 {
		fv = 1
	}
	return store.LicenseRecord{
		InstanceID:    lp.InstanceID,
		FormatVersion: fv,
		KeyID:         lp.KeyID,
		Seats:         lp.Seats,
		Edition:       lp.Edition,
		Term:          lp.Term,
		IssuedAt:      lp.IssuedAt,
		Payload:       payload,
		Signature:     signature,
	}, nil
}

func TestActivateLicenseWithDBManagedPrecedenceAndReplace(t *testing.T) {
	authPub, authPriv, _ := ed25519.GenerateKey(rand.Reader)
	instPub, _, _ := ed25519.GenerateKey(rand.Reader)
	fpSum := sha256.Sum256(instPub)
	pub := identity.Public{
		InstanceID:     "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
		KeyFingerprint: hex.EncodeToString(fpSum[:]),
	}
	ring := license.KeyRing{"k1": authPub}

	sign := func(seats int, issuedAt time.Time) []byte {
		exp := issuedAt.Add(30 * 24 * time.Hour)
		lp := license.Payload{
			FormatVersion:          2,
			InstanceID:             pub.InstanceID,
			InstanceKeyFingerprint: pub.KeyFingerprint,
			KeyID:                  "k1",
			Seats:                  seats,
			Edition:                "enterprise",
			Term:                   "annual",
			IssuedAt:               issuedAt.UTC(),
			ExpiresAt:              &exp,
		}
		canon, _ := json.Marshal(lp)
		sig := ed25519.Sign(authPriv, canon)
		b, _ := json.Marshal(license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)})
		return b
	}

	t0 := time.Now().UTC().Truncate(time.Second)
	t1 := t0.Add(time.Hour)
	oldManaged := sign(20, t0)
	newLicense := sign(90, t1)
	olderLicense := sign(30, t0.Add(-time.Hour))

	// 1. Refuses without -replace-managed when license.signed_file exists, without touching DB.
	connRaw, _ := json.Marshal(licenseserver.Connection{URL: "https://ls.example"})
	db := &fakeAdminLicenseDB{
		pub:      pub,
		settings: map[string][]byte{"license.signed_file": oldManaged, "license.connection": connRaw},
		floor:    &store.LicenseReplacementFloor{FormatVersion: 2, IssuedAt: t0, Parseable: true},
	}
	if _, _, err := activateLicenseWithDB(context.Background(), db, newLicense, ring, false, t1); err == nil || !strings.Contains(err.Error(), "-replace-managed") {
		t.Fatalf("expected refusal without -replace-managed, got %v", err)
	}
	if db.putCalled || db.activateCalled {
		t.Fatal("DB must not be modified when refusing without -replace-managed")
	}

	// 2. With -replace-managed, enforces replacement floor before writing.
	if _, _, err := activateLicenseWithDB(context.Background(), db, olderLicense, ring, true, t1); err == nil {
		t.Fatal("expected older license to be rejected even with -replace-managed")
	}
	if db.putCalled || db.activateCalled {
		t.Fatal("DB must not be modified when floor check fails")
	}

	// 3. With -replace-managed and valid strictly newer license, atomically writes settings, resets connection, and upserts instance_license.
	rec, src, err := activateLicenseWithDB(context.Background(), db, newLicense, ring, true, t1)
	if err != nil {
		t.Fatalf("activate with -replace-managed failed: %v", err)
	}
	if src != "managed" || rec.Seats != 90 || !db.putCalled || !db.activateCalled || db.putUpdatedBy != "cli:license-activate" {
		t.Fatalf("unexpected replace result: src=%s rec=%+v put=%v act=%v by=%s", src, rec, db.putCalled, db.activateCalled, db.putUpdatedBy)
	}
	var gotConn licenseserver.Connection
	if err := json.Unmarshal(db.settings["license.connection"], &gotConn); err != nil || gotConn.URL != "" || gotConn.Revoked {
		t.Fatalf("expected reset license.connection, got %s (%v)", string(db.settings["license.connection"]), err)
	}

	// A v2 file never replaces an installed v3 set, with or without -replace-managed.
	v3 := &fakeAdminLicenseDB{
		pub:      pub,
		settings: map[string][]byte{"license.signed_file": []byte(`{}`), "license.connection": connRaw},
		curSet:   &store.InstalledLicenseSet{FormatVersion: license.SetFormatVersion, Sequence: 5},
	}
	for _, replace := range []bool{false, true} {
		_, _, err := activateLicenseWithDB(context.Background(), v3, newLicense, ring, replace, t1)
		if !errors.Is(err, license.ErrDowngradeV2) || !strings.Contains(err.Error(), "nothing was changed") {
			t.Fatalf("replace=%v: v2 over an installed v3 = %v", replace, err)
		}
		if v3.putCalled || v3.activateCalled {
			t.Fatalf("replace=%v: the database was modified", replace)
		}
	}

	// 4. Without license.signed_file, writes instance_license, advances HWM, and reports authoritative_source=instance_license.
	dbPlain := &fakeAdminLicenseDB{pub: pub, settings: map[string][]byte{}}
	rec2, src2, err := activateLicenseWithDB(context.Background(), dbPlain, newLicense, ring, false, t1)
	if err != nil || src2 != "instance_license" || rec2.Seats != 90 || !dbPlain.activateCalled {
		t.Fatalf("unexpected plain activation: src=%s rec=%+v err=%v", src2, rec2, err)
	}
	if _, hasManaged := dbPlain.settings[store.SettingLicenseSignedFile]; hasManaged {
		t.Fatal("plain activation must not create license.signed_file")
	}
	if _, hasHWM := dbPlain.settings[store.SettingLicenseHighWaterAt]; !hasHWM {
		t.Fatal("plain activation should advance license.high_water_at")
	}

	// 5. v1 license is rejected on CLI activate.
	v1Exp := t1.Add(30 * 24 * time.Hour)
	v1LP := license.Payload{
		InstanceID: pub.InstanceID,
		Seats:      10,
		Edition:    "essential",
		Term:       "annual",
		IssuedAt:   t1,
		ExpiresAt:  &v1Exp,
	}
	v1Canon, _ := json.Marshal(v1LP)
	v1Sig := ed25519.Sign(authPriv, v1Canon)
	v1Bytes, _ := json.Marshal(license.File{License: v1LP, Signature: base64.StdEncoding.EncodeToString(v1Sig)})
	if _, _, err := activateLicenseWithDB(context.Background(), dbPlain, v1Bytes, ring, false, t1); !errors.Is(err, license.ErrLegacyV1NotAccepted) {
		t.Fatalf("v1 CLI activate = %v, want ErrLegacyV1NotAccepted", err)
	}
}

func TestPGActivateLicenseReplaceManaged(t *testing.T) {
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if migURL == "" || appURL == "" {
		t.Skip("CENDORYX_TEST_MIGRATOR_URL and CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pMig, err := store.Open(ctx, migURL)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()
	pApp, err := store.Open(ctx, appURL)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	defer pApp.Close()

	migConn, err := pgx.Connect(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer migConn.Close(context.Background())

	cleanup := func() {
		bg := context.Background()
		_, _ = migConn.Exec(bg, `DELETE FROM license_package`)
		_, _ = migConn.Exec(bg, `DELETE FROM license_set`)
		_, _ = migConn.Exec(bg, `DELETE FROM license_reminder_log`)
		_, _ = migConn.Exec(bg, `DELETE FROM instance_settings WHERE key IN ('license.signed_file', 'license.connection', 'license.high_water_at', 'instance.id', 'instance.public_key')`)
		_, _ = migConn.Exec(bg, `DELETE FROM instance_license`)
	}
	cleanup()
	defer cleanup()

	instPub, instPriv, _ := ed25519.GenerateKey(rand.Reader)
	fp := identity.Fingerprint(instPub)
	id := identity.Identity{
		ID:          "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
		PublicKey:   instPub,
		PrivateKey:  instPriv,
		Fingerprint: fp,
	}
	instHolder := new(identity.Holder)
	instHolder.Set(id)
	idJSON, _ := json.Marshal(id.ID)
	pubJSON, _ := json.Marshal(base64.StdEncoding.EncodeToString(instPub))
	if _, err := pMig.PutInstanceSettings(ctx, map[string][]byte{
		identity.KeyInstanceID: idJSON,
		identity.KeyPublicKey:  pubJSON,
	}, "test", store.SettingsAudit{}, false, time.Now().UTC()); err != nil {
		t.Fatalf("seed installation identity: %v", err)
	}

	authPub, authPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, oldPriv, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"vendor-1": authPub}

	sign := func(priv ed25519.PrivateKey, keyID string, seats int, issuedAt time.Time) []byte {
		exp := issuedAt.Add(30 * 24 * time.Hour)
		lp := license.Payload{
			FormatVersion:          2,
			InstanceID:             id.ID,
			InstanceKeyFingerprint: id.Fingerprint,
			KeyID:                  keyID,
			Seats:                  seats,
			Edition:                "enterprise",
			Term:                   "annual",
			IssuedAt:               issuedAt.UTC(),
			ExpiresAt:              &exp,
		}
		canon, _ := json.Marshal(lp)
		sig := ed25519.Sign(priv, canon)
		b, _ := json.Marshal(license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)})
		return b
	}

	t0 := time.Now().UTC().Truncate(time.Second)
	t1 := t0.Add(time.Minute)
	oldManaged := sign(oldPriv, "old-custom", 20, t0)
	newVendor := sign(authPriv, "vendor-1", 150, t1)
	connRaw, _ := json.Marshal(licenseserver.Connection{URL: "https://old-custom.example", Revoked: true, LastCheckIn: &t0})

	if _, err := pMig.PutInstanceSettings(ctx, map[string][]byte{
		"license.signed_file": oldManaged,
		"license.connection":  connRaw,
	}, "test", store.SettingsAudit{}, false, t0); err != nil {
		t.Fatal(err)
	}

	// Without -replace-managed -> refused.
	if _, _, err := activateLicenseWithDB(ctx, pgLicenseActivateDB{db: pMig}, newVendor, ring, false, t1); err == nil {
		t.Fatal("expected refusal without -replace-managed")
	}

	// With -replace-managed -> replaces license.signed_file, resets license.connection, updates instance_license.
	rec, src, err := activateLicenseWithDB(ctx, pgLicenseActivateDB{db: pMig}, newVendor, ring, true, t1)
	if err != nil || src != "managed" || rec.Seats != 150 {
		t.Fatalf("replace-managed on PG16 = (%+v, %q, %v)", rec, src, err)
	}

	// Verify runtime pApp sees the new 150-seat license via managedLicenseVerifier.
	lc := &licenseserver.Lifecycle{DB: pApp, Identity: instHolder, Ring: ring, Version: "test"}
	pApp.SetManagedLicenseVerifier(lc.Verify)
	got, err := pApp.GetInstanceLicense(ctx)
	if err != nil || got == nil || got.Seats != 150 {
		t.Fatalf("pApp.GetInstanceLicense after CLI replace-managed = (%+v, %v)", got, err)
	}
	st, err := lc.Status(ctx)
	if err != nil || st.URL != "" || st.Revoked {
		t.Fatalf("expected cleared connection after -replace-managed, got %+v (%v)", st, err)
	}

	// Once a v3 set is installed, the same command refuses v2 files and leaves it in place.
	exp := t1.Add(365 * 24 * time.Hour)
	set := license.Set{
		FormatVersion: license.SetFormatVersion, SetID: id.ID, InstanceKeyFingerprint: id.Fingerprint, KeyID: "vendor-1", Sequence: 5, IssuedAt: t1,
		Packages: []license.Package{{PackageID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", Kind: license.PackageKindBase, Seats: 40, Edition: "enterprise", Term: "annual", IssuedAt: t1, ExpiresAt: &exp}},
	}
	setRaw, _ := json.Marshal(license.SetFile{Set: set, Signature: "test"})
	if verdict, err := pApp.InstallLicenseSet(ctx, setRaw, set, true, nil, t1); err != nil || verdict != license.SetVerdictAccept {
		t.Fatalf("install v3 set = %v %v", verdict, err)
	}
	later := sign(authPriv, "vendor-1", 5, t1.Add(time.Hour))
	if _, _, err := activateLicenseWithDB(ctx, pgLicenseActivateDB{db: pMig}, later, ring, true, t1.Add(time.Hour)); !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("v2 over an installed v3 = %v", err)
	}
	cur, err := pApp.GetInstalledLicenseSet(ctx)
	settings, serr := pApp.ListInstanceSettings(ctx)
	if err != nil || serr != nil || cur == nil || cur.Sequence != 5 || !strings.Contains(string(settings["license.signed_file"]), `"sequence"`) {
		t.Fatalf("v3 set did not stay: %+v %v %v", cur, err, serr)
	}
}
