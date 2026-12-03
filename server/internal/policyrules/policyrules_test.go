package policyrules

import (
	"strings"
	"testing"
)

func TestValidateAcceptsSupportedRules(t *testing.T) {
	cases := []string{
		`{}`,
		`{"camera":{"disabled":true}}`,
		`{"camera":{"disabled":false}}`,
		`{"install":{"unknown_sources_blocked":true}}`,
		`{"kiosk":{"allowlist":[]}}`,
		`{"kiosk":{"allowlist":["com.android.settings"]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent","org.other.pkg2"]}}`,
		`{"kiosk":{"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.sli.qc"}]}}`,
		`{"kiosk":{"items":[{"type":"category","category":"camera"}],"layout":{"mode":"single"}}}`,
		`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra Technologies","model":"TC52","category":"camera","package":"com.zebra.camera"}]}}`,
		`{"kiosk":{"allowlist":["id.cendoryx.agent","com.sli.qc"],"items":[{"type":"category","category":"browser"},{"type":"package","package":"com.sli.qc"}]}}`,
		`{"password":{"quality":"numeric","min_length":4}}`,
		`{"password":{"quality":"none"}}`,
		`{"usb":{"blocked":true}}`,
		`{"usb":{"blocked":false}}`,
		`{"bluetooth":{"blocked":true}}`,
		`{"status_bar":{"disabled":true}}`,
		`{"developer_options":{"blocked":true}}`,
		`{"screen_capture":{"blocked":true}}`,
		`{"factory_reset":{"blocked":true}}`,
		`{"auto_time":{"required":true}}`,
		`{"location":{"mode":"on"}}`,
		`{"location":{"mode":"off"}}`,
		`{"web_filter":{"mode":"blocklist","domains":["ads.example.com","badsite.example"]}}`,
		`{"web_filter":{"mode":"allowlist","domains":["corp.example.com"]}}`,
		`{"web_filter":{"mode":"off","domains":[]}}`,
		`{"oem_config":{"package":"com.zebra.oemconfig.common","restrictions":{"mx_mode":"off"}}}`,
		`{"oem_config":{"package":"com.symbol.mxmf","restrictions":{"int":7,"bool":true,"str":"x"}}}`,
		`{"oem_config":{"package":"com.a.b","restrictions":{}}}`,
		`{"camera":{"disabled":true},"password":{"quality":"complex","min_length":8},"install":{"unknown_sources_blocked":false},"kiosk":{"allowlist":["com.a.b"]},"usb":{"blocked":true},"bluetooth":{"blocked":true},"status_bar":{"disabled":false},"developer_options":{"blocked":true},"screen_capture":{"blocked":false},"factory_reset":{"blocked":true},"auto_time":{"required":true}}`,
	}
	for _, rules := range cases {
		if err := Validate([]byte(rules)); err != nil {
			t.Errorf("Validate(%s) = %v, want nil", rules, err)
		}
	}
}

