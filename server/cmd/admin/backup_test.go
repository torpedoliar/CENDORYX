package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminEncryptAndDecryptBootstrap(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "prod.env")
	encPath := filepath.Join(dir, "prod.env.enc")
	outPath := filepath.Join(dir, "restored.env")
	passPath := filepath.Join(dir, "pass.txt")

	plain := []byte("CENDORYX_MASTER_KEY=secret-master-key\nCENDORYX_API_PORT=8080\n")
	if err := os.WriteFile(inPath, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(passPath, []byte("super-secret-passphrase-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := runEncryptBootstrap([]string{"--passphrase-file", passPath, inPath, encPath}); err != nil {
		t.Fatalf("runEncryptBootstrap: %v", err)
	}
	sealed, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("secret-master-key")) {
		t.Fatal("encrypted bootstrap leaked plaintext secret")
	}

	if err := runDecryptBootstrap([]string{"--passphrase-file", passPath, encPath, outPath}); err != nil {
		t.Fatalf("runDecryptBootstrap: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round-trip mismatch: got %q want %q", got, plain)
	}
}

func TestAdminEncryptBootstrapRejectsArgvPassphraseAndShortPass(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.env")
	encPath := filepath.Join(dir, "out.enc")
	if err := os.WriteFile(inPath, []byte("K=V\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := runEncryptBootstrap([]string{"--passphrase", "leak-secret-123", inPath, encPath})
	if err == nil || strings.Contains(err.Error(), "leak-secret-123") {
		t.Fatalf("expected argv passphrase rejection without echoing secret, got %v", err)
	}
	t.Setenv("CENDORYX_BACKUP_PASSPHRASE", "short")
	if err := runEncryptBootstrap([]string{inPath, encPath}); err == nil {
		t.Fatal("expected short passphrase error")
	}
}
