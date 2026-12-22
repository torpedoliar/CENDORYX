package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5"
)

func TestLifecycleOutageAndRecoveredAuthority(t *testing.T) {
	dbURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "test"}
	db.SetManagedLicenseVerifier(lc.Verify)
	audit := store.SettingsAudit{}
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if migURL == "" {
		t.Skip("CENDORYX_TEST_MIGRATOR_URL not set")
	}
	mig, err := pgx.Connect(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close(context.Background())
	var existing int
	if err := mig.QueryRow(ctx, `SELECT count(*) FROM instance_settings WHERE key IN ($1,$2)`, statusKey, signedFileKey).Scan(&existing); err != nil || existing != 0 {
		t.Fatalf("test requires a clean license state: %d (%v)", existing, err)
	}
	defer func() {
		_, _ = mig.Exec(context.Background(), `DELETE FROM license_package`)
		_, _ = mig.Exec(context.Background(), `DELETE FROM license_set`)
		_, _ = mig.Exec(context.Background(), `DELETE FROM license_reminder_log`)
		_, _ = mig.Exec(context.Background(), `DELETE FROM instance_settings WHERE key IN ($1,$2,$3)`, statusKey, signedFileKey, highWaterAtKey)
	}()
	db.SetAlertDelivery(store.AlertDelivery{EmailTo: "test@example.invalid", EmailTransport: true, TelegramChat: "test", TelegramTransport: true})
	f, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 50, "enterprise", "monthly", 1, 0, h.now)
	if err != nil {
		t.Fatal(err)
	}
	a := httptest.NewServer(http.NotFoundHandler())
	a.Close()
	if err := lc.save(ctx, Connection{URL: a.URL}, &f, audit, h.now); err != nil {
		t.Fatal(err)
	}
	near := f.License.ExpiresAt.Add(-time.Hour)
	defer func() {
		_, _ = mig.Exec(context.Background(), `DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE type='license.server_unreachable' AND raised_at=$1)`, near)
		_, _ = mig.Exec(context.Background(), `DELETE FROM alert WHERE type='license.server_unreachable' AND raised_at=$1`, near)
	}()
	lc.tick(ctx, near)
	lc.tick(ctx, near)
	var channels int
	if err := mig.QueryRow(ctx, `SELECT count(DISTINCT n.channel) FROM alert_notification n JOIN alert a ON a.id=n.alert_id WHERE a.type='license.server_unreachable' AND a.raised_at=$1`, near).Scan(&channels); err != nil || channels != 2 {
		t.Fatalf("expected email and Telegram notifications: %d (%v)", channels, err)
	}
	s, err := lc.Status(ctx)
	if err != nil || !s.Unreachable || !s.Warned {
		t.Fatalf("outage not recorded: %+v (%v)", s, err)
	}
	rec, err := db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 50 {
		t.Fatalf("outage replaced entitlement: %+v (%v)", rec, err)
	}
	var cached license.Payload
	if err := json.Unmarshal(rec.Payload, &cached); err != nil {
		t.Fatal(err)
	}
	if cached.Evaluate(near, true) != license.StateValid || cached.Evaluate(near.Add(2*time.Hour), true) != license.StateGrace || cached.Evaluate(near.Add(15*24*time.Hour), true) != license.StateExpired {
		t.Fatal("wrong outage grace boundaries")
	}
	pack, err := h.authority.ExportRecoveryPack("a sufficiently strong test passphrase", "", near)
	if err != nil {
		t.Fatal(err)
	}
	b := newTestHarness(t)
	if _, err := b.authority.ImportRecoveryPack(ctx, pack, "a sufficiently strong test passphrase", near); err != nil {
		t.Fatal(err)
	}
	b.advance(near.Sub(b.now))
	op := b.signIn(b.opEmail, b.opPass, b.opTOTP)
	var cust Customer
	created := b.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Recovered customer"}, op)
	if err := json.Unmarshal(created.Body.Bytes(), &cust); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create customer: %d (%v)", created.Code, err)
	}
	request, err := ExportOfflineRequest(id, lc.Version, near)
	if err != nil {
		t.Fatal(err)
	}
	issued := b.do(http.MethodPost, "/v1/offline/sign", b.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 80, "edition": "enterprise", "term": "monthly", "months": 2, "request": request,
	}), op)
	if issued.Code != http.StatusCreated {
		t.Fatalf("register at recovered authority: %d %s", issued.Code, issued.Body.String())
	}
	remote := httptest.NewServer(b.handler)
	defer remote.Close()
	if err := lc.Apply(ctx, "switch", remote.URL, "", nil, audit, near); err != nil {
		t.Fatal(err)
	}
	s, err = lc.Status(ctx)
	if err != nil || s.URL != remote.URL || s.Unreachable || s.LastCheckIn == nil {
		t.Fatalf("switch: %+v (%v)", s, err)
	}
	rec, err = db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 80 {
		t.Fatalf("renewal not stored: %+v (%v)", rec, err)
	}
	var offline struct {
		License json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &offline); err != nil {
		t.Fatal(err)
	}
	if err := lc.Apply(ctx, "import", "", "", offline.License, audit, near); !errors.Is(err, ErrOfflineSwitchConfirmRequired) {
		t.Fatalf("import without confirm_offline = %v, want ErrOfflineSwitchConfirmRequired", err)
	}
	if err := lc.ApplyWithOptions(ctx, "import", "", "", offline.License, audit, near, ApplyOptions{ConfirmOffline: true}); err == nil {
		t.Fatal("re-importing same IssuedAt while online must be rejected")
	}
	b.advance(time.Second)
	later := near.Add(time.Second)
	issued2 := b.do(http.MethodPost, "/v1/offline/sign", b.withOpStepUp(map[string]any{
		"customer_id": cust.ID, "seats": 80, "edition": "enterprise", "term": "monthly", "months": 2, "request": request,
	}), op)
	if issued2.Code != http.StatusCreated {
		t.Fatalf("re-sign offline: %d %s", issued2.Code, issued2.Body.String())
	}
	var offline2 struct {
		License json.RawMessage `json:"license"`
	}
	if err := json.Unmarshal(issued2.Body.Bytes(), &offline2); err != nil {
		t.Fatal(err)
	}
	if err := lc.ApplyWithOptions(ctx, "import", "", "", offline2.License, audit, later, ApplyOptions{ConfirmOffline: true}); err != nil {
		t.Fatal(err)
	}
	s, err = lc.Status(ctx)
	if err != nil || s.URL != "" {
		t.Fatalf("offline import must disconnect: %+v (%v)", s, err)
	}
	rec, err = db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 80 {
		t.Fatalf("offline import did not retain entitlement: %+v (%v)", rec, err)
	}
}

