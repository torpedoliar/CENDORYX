package licenseserver

import (
	"os"
	"strings"
	"testing"
)

// A failed backup says why on screen instead of a generic server error.
func TestUIBackupFailureNamesTheCause(t *testing.T) {
	f := newGuardFixture(t, false)
	f.run(t, f.h.ownerEmail, f.h.ownerPass, f.h.ownerTOTP, `
  await tick();
  getEl('backup-run-now-btn').dispatch('click', {});
  await tick();
  const text = collectText(getEl('global-alert'));
  assert(text.includes('backup destination directory is not configured') && !text.includes('mengalami masalah'), 'cause not shown: ' + text);
`)
}

// The in-app backup runs pg_dump inside the License Server image.
func TestLicenseServerImageShipsPgDump(t *testing.T) {
	raw, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	_, stage, _ := strings.Cut(string(raw), "AS license-server")
	stage, _, _ = strings.Cut(stage, "\nFROM ")
	if !strings.Contains(stage, "postgresql16-client") {
		t.Fatal("license-server image has no pg_dump 16")
	}
}
