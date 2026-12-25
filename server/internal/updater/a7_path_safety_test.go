package updater

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// The installed version's MSI is what Windows Installer repairs from: newer files left by
// failed updates must never push it out of the cache, and the cache must stay bounded.
func TestPruneMSICacheKeepsTheInstalledSource(t *testing.T) {
	defer func() { installerSourcesFn = installerSources }()
	unreadable := errors.New("access denied")
	for name, tc := range map[string]struct {
		from    string
		source  string // version Windows Installer reads from
		err     error
		refused bool
		left    int
	}{
		"version known":                         {from: "0.4.0", left: 2},
		"version unknown, installer knows":      {source: "0.4.0", left: 2},
		"version wrong, installer knows":        {from: "0.4.1", source: "0.4.0", left: 3},
		"version known, installer unreadable":   {from: "0.4.0", err: unreadable, left: 2},
		"neither known: refuse, remove nothing": {err: unreadable, refused: true, left: 5},
	} {
		installerSourcesFn = func(string) ([]string, error) {
			if tc.source == "" {
				return nil, tc.err
			}
			return []string{strings.ToUpper(msiCacheFilename(tc.source))}, tc.err
		}
		dataDir := t.TempDir()
		src := filepath.Join(t.TempDir(), "in.msi")
		if err := os.WriteFile(src, []byte("msi"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(msiCacheDir(dataDir), 0o750); err != nil {
			t.Fatal(err)
		}
		// Installed first, then four failed updates.
		for i, ver := range []string{"0.4.0", "0.4.1", "0.4.2", "0.4.3", "0.4.4"} {
			p := msiCachePath(dataDir, ver)
			if err := os.WriteFile(p, []byte("msi"), 0o600); err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(time.Duration(i-9) * time.Hour)
			if err := os.Chtimes(p, at, at); err != nil {
				t.Fatal(err)
			}
		}
		_, err := cacheWindowsMSI(dataDir, src, "0.5.0", tc.from)
		if (err != nil) != tc.refused {
			t.Errorf("%s: err = %v", name, err)
		}
		if _, err := os.Stat(msiCachePath(dataDir, "0.4.0")); err != nil {
			t.Errorf("%s: installed MSI removed: %v", name, err)
		}
		if held, _ := filepath.Glob(filepath.Join(msiCacheDir(dataDir), "*.msi")); len(held) != tc.left {
			t.Errorf("%s: %d packages left, want %d", name, len(held), tc.left)
		}
	}
}