func TestRevokeAfterActivateBypassBlocked(t *testing.T) {
	dbURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if dbURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mig, err := pgx.Connect(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close(context.Background())

	var existing int
	if err := mig.QueryRow(ctx, `SELECT count(*) FROM instance_settings WHERE key IN ($1,$2)`, statusKey, signedFileKey).Scan(&existing); err != nil || existing != 0 {
		t.Fatalf("test requires a clean license state: %d (%v)", existing, err)
	}
	defer func() {
		_, _ = mig.Exec(context.Background(), `DELETE FROM license_package`)
		_, _ = mig.Exec(context.Background(), `DELETE FROM license_set`)
		_, _ = mig.Exec(context.Background(), `DELETE FROM license_reminder_log`)
		_, _ = mig.Exec(context.Background(), `DELETE FROM instance_settings WHERE key IN ($1,$2,$3)`, statusKey, signedFileKey, highWaterAtKey)
	}()

	h := newTestHarness(t)
	pub, priv, fp := newInstKeys(t)
	id := identity.Identity{ID: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", PublicKey: pub, PrivateKey: priv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)
	lc := &Lifecycle{DB: db, Identity: holder, Ring: h.authority.KeyRing(), Version: "test"}
	db.SetManagedLicenseVerifier(lc.Verify)

	t1 := h.now.UTC()
	t0 := t1.Add(-time.Hour)
	t2 := t1.Add(time.Hour)
	f0, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 10, "enterprise", "monthly", 1, 0, t0)
	if err != nil {
		t.Fatal(err)
	}
	f1, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 25, "enterprise", "monthly", 1, 0, t1)
	if err != nil {
		t.Fatal(err)
	}
	f2, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 60, "enterprise", "monthly", 1, 0, t2)
	if err != nil {
		t.Fatal(err)
	}

	raw := func(f license.File) json.RawMessage {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	var activateFile license.File = f1
	var checkRevoked bool
	var checkFile license.File = f1

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/installations/activate":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"license": raw(activateFile)})
		case "/v1/installations/checkin":
			var req CheckInRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			resp := CheckInResponse{Status: "ok", CheckedInAt: t1, Revoked: checkRevoked}
			if checkRevoked {
				resp.RevokedReason = "revoked in test"
			} else {
				resp.License = raw(checkFile)
			}
			if err := h.authority.signCheckInResponse(req, &resp); err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	audit := store.SettingsAudit{}
	if err := lc.Apply(ctx, "activate", srv.URL, "CODE-1", nil, audit, t1); err != nil {
		t.Fatalf("initial activate: %v", err)
	}

	checkRevoked = true
	lc.tick(ctx, t1.Add(24*time.Hour))
	st, err := lc.Status(ctx)
	if err != nil || !st.Revoked {
		t.Fatalf("expected revoked status after check-in, got %+v (%v)", st, err)
	}

	// Replaying the same IssuedAt via activate must be blocked and keep Revoked=true.
	activateFile = f1
	err = lc.Apply(ctx, "activate", srv.URL, "CODE-2", nil, audit, t1.Add(25*time.Hour))
	if err == nil || !strings.Contains(err.Error(), "a newly issued license is required after revocation") {
		t.Fatalf("activate with same IssuedAt = %v, want newly issued license error", err)
	}
	if st, err = lc.Status(ctx); err != nil || !st.Revoked {
		t.Fatalf("same-IssuedAt activate cleared Revoked: %+v (%v)", st, err)
	}

	// Returning an older IssuedAt via activate must also be blocked and keep Revoked=true.
	activateFile = f0
	err = lc.Apply(ctx, "activate", srv.URL, "CODE-3", nil, audit, t1.Add(25*time.Hour))
	if err == nil || !strings.Contains(err.Error(), "a newly issued license is required after revocation") {
		t.Fatalf("activate with older IssuedAt = %v, want newly issued license error", err)
	}
	if st, err = lc.Status(ctx); err != nil || !st.Revoked {
		t.Fatalf("older-IssuedAt activate cleared Revoked: %+v (%v)", st, err)
	}

	// Returning the same IssuedAt via check-in must also be blocked and keep Revoked=true.
	checkRevoked = false
	checkFile = f1
	err = lc.Apply(ctx, "switch", srv.URL, "", nil, audit, t1.Add(25*time.Hour))
	if err == nil || !strings.Contains(err.Error(), "a newly issued license is required after revocation") {
		t.Fatalf("check-in with same IssuedAt = %v, want newly issued license error", err)
	}
	if st, err = lc.Status(ctx); err != nil || !st.Revoked {
		t.Fatalf("same-IssuedAt check-in cleared Revoked: %+v (%v)", st, err)
	}

	// Strictly newer license via activate succeeds and clears Revoked.
	activateFile = f2
	if err := lc.Apply(ctx, "activate", srv.URL, "CODE-4", nil, audit, t2); err != nil {
		t.Fatalf("activate with strictly newer license: %v", err)
	}
	if st, err = lc.Status(ctx); err != nil || st.Revoked || st.URL != srv.URL {
		t.Fatalf("expected active connection after newer license, got %+v (%v)", st, err)
	}
	rec, err := db.GetInstanceLicense(ctx)
	if err != nil || rec == nil || rec.Seats != 60 {
		t.Fatalf("expected 60-seat newer license installed, got %+v (%v)", rec, err)
	}
}

