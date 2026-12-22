package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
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

type fakeV3LicenseStore struct {
	eff          store.EffectiveLicense
	ackCalls     int
	lastAckAt    time.Time
	remindersLog []store.LicenseReminderEntry
}

func (f *fakeV3LicenseStore) GetLicense(context.Context, string) (*store.LicenseRecord, error) {
	return f.eff.Record, f.eff.Error
}

func (f *fakeV3LicenseStore) CountTenantDevices(context.Context, string) (int, error) {
	return f.eff.DevicesUsed, nil
}

func (f *fakeV3LicenseStore) LicenseState(context.Context, string) (store.LicenseState, error) {
	return store.LicenseState{Record: f.eff.Record, DevicesUsed: f.eff.DevicesUsed}, f.eff.Error
}

func (f *fakeV3LicenseStore) ResolveEffectiveLicense(context.Context, string, time.Time) store.EffectiveLicense {
	return f.eff
}

func (f *fakeV3LicenseStore) AckLicenseSetNotice(_ context.Context, now time.Time) error {
	f.ackCalls++
	t := now.UTC()
	f.lastAckAt = t
	if f.eff.InstalledSet != nil && f.eff.InstalledSet.NoticeAckAt == nil {
		f.eff.InstalledSet.NoticeAckAt = &t
	}
	return nil
}

func (f *fakeV3LicenseStore) ListLicenseReminders(context.Context, []string, time.Time) ([]store.LicenseReminderEntry, error) {
	return f.remindersLog, nil
}

type fakeV3DeviceRetirer struct {
	*fakeDetailReader
	retired []string
}

func (f *fakeV3DeviceRetirer) RetireDevice(_ context.Context, _ string, id string, _ store.AuditActor, now time.Time) (store.RetiredDevice, error) {
	f.retired = append(f.retired, id)
	return store.RetiredDevice{DeviceID: id, RetiredAt: now.UTC()}, nil
}

func makeV3EffectiveLicense(t *testing.T, pub ed25519.PublicKey, pkgs []license.Package, seq int64, devicesUsed int, now time.Time, convertedFromV2 bool, graceUntil *time.Time, lastCheckIn *time.Time) store.EffectiveLicense {
	t.Helper()
	sum := sha256.Sum256(pub)
	fp := hex.EncodeToString(sum[:])
	instID := "00000000-0000-4000-8000-000000000099"
	set := license.Set{
		FormatVersion:          license.SetFormatVersion,
		SetID:                  instID,
		InstanceKeyFingerprint: fp,
		KeyID:                  "k1",
		Sequence:               seq,
		IssuedAt:               now.Add(-time.Hour),
		Packages:               pkgs,
	}
	agg := license.AggregateSet(set, now)
	st := store.LicenseStatusValid
	if agg.State != license.StateValid {
		st = store.LicenseStatusExpired
	}
	synLP := agg.Payload(set)
	return store.EffectiveLicense{
		Status:        st,
		Configured:    true,
		Source:        "managed",
		FormatVersion: 3,
		Record: &store.LicenseRecord{
			InstanceID: instID, FormatVersion: 3, KeyID: "k1", InstanceKeyFingerprint: fp,
			Seats: agg.SeatsTotal, Edition: agg.Edition, Term: synLP.Term, IssuedAt: set.IssuedAt,
			ExpiresAt: agg.ExpiresAt, MaintenanceUntil: agg.MaintenanceUntil,
		},
		Payload:      synLP,
		Set:          &set,
		Aggregate:    &agg,
		DevicesUsed:  devicesUsed,
		OverCapacity: st == store.LicenseStatusValid && agg.OverCapacity(devicesUsed),
		InstalledSet: &store.InstalledLicenseSet{
			FormatVersion:       3,
			SetID:               instID,
			Sequence:            seq,
			KeyID:               "k1",
			IssuedAt:            set.IssuedAt,
			CanonicalSHA256:     license.SetHash(set),
			ConvertedFromV2:     convertedFromV2,
			GraceForfeitedUntil: graceUntil,
			InstalledAt:         now.Add(-time.Minute),
		},
		EffectiveNow: now,
		Connection: store.LicenseConnectionSummary{
			LastCheckIn: lastCheckIn,
		},
	}
}

