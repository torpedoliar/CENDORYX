package updater

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// setup.ps1 ends a failed run with "<time>Z FAILED: <why>", which msiexec keeps in its log.
var (
	setupFailedLine = regexp.MustCompile(`\dZ FAILED: ([^\r\n]+)`)
	// The installed setup.ps1 may be an older one that logs without hiding passwords.
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(postgres://[^:\s]+:)[^@\s]+(@)`),
		regexp.MustCompile(`(?i)(PASSWORD\s+E?')(?:[^']|'')*('|$)`),
	}
)

const causeMarker = " [installer: "

// addInstallerCause appends the installer's own reason to a run that did not succeed and
// reports whether it did. The dashboard shows what follows the marker.
func (e *Engine) addInstallerCause(rec *RunRecord) bool {
	if rec.Status != "failed" && rec.Status != "rolled_back" || strings.Contains(rec.ErrorMessage, causeMarker) {
		return false
	}
	name := "msi-" + filepath.Base(rec.ID) + ".log"
	// A newer MSI moves older logs from the data folder to logs\ beside it.
	for _, dir := range []string{filepath.Join(e.cfg.DataDir, "updater-logs"), filepath.Join(e.cfg.DataDir, "..", "logs")} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		m := setupFailedLine.FindStringSubmatch(decodeMSILogBytes(raw))
		if m == nil {
			return false
		}
		cause := strings.TrimSpace(m[1])
		for _, p := range secretPatterns {
			cause = p.ReplaceAllString(cause, "${1}***${2}")
		}
		if r := []rune(cause); len(r) > 300 {
			cause = string(r[:300]) + "..."
		}
		rec.ErrorMessage += causeMarker + cause + "]"
		return true
	}
	return false
}

// backfillInstallerCauses adds the reason to failures an older updater recorded without it.
func (e *Engine) backfillInstallerCauses() {
	changed := false
	for i := range e.history {
		changed = e.addInstallerCause(&e.history[i]) || changed
	}
	if changed {
		e.saveHistoryLocked()
	}
}
