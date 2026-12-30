//go:build linux

package updater_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

// The service account owns the data dir, so it can put its own folder, or a link, where the
// updater's dumps were. Root must remove nothing through either.
func TestOldDumpsOnlyInTheUpdatersOwnFolderAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	cfg := diskConfig(t)
	runs := []updater.RunRecord{{Status: "succeeded"}, {Status: "succeeded"}, {Status: "succeeded"}, {Status: "succeeded"}}
	dir := dumpFolder(t, cfg, runs)
	eng := updater.NewStoppedEngineForTest(cfg, license.KeyRing{}, noStop{t})
	refused := func(what, victim string) {
		t.Helper()
		if _, _, err := eng.OldDumps(); err == nil {
			t.Errorf("%s: listed", what)
		}
		if _, err := eng.DeleteOldDumps([]string{dumpAt(1)}); err == nil {
			t.Errorf("%s: deleted", what)
		}
		eng.PruneOldDumps()
		if _, err := os.Stat(victim); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}

	if err := os.Chown(dir, 1000, 1000); err != nil {
		t.Fatal(err)
	}
	refused("folder of another account", filepath.Join(dir, dumpAt(1)))

	if err := os.Chown(dir, 0, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	refused("group writable folder", filepath.Join(dir, dumpAt(1)))
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	moved := dir + ".moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, dir); err != nil {
		t.Fatal(err)
	}
	refused("link in place of the folder", filepath.Join(moved, dumpAt(1)))
}
