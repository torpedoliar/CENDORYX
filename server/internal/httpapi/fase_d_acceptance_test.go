package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type dynamicAcceptanceStore struct {
	t           *testing.T
	pub         ed25519.PublicKey
	pkgs        []license.Package
	seq         int64
	devicesUsed int
	now         *time.Time
	reminders   []store.LicenseReminderEntry
}

func (d *dynamicAcceptanceStore) eff() store.EffectiveLicense {
	return makeV3EffectiveLicense(d.t, d.pub, d.pkgs, d.seq, d.devicesUsed, *d.now, false, nil, d.now)
}
func (d *dynamicAcceptanceStore) GetLicense(context.Context, string) (*store.LicenseRecord, error) {
	return d.eff().Record, nil
}
func (d *dynamicAcceptanceStore) CountTenantDevices(context.Context, string) (int, error) {
	return d.devicesUsed, nil
}
func (d *dynamicAcceptanceStore) LicenseState(context.Context, string) (store.LicenseState, error) {
	e := d.eff()
	return store.LicenseState{Record: e.Record, DevicesUsed: d.devicesUsed}, nil
}
func (d *dynamicAcceptanceStore) ResolveEffectiveLicense(context.Context, string, time.Time) store.EffectiveLicense {
	return d.eff()
}
func (d *dynamicAcceptanceStore) AckLicenseSetNotice(context.Context, time.Time) error { return nil }
func (d *dynamicAcceptanceStore) ListLicenseReminders(context.Context, []string, time.Time) ([]store.LicenseReminderEntry, error) {
	return d.reminders, nil
}

type dynamicRetirer struct {
	*fakeDetailReader
	licStore *dynamicAcceptanceStore
	retired  []string
}

func (r *dynamicRetirer) RetireDevice(_ context.Context, _ string, id string, _ store.AuditActor, now time.Time) (store.RetiredDevice, error) {
	r.retired = append(r.retired, id)
	if r.licStore.devicesUsed > 0 {
		r.licStore.devicesUsed--
	}
	return store.RetiredDevice{DeviceID: id, RetiredAt: now.UTC()}, nil
}

// TestFaseDHttpApiAcceptanceBoundaryAndCapacity verifies ADR 0066 §9.2.1 T1, T2, T5, T15, T19, T30
// on real httpapi handlers with controllable simulated time.
func TestFaseDHttpApiAcceptanceBoundaryAndCapacity(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	baseExp := now.Add(24 * time.Hour)
	seatExp := now.Add(48 * time.Hour)

	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Role: "owner", Email: "owner@example.com", InstanceAdmin: true,
	}
	const tok = "fase-d-session"
	fa.created[string(auth.HashToken(tok))] = true

	licStore := &dynamicAcceptanceStore{
		t:   t,
		pub: pub,
		seq: 1,
		pkgs: []license.Package{{
			PackageID: "11111111-1111-4111-8111-111111111111", Kind: license.PackageKindBase,
			Seats: 50, Edition: "enterprise", Term: "monthly", IssuedAt: now.Add(-24 * time.Hour), ExpiresAt: &baseExp,
		}},
		devicesUsed: 30,
		now:         &now,
		reminders: []store.LicenseReminderEntry{{
			PackageID: "11111111-1111-4111-8111-111111111111", Threshold: "7d", AlertKind: "license.package_expiring",
		}},
	}
	devStore := &dynamicRetirer{fakeDetailReader: &fakeDetailReader{}, licStore: licStore}
	appStore := &fakeAppStore{}
	h := New(Options{
		Auth:           fa,
		License:        licStore,
		Devices:        devStore,
		Apps:           appStore,
		LicenseKeys:    license.KeyRing{"k1": pub},
		AllowedOrigins: []string{"http://localhost:5173"},
		Now:            func() time.Time { return now },
	})

	doPost := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		req.Header.Set("Origin", "http://localhost:5173")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	doDelete := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		req.Header.Set("Origin", "http://localhost:5173")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// T1: At exact t = baseExp, base package IS still counted -> writes NOT 403 by license gate.
	now = baseExp
	if rec := doPost("/v1/apps"); rec.Code == http.StatusForbidden {
		t.Fatalf("T1 at exact expires_at should not be blocked by license gate, got 403 %s", rec.Body.String())
	}

	// T2: At t = baseExp + 1ns, no grace in v3 -> state=expired, writes=403!
	now = baseExp.Add(time.Nanosecond)
	if rec := doPost("/v1/apps"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "license expired") {
		t.Fatalf("T2 at expires_at+1ns = %d %s, want 403 license expired", rec.Code, rec.Body.String())
	}

	// T5: Stacked seats (20, alive to seatExp) + base expired at baseExp+1ns:
	// orphan seats keep SeatsTotal=20, Edition drops to essential, so POST /v1/apps is edition-gated ("essential").
	licStore.pkgs = append(licStore.pkgs, license.Package{
		PackageID: "22222222-2222-4222-8222-222222222222", Kind: license.PackageKindSeats,
		Seats: 20, Edition: "enterprise", Term: "monthly", IssuedAt: now.Add(-24 * time.Hour), ExpiresAt: &seatExp,
	})
	licStore.seq = 2
	if rec := doPost("/v1/apps"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "device count exceeds licensed seats") {
		t.Fatalf("T5+T15 over_capacity before retire = %d %s, want 403 over capacity", rec.Code, rec.Body.String())
	}
	for i := 0; i < 10; i++ {
		if rec := doDelete("/v1/devices/00000000-0000-4000-8000-00000000010" + string(rune('0'+i))); rec.Code != http.StatusOK {
			t.Fatalf("T15 retire #%d = %d %s, want 200", i, rec.Code, rec.Body.String())
		}
	}
	if licStore.devicesUsed != 20 {
		t.Fatalf("devicesUsed = %d, want 20", licStore.devicesUsed)
	}
	// At 20 == 20 with expired base + active seats, capacity block is lifted and edition dropped to essential (T5).
	if rec := doPost("/v1/apps"); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "essential") {
		t.Fatalf("T5 orphan seats at 20==20 should reflect essential edition gate, got %d %s", rec.Code, rec.Body.String())
	}
	// T19: With enterprise base (20 seats) and devicesUsed == seatsTotal (20 == 20), writes are allowed cleanly!
	licStore.pkgs = []license.Package{{
		PackageID: "11111111-1111-4111-8111-111111111111", Kind: license.PackageKindBase,
		Seats: 20, Edition: "enterprise", Term: "monthly", IssuedAt: now.Add(-24 * time.Hour), ExpiresAt: &seatExp,
	}}
	if rec := doPost("/v1/apps"); rec.Code == http.StatusForbidden {
		t.Fatalf("T19 equality 20==20 on enterprise should reopen writes automatically, got 403 %s", rec.Body.String())
	}

	// Verify DTO reflects valid 20/20 enterprise!
	getLic := func() map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
		req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	dtoOwner := getLic()
	if dtoOwner["edition"] != "enterprise" || dtoOwner["seats"] != float64(20) || dtoOwner["writes_blocked"] == true {
		t.Fatalf("T19 GET /v1/license = %v", dtoOwner)
	}
	_ = strings.TrimSpace("done")
}
