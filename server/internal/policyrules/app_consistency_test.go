package policyrules

import "testing"

func TestValidateAppRuleConsistency(t *testing.T) {
	for _, tc := range []struct {
		name, rules string
		valid       bool
	}{
		{"overlap", `{"kiosk":{"allowlist":["com.android.chrome"]},"apps":{"blocked":["com.android.chrome"]}}`, false},
		{"missing launcher", `{"kiosk":{"allowlist":["com.android.chrome","com.example.work"]}}`, false},
		{"blocked launcher", `{"apps":{"blocked":["id.cendoryx.agent"]}}`, false},
		{"multi", `{"kiosk":{"allowlist":["id.cendoryx.agent","com.android.chrome"]},"apps":{"blocked":["com.example.game"]}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := Validate([]byte(tc.rules)); (err == nil) != tc.valid {
				t.Fatalf("Validate = %v; want valid=%t", err, tc.valid)
			}
		})
	}
}