func TestValidateRejectsUnknownAndMalformedRules(t *testing.T) {
	cases := []struct{ rules, want string }{
		{`[]`, "must be a single JSON object"},
		{`"camera"`, "must be a single JSON object"},
		{`{"probe":true}`, `unknown rule "probe"`},
		{`{"camera":{"disabled":"yes"}}`, "camera disabled must be true or false"},
		{`{"camera":{}}`, "camera disabled must be true or false"},
		{`{"camera":{"disabled":true,"extra":1}}`, `camera unknown field "extra"`},
		{`{"camera":"disabled"}`, "camera must be a JSON object"},
		{`{"install":{"blocked":true}}`, `install unknown field "blocked"`},
		{`{"kiosk":{"allowlist":"com.a"}}`, "kiosk allowlist must be an array"},
		{`{"kiosk":{}}`, "kiosk allowlist or items is required"},
		{`{"kiosk":{"allowlist":["not a package!"]}}`, `entry "not a package!" is not a valid package name`},
		{`{"kiosk":{"allowlist":[".leading.dot"]}}`, "not a valid package name"},
		{`{"kiosk":{"allowlist":["1digit.start"]}}`, "not a valid package name"},
		{`{"kiosk":{"allowlist":["com.a.b","com.a.b"]}}`, `repeats "com.a.b"`},
		{`{"password":{}}`, "password quality is required"},
		{`{"password":{"quality":"unguessable"}}`, "password quality must be one of"},
		{`{"password":{"quality":2}}`, "password quality must be one of"},
		{`{"password":{"quality":"numeric","min_length":"4"}}`, "password min_length must be an integer"},
		{`{"password":{"quality":"numeric","min_length":4.5}}`, "password min_length must be an integer"},
		{`{"password":{"quality":"numeric","min_length":0}}`, "password min_length must be an integer"},
		{`{"password":{"quality":"numeric","min_length":65}}`, "password min_length must be an integer"},
		{`{"password":{"quality":"none","min_length":4}}`, "min_length needs a quality other than none"},
		{`{"password":{"quality":"numeric","extra":1}}`, `password unknown field "extra"`},
		// ADR 0048: the single-boolean restriction rules each carry exactly one knob.
		{`{"usb":{"blocked":"yes"}}`, "usb blocked must be true or false"},
		{`{"usb":{}}`, "usb blocked must be true or false"},
		{`{"usb":{"blocked":true,"extra":1}}`, `usb unknown field "extra"`},
		{`{"usb":{"unknown_sources_blocked":true}}`, `usb unknown field "unknown_sources_blocked"`},
		{`{"bluetooth":{"blocked":1}}`, "bluetooth blocked must be true or false"},
		{`{"status_bar":{"blocked":true}}`, `status_bar unknown field "blocked"`},
		{`{"status_bar":{"disabled":0}}`, "status_bar disabled must be true or false"},
		{`{"developer_options":{}}`, "developer_options blocked must be true or false"},
		{`{"screen_capture":{"blocked":null}}`, "screen_capture blocked must be true or false"},
		{`{"factory_reset":{"blocked":"true"}}`, "factory_reset blocked must be true or false"},
		{`{"auto_time":{"required":2}}`, "auto_time required must be true or false"},
		{`{"auto_time":{"blocked":true}}`, `auto_time unknown field "blocked"`},
		{`{"location":{"mode":"always"}}`, "location mode must be on or off"},
		{`{"location":{}}`, "location mode must be on or off"},
		{`{"location":{"on":true}}`, `location unknown field "on"`},
		{`{"web_filter":{"mode":"block"}}`, "web_filter mode must be off, blocklist or allowlist"},
		{`{"web_filter":{"mode":"blocklist"}}`, "web_filter domains is required"},
		{`{"web_filter":{"mode":"blocklist","domains":["UPPER.example"]}}`, `domain "UPPER.example" is not a valid domain name`},
		{`{"web_filter":{"mode":"blocklist","domains":["bad site.example"]}}`, `is not a valid domain name`},
		{`{"web_filter":{"mode":"blocklist","domains":["*.example.com"]}}`, `is not a valid domain name`},
		{`{"oem_config":{"restrictions":{}}}`, "oem_config package is required"},
		{`{"oem_config":{"package":"not a package","restrictions":{}}}`, "oem_config package must be a valid package name"},
		{`{"oem_config":{"package":"com.a.b"}}`, "oem_config restrictions is required"},
		{`{"oem_config":{"package":"com.a.b","restrictions":"x"}}`, "oem_config restrictions must be a JSON object"},
		{`{"oem_config":{"package":"com.a.b","restrictions":{"nested":{"a":1}}}}`, "nested values are unsupported"},
		{`{"oem_config":{"package":"com.a.b","restrictions":{"arr":[1,2]}}}`, "nested values are unsupported"},
	}
	for _, c := range cases {
		err := Validate([]byte(c.rules))
		if err == nil {
			t.Errorf("Validate(%s) = nil, want error containing %q", c.rules, c.want)
			continue
		}
		if !contains(err.Error(), c.want) {
			t.Errorf("Validate(%s) = %q, want it to contain %q", c.rules, err.Error(), c.want)
		}
	}
}

