package policyrules

import "testing"

func TestValidateAcceptsSupportedRules(t *testing.T) {
	cases := []string{
		`{}`,
		`{"camera":{"disabled":true}}`,
		`{"camera":{"disabled":false}}`,
		`{"install":{"unknown_sources_blocked":true}}`,
		`{"kiosk":{"allowlist":[]}}`,
		`{"kiosk":{"allowlist":["com.android.settings"]}}`,
		`{"kiosk":{"allowlist":["com.example.app","org.other.pkg2"]}}`,
		`{"password":{"quality":"numeric","min_length":4}}`,
		`{"password":{"quality":"none"}}`,
		`{"camera":{"disabled":true},"password":{"quality":"complex","min_length":8},"install":{"unknown_sources_blocked":false},"kiosk":{"allowlist":["com.a.b"]}}`,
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
		{`{"kiosk":{}}`, "kiosk allowlist is required"},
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
