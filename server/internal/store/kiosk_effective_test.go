package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// EffectivePolicyApply is the one place that turns an agent's optimistic "kiosk applied"
// into "not locked" for a one-app kiosk the agent cannot hold, so the device detail, group
// summary and overview all agree. These cases are the three the guard found: a device that
// already held the kiosk, one moved into the group, and the same device after the update.
func TestEffectivePolicyApplySingleAppKiosk(t *testing.T) {
	single := PublishedPolicy{
		Version: 7,
		Rules:   []byte(`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"allowlist":["com.sli.qc"]}}`),
	}
	selfPin := PublishedPolicy{Version: 7, Rules: []byte(`{"kiosk":{"allowlist":["id.cendoryx.agent"]}}`)}
	appliedState := "applied"
	seen7, seen6 := uint64(7), uint64(6)
	device := func(caps []string, version *uint64) Device {
		return Device{
			AppliedPolicyVersion: version, PolicyApplyState: &appliedState,
			AgentCapabilities: caps,
			PolicyApplyDetail: []byte(`{"rules":[{"rule":"kiosk","state":"applied"}]}`),
		}
	}

	for _, tc := range []struct {
		name       string
		dev        Device
		published  PublishedPolicy
		wantState  string
		wantReason string
	}{
		// Old agent that already holds the kiosk (pre-existing or moved into the group): not locked.
		{"old agent, published kiosk", device(nil, &seen7), single, "failed", KioskNotLocked},
		// Moved into the group: move clears applied version, so nothing is corrected until it syncs.
		{"moved, not yet applied", device(nil, nil), single, "applied", ""},
		// Same device after the app update reports kiosk_single_v1: the report is trusted.
		{"after update", device([]string{KioskCapabilitySingleV1}, &seen7), single, "applied", ""},
		// A kiosk pinning the agent itself needs no capability.
		{"self-pin", device(nil, &seen7), selfPin, "applied", ""},
		// The device has not applied this version: not corrected.
		{"stale applied version", device(nil, &seen6), single, "applied", ""},
		// No published policy.
		{"no policy", device(nil, &seen7), PublishedPolicy{}, "applied", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, detail := EffectivePolicyApply(tc.dev, tc.published, hasCapability(tc.dev.AgentCapabilities, KioskCapabilitySingleV1))
			gotState := ""
			if state != nil {
				gotState = *state
			}
			if gotState != tc.wantState {
				t.Fatalf("state = %q, want %q", gotState, tc.wantState)
			}
			var d struct {
				Rules []struct{ Rule, State, Reason string } `json:"rules"`
			}
			if err := json.Unmarshal(detail, &d); err != nil {
				t.Fatalf("decode detail: %v", err)
			}
			gotReason := ""
			for _, r := range d.Rules {
				if r.Rule == "kiosk" {
					gotReason = r.Reason
				}
			}
			if gotReason != tc.wantReason {
				t.Fatalf("kiosk reason = %q, want %q (detail=%s)", gotReason, tc.wantReason, detail)
			}
			// Exactly one kiosk rule remains, even after replacing an "applied" one.
			kioskRules := 0
			for _, r := range d.Rules {
				if r.Rule == "kiosk" {
					kioskRules++
				}
			}
			if kioskRules != 1 {
				t.Fatalf("kiosk rules = %d, want 1: %s", kioskRules, detail)
			}
		})
	}
}

// The device read model now carries the agent's capabilities, so the HTTP layer can apply
// the correction without a second per-device query.
func TestGetDeviceCarriesAgentCapabilities(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = f.mig.pool.Exec(bg, "DELETE FROM device WHERE group_id = $1", f.groupA)
	})
	id := newProbeUUID(t)
	mustExec(t, f.mig, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, last_seen_at, enrolled_at, agent_capabilities)
		VALUES ($1, $2, $3, $4, 'android', $5, now(), now(), $6)`,
		id, probeTenantA, f.sites[0], f.groupA, f.tag+"-CAP", []string{KioskCapabilityCategoriesV1})
	d, err := f.app.GetDevice(ctx, probeTenantA, id)
	if err != nil {
		t.Fatalf("get device: %v", err)
	}
	if !hasCapability(d.AgentCapabilities, KioskCapabilityCategoriesV1) || hasCapability(d.AgentCapabilities, KioskCapabilitySingleV1) {
		t.Fatalf("agent capabilities = %v", d.AgentCapabilities)
	}
}