type fakeLifecycleDB struct {
	settings map[string][]byte
	floor    *store.LicenseReplacementFloor
	floorErr error
	instRec  *store.LicenseRecord
	instErr  error
}

func (f *fakeLifecycleDB) ListInstanceSettings(context.Context) (map[string][]byte, error) {
	out := make(map[string][]byte, len(f.settings))
	for k, v := range f.settings {
		out[k] = v
	}
	return out, nil
}

func (f *fakeLifecycleDB) PutInstanceSettings(_ context.Context, values map[string][]byte, _ string, _ store.SettingsAudit, _ bool, _ time.Time) (int, error) {
	if f.settings == nil {
		f.settings = map[string][]byte{}
	}
	for k, v := range values {
		f.settings[k] = v
	}
	if raw, ok := values[signedFileKey]; ok {
		var lf license.File
		if json.Unmarshal(raw, &lf) == nil && !lf.License.IssuedAt.IsZero() {
			fv := lf.License.FormatVersion
			if fv == 0 {
				fv = 1
			}
			f.floor = &store.LicenseReplacementFloor{FormatVersion: fv, IssuedAt: lf.License.IssuedAt, Parseable: true}
		}
	}
	return len(values), nil
}

func (f *fakeLifecycleDB) GetLicenseReplacementFloor(context.Context) (*store.LicenseReplacementFloor, error) {
	return f.floor, f.floorErr
}

