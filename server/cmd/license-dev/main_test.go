package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

func TestLicenseDevKeygenAndIssue(t *testing.T) {
	dir := t.TempDir()
	keyPrefix := filepath.Join(dir, "devlic")
	if err := run([]string{"keygen", "-id", "devk1", "-out", keyPrefix}); err != nil {
		t.Fatalf("keygen failed: %v", err)
	}

	pubBytes, err := os.ReadFile(keyPrefix + ".pub")
	if err != nil {
		t.Fatalf("read pub key: %v", err)
	}
	ring, err := license.ParseKeyRing("devk1:" + strings.TrimSpace(string(pubBytes)))
	if err != nil {
		t.Fatalf("parse generated pub key: %v", err)
	}

	const instID = "11111111-2222-4333-8444-555555556666"
	fp := strings.Repeat("a", 64)
	licPath := filepath.Join(dir, "license.json")
	if err := run([]string{
		"issue",
		"-private", keyPrefix + ".ed25519",
		"-key-id", "devk1",
		"-instance", instID,
		"-fingerprint", fp,
		"-seats", "42",
		"-edition", "enterprise",
		"-term", "annual",
		"-months", "12",
		"-out", licPath,
	}); err != nil {
		t.Fatalf("issue failed: %v", err)
	}

	rawLic, err := os.ReadFile(licPath)
	if err != nil {
		t.Fatalf("read issued license: %v", err)
	}
	lp, err := license.VerifyForInstallation(rawLic, ring, instID, fp)
	if err != nil {
		t.Fatalf("VerifyForInstallation failed: %v", err)
	}
	if lp.FormatVersion != 2 || lp.Seats != 42 || lp.Edition != "enterprise" || lp.KeyID != "devk1" {
		t.Fatalf("unexpected issued payload: %+v", lp)
	}

	if err := run([]string{"unknown"}); err == nil {
		t.Fatal("expected unknown subcommand error")
	}
}
