package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// A one-app kiosk that pins an app other than the agent is reported applied by an agent
// without kiosk_single_v1 while nothing is locked. The read path must correct that to
// failed/kiosk_not_locked, and stop correcting once the agent reports the capability.
func TestDeviceReadShowsKioskNotLockedForUnsupportedAgent(t *testing.T) {
	groupID := "00000000-0000-0000-0000-000000000031"
	seen := uint64(7)
	applied := "applied"
	published := store.PublishedPolicy{
		Version: 7,
		Rules:   []byte(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"allowlist":["com.sli.qc"]}}`),
	}

	serve := func(t *testing.T, d store.Device, pol store.PublishedPolicy) map[string]any {
		t.Helper()
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			t.Fatal(err)
		}
		fa := newFakeAuth(t, testPassword, secret, "owner")
		fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011", Email: "owner@example.com", DisplayName: "Owner", Role: "owner", ExpiresAt: time.Now().Add(time.Hour)}
		h := New(Options{Auth: fa, Devices: &fakeDetailReader{fakeReader: &fakeReader{}, device: d}, AgentPolicy: &fakeAgentPolicy{policy: pol}, Now: time.Now})
		code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
		login := loginReq(t, h, "owner@example.com", testPassword, code)
		req := httptest.NewRequest(http.MethodGet, "/v1/devices/"+d.ID, nil)
		req.AddCookie(login.Result().Cookies()[0])
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	base := func(caps []string) store.Device {
		return store.Device{
			ID: detailDeviceID, TenantID: "00000000-0000-0000-0000-000000000011", GroupID: groupID,
			Name: "TC52-OLD", Platform: "android", ConnectionState: "online",
			AppliedPolicyVersion: &seen, PolicyApplyState: &applied, AgentCapabilities: caps,
			PolicyApplyDetail: []byte(`{"rules":[{"rule":"kiosk","state":"applied"}]}`),
		}
	}
	kioskState := func(body map[string]any) (state, ruleState, reason string) {
		if s, ok := body["policy_apply_state"].(string); ok {
			state = s
		}
		rules, _ := body["policy_rule_status"].([]any)
		for _, raw := range rules {
			m, _ := raw.(map[string]any)
			if m["rule"] == "kiosk" {
				ruleState, _ = m["state"].(string)
				reason, _ = m["reason"].(string)
			}
		}
		return
	}

	// 1. Old agent (0.4.0, no kiosk_single_v1) that already holds the published kiosk.
	state, ruleState, reason := kioskState(serve(t, base(nil), published))
	if state != "failed" || ruleState != "failed" || reason != store.KioskNotLocked {
		t.Fatalf("old agent: state=%q rule=%q reason=%q, want failed/%q", state, ruleState, reason, store.KioskNotLocked)
	}

	// 2. Same device after the app update reports kiosk_single_v1: the report is trusted.
	state, ruleState, _ = kioskState(serve(t, base([]string{store.KioskCapabilitySingleV1}), published))
	if state != "applied" || ruleState != "applied" {
		t.Fatalf("upgraded agent: state=%q rule=%q, want applied/applied", state, ruleState)
	}

	// 3. A kiosk that pins the agent itself or a category needs no capability: untouched.
	selfPin := store.PublishedPolicy{Version: 7, Rules: []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent"]}}`)}
	if state, _, _ := kioskState(serve(t, base(nil), selfPin)); state != "applied" {
		t.Fatalf("self-pin: state=%q, want applied", state)
	}

	// 4. A version the device has not applied is not corrected (nothing to compare against).
	other := store.PublishedPolicy{Version: 8, Rules: published.Rules}
	if state, _, _ := kioskState(serve(t, base(nil), other)); state != "applied" {
		t.Fatalf("unapplied version: state=%q, want applied", state)
	}

	// 5. No published policy: no correction.
	if state, _, _ := kioskState(serve(t, base(nil), store.PublishedPolicy{})); state != "applied" {
		t.Fatalf("no published policy: state=%q, want applied", state)
	}
}

// An agent keeps reporting its PIN pause after the kiosk is removed from the policy. Once the
// device applied a policy without a kiosk, there is nothing to resume (finding 2-33).
func TestDeviceReadDropsKioskPauseWhenKioskIsGone(t *testing.T) {
	kiosk := []byte(`{"kiosk":{"allowlist":["com.sli.qc"],"items":[{"type":"package","package":"com.sli.qc"}]}}`)
	cases := []struct {
		name      string
		applied   uint64
		published store.PublishedPolicy
		paused    bool
	}{
		{"kiosk still published", 7, store.PublishedPolicy{Version: 7, Rules: kiosk}, true},
		{"removal not applied yet", 7, store.PublishedPolicy{Version: 8, Rules: []byte(`{}`)}, true},
		{"kiosk removed and applied", 8, store.PublishedPolicy{Version: 8, Rules: []byte(`{}`)}, false},
		{"kiosk emptied and applied", 8, store.PublishedPolicy{Version: 8, Rules: []byte(`{"kiosk":{"allowlist":[],"items":[]}}`)}, false},
		{"group without policy", 0, store.PublishedPolicy{}, false},
	}
	until := time.Now().Add(10 * time.Minute)
	for _, c := range cases {
		applied := c.applied
		d := store.Device{ID: detailDeviceID, Platform: "android", AppliedPolicyVersion: &applied, KioskPausedUntil: &until}
		got := toDeviceDTO(d, c.published, deviceView{}, time.Now()).KioskPausedUntil != nil
		if got != c.paused {
			t.Errorf("%s: paused = %v, want %v", c.name, got, c.paused)
		}
	}
}
