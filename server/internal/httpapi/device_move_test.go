package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const moveTargetGroupID = "00000000-0000-0000-0000-000000000032"

type fakeMover struct {
	*fakeDetailReader
	err       error
	calls     int
	gotGroup  string
	gotActor  store.AuditActor
	movedResp store.Device
}

func (f *fakeMover) MoveDeviceGroup(_ context.Context, tenantID, deviceID, targetGroupID string, actor store.AuditActor, _ time.Time) (store.Device, error) {
	f.calls++
	f.gotTenant, f.gotID, f.gotGroup, f.gotActor = tenantID, deviceID, targetGroupID, actor
	if f.err != nil {
		return store.Device{}, f.err
	}
	return f.movedResp, nil
}

func moveServer(t *testing.T, f *fakeMover, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{
		AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour),
	}
	h := New(Options{Auth: fa, Devices: f, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

func moveDo(h http.Handler, cookie *http.Cookie, deviceID, body, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPatch, "/v1/devices/"+deviceID+"/group", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestMoveDeviceGroupRoute(t *testing.T) {
	okDev := store.Device{
		ID: detailDeviceID, TenantID: "00000000-0000-0000-0000-000000000011",
		SiteID: "00000000-0000-0000-0000-000000000021", GroupID: moveTargetGroupID,
		Name: "SN-123", Platform: "android", ConnectionState: "online", ComplianceState: "unspecified",
		AttentionReasons: []string{},
	}
	for _, tc := range []struct {
		name     string
		role     string
		deviceID string
		body     string
		err      error
		want     int
		wantCode string
		calls    int
	}{
		{"owner ok", "owner", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, nil, http.StatusOK, "", 1},
		{"admin ok", "admin", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, nil, http.StatusOK, "", 1},
		{"helpdesk ok", "helpdesk", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, nil, http.StatusOK, "", 1},
		{"viewer forbidden", "viewer", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, nil, http.StatusForbidden, "", 0},
		{"operator_manager forbidden", "operator_manager", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, nil, http.StatusForbidden, "", 0},
		{"bad device id", "owner", "not-a-uuid", `{"group_id":"` + moveTargetGroupID + `"}`, nil, http.StatusNotFound, "not_found", 0},
		{"bad group id", "owner", detailDeviceID, `{"group_id":"not-a-uuid"}`, nil, http.StatusBadRequest, "invalid_request", 0},
		{"unknown json field", "owner", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `","extra":1}`, nil, http.StatusBadRequest, "invalid_request", 0},
		{"device not found", "owner", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, store.ErrDeviceNotFound, http.StatusNotFound, "not_found", 1},
		{"group not found", "owner", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, store.ErrGroupNotFound, http.StatusNotFound, "not_found", 1},
		{"device retired", "owner", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, store.ErrDeviceRetired, http.StatusConflict, "retired", 1},
		{"cross-site move", "owner", detailDeviceID, `{"group_id":"` + moveTargetGroupID + `"}`, store.ErrCrossSiteMove, http.StatusConflict, "cross_site_move_unsupported", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeMover{fakeDetailReader: &fakeDetailReader{fakeReader: &fakeReader{}}, err: tc.err, movedResp: okDev}
			h, cookie := moveServer(t, f, tc.role)
			rr := moveDo(h, cookie, tc.deviceID, tc.body, "http://localhost:5173")
			if rr.Code != tc.want || f.calls != tc.calls {
				t.Fatalf("status=%d calls=%d, want %d/%d body=%s", rr.Code, f.calls, tc.want, tc.calls, rr.Body.String())
			}
			if tc.want == http.StatusOK {
				var dto deviceDTO
				if err := json.Unmarshal(rr.Body.Bytes(), &dto); err != nil || dto.GroupID != moveTargetGroupID {
					t.Fatalf("dto=%+v err=%v", dto, err)
				}
			} else if tc.wantCode != "" {
				var resp statusResponse
				if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil || resp.Status != tc.wantCode {
					t.Fatalf("status body=%s want status=%q", rr.Body.String(), tc.wantCode)
				}
			}
		})
	}

	t.Run("foreign origin rejected", func(t *testing.T) {
		f := &fakeMover{fakeDetailReader: &fakeDetailReader{fakeReader: &fakeReader{}}, movedResp: okDev}
		h, cookie := moveServer(t, f, "owner")
		rr := moveDo(h, cookie, detailDeviceID, `{"group_id":"`+moveTargetGroupID+`"}`, "https://evil.example")
		if rr.Code != http.StatusForbidden || f.calls != 0 {
			t.Fatalf("foreign origin status=%d calls=%d, want 403/0", rr.Code, f.calls)
		}
	})
}
