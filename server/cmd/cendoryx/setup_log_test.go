package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// The dashboard setup code is a credential. When the code file cannot be written, the log
// must not silently become the channel that carries it: logs are copied and retained, the
// file is access-controlled (design task 17).
func TestDashboardSetupLogNeverCarriesTheCode(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(old)

	logSetupRequired("/var/lib/cendoryx/setup-code.txt")

	logged := out.String()
	if !strings.Contains(logged, "SETUP REQUIRED") {
		t.Fatalf("the operator still needs to be told setup is pending: %q", logged)
	}
	if !strings.Contains(logged, "/var/lib/cendoryx/setup-code.txt") {
		t.Fatalf("the log must name the file to read: %q", logged)
	}
}