func TestValidateRejectsTooManyKioskPackages(t *testing.T) {
	rules := `{"kiosk":{"allowlist":[`
	for i := 0; i <= MaxKioskPackages; i++ {
		if i > 0 {
			rules += ","
		}
		rules += `"com.p` + string(rune('a'+i%26)) + `.` + itoa(i) + `"`
	}
	rules += `]}}`
	err := Validate([]byte(rules))
	if err == nil || !contains(err.Error(), "at most") {
		t.Fatalf("Validate = %v, want an at-most error", err)
	}
}

func contains(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0)
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// The rejection names the rules the validator accepts; every accepted rule must appear in
// that list, otherwise the message misleads whoever is authoring a policy. It omitted
// location and web_filter until T13.d found the drift.
func TestUnknownRuleMessageNamesEverySupportedRule(t *testing.T) {
	err := Validate([]byte(`{"probe":true}`))
	if err == nil {
		t.Fatal("Validate(probe) accepted an unknown rule")
	}
	msg := err.Error()
	for _, rule := range []string{
		"auto_time", "bluetooth", "camera", "developer_options", "factory_reset",
		"install", "kiosk", "location", "oem_config", "password", "screen_capture",
		"status_bar", "usb", "web_filter",
	} {
		if !strings.Contains(msg, rule) {
			t.Errorf("unknown-rule message omits %q: %s", rule, msg)
		}
	}
}

func TestValidateAppsBlocklist(t *testing.T) {
	for _, ok := range []string{
		`{"apps":{"blocked":[]}}`,
		`{"apps":{"blocked":["com.example.game","org.video.player"]}}`,
	} {
		if err := Validate([]byte(ok)); err != nil {
			t.Errorf("Validate(%s) = %v, want nil", ok, err)
		}
	}
	for _, tc := range []struct{ rules, want string }{
		{`{"apps":{}}`, "apps blocked is required"},
		{`{"apps":{"blocked":"com.a"}}`, "apps blocked must be an array"},
		{`{"apps":{"blocked":["not a package"]}}`, "not a valid package name"},
		{`{"apps":{"blocked":["com.a.b","com.a.b"]}}`, `repeats "com.a.b"`},
		{`{"apps":{"blocked":["id.cendoryx.agent"]}}`, "cannot be blocked"},
		{`{"apps":{"blocked":["android"]}}`, "cannot be blocked"},
		{`{"apps":{"blocked":[],"allow":[]}}`, `apps unknown field "allow"`},
	} {
		err := Validate([]byte(tc.rules))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Validate(%s) = %v, want error containing %q", tc.rules, err, tc.want)
		}
	}
}

func TestValidateKioskExitPin(t *testing.T) {
	salt := "AAECAwQFBgcICQoLDA0ODw=="                     // 16 bytes
	hash := "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=" // 32 bytes
	ok := `{"kiosk":{"allowlist":["com.a.b"],"exit_pin":{"salt":"` + salt + `","hash":"` + hash + `","iterations":120000}}}`
	if err := Validate([]byte(ok)); err != nil {
		t.Fatalf("valid exit_pin refused: %v", err)
	}
	for _, tc := range []struct{ pin, want string }{
		{`{"salt":"` + salt + `","hash":"` + hash + `","iterations":1000}`, "iterations must be"},
		{`{"salt":"AAEC","hash":"` + hash + `","iterations":120000}`, "salt must be 16 bytes"},
		{`{"salt":"` + salt + `","hash":"AAEC","iterations":120000}`, "hash must be 32 bytes"},
		{`{"salt":"` + salt + `","hash":"` + hash + `","iterations":120000,"pin":"1234"}`, `unknown field "pin"`},
		{`"1234"`, "exit_pin must be a JSON object"},
	} {
		err := Validate([]byte(`{"kiosk":{"allowlist":[],"exit_pin":` + tc.pin + `}}`))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("exit_pin %s = %v, want %q", tc.pin, err, tc.want)
		}
	}
}

