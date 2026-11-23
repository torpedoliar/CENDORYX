package buildinfo

import "testing"

func TestCurrentDefaults(t *testing.T) {
	origV, origC, origB := Version, Commit, BuiltAt
	t.Cleanup(func() {
		Version, Commit, BuiltAt = origV, origC, origB
	})

	Version, Commit, BuiltAt = "", "", ""
	got := Current()
	if got.Version != "dev" || got.Commit != "" || got.BuiltAt != "" {
		t.Fatalf("Current() with empty vars = %+v, want Version=dev", got)
	}

	Version, Commit, BuiltAt = " 0.2.0-rc1 ", " abc123def456 ", " 2026-11-23T00:00:00Z "
	got = Current()
	if got.Version != "0.2.0-rc1" || got.Commit != "abc123def456" || got.BuiltAt != "2026-11-23T00:00:00Z" {
		t.Fatalf("Current() with injected vars = %+v", got)
	}
}