func (f *fakeLifecycleDB) GetInstanceLicense(context.Context) (*store.LicenseRecord, error) {
	return f.instRec, f.instErr
}

func (f *fakeLifecycleDB) InstallationTelemetry(context.Context) (int, string, error) {
	return 0, "unlicensed", nil
}

func (f *fakeLifecycleDB) RaiseLicenseOfflineAlert(context.Context, time.Time) error {
	return nil
}

func signFakeV2(t *testing.T, priv ed25519.PrivateKey, keyID string, id identity.Identity, seats int, issuedAt time.Time) license.File {
	t.Helper()
	exp := issuedAt.Add(30 * 24 * time.Hour)
	lp := license.Payload{
		FormatVersion:          2,
		InstanceID:             id.ID,
		InstanceKeyFingerprint: id.Fingerprint,
		KeyID:                  keyID,
		Seats:                  seats,
		Edition:                "enterprise",
		Term:                   "monthly",
		IssuedAt:               issuedAt.UTC(),
		ExpiresAt:              &exp,
	}
	canonical, _ := json.Marshal(lp)
	sig := ed25519.Sign(priv, canonical)
	return license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)}
}

func signFakeV1(t *testing.T, priv ed25519.PrivateKey, instanceID string, seats int, issuedAt time.Time) license.File {
	t.Helper()
	exp := issuedAt.Add(30 * 24 * time.Hour)
	lp := license.Payload{
		InstanceID: instanceID,
		Seats:      seats,
		Edition:    "enterprise",
		Term:       "monthly",
		IssuedAt:   issuedAt.UTC(),
		ExpiresAt:  &exp,
	}
	canonical, _ := json.Marshal(lp)
	sig := ed25519.Sign(priv, canonical)
	return license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)}
}

