package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeLicenseStore struct {
	rec *store.LicenseRecord
}

func (f *fakeLicenseStore) GetLicense(context.Context, string) (*store.LicenseRecord, error) {
	return f.rec, nil
}

func (f *fakeLicenseStore) CountTenantDevices(context.Context, string) (int, error) { return 0, nil }

func (f *fakeLicenseStore) LicenseState(context.Context, string) (store.LicenseState, error) {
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

func ptrLicenseTime(t time.Time) *time.Time { return &t }
