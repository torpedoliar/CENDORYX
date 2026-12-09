package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStripVersionVAndMSICachePathSafety(t *testing.T) {
	if got := stripVersionV("v1.2.3"); got != "1.2.3" {
		t.Fatalf("stripVersionV(v1.2.3) = %q, want 1.2.3", got)
	}
	if got := stripVersionV("dev"); got != "dev" {
		t.Fatalf("stripVersionV(dev) = %q, want dev", got)
	}
	for _, bad := range []string{"../1.0.0", "1.0.0/../../evil", `1.0.0\evil`, "1.0.0..1", "1.0.0 evil", "1.0.0\n"} {
		if got := stripVersionV(bad); got != "" {
			t.Fatalf("stripVersionV(%q) = %q, want empty", bad, got)
		}
		if got := msiCacheFilename(bad); got != "" {
			t.Fatalf("msiCacheFilename(%q) = %q, want empty", bad, got)
		}
		if got := msiCachePath(t.TempDir(), bad); got != "" {
			t.Fatalf("msiCachePath(%q) = %q, want empty", bad, got)
		}
	}

	if got := msiCacheFilename("v1.2.3-rc.1+build.5"); got != "cendoryx-server-1.2.3-rc.1+build.5-x64.msi" {
		t.Fatalf("msiCacheFilename valid semver = %q", got)
	}
	if got := msiCacheFilename("not-semver"); got != "" {
		t.Fatalf("msiCacheFilename(not-semver) = %q, want empty", got)
	}

	dataDir := t.TempDir()
	srcMSI := filepath.Join(t.TempDir(), "src.msi")
	if err := os.WriteFile(srcMSI, []byte("msi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cacheWindowsMSI(dataDir, srcMSI, "../../evil", "0.1.0"); err == nil {
		t.Fatal("cacheWindowsMSI unexpectedly accepted traversal version")
	}
	cached, err := cacheWindowsMSI(dataDir, srcMSI, "0.2.0", "0.1.0")
	if err != nil {
		t.Fatalf("cacheWindowsMSI valid version: %v", err)
	}
	wantPrefix := filepath.Clean(msiCacheDir(dataDir)) + string(filepath.Separator)
	if filepath.Dir(cached)+string(filepath.Separator) != wantPrefix {
		t.Fatalf("cached MSI path %q escaped %q", cached, wantPrefix)
	}
}
