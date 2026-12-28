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

func TestInstallerCauseHidesSecrets(t *testing.T) {
	for in, want := range map[string]string{
		`PGPASSWORD=hunter2hunter psql failed`:             `PGPASSWORD=*** psql failed`,
		`$env:PGPASSWORD = 'two words' failed`:             `$env:PGPASSWORD = *** failed`,
		`CENDORYX_MASTER_KEY=c2VjcmV0a2V5PT0=, stop`:       `CENDORYX_MASTER_KEY=***, stop`,
		`CENDORYX_UPDATER_TOKEN=abc123def`:                 `CENDORYX_UPDATER_TOKEN=***`,
		`body {"token": "abc123def"} refused`:              `body {"token": ***} refused`,
		`Authorization: Bearer eyJhbGciOi.J9-_x refused`:   `Authorization: Bearer *** refused`,
		`CENDORYX_SMTP_PASS=pw!x failed`:                   `CENDORYX_SMTP_PASS=*** failed`,
		`Could not find a part of the path 'C:\backups\x'`: `Could not find a part of the path 'C:\backups\x'`,
	} {
		data := t.TempDir()
		writeMSILog(t, data, "2026-12-25T13:46:00Z FAILED: "+in+"\r\n")
		rec := RunRecord{ID: "run-1", Status: "failed"}
		(&Engine{cfg: Config{DataDir: data}}).addInstallerCause(&rec)
		if got := rec.ErrorMessage; got != causeMarker+want+"]" {
			t.Errorf("%s: got %q", in, got)
		}
	}
}

// Only the end of a log is read, UTF-16 as msiexec writes it included.
func TestMSILogIsReadFromItsEnd(t *testing.T) {
	data := t.TempDir()
	tail := "2026-12-25T13:46:00Z FAILED: at the end\r\nInstallation success or error status: 1603.\r\n"
	early := "2026-12-25T13:00:00Z FAILED: too far back\r\nMARKER-AT-START\r\n"
	utf16le := []byte{0xFF, 0xFE}
	for _, r := range early + strings.Repeat("x", maxLogRead) + tail {
		utf16le = append(utf16le, byte(r), 0)
	}
	path := writeMSILog(t, data, string(utf16le))

	raw, err := readLogTail(path)
	if err != nil || len(raw) > maxLogRead {
		t.Fatalf("read %d bytes, err %v", len(raw), err)
	}
	if code, ok := ParseMSILogStatus(path); !ok || code != 1603 {
		t.Fatalf("status = %d %v", code, ok)
	}
	if strings.Contains(decodeMSILogBytes(raw), "MARKER-AT-START") {
		t.Fatal("read the start of an oversized log")
	}
	rec := RunRecord{ID: "run-1", Status: "failed"}
	(&Engine{cfg: Config{DataDir: data}}).addInstallerCause(&rec)
	if rec.ErrorMessage != causeMarker+"at the end]" {
		t.Fatalf("cause = %q", rec.ErrorMessage)
	}
}

func writeMSILog(t *testing.T, data, text string) string {
	t.Helper()
	path := filepath.Join(data, "updater-logs", "msi-run-1.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
