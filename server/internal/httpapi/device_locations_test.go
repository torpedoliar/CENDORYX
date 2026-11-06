package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeLocationReader struct {
	*fakeReader
	fixes     []store.DeviceLocation
	err       error
	gotTenant string
	gotID     string
	gotLimit  int
}

func (f *fakeLocationReader) ListDeviceLocations(_ context.Context, tenantID, id string, limit int) ([]store.DeviceLocation, error) {
	f.gotTenant, f.gotID, f.gotLimit = tenantID, id, limit
	return f.fixes, f.err
}

func locationServer(t *testing.T, reader *fakeLocationReader, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: reader, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

func TestListDeviceLocationsMirrorsFixes(t *testing.T) {
	at := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	acc := 8.0
	f := &fakeLocationReader{fakeReader: &fakeReader{}, fixes: []store.DeviceLocation{
		{Lat: -6.23827, Lng: 107.0, AccuracyM: &acc, OccurredAt: at},
		{Lat: -6.24, Lng: 107.01, OccurredAt: at.Add(-time.Minute)},
	}}
	h, cookie := locationServer(t, f, "owner")
	req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID+"/locations?page_size=2", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if f.gotTenant != "00000000-0000-0000-0000-000000000011" || f.gotID != detailDeviceID || f.gotLimit != 2 {
		t.Fatalf("session tenant/id/limit not used: %s %s %d", f.gotTenant, f.gotID, f.gotLimit)
	}
	var body struct {
		DeviceID  string           `json:"device_id"`
		Locations []map[string]any `json:"locations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.DeviceID != detailDeviceID || len(body.Locations) != 2 {
		t.Fatalf("payload mismatch: %+v", body)
	}
	if body.Locations[0]["accuracy_m"] != 8.0 {
		t.Fatalf("accuracy lost: %+v", body.Locations[0])
	}
	if _, has := body.Locations[1]["accuracy_m"]; has {
		t.Fatalf("absent accuracy must be omitted: %+v", body.Locations[1])
	}
}

func TestListDeviceLocationsErrorsAndGates(t *testing.T) {
	f := &fakeLocationReader{fakeReader: &fakeReader{}, err: store.ErrDeviceNotFound}
	h, cookie := locationServer(t, f, "owner")

	req := httptest.NewRequest(http.MethodGet, "/v1/devices/not-a-uuid/locations", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-uuid: status=%d", rec.Code)
	}

	f2 := &fakeLocationReader{fakeReader: &fakeReader{}, fixes: []store.DeviceLocation{}}
	h2, cookie2 := locationServer(t, f2, "viewer")
	req2 := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID+"/locations", nil)
	req2.AddCookie(cookie2)
	rec2 := httptest.NewRecorder()
	h2.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("viewer has devices.read: status=%d", rec2.Code)
	}

	// Without a session the endpoint answers 401 like every other read.
	req3 := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID+"/locations", nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: status=%d", rec3.Code)
	}
}
