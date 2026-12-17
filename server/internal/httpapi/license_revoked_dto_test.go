package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func TestGetLicenseAdminRevokedReasonAndInterval(t *testing.T) {
	sa := newSyntheticAuthority(t)
	f := newMDMFixture(t, sa, sa.authority.KeyRing())

	revAt := time.Date(2026, 12, 15, 8, 30, 0, 0, time.UTC)
	conn := licenseserver.Connection{
		URL:           "https://lisensi.example",
		LastCheckIn:   &revAt,
		LastAttemptAt: &revAt,
		LastResult:    licenseserver.ResultRevoked,
		Revoked:       true,
		RevokedAt:     &revAt,
		RevokedReason: "Salah edisi, lisensi pengganti sedang disiapkan.",
	}
	f.db.values["license.connection"], _ = json.Marshal(conn)

	// 1. Instance admin receives revoked_reason, revoked_at, and check_in_interval_seconds.
	dto := f.getLicense(t)
	if dto["state"] != "revoked" {
		t.Fatalf("state = %v, want revoked", dto["state"])
	}
	if dto["revoked_reason"] != conn.RevokedReason {
		t.Fatalf("revoked_reason = %v, want %q", dto["revoked_reason"], conn.RevokedReason)
	}
	if dto["revoked_at"] == nil {
		t.Fatal("expected revoked_at in admin GET /v1/license")
	}
	if got, ok := dto["check_in_interval_seconds"].(float64); !ok || int(got) != 86400 {
		t.Fatalf("check_in_interval_seconds = %v, want 86400", dto["check_in_interval_seconds"])
	}

	// Pending state reports 15-minute (900s) check-in interval.
	f.db.values["license.connection"], _ = json.Marshal(licenseserver.Connection{
		URL:        "https://lisensi.example",
		LastResult: licenseserver.ResultPending,
	})
	pendingDTO := f.getLicense(t)
	if got, ok := pendingDTO["check_in_interval_seconds"].(float64); !ok || int(got) != 900 {
		t.Fatalf("pending check_in_interval_seconds = %v, want 900", pendingDTO["check_in_interval_seconds"])
	}

	// 2. Non-instance-admin does NOT receive revoked_reason, revoked_at, or check_in_interval_seconds.
	f.db.values["license.connection"], _ = json.Marshal(conn)
	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{
		AdminID: "admin-2", TenantID: "00000000-0000-0000-0000-000000000011",
		Role: "owner", Email: "tenant@example.com", InstanceAdmin: false,
	}
	fa.created[string(auth.HashToken(f.cookie.Value))] = true
	h := New(Options{
		Auth:             fa,
		License:          &fakeLicenseStore{},
		LicenseLifecycle: f.lc,
		LicenseKeys:      f.ring,
		AllowedOrigins:   []string{"http://localhost:5173"},
	})
	req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req.AddCookie(f.cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("non-admin GET /v1/license = %d %s", rr.Code, rr.Body.String())
	}
	var nonAdmin map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &nonAdmin)
	for _, hidden := range []string{"revoked_reason", "revoked_at", "check_in_interval_seconds", "server_url"} {
		if _, exists := nonAdmin[hidden]; exists {
			t.Fatalf("non-admin GET /v1/license leaked %q: %v", hidden, nonAdmin)
		}
	}
}