func TestValidateKioskLayout(t *testing.T) {
	valid := `{"kiosk":{"allowlist":["id.cendoryx.agent","com.android.chrome"],"layout":{"mode":"multi","columns":3,"tile":"l","wallpaper":"blueprint","header_title":"Quality Control","show_logo":true,"strip":{"operator":true,"battery":true,"wifi":true,"clock":true,"end_shift":false}}}}`
	if err := Validate([]byte(valid)); err != nil {
		t.Fatalf("valid layout refused: %v", err)
	}
	partial := `{"kiosk":{"allowlist":["com.a.b"],"layout":{"mode":"single","header_title":"Line 1"}}}`
	if err := Validate([]byte(partial)); err != nil {
		t.Fatalf("partial layout refused: %v", err)
	}
	for _, tc := range []struct{ layout, want string }{
		{`"multi"`, "kiosk layout must be a JSON object"},
		{`{"mode":"grid"}`, "kiosk layout mode"},
		{`{"columns":1}`, "kiosk layout columns"},
		{`{"columns":5}`, "kiosk layout columns"},
		{`{"columns":2.5}`, "kiosk layout columns"},
		{`{"tile":"xl"}`, "kiosk layout tile"},
		{`{"wallpaper":"ocean"}`, "kiosk layout wallpaper"},
		{`{"header_title":"01234567890123456789012345678"}`, "kiosk layout header_title"},
		{`{"header_title":123}`, "kiosk layout header_title"},
		{`{"show_logo":"yes"}`, "kiosk layout show_logo"},
		{`{"show_logo":null}`, "kiosk layout show_logo"},
		{`{"strip":"all"}`, "kiosk layout strip must be a JSON object"},
		{`{"strip":{"operator":"yes"}}`, "kiosk layout strip operator"},
		{`{"strip":{"sound":true}}`, `unknown field "sound"`},
		{`{"theme":"dark"}`, `unknown field "theme"`},
	} {
		err := Validate([]byte(`{"kiosk":{"allowlist":[],"layout":` + tc.layout + `}}`))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("layout %s = %v, want error containing %q", tc.layout, err, tc.want)
		}
	}
}

func TestValidateKioskItemsAndModelOverrides(t *testing.T) {
	for _, bad := range []struct{ rules, want string }{
		{`{"kiosk":{"items":"bad"}}`, "kiosk items must be an array"},
		{`{"kiosk":{"items":[null]}}`, "kiosk items entry must be a JSON object"},
		{`{"kiosk":{"items":[{}]}}`, "type is required"},
		{`{"kiosk":{"items":[{"type":"intent"}]}}`, "type must be package or category"},
		{`{"kiosk":{"items":[{"type":"package"}]}}`, "package is required"},
		{`{"kiosk":{"items":[{"type":"package","package":"bad pkg"}]}}`, "not a valid package name"},
		{`{"kiosk":{"items":[{"type":"package","package":"com.a.b","category":"camera"}]}}`, `unknown field "category"`},
		{`{"kiosk":{"items":[{"type":"package","package":"com.a.b"},{"type":"package","package":"com.a.b"}]}}`, `repeats package "com.a.b"`},
		{`{"kiosk":{"items":[{"type":"category"}]}}`, "category is required"},
		{`{"kiosk":{"items":[{"type":"category","category":"games"}]}}`, "unsupported"},
		{`{"kiosk":{"items":[{"type":"category","category":"camera","package":"com.a.b"}]}}`, `unknown field "package"`},
		{`{"kiosk":{"items":[{"type":"category","category":"camera"},{"type":"category","category":"camera"}]}}`, `repeats category "camera"`},
		{`{"kiosk":{"items":[],"model_overrides":"bad"}}`, "model_overrides must be an array"},
		{`{"kiosk":{"items":[],"model_overrides":[{"manufacturer":"Zebra","model":"TC52","category":"camera"}]}}`, "package is required"},
		{`{"kiosk":{"items":[],"model_overrides":[{"manufacturer":" ","model":"TC52","category":"camera","package":"com.zebra.cam"}]}}`, "manufacturer must be 1..64"},
		{`{"kiosk":{"items":[],"model_overrides":[{"manufacturer":"Zebra","model":"` + strings.Repeat("m", 65) + `","category":"camera","package":"com.zebra.cam"}]}}`, "model must be 1..64"},
		{`{"kiosk":{"items":[],"model_overrides":[{"manufacturer":"Zebra","model":"TC52","category":"unknown","package":"com.zebra.cam"}]}}`, "unsupported"},
		{`{"kiosk":{"items":[],"model_overrides":[{"manufacturer":"Zebra","model":"TC52","category":"camera","package":"android"}]}}`, "cannot be used as an override"},
		{`{"kiosk":{"items":[],"model_overrides":[{"manufacturer":"Zebra","model":"TC52","category":"camera","package":"com.a.one"},{"manufacturer":" zebra ","model":"tc52","category":"camera","package":"com.a.two"}]}}`, "repeats"},
		{`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}]},"apps":{"blocked":["com.sli.qc"]}}`, "cannot be both kiosk-allowed and blocked"},
		{`{"kiosk":{"items":[{"type":"category","category":"camera"}],"model_overrides":[{"manufacturer":"Zebra","model":"TC52","category":"camera","package":"com.zebra.cam"}]},"apps":{"blocked":["com.zebra.cam"]}}`, "cannot be both kiosk-allowed and blocked"},
		{`{"kiosk":{"allowlist":["com.a.b","com.c.d"]}}`, "multi-app kiosk requires id.cendoryx.agent"},
		{`{"kiosk":{"items":[{"type":"category","category":"camera"},{"type":"package","package":"com.sli.qc"}],"layout":{"mode":"single"}}}`, "kiosk single mode allows at most 1 item"},
	} {
		err := Validate([]byte(bad.rules))
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("Validate(%s) = %v, want substring %q", bad.rules, err, bad.want)
		}
	}
}

