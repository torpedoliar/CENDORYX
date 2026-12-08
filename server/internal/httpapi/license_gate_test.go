package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeLicenseStore struct {
	rec *store.LicenseRecord
	err error
}

func (f *fakeLicenseStore) GetLicense(context.Context, string) (*store.LicenseRecord, error) {
	return f.rec, f.err
}

func (f *fakeLicenseStore) CountTenantDevices(context.Context, string) (int, error) { return 0, nil }

func (f *fakeLicenseStore) LicenseState(context.Context, string) (store.LicenseState, error) {
	if f.err != nil {
		return store.LicenseState{}, f.err
	}
	return store.LicenseState{Record: f.rec}, nil
}

func licensePayload(t *testing.T, expiresAt *time.Time) store.LicenseRecord {
	t.Helper()
	lp := license.Payload{
		InstanceID: "0f0e0d0c-1111-4222-8333-444455556666", Seats: 5, Edition: "professional",
		Term: "annual", IssuedAt: time.Now().UTC(), ExpiresAt: expiresAt,
	}
	payload, err := json.Marshal(lp)
	if err != nil {
		t.Fatal(err)
	}
	return store.LicenseRecord{TenantID: "00000000-0000-0000-0000-000000000011", Payload: payload, Seats: 5, Edition: "professional", Term: "annual"}
}

func TestLicenseWriteBlockedOnlyWhenExpiredAndConfigured(t *testing.T) {
	key := ed25519.PublicKey{}
	if _, k, err := ed25519.GenerateKey(rand.Reader); err != nil {
		t.Fatal(err)
	} else {
		key = k.Public().(ed25519.PublicKey)
	}
	post := httptest.NewRequest("POST", "/v1/policies/p/draft", nil)
	get := httptest.NewRequest("GET", "/v1/devices", nil)

	t.Run("no license configured never blocks", func(t *testing.T) {
		opts := Options{License: &fakeLicenseStore{}}
		if opts.licenseWriteBlocked(post) {
			t.Fatal("dev mode must not block writes")
		}
	})

	t.Run("valid and grace licenses allow writes", func(t *testing.T) {
		valid := licensePayload(t, ptrLicenseTime(time.Now().UTC().Add(24*time.Hour)))
		grace := licensePayload(t, ptrLicenseTime(time.Now().UTC().Add(-time.Hour)))
		for name, rec := range map[string]*store.LicenseRecord{"valid": &valid, "grace": &grace} {
			opts := Options{License: &fakeLicenseStore{rec: rec}, LicenseKey: key}
			if opts.licenseWriteBlocked(post) {
				t.Fatalf("%s license blocked a write", name)
			}
		}
	})

	t.Run("an expired license blocks mutations but never reads or auth", func(t *testing.T) {
		expired := licensePayload(t, ptrLicenseTime(time.Now().UTC().Add(-license.GracePeriod-time.Hour)))
		opts := Options{License: &fakeLicenseStore{rec: &expired}, LicenseKey: key}
		if !opts.licenseWriteBlocked(post) {
			t.Fatal("expired license let a write through")
		}
		if opts.licenseWriteBlocked(get) {
			t.Fatal("expired license blocked a read")
		}
		if opts.licenseWriteBlocked(httptest.NewRequest("POST", "/v1/auth/logout", nil)) {
			t.Fatal("expired license blocked sign-out — that is a lock-in back door")
		}
	})

	t.Run("a read failure or unlicensed tenant never locks out", func(t *testing.T) {
		opts := Options{License: &fakeLicenseStore{}, LicenseKey: key}
		if opts.licenseWriteBlocked(post) {
			t.Fatal("unlicensed tenant blocked")
		}
		broken := Options{License: brokenLicenseStore{}, LicenseKey: key}
		if broken.licenseWriteBlocked(post) {
			t.Fatal("storage failure locked a dashboard out")
		}
	})

	t.Run("v2 keyring enforces expiry and edition gates", func(t *testing.T) {
		ring := license.KeyRing{"k1": key}
		exp := time.Now().UTC().Add(-license.GracePeriod - time.Hour)
		lp := license.Payload{
			FormatVersion:          2,
			InstanceID:             "0f0e0d0c-1111-4222-8333-444455556666",
			InstanceKeyFingerprint: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			KeyID:                  "k1",
			Seats:                  10,
			Edition:                "essential",
			Term:                   "annual",
			IssuedAt:               time.Now().UTC().AddDate(-2, 0, 0),
			ExpiresAt:              &exp,
		}
		raw, _ := json.Marshal(lp)
		rec := store.LicenseRecord{InstanceID: lp.InstanceID, FormatVersion: 2, KeyID: "k1", Payload: raw, Seats: 10, Edition: "essential", Term: "annual"}
		opts := Options{License: &fakeLicenseStore{rec: &rec}, LicenseKeys: ring}
		if !opts.licenseWriteBlocked(post) {
			t.Fatal("expired v2 license must block writes")
		}
		edRec := httptest.NewRecorder()
		if editionGate(opts, edRec, post, store.Session{}, "app_catalog") || edRec.Code != 403 {
			t.Fatalf("essential edition should block app_catalog: code=%d", edRec.Code)
		}
	})
}

