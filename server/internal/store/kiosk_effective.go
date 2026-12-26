package store

import (
	"encoding/json"

	"github.com/cendoryx/cendoryx/server/internal/policyrules"
)

// KioskNotLocked is the apply reason a one-app kiosk carries when the agent cannot hold it.
// It names the real state (the device is not locked), not "applied", so the dashboard shows
// the rule as not enforced instead of trusting the agent's optimistic report.
const KioskNotLocked = "kiosk_not_locked"

// EffectivePolicyApply corrects an agent's enforcement report for a one-app kiosk that pins
// an app other than the agent: an agent without kiosk_single_v1 reports the rule applied
// while nothing is locked. published is the group's current published policy (zero Version
// when there is none). The correction runs on the read path, so it covers devices that
// already existed, enrolled later, moved into the group, or synced before the app upgrade;
// once the agent reports the capability the stored report is returned unchanged, so the
// device recovers on its own after the next sync.
func EffectivePolicyApply(d Device, published PublishedPolicy, agentHasSingleCapability bool) (policyApplyState *string, ruleStatus []byte) {
	ruleStatus = d.PolicyApplyDetail
	// Kiosk is an Android Device Owner hold: a Windows agent never applies it, and a retired
	// or releasing device is on its way out, so neither is "not locked".
	if d.Platform != "android" || d.RetiredAt != nil {
		return d.PolicyApplyState, ruleStatus
	}
	if published.Version == 0 || !policyrules.NeedsSingleAppKiosk(published.Rules) || agentHasSingleCapability {
		return d.PolicyApplyState, ruleStatus
	}
	if d.AppliedPolicyVersion == nil || *d.AppliedPolicyVersion != uint64(published.Version) {
		// The device has not applied this kiosk version, so the report is not about it.
		return d.PolicyApplyState, ruleStatus
	}
	// The device applied the pinned-one-app kiosk and cannot hold it.
	ruleStatus = appendKioskNotLocked(ruleStatus)
	// Only a bare "applied" is downgraded: pending or partial already show work remains.
	if d.PolicyApplyState != nil && *d.PolicyApplyState == "applied" {
		s := "failed"
		return &s, ruleStatus
	}
	return d.PolicyApplyState, ruleStatus
}

// appendKioskNotLocked sets the kiosk rule to failed/kiosk_not_locked, replacing any
// earlier kiosk entry (an optimistic "applied") so exactly one kiosk rule remains.
func appendKioskNotLocked(raw []byte) []byte {
	rules := []map[string]string{}
	if len(raw) > 0 {
		var detail struct {
			Rules []map[string]string `json:"rules"`
		}
		if json.Unmarshal(raw, &detail) == nil {
			rules = detail.Rules
		}
	}
	out := make([]map[string]string, 0, len(rules)+1)
	seen := false
	for _, r := range rules {
		if r["rule"] == "kiosk" {
			if seen {
				continue
			}
			seen = true
			out = append(out, map[string]string{"rule": "kiosk", "state": "failed", "reason": KioskNotLocked})
			continue
		}
		out = append(out, r)
	}
	if !seen {
		out = append(out, map[string]string{"rule": "kiosk", "state": "failed", "reason": KioskNotLocked})
	}
	body, _ := json.Marshal(map[string]any{"rules": out})
	return body
}