func TestValidateKioskPrerequisites(t *testing.T) {
	relA := "00000000-0000-0000-0000-0000000000a1"
	relB := "00000000-0000-0000-0000-0000000000a2"
	valid := `{"kiosk":{"items":[{"type":"category","category":"notes"},{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"category","category":"notes","release_id":"` + relA + `"},{"for_type":"package","package":"com.sli.qc","release_id":"` + relB + `"}]}}`
	if err := Validate([]byte(valid)); err != nil {
		t.Fatalf("valid prerequisites refused: %v", err)
	}
	if !HasKioskPrerequisites([]byte(valid)) {
		t.Fatalf("HasKioskPrerequisites = false, want true")
	}

	for _, bad := range []struct{ rules, want string }{
		{`{"kiosk":{"items":[],"prerequisites":"bad"}}`, "prerequisites must be an array"},
		{`{"kiosk":{"allowlist":["com.sli.qc"],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":"` + relA + `"}]}}`, "requires items"},
		{`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":"not-uuid"}]}}`, "valid UUID"},
		{`{"kiosk":{"items":[{"type":"package","package":"id.cendoryx.agent"}],"prerequisites":[{"for_type":"package","package":"id.cendoryx.agent","release_id":"` + relA + `"}]}}`, "is protected"},
		{`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.other","release_id":"` + relA + `"}]}}`, "not in kiosk items"},
		{`{"kiosk":{"items":[{"type":"category","category":"notes"}],"prerequisites":[{"for_type":"category","category":"camera","release_id":"` + relA + `"}]}}`, "not in kiosk items"},
		{`{"kiosk":{"items":[{"type":"package","package":"com.sli.qc"}],"prerequisites":[{"for_type":"package","package":"com.sli.qc","release_id":"` + relA + `"},{"for_type":"package","package":"com.sli.qc","release_id":"` + relB + `"}]}}`, "repeats package"},
		{`{"kiosk":{"items":[{"type":"category","category":"notes"}],"prerequisites":[{"for_type":"category","category":"notes","release_id":"` + relA + `"},{"for_type":"category","category":"notes","release_id":"` + relB + `"}]}}`, "repeats category"},
		{`{"kiosk":{"items":[{"type":"category","category":"notes"}],"prerequisites":[{"for_type":"intent","release_id":"` + relA + `"}]}}`, "for_type must be package or category"},
	} {
		err := Validate([]byte(bad.rules))
		if err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("Validate(%s) = %v, want %q", bad.rules, err, bad.want)
		}
	}
}
