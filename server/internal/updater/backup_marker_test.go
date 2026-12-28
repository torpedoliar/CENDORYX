package updater

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

const backupPhrase = "the backup before it did not succeed"

// Cut from a real verbose log of the 0.4.0 MSI (paths replaced, command shortened). Windows
// Installer prints both lines whether or not RunPreUpgrade runs; during an upgrade the removal
// of 0.4.0 adds them to the new version's log.
const oldPackageDump = `MSI (s) (F4:44) [21:43:18:868]: PROPERTY CHANGE: Adding RunPreUpgrade property. Its value is '"[System32]powershell.exe" -NoProfile -Command "& '[App]setup.ps1' -Mode preupgrade; if ($LASTEXITCODE -ne 0) { $m = 'ERROR the update was stopped: the backup before it did not succeed, so nothing was replaced.'; $m; exit 1 }"'.
Property(S): RunPreUpgrade = "[System32]powershell.exe" -NoProfile -Command "& '[App]setup.ps1' -Mode preupgrade; if ($LASTEXITCODE -ne 0) { $m = 'ERROR the update was stopped: the backup before it did not succeed, so nothing was replaced.'; $m; exit 1 }"
`

const migrationFailed = `WixQuietExec:  2026-12-25T14:00:00Z FAILED: 0071_notification_read.sql: relation already exists
Action ended 14:00:00: INSTALL. Return value 3.
MSI (s) (F4:44) [14:00:00:000]: Windows Installer installed the product. Installation success or error status: 1603.
`

const backupFailed = `WixQuietExec:  2026-12-25T13:46:00Z FAILED: backups is a file
WixQuietExec:  ERROR the update was stopped: the backup before it did not succeed, so nothing was replaced. Fix the cause logged above, then run the installer again.
MSI (s) (F4:44) [13:46:00:000]: Windows Installer installed the product. Installation success or error status: 1603.
`

func utf16Log(text string) []byte {
	out := []byte{0xFF, 0xFE}
	for _, u := range utf16.Encode([]rune(strings.ReplaceAll(text, "\n", "\r\n"))) {
		out = binary.LittleEndian.AppendUint16(out, u)
	}
	return out
}

func TestBackupFailureReadFromInstallerOutputOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.4.0"}`))
	}))
	defer srv.Close()

	for name, tc := range map[string]struct {
		log          string
		backupFailed bool
	}{
		"backup succeeded, migration failed": {log: oldPackageDump + migrationFailed},
		"backup failed":                      {log: oldPackageDump + backupFailed, backupFailed: true},
	} {
		t.Run(name, func(t *testing.T) {
			e := &Engine{cfg: Config{DataDir: t.TempDir(), ReadyURL: srv.URL, VersionURL: srv.URL}, reconcileTimeout: 20 * time.Second}
			logPath := filepath.Join(e.cfg.DataDir, "msi.log")
			if err := os.WriteFile(logPath, utf16Log(tc.log), 0o600); err != nil {
				t.Fatal(err)
			}
			pending := pendingMSIUpdate{RunID: "run-1", FromVersion: "0.4.0", ToVersion: "0.5.0", LogPath: logPath, StartedAt: time.Now().UTC()}
			if err := writeJSONAtomic(e.pendingPath(), pending); err != nil {
				t.Fatal(err)
			}
			if err := e.ReconcilePending(context.Background()); err != nil {
				t.Fatal(err)
			}
			h := e.History()
			if len(h) != 1 || h[0].Status == "succeeded" {
				t.Fatalf("history = %+v, want one unsuccessful run", h)
			}
			if got := strings.HasPrefix(h[0].ErrorMessage, "pre-update backup failed"); got != tc.backupFailed {
				t.Fatalf("message %q: backup failure = %v, want %v", h[0].ErrorMessage, got, tc.backupFailed)
			}
		})
	}
}

// Installed 0.4.0 updaters search the whole tail of the log for the phrase, so the 0.5.0 MSI has
// to keep it out of that tail unless the backup really failed.
func TestMSIKeepsBackupPhraseFromOldUpdaters(t *testing.T) {
	read := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "deploy", "windows", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	// The new package's own dump quotes the command; the command still prints the whole phrase.
	wxs := read("cendoryx-server.wxs")
	if strings.Contains(wxs, backupPhrase) {
		t.Error("cendoryx-server.wxs spells the marker phrase: every verbose log would contain it")
	}
	if !strings.Contains(strings.ReplaceAll(wxs, "' + '", ""), backupPhrase) {
		t.Error("cendoryx-server.wxs no longer prints the marker phrase when the backup fails")
	}

	// The old package's dump cannot be changed: setup.ps1 has to push it out of the tail.
	setup := read("setup.ps1")
	m := regexp.MustCompile(`\('\.' \* (\d+)\)\s+foreach \(\$i in 1\.\.(\d+)\)`).FindStringSubmatch(setup)
	if m == nil || !strings.Contains(setup, "if ($Mode -eq 'install') { PadUpdaterLog }\n    Log ('FAILED: '") {
		t.Fatal("setup.ps1 does not pad the log before it reports a failed install")
	}
	width, _ := strconv.Atoi(m[1])
	lines, _ := strconv.Atoi(m[2])
	padding := strings.Repeat(strings.Repeat(".", width)+"\n", lines)

	path := filepath.Join(t.TempDir(), "msi.log")
	if err := os.WriteFile(path, utf16Log(oldPackageDump+padding+migrationFailed), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := readLogTail(path)
	if err != nil {
		t.Fatal(err)
	}
	tail := decodeMSILogBytes(raw)
	if strings.Contains(tail, backupPhrase) || !strings.Contains(tail, "Z FAILED: 0071_") {
		t.Fatal("the old updater would still read the old package's dump, or lose the reason")
	}
}