func TestLifecycleReplaceInvalidManagedLicenseAndEnforceFloor(t *testing.T) {
	vendorPub, vendorPriv, _ := ed25519.GenerateKey(rand.Reader)
	_, customPriv, _ := ed25519.GenerateKey(rand.Reader)
	instPub, instPriv, fp := newInstKeys(t)
	id := identity.Identity{ID: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)

	t0 := time.Now().UTC().Truncate(time.Second)
	t1 := t0.Add(time.Hour)
	t2 := t1.Add(time.Hour)

	oldCustom := signFakeV2(t, customPriv, "custom-1", id, 25, t1)
	oldCustomRaw, _ := json.Marshal(oldCustom)
	olderVendorV2 := signFakeV2(t, vendorPriv, "vendor-1", id, 30, t0)
	olderVendorV2Raw, _ := json.Marshal(olderVendorV2)
	sameTsVendorV2 := signFakeV2(t, vendorPriv, "vendor-1", id, 40, t1)
	sameTsVendorV2Raw, _ := json.Marshal(sameTsVendorV2)
	newerVendorV1 := signFakeV1(t, vendorPriv, id.ID, 50, t2)
	newerVendorV1Raw, _ := json.Marshal(newerVendorV1)
	newerVendorV2 := signFakeV2(t, vendorPriv, "vendor-1", id, 80, t2)
	newerVendorV2Raw, _ := json.Marshal(newerVendorV2)

	t.Run("online custom-authority invalid license rejects older/same-IssuedAt/v1 and allows strictly newer offline import with confirm", func(t *testing.T) {
		connRaw, _ := json.Marshal(Connection{URL: "https://custom-ls.example", LastCheckIn: &t1})
		fdb := &fakeLifecycleDB{
			settings: map[string][]byte{signedFileKey: oldCustomRaw, statusKey: connRaw},
			floor:    &store.LicenseReplacementFloor{FormatVersion: 2, IssuedAt: t1, Parseable: true},
			instErr:  &store.ManagedLicenseInvalidError{Err: license.ErrUnknownKeyID},
		}
		lc := &Lifecycle{DB: fdb, Identity: holder, Ring: license.KeyRing{"vendor-1": vendorPub}, Version: "test"}
		ctx := context.Background()

		// v1 licenses are rejected for new import regardless of floor
		if err := lc.ApplyWithOptions(ctx, "import", "", "", newerVendorV1Raw, store.SettingsAudit{}, t2, ApplyOptions{ConfirmOffline: true}); !errors.Is(err, license.ErrLegacyV1NotAccepted) {
			t.Fatalf("v1 import = %v, want ErrLegacyV1NotAccepted", err)
		}
		// older IssuedAt rejected
		if err := lc.ApplyWithOptions(ctx, "import", "", "", olderVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{ConfirmOffline: true}); err == nil || !strings.Contains(err.Error(), "older license") {
			t.Fatalf("older IssuedAt import = %v, want older license error", err)
		}
		// online->offline without confirm_offline returns ErrOfflineSwitchConfirmRequired
		if err := lc.ApplyWithOptions(ctx, "import", "", "", newerVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{}); !errors.Is(err, ErrOfflineSwitchConfirmRequired) {
			t.Fatalf("import without confirm_offline = %v, want ErrOfflineSwitchConfirmRequired", err)
		}
		// online->offline with same IssuedAt rejected even with confirm_offline
		if err := lc.ApplyWithOptions(ctx, "import", "", "", sameTsVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{ConfirmOffline: true}); err == nil || !strings.Contains(err.Error(), "newly issued offline license") {
			t.Fatalf("same-IssuedAt online->offline import = %v, want newly issued offline license error", err)
		}
		// strictly newer vendor v2 with confirm_offline succeeds and atomically replaces signed_file + clears connection
		if err := lc.ApplyWithOptions(ctx, "import", "", "", newerVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{ConfirmOffline: true}); err != nil {
			t.Fatalf("valid recovery offline import failed: %v", err)
		}
		gotF, err := lc.Verify(fdb.settings[signedFileKey])
		if err != nil || gotF.License.Seats != 80 {
			t.Fatalf("replaced signed_file verify = (%+v, %v), want 80 seats", gotF, err)
		}
		st, err := lc.Status(ctx)
		if err != nil || st.URL != "" {
			t.Fatalf("expected disconnected status after offline import, got %+v (%v)", st, err)
		}
	})

	t.Run("corrupt unparseable floor enforces LastCheckIn when revoked and allows replacement when not revoked", func(t *testing.T) {
		fdb := &fakeLifecycleDB{
			settings: map[string][]byte{
				signedFileKey: []byte(`"corrupt"`),
				statusKey: func() []byte {
					b, _ := json.Marshal(Connection{URL: "https://ls.example", Revoked: true, LastCheckIn: &t1})
					return b
				}(),
			},
			floor: &store.LicenseReplacementFloor{Parseable: false},
		}
		lc := &Lifecycle{DB: fdb, Identity: holder, Ring: license.KeyRing{"vendor-1": vendorPub}, Version: "test"}
		ctx := context.Background()
		if err := lc.ApplyWithOptions(ctx, "import", "", "", sameTsVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{ConfirmOffline: true}); err == nil || !strings.Contains(err.Error(), "after revocation") {
			t.Fatalf("revoked unparseable floor with same LastCheckIn = %v, want revocation error", err)
		}
		if err := lc.ApplyWithOptions(ctx, "import", "", "", newerVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{ConfirmOffline: true}); err != nil {
			t.Fatalf("revoked unparseable floor with IssuedAt > LastCheckIn failed: %v", err)
		}

		// Non-revoked unparseable floor allows replacement
		fdb2 := &fakeLifecycleDB{
			settings: map[string][]byte{signedFileKey: []byte(`"corrupt"`)},
			floor:    &store.LicenseReplacementFloor{Parseable: false},
		}
		lc2 := &Lifecycle{DB: fdb2, Identity: holder, Ring: license.KeyRing{"vendor-1": vendorPub}, Version: "test"}
		if err := lc2.ApplyWithOptions(ctx, "import", "", "", olderVendorV2Raw, store.SettingsAudit{}, t2, ApplyOptions{}); err != nil {
			t.Fatalf("non-revoked unparseable floor replacement failed: %v", err)
		}
	})

	t.Run("activate and switch replace invalid managed license via HTTP", func(t *testing.T) {
		h := newTestHarness(t)
		vFile, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 120, "enterprise", "annual", 1, 0, t2)
		if err != nil {
			t.Fatal(err)
		}
		vRaw, _ := json.Marshal(vFile)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/installations/activate":
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"license": json.RawMessage(vRaw)})
			case "/v1/installations/checkin":
				var req CheckInRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				resp := CheckInResponse{Status: "ok", CheckedInAt: t2, License: json.RawMessage(vRaw)}
				_ = h.authority.signCheckInResponse(req, &resp)
				_ = json.NewEncoder(w).Encode(resp)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		fdb := &fakeLifecycleDB{
			settings: map[string][]byte{signedFileKey: oldCustomRaw},
			floor:    &store.LicenseReplacementFloor{FormatVersion: 2, IssuedAt: t1, Parseable: true},
		}
		lc := &Lifecycle{DB: fdb, Identity: holder, Ring: h.authority.KeyRing(), Version: "test"}
		if err := lc.Apply(context.Background(), "activate", srv.URL, "CODE-NEW", nil, store.SettingsAudit{}, t2); err != nil {
			t.Fatalf("activate recovery failed: %v", err)
		}
		if err := lc.Apply(context.Background(), "switch", srv.URL, "", nil, store.SettingsAudit{}, t2); err != nil {
			t.Fatalf("switch recovery failed: %v", err)
		}
		gotF, err := lc.Verify(fdb.settings[signedFileKey])
		if err != nil || gotF.License.Seats != 120 {
			t.Fatalf("expected 120 seats after activate+switch, got %+v (%v)", gotF, err)
		}
	})
}

