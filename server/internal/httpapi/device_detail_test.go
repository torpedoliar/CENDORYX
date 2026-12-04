package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const detailDeviceID = "00000000-0000-0000-0000-000000000100"

type fakeDetailReader struct {
	*fakeReader
	device           store.Device
	err              error
	gotTenant, gotID string
	calls            int
}

func (f *fakeDetailReader) GetDevice(_ context.Context, tenantID, id string) (store.Device, error) {
	f.calls++
	f.gotTenant, f.gotID = tenantID, id
	return f.device, f.err
}

func deviceDetailServer(t *testing.T, reader *fakeDetailReader, role string) (http.Handler, *http.Cookie) {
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

func TestGetDeviceUsesSessionTenantAndMapsFacts(t *testing.T) {
	seen := uint64(4)
	last := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	d := store.Device{ID: detailDeviceID, TenantID: "00000000-0000-0000-0000-000000000011", SiteID: "site-1", GroupID: "group-1", Name: "SN-123", Platform: "android", ConnectionState: "online", ComplianceState: "unspecified", AttentionReasons: []string{}, LastSeenAt: &last, SerialNumber: strPtrDetail("SN-123"), BatteryPercent: intPtrDetail(77), AgentVersion: strPtrDetail("0.2.0"), PolicyVersionSeen: &seen}
	f := &fakeDetailReader{fakeReader: &fakeReader{}, device: d}
	h, cookie := deviceDetailServer(t, f, "owner")
	req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID, nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if f.gotTenant != "00000000-0000-0000-0000-000000000011" || f.gotID != detailDeviceID {
		t.Fatalf("store args tenant=%q id=%q", f.gotTenant, f.gotID)
	}
	for _, want := range []string{"SN-123", "online", "0.2.0", "77", "policy_version_seen", "last_seen_at"} {
		if !strings.Contains(rr.Body.String(), want) {
			t.Fatalf("body missing %q: %s", want, rr.Body.String())
		}
	}
}

func TestGetDeviceRoleGateAndNotFound(t *testing.T) {
	for _, tc := range []struct {
		role string
		err  error
		want int
	}{{"viewer", nil, http.StatusOK}, {"owner", store.ErrDeviceNotFound, http.StatusNotFound}} {
		t.Run(tc.role, func(t *testing.T) {
			f := &fakeDetailReader{fakeReader: &fakeReader{}, device: store.Device{ID: detailDeviceID}, err: tc.err}
			h, cookie := deviceDetailServer(t, f, tc.role)
			req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID, nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}

// The holder's identity is personal data (ADR 0046): device detail may only emit it to
// roles holding custody.read. Every role still learns holder_present, so the dashboard
// can show "held" without showing who (ADR 0047).
func TestGetDeviceRedactsShiftWithoutCustodyRead(t *testing.T) {
	shift := &store.ActiveShift{
		OperatorEmployeeID: "E-1001",
		OperatorName:       "Budi Santoso",
		StartedAt:          time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC),
	}
	for _, tc := range []struct {
		role      string
		wantShift bool
	}{
		{"owner", true},
		{"admin", true},
		{"operator_manager", true},
		{"helpdesk", false},
		{"viewer", false},
	} {
		t.Run(tc.role, func(t *testing.T) {
			f := &fakeDetailReader{fakeReader: &fakeReader{}, device: store.Device{ID: detailDeviceID, CurrentShift: shift}}
			h, cookie := deviceDetailServer(t, f, tc.role)
			req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID, nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			body := rr.Body.String()
			if !strings.Contains(body, `"holder_present":true`) {
				t.Fatalf("body must always report holder_present: %s", body)
			}
			if tc.wantShift {
				for _, want := range []string{`"current_shift"`, "E-1001", "Budi Santoso"} {
					if !strings.Contains(body, want) {
						t.Fatalf("body missing %q: %s", want, body)
					}
				}
				return
			}
			for _, leaked := range []string{"current_shift", "E-1001", "Budi Santoso"} {
				if strings.Contains(body, leaked) {
					t.Fatalf("role %s must not see operator identity (%q leaked): %s", tc.role, leaked, body)
				}
			}
		})
	}
}

// A free device reports holder_present=false for every role, including ones that would
// normally see the shift object.
func TestGetDeviceHolderPresentFalseWhenFree(t *testing.T) {
	f := &fakeDetailReader{fakeReader: &fakeReader{}, device: store.Device{ID: detailDeviceID}}
	h, cookie := deviceDetailServer(t, f, "operator_manager")
	req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID, nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"holder_present":false`) {
		t.Fatalf("body must report holder_present=false: %s", rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "current_shift") {
		t.Fatalf("free device must not carry current_shift: %s", rr.Body.String())
	}
}

func TestGetDeviceKioskPauseAndRetireOnWipeEmission(t *testing.T) {
	future := time.Now().UTC().Add(10 * time.Minute)
	past := time.Now().UTC().Add(-10 * time.Minute)

	for _, tc := range []struct {
		name      string
		paused    *time.Time
		retire    bool
		wantPause bool
		wantROW   bool
	}{
		{"active pause and retire_on_wipe", &future, true, true, true},
		{"expired pause omitted", &past, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDetailReader{fakeReader: &fakeReader{}, device: store.Device{
				ID: detailDeviceID, KioskPausedUntil: tc.paused, RetireOnWipe: tc.retire,
			}}
			h, cookie := deviceDetailServer(t, f, "owner")
			req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+detailDeviceID, nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			body := rr.Body.String()
			if got := strings.Contains(body, `"kiosk_paused_until"`); got != tc.wantPause {
				t.Fatalf("kiosk_paused_until present=%v, want %v; body=%s", got, tc.wantPause, body)
			}
			if got := strings.Contains(body, `"retire_on_wipe":true`); got != tc.wantROW {
				t.Fatalf("retire_on_wipe present=%v, want %v; body=%s", got, tc.wantROW, body)
			}
		})
	}
}

func strPtrDetail(v string) *string { return &v }
func intPtrDetail(v int) *int       { return &v }