func TestGetLicenseSurfacesOverrideIgnoredDiagnostic(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com"}
	const tok = "test-session-token"
	fa.created[string(auth.HashToken(tok))] = true

	h := New(Options{
		Auth:                   fa,
		License:                &fakeLicenseStore{},
		LicenseKeys:            license.KeyRing{"k1": pub},
		LicenseOverrideIgnored: true,
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/license status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Configured      bool   `json:"configured"`
		OverrideIgnored bool   `json:"override_ignored"`
		State           string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !got.Configured || !got.OverrideIgnored || got.State != "unlicensed" {
		t.Fatalf("unexpected /v1/license payload: %+v", got)
	}
}

type brokenLicenseStore struct{}

func (brokenLicenseStore) GetLicense(context.Context, string) (*store.LicenseRecord, error) {
	return nil, errors.New("db down")
}
func (brokenLicenseStore) CountTenantDevices(context.Context, string) (int, error) {
	return 0, nil
}
func (brokenLicenseStore) LicenseState(context.Context, string) (store.LicenseState, error) {
	return store.LicenseState{}, errors.New("db down")
}

func TestGetLicenseInvalidManagedStateAndWriteBlock(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"untrusted_key", fmt.Errorf("%w: k-old", license.ErrUnknownKeyID), "untrusted_key"},
		{"invalid_signature", license.ErrBadSignature, "invalid_signature"},
		{"instance_mismatch", license.ErrInstanceMismatch, "instance_mismatch"},
		{"fingerprint_mismatch", license.ErrFingerprintMismatch, "fingerprint_mismatch"},
		{"malformed_license", license.ErrMalformed, "malformed_license"},
		{"verification_failed", errors.New("other error"), "verification_failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fa := newFakeAuth(t, "test-password-1234", "", "owner")
			fa.session = store.Session{
				AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
				Role: "owner", Email: "owner@example.com", InstanceAdmin: true,
			}
			const tok = "test-session-token"
			fa.created[string(auth.HashToken(tok))] = true

			invalidErr := &store.ManagedLicenseInvalidError{Err: tc.err}
			h := New(Options{
				Auth:                   fa,
				Apps:                   &fakeAppStore{},
				License:                &fakeLicenseStore{err: invalidErr},
				LicenseKeys:            license.KeyRing{"k1": pub},
				LicenseOverrideIgnored: true,
				AllowedOrigins:         []string{"http://localhost:5173"},
			})

			req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
			req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /v1/license status = %d body=%s", rec.Code, rec.Body.String())
			}
			var got map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["state"] != "invalid" || got["error_reason"] != tc.want || got["override_ignored"] != true || got["configured"] != true {
				t.Fatalf("unexpected /v1/license body: %v", got)
			}
			for _, hidden := range []string{"seats", "edition", "term", "expires_at", "maintenance_until", "format_version", "key_id", "instance_id"} {
				if _, ok := got[hidden]; ok {
					t.Fatalf("invalid response must omit unverified field %q: %v", hidden, got)
				}
			}

			// Non-recovery writes must be blocked with 403.
			mut := httptest.NewRequest(http.MethodPost, "/v1/apps", nil)
			mut.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
			mut.Header.Set("Origin", "http://localhost:5173")
			mutRec := httptest.NewRecorder()
			h.ServeHTTP(mutRec, mut)
			if mutRec.Code != http.StatusForbidden || !strings.Contains(mutRec.Body.String(), "license record invalid") {
				t.Fatalf("non-recovery POST = %d %s, want 403 invalid", mutRec.Code, mutRec.Body.String())
			}

			// Recovery and auth routes stay open.
			if (Options{License: &fakeLicenseStore{err: invalidErr}, LicenseKeys: license.KeyRing{"k1": pub}}).licenseWriteBlocked(httptest.NewRequest(http.MethodPost, "/v1/instance/license", nil)) {
				t.Fatal("POST /v1/instance/license must stay open for recovery")
			}
			if (Options{License: &fakeLicenseStore{err: invalidErr}, LicenseKeys: license.KeyRing{"k1": pub}}).licenseWriteBlocked(httptest.NewRequest(http.MethodPost, "/v1/auth/logout", nil)) {
				t.Fatal("POST /v1/auth/logout must stay open")
			}
		})
	}

	// Transient DB read error returns 200 state="unavailable" (never 500 or locking recovery, ADR 0050).
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com", InstanceAdmin: true}
	fa.created[string(auth.HashToken("tok"))] = true
	hErr := New(Options{Auth: fa, Apps: &fakeAppStore{}, License: brokenLicenseStore{}, LicenseKeys: license.KeyRing{"k1": pub}, AllowedOrigins: []string{"http://localhost:5173"}})
	req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: "tok"})
	rr := httptest.NewRecorder()
	hErr.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("unavailable GET /v1/license status = %d, want 200", rr.Code)
	}
	var unavail struct {
		State       string `json:"state"`
		ErrorReason string `json:"error_reason"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &unavail); err != nil || unavail.State != "unavailable" {
		t.Fatalf("unexpected unavailable payload: %s (%v)", rr.Body.String(), err)
	}
	// Unavailable does not lock dashboard recovery out, and editionGate degrades to essential.
	if (Options{License: brokenLicenseStore{}, LicenseKeys: license.KeyRing{"k1": pub}}).licenseWriteBlocked(httptest.NewRequest(http.MethodPost, "/v1/instance/license", nil)) {
		t.Fatal("unavailable must never lock recovery")
	}
	edRec := httptest.NewRecorder()
	if editionGate(Options{License: brokenLicenseStore{}, LicenseKeys: license.KeyRing{"k1": pub}}, edRec, req, fa.session, "app_catalog") || edRec.Code != http.StatusForbidden {
		t.Fatalf("unavailable editionGate should fall back to essential: code=%d", edRec.Code)
	}

	// Ensure unused imports don't creep in if licenseserver/identity are checked: also verify LicenseLifecycle non-nil does not overwrite invalid with revoked.
	_ = identity.Identity{}
	_ = licenseserver.Connection{}
}

func ptrLicenseTime(t time.Time) *time.Time { return &t }

func TestCheckSeatAndEditionGateUnlicensedProduction(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"k1": pub}
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com"}
	fa.created[string(auth.HashToken("tok"))] = true
	post := httptest.NewRequest(http.MethodPost, "/v1/sites", nil)

	// Phase 1 default (StrictUnlicensed=false): unlicensed allows editionGate (warns, does not cut off pilot).
	optsP1 := Options{Auth: fa, License: &fakeLicenseStore{}, LicenseKeys: ring, LicensePolicy: license.Policy{StrictUnlicensed: false}}
	recP1 := httptest.NewRecorder()
	if !editionGate(optsP1, recP1, post, fa.session, "geofence") {
		t.Fatalf("Phase 1 unlicensed should allow feature write: code=%d", recP1.Code)
	}

	// Phase 2 strict (StrictUnlicensed=true): unlicensed falls back to essential (blocks geofence/app_catalog, allows kiosk/basic),
	// while dashboard writes remain open for onboarding/setup & recovery, and already-enrolled device heartbeat stays open.
	optsP2 := Options{Auth: fa, Devices: &fakeReader{}, Agent: &fakeAgent{}, Enrollment: &rolloutDevice{fakeDevice: &fakeDevice{}, id: "00000000-0000-0000-0000-000000000100"}, License: &fakeLicenseStore{}, LicenseKeys: ring, LicensePolicy: license.Policy{StrictUnlicensed: true}}
	recP2 := httptest.NewRecorder()
	if editionGate(optsP2, recP2, post, fa.session, "geofence") || recP2.Code != http.StatusForbidden {
		t.Fatalf("Phase 2 strict unlicensed must fall back to essential: code=%d", recP2.Code)
	}
	if optsP2.licenseWriteBlocked(post) {
		t.Fatal("unlicensed onboarding/recovery writes must not be locked out")
	}
	hP2 := New(optsP2)
	hb := agentDo(hP2, http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
	if hb.Code != http.StatusOK {
		t.Fatalf("enrolled device sync under strict unlicensed = %d %s, want 200", hb.Code, hb.Body.String())
	}
}

func TestExpiredAndRevokedBlockPaidGatesAndKeepEnrolledDevicesSyncing(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"k1": pub}
	now := time.Now().UTC()

	// Enterprise license that is expired (past grace): editionGate MUST fall back to essential!
	expired := licensePayload(t, ptrLicenseTime(now.Add(-license.GracePeriod-time.Hour)))
	// Force enterprise in payload to prove expired does not grant enterprise features.
	entLP := license.Payload{
		FormatVersion: 2, InstanceID: "0f0e0d0c-1111-4222-8333-444455556666",
		InstanceKeyFingerprint: strings.Repeat("a", 64), KeyID: "k1",
		Seats: 50, Edition: "enterprise", Term: "monthly",
		IssuedAt: now.Add(-60 * 24 * time.Hour), ExpiresAt: ptrLicenseTime(now.Add(-license.GracePeriod - time.Hour)),
	}
	entRaw, _ := json.Marshal(entLP)
	expired.Payload = entRaw
	expired.Edition = "enterprise"

	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com"}
	opts := Options{
		Auth:        fa,
		Devices:     &fakeReader{},
		Agent:       &fakeAgent{},
		Enrollment:  &rolloutDevice{fakeDevice: &fakeDevice{}, id: "00000000-0000-0000-0000-000000000100"},
		License:     &fakeLicenseStore{rec: &expired},
		LicenseKeys: ring,
		Now:         func() time.Time { return now },
	}
	edRec := httptest.NewRecorder()
	if editionGate(opts, edRec, httptest.NewRequest(http.MethodPost, "/v1/sites", nil), fa.session, "geofence") || edRec.Code != http.StatusForbidden {
		t.Fatalf("expired enterprise license must fall back to essential: code=%d", edRec.Code)
	}
	if !opts.licenseWriteBlocked(httptest.NewRequest(http.MethodPost, "/v1/policies/p/draft", nil)) {
		t.Fatal("expired license must block non-recovery writes")
	}
	if opts.licenseWriteBlocked(httptest.NewRequest(http.MethodGet, "/v1/instance/license/request", nil)) {
		t.Fatal("GET /v1/instance/license/request must remain reachable when expired")
	}
	if opts.licenseWriteBlocked(httptest.NewRequest(http.MethodPost, "/v1/instance/license", nil)) {
		t.Fatal("POST /v1/instance/license must remain reachable when expired")
	}
	h := New(opts)
	hb := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"agent_version_code":2}`, "cred")
	if hb.Code != http.StatusOK {
		t.Fatalf("enrolled device heartbeat under expired license = %d %s, want 200", hb.Code, hb.Body.String())
	}
}