func TestImportRejectsV1License(t *testing.T) {
	vendorPub, vendorPriv, _ := ed25519.GenerateKey(rand.Reader)
	instPub, instPriv, fp := newInstKeys(t)
	id := identity.Identity{ID: "abababab-abab-4bab-8bab-abababababab", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)

	v1 := signFakeV1(t, vendorPriv, id.ID, 50, time.Now().UTC())
	v1Raw, _ := json.Marshal(v1)

	fdb := &fakeLifecycleDB{settings: map[string][]byte{}}
	lc := &Lifecycle{DB: fdb, Identity: holder, Ring: license.KeyRing{"vendor-1": vendorPub}, Version: "test"}
	err := lc.Apply(context.Background(), "import", "", "", v1Raw, store.SettingsAudit{}, time.Now().UTC())
	if !errors.Is(err, license.ErrLegacyV1NotAccepted) {
		t.Fatalf("v1 import err = %v, want ErrLegacyV1NotAccepted", err)
	}
	if _, ok := fdb.settings[signedFileKey]; ok {
		t.Fatal("v1 license must not be written on rejected import")
	}
}

func TestLifecycleHighWaterMarkMonotonic(t *testing.T) {
	h := newTestHarness(t)
	instPub, instPriv, fp := newInstKeys(t)
	id := identity.Identity{ID: "bcbcbcbc-bcbc-4cbc-8cbc-bcbcbcbcbcbc", PublicKey: instPub, PrivateKey: instPriv, Fingerprint: fp}
	holder := new(identity.Holder)
	holder.Set(id)

	t1 := h.now.UTC().Truncate(time.Second)
	t2 := t1.Add(2 * time.Hour)
	t3 := t2.Add(24 * time.Hour)
	t4 := t3.Add(24 * time.Hour)

	f1, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 30, "enterprise", "monthly", 1, 0, t1)
	if err != nil {
		t.Fatal(err)
	}
	f2, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 40, "enterprise", "monthly", 1, 0, t3)
	if err != nil {
		t.Fatal(err)
	}
	f4, _, _, err := h.authority.SignLicenseV2(id.ID, fp, 50, "enterprise", "monthly", 1, 0, t4)
	if err != nil {
		t.Fatal(err)
	}
	raw := func(f license.File) []byte { b, _ := json.Marshal(f); return b }

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/installations/activate":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"license": json.RawMessage(raw(f1))})
		case "/v1/installations/checkin":
			var req CheckInRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			resp := CheckInResponse{Status: "ok", CheckedInAt: t3, License: json.RawMessage(raw(f2))}
			_ = h.authority.signCheckInResponse(req, &resp)
			_ = json.NewEncoder(w).Encode(resp)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	fdb := &fakeLifecycleDB{settings: map[string][]byte{}}
	lc := &Lifecycle{DB: fdb, Identity: holder, Ring: h.authority.KeyRing(), Version: "test", noAutoCheckIn: true}
	ctx := context.Background()

	// 1. activate sets license.high_water_at = t1.
	if err := lc.Apply(ctx, "activate", srv.URL, "CODE-1", nil, store.SettingsAudit{}, t1); err != nil {
		t.Fatalf("activate: %v", err)
	}
	if got := parseHighWaterAt(fdb.settings[highWaterAtKey]); !got.Equal(t1) {
		t.Fatalf("HWM after activate = %v, want %v", got, t1)
	}

	// 2. tick at t2 advances HWM to t2.
	lc.tick(ctx, t2)
	if got := parseHighWaterAt(fdb.settings[highWaterAtKey]); !got.Equal(t2) {
		t.Fatalf("HWM after tick(t2) = %v, want %v", got, t2)
	}

	// 3. tick with rolled-back clock (t1 < t2) must NOT regress HWM.
	lc.tick(ctx, t1)
	if got := parseHighWaterAt(fdb.settings[highWaterAtKey]); !got.Equal(t2) {
		t.Fatalf("HWM regressed on clock rollback: got %v, want %v", got, t2)
	}

	// 4. check via tick(t3) advances HWM to t3.
	lc.tick(ctx, t3)
	if got := parseHighWaterAt(fdb.settings[highWaterAtKey]); !got.Equal(t3) {
		t.Fatalf("HWM after check-in(t3) = %v, want %v", got, t3)
	}

	// 5. import at t4 advances HWM to t4, and rollback import at t1 preserves t4.
	if err := lc.ApplyWithOptions(ctx, "import", "", "", raw(f4), store.SettingsAudit{}, t4, ApplyOptions{ConfirmOffline: true}); err != nil {
		t.Fatalf("import(t4): %v", err)
	}
	if got := parseHighWaterAt(fdb.settings[highWaterAtKey]); !got.Equal(t4) {
		t.Fatalf("HWM after import(t4) = %v, want %v", got, t4)
	}
	lc.tick(ctx, t1)
	if got := parseHighWaterAt(fdb.settings[highWaterAtKey]); !got.Equal(t4) {
		t.Fatalf("HWM regressed after import: got %v, want %v", got, t4)
	}
}
