package main

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
)

// The first-run setup code is the only credential the setup handlers accept. Logs are
// copied, shipped and kept; the code must be reachable through the restricted file only, so
// the startup line names where it is, never what it is (design task 17).
func TestSetupStartupLogOmitsTheCode(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(old)

	const code = "ABCDE-FGHIJ-KLMNO-PQRST"
	logFirstRunSetup(code, "/var/lib/cendoryx")

	logged := out.String()
	if strings.Contains(logged, code) || strings.Contains(logged, "ABCDE") {
		t.Fatalf("the setup code reached the log: %q", logged)
	}
	// The path is what the operator needs; the value is what must never appear.
	if !strings.Contains(filepath.ToSlash(logged), "setup-code.txt") {
		t.Fatalf("the log must still tell the operator which file holds the code: %q", logged)
	}
}

// With no data directory there is no restricted file, so the log must say exactly that
// instead of sending the operator to a path that was never written.
func TestSetupLogWithoutADataDirSaysSo(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(old)

	logFirstRunSetup("ABCDE-FGHIJ-KLMNO-PQRST", "")

	logged := out.String()
	if strings.Contains(logged, "ABCDE") {
		t.Fatalf("the code reached the log: %q", logged)
	}
	if !strings.Contains(logged, "no data directory") {
		t.Fatalf("the log must tell the operator that no file channel exists: %q", logged)
	}
}