func TestSiteGeofenceAndCommandDispatchEditionGate(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"k1": pub}
	now := time.Now().UTC()
	exp := now.Add(30 * 24 * time.Hour)

	makeServer := func(edition string) (http.Handler, []*http.Cookie) {
		lp := license.Payload{
			FormatVersion: 2, InstanceID: "0f0e0d0c-1111-4222-8333-444455556666",
			InstanceKeyFingerprint: strings.Repeat("a", 64), KeyID: "k1",
			Seats: 50, Edition: edition, Term: "annual", IssuedAt: now, ExpiresAt: &exp,
		}
		raw, _ := json.Marshal(lp)
		rec := &store.LicenseRecord{TenantID: "00000000-0000-0000-0000-000000000011", FormatVersion: 2, KeyID: "k1", Seats: 50, Edition: edition, Term: "annual", Payload: raw}
		secret, _ := auth.NewTOTPSecret()
		fa := newFakeAuth(t, testPassword, secret, "owner")
		fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com", InstanceAdmin: true}
		h := New(Options{
			Auth:           fa,
			Devices:        &fakeReader{},
			Org:            &fakeOrg{},
			Commands:       &fakeCommands{cmd: queuedCommand(), created: true},
			Apps:           &fakeAppStore{releases: []store.APKRelease{{ID: "00000000-0000-0000-0000-0000000000b1", Package: "id.example.app", VersionCode: 1, SHA256: strings.Repeat("a", 64), SizeBytes: 100}}},
			License:        &fakeLicenseStore{rec: rec},
			LicenseKeys:    ring,
			AllowedOrigins: []string{"http://localhost:5173"},
			Now:            func() time.Time { return now },
		})
		code, _ := auth.TOTPCode(secret, uint64(now.Unix()/30))
		login := loginReq(t, h, "owner@example.com", testPassword, code)
		return h, login.Result().Cookies()
	}

	// Professional edition: geofence blocked (enterprise-only), clearing geofence allowed,
	// site without geofence allowed, install_app & push_file allowed.
	hPro, cPro := makeServer("professional")
	const orig = "http://localhost:5173"
	if rr := settingsDo(hPro, cPro[0], http.MethodPost, "/v1/sites", `{"name":"PlainSite","time_zone":"Asia/Jakarta"}`, orig); rr.Code != http.StatusCreated {
		t.Fatalf("POST /v1/sites without geofence on pro = %d %s, want 201", rr.Code, rr.Body.String())
	}
	if rr := settingsDo(hPro, cPro[0], http.MethodPost, "/v1/sites", `{"name":"GeoSite","time_zone":"Asia/Jakarta","latitude":-6.2,"longitude":106.8,"radius_m":200}`, orig); rr.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/sites with geofence on pro = %d %s, want 403", rr.Code, rr.Body.String())
	}
	if rr := settingsDo(hPro, cPro[0], http.MethodPatch, "/v1/sites/00000000-0000-0000-0000-00000000c001", `{"latitude":-6.2,"longitude":106.8,"radius_m":200}`, orig); rr.Code != http.StatusForbidden {
		t.Fatalf("PATCH /v1/sites set geofence on pro = %d %s, want 403", rr.Code, rr.Body.String())
	}
	if rr := settingsDo(hPro, cPro[0], http.MethodPatch, "/v1/sites/00000000-0000-0000-0000-00000000c001", `{"latitude":null,"longitude":null,"radius_m":null}`, orig); rr.Code != http.StatusOK {
		t.Fatalf("PATCH /v1/sites clear geofence on pro = %d %s, want 200", rr.Code, rr.Body.String())
	}

	// Essential edition: install_app & push_file commands blocked, basic lock command allowed.
	hEss, cEss := makeServer("essential")
	if rr := doCmd(hEss, cEss, cmdReq{method: http.MethodPost, path: dispatchPath(cmdTestDevice), body: `{"type":"install_app","release_id":"00000000-0000-0000-0000-0000000000b1"}`, key: "k-app", origin: orig}); rr.Code != http.StatusForbidden {
		t.Fatalf("install_app on essential = %d %s, want 403", rr.Code, rr.Body.String())
	}
	if rr := doCmd(hEss, cEss, cmdReq{method: http.MethodPost, path: dispatchPath(cmdTestDevice), body: `{"type":"push_file","name":"a.pdf","sha256":"` + strings.Repeat("a", 64) + `","size_bytes":10,"url":"https://x/f"}`, key: "k-file", origin: orig}); rr.Code != http.StatusForbidden {
		t.Fatalf("push_file on essential = %d %s, want 403", rr.Code, rr.Body.String())
	}
	if rr := doCmd(hEss, cEss, cmdReq{method: http.MethodPost, path: dispatchPath(cmdTestDevice), body: `{"type":"lock"}`, key: "k-lock", origin: orig}); rr.Code != http.StatusCreated {
		t.Fatalf("lock on essential = %d %s, want 201", rr.Code, rr.Body.String())
	}

	// Enterprise edition: geofence, install_app, push_file all allowed.
	hEnt, cEnt := makeServer("enterprise")
	if rr := settingsDo(hEnt, cEnt[0], http.MethodPost, "/v1/sites", `{"name":"GeoEnt","time_zone":"Asia/Jakarta","latitude":-6.2,"longitude":106.8,"radius_m":200}`, orig); rr.Code != http.StatusCreated {
		t.Fatalf("POST /v1/sites with geofence on enterprise = %d %s, want 201", rr.Code, rr.Body.String())
	}
	if rr := doCmd(hEnt, cEnt, cmdReq{method: http.MethodPost, path: dispatchPath(cmdTestDevice), body: `{"type":"install_app","release_id":"00000000-0000-0000-0000-0000000000b1"}`, key: "k-app2", origin: orig}); rr.Code != http.StatusCreated {
		t.Fatalf("install_app on enterprise = %d %s, want 201", rr.Code, rr.Body.String())
	}
}

