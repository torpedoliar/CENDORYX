package policyrules

import (
	"encoding/json"
	"reflect"
	"strings"
)

// paidParts returns the parts of a validated rules document that belong to a paid edition
// (docs/editions.md), keyed by license feature. Parts that are off or absent are omitted,
// so turning one off never counts as a change.
func paidParts(rules []byte) map[string]any {
	var root map[string]any
	if json.Unmarshal(rules, &root) != nil {
		return nil
	}
	out := map[string]any{}
	if wf, ok := root["web_filter"].(map[string]any); ok && wf["mode"] != "off" {
		out["web_filter"] = wf
	}
	if loc, ok := root["location"].(map[string]any); ok && loc["mode"] == "on" {
		out["location"] = loc
	}
	if oem := restrictedRule(root["oem_config"]); oem != nil {
		out["oem_config"] = oem
	}
	// Managed configuration of ordinary apps is not listed in editions.md and stays open.
	// Only the vendor OEMConfig apps (Zebra, Honeywell) are the OEMConfig row.
	if mc := restrictedRule(root["managed_config"]); mc != nil {
		if pkg, _ := mc["package"].(string); strings.Contains(strings.ToLower(pkg), "oemconfig") {
			out["oem_config_managed"] = mc
		}
	}
	kiosk, _ := root["kiosk"].(map[string]any)
	if pre, _ := kiosk["prerequisites"].([]any); len(pre) > 0 {
		out["app_catalog"] = pre
	}
	allow, _ := kiosk["allowlist"].([]any)
	items, _ := kiosk["items"].([]any)
	layout, _ := kiosk["layout"].(map[string]any)
	if len(allow) > 1 || len(items) > 1 || (layout["mode"] == "multi" && len(allow)+len(items) > 0) {
		multi := map[string]any{}
		for _, k := range []string{"allowlist", "items", "model_overrides", "layout"} {
			if v, ok := kiosk[k]; ok {
				multi[k] = v
			}
		}
		out["kiosk_multi"] = multi
	}
	return out
}

// LocationOn reports whether rules turn location tracking on.
func LocationOn(rules []byte) bool { return paidParts(rules)["location"] != nil }

// restrictedRule returns a configuration rule that actually sets something.
func restrictedRule(v any) map[string]any {
	rule, _ := v.(map[string]any)
	if r, _ := rule["restrictions"].(map[string]any); len(r) == 0 {
		return nil
	}
	return rule
}

// covered reports whether next only keeps or removes what base already had.
func covered(next, base any) bool {
	switch n := next.(type) {
	case map[string]any:
		b, ok := base.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range n {
			old, ok := b[k]
			if !ok || !covered(v, old) {
				return false
			}
		}
		return true
	case []any:
		b, ok := base.([]any)
		if !ok {
			return false
		}
		for _, v := range n {
			found := false
			for _, old := range b {
				if covered(v, old) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(next, base)
	}
}

// AddedPaidFeature names a paid feature that next adds or changes compared with every one
// of the existing rule documents, or "" when next only keeps or removes paid parts.
func AddedPaidFeature(next []byte, existing ...[]byte) string {
	parts := paidParts(next)
	for _, feature := range []string{"kiosk_multi", "app_catalog", "web_filter", "location", "oem_config", "oem_config_managed"} {
		part, ok := parts[feature]
		if !ok {
			continue
		}
		kept := false
		for _, old := range existing {
			if covered(part, paidParts(old)[feature]) {
				kept = true
				break
			}
		}
		if !kept {
			return strings.TrimSuffix(feature, "_managed")
		}
	}
	return ""
}