func TestHttpApiV3DTOOverCapacityRetireNoticeAckAndEditionGate(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	expFuture := now.Add(5 * 24 * time.Hour)
	expPast := now.Add(-3 * 24 * time.Hour)
	graceEnd := expPast.Add(license.GracePeriod)
	lastCI := now.Add(-20 * 24 * time.Hour) // > 14 days stale

	basePkg := license.Package{
		PackageID: "11111111-1111-4111-8111-111111111111", Kind: license.PackageKindBase,
		Seats: 20, Edition: "essential", Term: "annual", IssuedAt: now.Add(-24 * time.Hour), ExpiresAt: &expFuture,
	}
	editionPkg := license.Package{
		PackageID: "22222222-2222-4222-8222-222222222222", Kind: license.PackageKindEdition,
		Seats: 1, Edition: "enterprise", Term: "monthly", IssuedAt: now.Add(-24 * time.Hour), ExpiresAt: &expFuture,
	}

	fa := newFakeAuth(t, "test-password-1234", "", "owner")
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Role: "owner", Email: "owner@example.com", InstanceAdmin: true,
	}
	const tok = "v3-session-tok"
	fa.created[string(auth.HashToken(tok))] = true

	// 1. Valid set, at equality (20 used / 20 licensed): writes_blocked=false, edition=enterprise (edition package marker NOT counted in seats!).
	licStore := &fakeV3LicenseStore{
		eff: makeV3EffectiveLicense(t, pub, []license.Package{basePkg, editionPkg}, 2, 20, now, false, nil, &lastCI),
	}
	devStore := &fakeV3DeviceRetirer{fakeDetailReader: &fakeDetailReader{}}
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

	req := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/license = %d %s", rec.Code, rec.Body.String())
	}
	var dto map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &dto)
	if dto["seats"] != float64(20) || dto["edition"] != "enterprise" || dto["writes_blocked"] == true || dto["over_capacity"] == true {
		t.Fatalf("equality DTO unexpected: %v", dto)
	}
	if dto["legacy_v2"] == true {
		t.Fatalf("v3 DTO must not set legacy_v2=true: %v", dto)
	}
	if dto["checkin_stale_days"] != float64(20) {
		t.Fatalf("expected checkin_stale_days=20, got %v", dto["checkin_stale_days"])
	}
	if rems, ok := dto["reminders"].([]any); !ok || len(rems) == 0 {
		t.Fatalf("expected expiring reminders within 7d window, got %v", dto["reminders"])
	}

	// 2. Over capacity (30 used / 20 licensed): writes_blocked=true, POST /v1/apps blocked 403, DELETE /v1/devices/{id} ALLOWED!
	licStore.eff = makeV3EffectiveLicense(t, pub, []license.Package{basePkg, editionPkg}, 2, 30, now, false, nil, &lastCI)
	mutReq := httptest.NewRequest(http.MethodPost, "/v1/apps", strings.NewReader(`{}`))
	mutReq.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	mutReq.Header.Set("Origin", "http://localhost:5173")
	mutRec := httptest.NewRecorder()
	h.ServeHTTP(mutRec, mutReq)
	if mutRec.Code != http.StatusForbidden || !strings.Contains(mutRec.Body.String(), "device count exceeds licensed seats") {
		t.Fatalf("over capacity POST /v1/apps = %d %s, want 403", mutRec.Code, mutRec.Body.String())
	}

	retireReq := httptest.NewRequest(http.MethodDelete, "/v1/devices/00000000-0000-4000-8000-000000000777", nil)
	retireReq.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	retireReq.Header.Set("Origin", "http://localhost:5173")
	retireRec := httptest.NewRecorder()
	h.ServeHTTP(retireRec, retireReq)
	if retireRec.Code != http.StatusOK || len(devStore.retired) != 1 {
		t.Fatalf("over capacity DELETE /v1/devices/{id} = %d %s, retired=%v, want 200", retireRec.Code, retireRec.Body.String(), devStore.retired)
	}

	// 3. Converted v2 expired (past expires_at by 3d, within 14d grace window):
	// state="expired" (no grace!), writes_blocked=true, DELETE /v1/devices/{id} BLOCKED 403 (A3),
	// conversion_notice populated, and POST /v1/license/notice-ack ALLOWED (204) & idempotent!
	expiredBase := basePkg
	expiredBase.ExpiresAt = &expPast
	licStore.eff = makeV3EffectiveLicense(t, pub, []license.Package{expiredBase}, 1, 5, now, true, &graceEnd, nil)

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req2.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	h.ServeHTTP(rec2, req2)
	var dto2 map[string]any
	_ = json.Unmarshal(rec2.Body.Bytes(), &dto2)
	if dto2["state"] != "expired" || dto2["writes_blocked"] != true || dto2["checkin_never"] != true {
		t.Fatalf("converted expired DTO = %v", dto2)
	}
	cn, _ := dto2["conversion_notice"].(map[string]any)
	if cn == nil || cn["acknowledged"] != false || cn["grace_forfeited_until"] == nil {
		t.Fatalf("conversion_notice unexpected: %v", dto2["conversion_notice"])
	}

	// Retire MUST be blocked when expired (only allowed on capacity block).
	retireExpReq := httptest.NewRequest(http.MethodDelete, "/v1/devices/00000000-0000-4000-8000-000000000888", nil)
	retireExpReq.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	retireExpReq.Header.Set("Origin", "http://localhost:5173")
	retireExpRec := httptest.NewRecorder()
	h.ServeHTTP(retireExpRec, retireExpReq)
	if retireExpRec.Code != http.StatusForbidden {
		t.Fatalf("expired DELETE /v1/devices/{id} = %d %s, want 403", retireExpRec.Code, retireExpRec.Body.String())
	}

	// Viewer cannot call POST /v1/license/notice-ack; owner/admin can even while expired/read-only.
	fa.session.Role = "viewer"
	fa.session.InstanceAdmin = false
	ackDenied := httptest.NewRecorder()
	ackReq1 := httptest.NewRequest(http.MethodPost, "/v1/license/notice-ack", nil)
	ackReq1.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	ackReq1.Header.Set("Origin", "http://localhost:5173")
	h.ServeHTTP(ackDenied, ackReq1)
	if ackDenied.Code != http.StatusForbidden {
		t.Fatalf("viewer notice-ack = %d, want 403", ackDenied.Code)
	}

	fa.session.Role = "owner"
	fa.session.InstanceAdmin = true
	ackOK := httptest.NewRecorder()
	ackReq2 := httptest.NewRequest(http.MethodPost, "/v1/license/notice-ack", nil)
	ackReq2.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	ackReq2.Header.Set("Origin", "http://localhost:5173")
	h.ServeHTTP(ackOK, ackReq2)
	if ackOK.Code != http.StatusNoContent || licStore.ackCalls != 1 {
		t.Fatalf("owner notice-ack = %d, ackCalls=%d, want 204", ackOK.Code, licStore.ackCalls)
	}
	// Reload GET /v1/license -> conversion_notice.acknowledged == true
	rec3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodGet, "/v1/license", nil)
	req3.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	h.ServeHTTP(rec3, req3)
	var dto3 map[string]any
	_ = json.Unmarshal(rec3.Body.Bytes(), &dto3)
	cn3, _ := dto3["conversion_notice"].(map[string]any)
	if cn3 == nil || cn3["acknowledged"] != true {
		t.Fatalf("expected acknowledged=true after notice-ack, got %v", dto3["conversion_notice"])
	}

	// 4. Stacked v3 editionGate & maintenance_until (T4): base (essential, maint +10d) + edition (enterprise, expires +5d).
	maintBase := now.Add(10 * 24 * time.Hour)
	maintSeat := now.Add(90 * 24 * time.Hour)
	perpBase := license.Package{
		PackageID: basePkg.PackageID, Kind: license.PackageKindBase, Seats: 20, Edition: "essential", Term: "perpetual",
		IssuedAt: now.Add(-24 * time.Hour), MaintenanceUntil: &maintBase,
	}
	perpSeat := license.Package{
		PackageID: "33333333-3333-4333-8333-333333333333", Kind: license.PackageKindSeats, Seats: 10, Edition: "essential", Term: "perpetual",
		IssuedAt: now.Add(-24 * time.Hour), MaintenanceUntil: &maintSeat,
	}
	licStore.eff = makeV3EffectiveLicense(t, pub, []license.Package{perpBase, perpSeat, editionPkg}, 4, 15, now, false, nil, &lastCI)
	if !editionGate(Options{License: licStore, LicenseKeys: license.KeyRing{"k1": pub}, Now: func() time.Time { return now }}, httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), fa.session, "remote_view") {
		t.Fatal("editionGate should allow remote_view while enterprise edition package is active")
	}
	_, updateLP, _, blockReason := resolveEffectiveUpdateLicense(context.Background(), Options{License: licStore, LicenseKeys: license.KeyRing{"k1": pub}, Now: func() time.Time { return now }}, fa.session.TenantID)
	if blockReason != "" || updateLP == nil || updateLP.MaintenanceUntil == nil || !updateLP.MaintenanceUntil.Equal(maintSeat) {
		t.Fatalf("resolveEffectiveUpdateLicense expected max maintenance_until=%v, got lp=%+v block=%q", maintSeat, updateLP, blockReason)
	}
	// After editionPkg expires (expFuture + 1ns), edition falls back to base ("essential") -> remote_view 403!
	afterEdExp := expFuture.Add(time.Nanosecond)
	licStore.eff = makeV3EffectiveLicense(t, pub, []license.Package{perpBase, perpSeat, editionPkg}, 4, 15, afterEdExp, false, nil, &lastCI)
	edDeny := httptest.NewRecorder()
	if editionGate(Options{License: licStore, LicenseKeys: license.KeyRing{"k1": pub}, Now: func() time.Time { return afterEdExp }}, edDeny, httptest.NewRequest(http.MethodGet, "/", nil), fa.session, "remote_view") {
		t.Fatal("editionGate should deny remote_view once edition package expired without grace")
	}
	if edDeny.Code != http.StatusForbidden {
		t.Fatalf("editionGate status = %d, want 403", edDeny.Code)
	}
}
