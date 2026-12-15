package httpapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// GET /v1/license carries two authoritative readiness signals the onboarding checklist
// needs: strict_unlicensed (Phase 2 gate that blocks new enrollments) and writes_blocked
// (the same predicate that turns every mutation into 403). The checklist must never derive
// either from the edition or from the state name alone.
func TestGetLicenseSurfacesOnboardingReadiness(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	ring := license.KeyRing{"k1": pub}
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Role: "owner", Email: "owner@example.com"}
	const tok = "test-readiness-token"
	fa.created[string(auth.HashToken(tok))] = true

	get := func(t *testing.T, opts Options) licenseStateDTO {
		t.Helper()
		h := New(opts)
		req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /v1/license = %d %s", rec.Code, rec.Body.String())
		}
		var dto licenseStateDTO
		if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
			t.Fatalf("decode: %v (%s)", err, rec.Body.String())
		}
		return dto
	}

	t.Run("strict unlicensed is reported as a required license", func(t *testing.T) {
		dto := get(t, Options{Auth: fa, License: &fakeLicenseStore{}, LicenseKeys: ring,
			LicensePolicy: license.Policy{StrictUnlicensed: true}})
		if dto.State != "unlicensed" || !dto.StrictUnlicensed {
			t.Fatalf("strict unlicensed payload = %+v, want state=unlicensed strict_unlicensed=true", dto)
		}
	})

	t.Run("phase 1 unlicensed is a warning, not strict", func(t *testing.T) {
		dto := get(t, Options{Auth: fa, License: &fakeLicenseStore{}, LicenseKeys: ring})
		if dto.State != "unlicensed" || dto.StrictUnlicensed {
			t.Fatalf("phase 1 payload = %+v, want state=unlicensed strict_unlicensed=false", dto)
		}
	})

	t.Run("expired license reports writes blocked", func(t *testing.T) {
		expired := licensePayload(t, ptrLicenseTime(time.Now().UTC().Add(-license.GracePeriod-time.Hour)))
		dto := get(t, Options{Auth: fa, License: &fakeLicenseStore{rec: &expired}, LicenseKeys: ring})
		if dto.State != "expired" || !dto.WritesBlocked {
			t.Fatalf("expired payload = %+v, want state=expired writes_blocked=true", dto)
		}
	})

	t.Run("unlicensed never blocks writes in phase 1", func(t *testing.T) {
		dto := get(t, Options{Auth: fa, License: &fakeLicenseStore{}, LicenseKeys: ring})
		if dto.WritesBlocked {
			t.Fatalf("phase 1 unlicensed reported writes_blocked: %+v", dto)
		}
	})
}