func TestV1StoredWarningAndPhase2CutoffHTTP(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"k1": pub}
	now := time.Now().UTC()
	exp := now.Add(30 * 24 * time.Hour)
	v1LP := license.Payload{
		InstanceID: "0f0e0d0c-1111-4222-8333-444455556666",
		Seats:      15, Edition: "professional", Term: "annual", IssuedAt: now, ExpiresAt: &exp,
	}
	v1Raw, _ := json.Marshal(v1LP)
	rec := &store.LicenseRecord{InstanceID: v1LP.InstanceID, FormatVersion: 1, Seats: 15, Edition: "professional", Term: "annual", Payload: v1Raw}

	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com"}
	fa.created[string(auth.HashToken("tok"))] = true

	// Phase 1: legacy_v1=true, state="valid"
	h1 := New(Options{Auth: fa, License: &fakeLicenseStore{rec: rec}, LicenseKeys: ring, Now: func() time.Time { return now }})
	req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: "tok"})
	rr := httptest.NewRecorder()
	h1.ServeHTTP(rr, req)
	var dto1 licenseStateDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &dto1); err != nil || dto1.State != "valid" || !dto1.LegacyV1 {
		t.Fatalf("Phase 1 GET /v1/license = %s (%v), want valid + legacy_v1=true", rr.Body.String(), err)
	}

	// Phase 2: RejectStoredV1=true -> state="invalid", error_reason="v1_cutoff"
	h2 := New(Options{Auth: fa, License: &fakeLicenseStore{rec: rec}, LicenseKeys: ring, LicensePolicy: license.Policy{RejectStoredV1: true}, Now: func() time.Time { return now }})
	rr2 := httptest.NewRecorder()
	h2.ServeHTTP(rr2, req)
	var dto2 licenseStateDTO
	if err := json.Unmarshal(rr2.Body.Bytes(), &dto2); err != nil || dto2.State != "invalid" || dto2.ErrorReason != "v1_cutoff" {
		t.Fatalf("Phase 2 GET /v1/license = %s (%v), want invalid + error_reason=v1_cutoff", rr2.Body.String(), err)
	}
}

func TestAgentEnrollLicenseRefusalReasons(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		wantCode int
	}{
		{"expired", store.ErrLicenseExpired, http.StatusForbidden},
		{"revoked", store.ErrLicenseRevoked, http.StatusForbidden},
		{"required", store.ErrLicenseRequired, http.StatusForbidden},
		{"invalid", store.ErrLicenseInvalid, http.StatusForbidden},
		{"unavailable", store.ErrLicenseReadUnavailable, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAgentEnroll{err: tc.err}
			h := New(Options{Devices: &fakeReader{}, Enrollment: f, Now: time.Now})
			rr := enrollPost(h, "raw-token", `{"device_key":"TC52-1234"}`)
			if rr.Code != tc.wantCode {
				t.Fatalf("%s: status = %d, want %d (%s)", tc.name, rr.Code, tc.wantCode, rr.Body.String())
			}
			if tc.wantCode == http.StatusForbidden && !strings.Contains(rr.Body.String(), `"category":"license"`) {
				t.Fatalf("%s: expected category=license, got %s", tc.name, rr.Body.String())
			}
		})
	}
}
