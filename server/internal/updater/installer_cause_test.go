package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 0.3.0 recorded only "msi installation failed"; the updater installed later adds the cause.
func TestBackfillInstallerCause(t *testing.T) {
	root := t.TempDir()
	data, logs := filepath.Join(root, "data"), filepath.Join(root, "logs")
	for _, d := range []string{data, logs} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	history := `[{"id":"run-1","status":"rolled_back","error_message":"msi installation failed with status 1603"},
		{"id":"run-2","status":"succeeded"}]`
	log := "WixQuietExec:  2026-12-25T13:46:00Z FAILED: psql -c ALTER ROLE x PASSWORD 'hunter2' and postgres://u:s3cret@host failed\r\n"
	for path, text := range map[string]string{
		filepath.Join(data, "updater-history.json"): history,
		filepath.Join(logs, "msi-run-1.log"):        log, // where the newer MSI moves it
		filepath.Join(logs, "msi-run-2.log"):        log,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // the second start must not append it again
		h := NewEngine(Config{DataDir: data}, nil, nil).History()
		msg := h[0].ErrorMessage
		if strings.Count(msg, "[installer: psql -c ALTER ROLE x PASSWORD '***'") != 1 ||
			strings.Contains(msg, "hunter2") || strings.Contains(msg, "s3cret") {
			t.Fatalf("error message = %q", msg)
		}
		if h[1].ErrorMessage != "" {
			t.Fatalf("succeeded run got a cause: %q", h[1].ErrorMessage)
		}
	}
}
