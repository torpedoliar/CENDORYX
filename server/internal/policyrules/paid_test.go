package policyrules

import "testing"

func TestAddedPaidFeature(t *testing.T) {
	const multi = `{"kiosk":{"allowlist":["id.cendoryx.agent","com.a.app","com.b.app"],"layout":{"mode":"multi","columns":3}}}`
	const web = `{"web_filter":{"mode":"blocklist","domains":["a.com","b.com"]}}`
	const oem = `{"oem_config":{"package":"com.zebra.oemconfig.common","restrictions":{"a":1,"b":2}}}`
	cases := []struct {
		name, next, old, want string
	}{
		{"single kiosk", `{"kiosk":{"allowlist":["com.a.app"],"items":[{"type":"package","package":"com.a.app"}],"layout":{"mode":"single"}}}`, `{}`, ""},
		{"essential rules", `{"camera":{"disabled":true},"apps":{"blocked":["com.a.app"]},"web_filter":{"mode":"off","domains":[]},"location":{"mode":"off"}}`, `{}`, ""},
		{"new multi kiosk", multi, `{}`, "kiosk_multi"},
		{"kept multi kiosk, other change", `{"camera":{"disabled":true},` + multi[1:], multi, ""},
		{"app removed from multi kiosk", `{"kiosk":{"allowlist":["id.cendoryx.agent","com.a.app"],"layout":{"mode":"multi","columns":3}}}`, multi, ""},
		{"app added to multi kiosk", `{"kiosk":{"allowlist":["id.cendoryx.agent","com.a.app","com.c.app"],"layout":{"mode":"multi","columns":3}}}`, multi, "kiosk_multi"},
		{"multi kiosk restyled", `{"kiosk":{"allowlist":["id.cendoryx.agent","com.a.app","com.b.app"],"layout":{"mode":"multi","columns":4}}}`, multi, "kiosk_multi"},
		{"kiosk turned off", `{}`, multi, ""},
		{"new web filter", web, `{}`, "web_filter"},
		{"web filter kept", web, web, ""},
		{"web domain removed", `{"web_filter":{"mode":"blocklist","domains":["a.com"]}}`, web, ""},
		{"web mode changed", `{"web_filter":{"mode":"allowlist","domains":["a.com"]}}`, web, "web_filter"},
		{"new location", `{"location":{"mode":"on"}}`, `{}`, "location"},
		{"new oem", oem, `{}`, "oem_config"},
		{"oem key removed", `{"oem_config":{"package":"com.zebra.oemconfig.common","restrictions":{"a":1}}}`, oem, ""},
		{"oem value changed", `{"oem_config":{"package":"com.zebra.oemconfig.common","restrictions":{"a":9}}}`, oem, "oem_config"},
		{"vendor oemconfig via managed_config", `{"managed_config":{"package":"com.honeywell.oemconfig","restrictions":{"a":1}}}`, `{}`, "oem_config"},
		{"ordinary managed_config", `{"managed_config":{"package":"com.android.chrome","restrictions":{"a":1}}}`, `{}`, ""},
		{"new prerequisite", `{"kiosk":{"allowlist":["com.a.app"],"prerequisites":[{"for_type":"package","package":"com.a.app","release_id":"r"}]}}`, `{}`, "app_catalog"},
	}
	for _, c := range cases {
		if got := AddedPaidFeature([]byte(c.next), []byte(c.old)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
