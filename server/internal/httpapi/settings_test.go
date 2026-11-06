package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeSettings struct {
	got    store.TenantSettings
	tenant string
	err    error
}

func (f *fakeSettings) GetTenantSettings(_ context.Context, tenantID string) (store.TenantSettings, error) {
	f.tenant = tenantID
	return f.got, f.err
}

func (f *fakeSettings) UpsertTenantSettings(_ context.Context, tenantID string, s store.TenantSettings, now time.Time, actor store.AuditActor) (store.TenantSettings, error) {
	f.tenant = tenantID
	if f.err != nil {
		return store.TenantSettings{}, f.err
	}
	f.got = s
	f.got.UpdatedBy = actor.Identifier
	f.got.UpdatedAt = now
	return f.got, nil
}

func settingsServer(t *testing.T, fs *fakeSettings, role string) (http.Handler, *http.Cookie) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, role)
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Settings: fs,
		AllowedOrigins: []string{"http://localhost:5173"},
		Now:            time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login = %d", login.Code)
	}
	return h, login.Result().Cookies()[0]
}

func TestSettingsReadShowsEffectiveDefaults(t *testing.T) {
	fs := &fakeSettings{}
	h, cookie := settingsServer(t, fs, "viewer")
	rr := do(h, cookie, "GET", "/v1/settings", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
	}
	var body settingsDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.OfflineThresholdMinutes != nil || body.AlertEmailTo != nil || body.AlertTelegramChatID != nil {
		t.Errorf("unset fields must be null, got %+v", body)
	}
	if body.DefaultOfflineThresholdMinutes != 60 {
		t.Errorf("default threshold = %d, want 60", body.DefaultOfflineThresholdMinutes)
	}
	if fs.tenant != "00000000-0000-0000-0000-000000000011" {
		t.Errorf("tenant = %q, want the session tenant", fs.tenant)
	}
}

func TestSettingsWriteRoleMatrixAndOrigin(t *testing.T) {
	body := `{"offline_threshold_minutes":30,"alert_email_to":"ops@example.com","alert_telegram_chat_id":"-100123"}`
	fs := &fakeSettings{}
	h, cookie := settingsServer(t, fs, "owner")
	rr := do(h, cookie, "PUT", "/v1/settings", body)
	if rr.Code != http.StatusOK {
		t.Fatalf("owner PUT = %d body=%s", rr.Code, rr.Body.String())
	}
	if fs.got.OfflineThresholdMinutes == nil || *fs.got.OfflineThresholdMinutes != 30 {
		t.Errorf("owner saved threshold = %v", fs.got.OfflineThresholdMinutes)
	}
	if fs.got.AlertEmailTo == nil || *fs.got.AlertEmailTo != "ops@example.com" {
		t.Errorf("owner saved email = %v", fs.got.AlertEmailTo)
	}
	// settings.write is owner-only (rbac.go); every other role is refused before the store.
	for _, role := range []string{"admin", "operator_manager", "helpdesk", "viewer"} {
		fs := &fakeSettings{}
		h, cookie := settingsServer(t, fs, role)
		rr := do(h, cookie, "PUT", "/v1/settings", body)
		if rr.Code != http.StatusForbidden {
			t.Errorf("%s PUT = %d, want 403", role, rr.Code)
		}
		if fs.got.OfflineThresholdMinutes != nil {
			t.Errorf("%s wrote settings despite the role gate", role)
		}
	}
	// A cross-origin write is refused even for the owner (ADR 0024).
	fs = &fakeSettings{}
	h, cookie = settingsServer(t, fs, "owner")
	rr = do(h, cookie, "PUT", "/v1/settings", body, "Origin", "http://evil.example")
	if rr.Code != http.StatusForbidden {
		t.Errorf("cross-origin PUT = %d, want 403", rr.Code)
	}
	// An allowed dashboard origin passes.
	rr = do(h, cookie, "PUT", "/v1/settings", body, "Origin", "http://localhost:5173")
	if rr.Code != http.StatusOK {
		t.Errorf("allowed-origin PUT = %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestSettingsWriteValidation(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"offline_threshold_minutes":2}`, "between 5 and 1440"},
		{`{"offline_threshold_minutes":1441}`, "between 5 and 1440"},
		{`{"alert_email_to":"not-an-address"}`, "valid email"},
		{`{"alert_telegram_chat_id":"two tokens"}`, "one token"},
		{`{"offline_threshold_minutes":30,"extra":1}`, "settings object"},
		{`[]`, "settings object"},
	}
	for _, tc := range cases {
		fs := &fakeSettings{}
		h, cookie := settingsServer(t, fs, "owner")
		rr := do(h, cookie, "PUT", "/v1/settings", tc.body)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400", tc.body, rr.Code)
			continue
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || body.Reason == "" {
			t.Errorf("PUT %s: missing reason (%s)", tc.body, rr.Body.String())
			continue
		}
		if !strings.Contains(strings.ToLower(body.Reason), strings.ToLower(tc.want)) {
			t.Errorf("PUT %s reason = %q, want it to mention %q", tc.body, body.Reason, tc.want)
		}
	}
	// Clearing a channel is an explicit empty string, not a validation error.
	fs := &fakeSettings{}
	h, cookie := settingsServer(t, fs, "owner")
	rr := do(h, cookie, "PUT", "/v1/settings", `{"alert_email_to":""}`)
	if rr.Code != http.StatusOK || fs.got.AlertEmailTo == nil || *fs.got.AlertEmailTo != "" {
		t.Errorf("empty email = %d %+v, want 200 with an explicit empty override", rr.Code, fs.got.AlertEmailTo)
	}
}
