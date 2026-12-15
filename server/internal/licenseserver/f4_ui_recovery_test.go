package licenseserver

import (
	"strings"
	"testing"
)

// Task 14 Central UI: a task needing manual recovery or a manual check shows that state (and
// the pre-upgrade backup basename when reported), and the console never offers an automatic
// MSI downgrade for it.
func TestUIInstallationTaskRecoveryState(t *testing.T) {
	appJS := readEmbeddedFile(t, "ui/app.js")
	for _, needle := range []string{
		"manual_recovery_required: ['Perlu pemulihan manual', 'bad']",
		"manual_check_required: ['Perlu pemeriksaan manual', 'warn']",
		"taskBackupRef",
		"Backup pra-upgrade: ",
	} {
		if !strings.Contains(appJS, needle) {
			t.Fatalf("app.js missing %s", needle)
		}
	}
	// The backup reference is displayed only as a basename.
	refFn := appJS[strings.Index(appJS, "function taskBackupRef"):]
	refFn = refFn[:strings.Index(refFn, "\n  }")]
	for _, guard := range []string{`ref.includes('/')`, `ref.includes('\\')`} {
		if !strings.Contains(refFn, guard) {
			t.Fatalf("taskBackupRef must drop paths, missing %s", guard)
		}
	}
	// No automatic downgrade control anywhere in the console UI: no handler, button label or
	// onclick path that would run one (the word may appear in an explanatory comment).
	for _, forbidden := range []string{"rollbackTask", "restoreBackup", "onclick = downgrade", "'Downgrade'", "'Turunkan versi'"} {
		if strings.Contains(appJS, forbidden) {
			t.Fatalf("app.js must not offer an automatic downgrade: %s", forbidden)
		}
	}
	if strings.Contains(appJS, "downgrade(") || strings.Contains(appJS, "function downgrade") {
		t.Fatal("app.js defines a downgrade control")
	}
}
