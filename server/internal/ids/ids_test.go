package ids

import "testing"

func TestIsUUID(t *testing.T) {
	valid := []string{
		"00000000-0000-0000-0000-000000000011",
		"3F2504E0-4F89-11D3-9A0C-0305E82C3301",
	}
	for _, s := range valid {
		if !IsUUID(s) {
			t.Errorf("rejected valid uuid %q", s)
		}
	}
	invalid := []string{"", "short", "00000000-0000-0000-0000-00000000001", "00000000-0000-0000-0000-0000000000111",
		"000000000000000000000000000000000011", "zzzzzzzz-0000-0000-0000-000000000011",
		"00000000_0000-0000-0000-000000000011", " 00000000-0000-0000-0000-000000000011"}
	for _, s := range invalid {
		if IsUUID(s) {
			t.Errorf("accepted invalid uuid %q", s)
		}
	}
}
