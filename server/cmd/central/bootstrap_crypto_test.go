package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/backup"
)

func TestEncryptAndDecryptBootstrapWithEnv(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "license-server.conf")
	encPath := filepath.Join(dir, "license-server.conf.enc")
	outPath := filepath.Join(dir, "restored.conf")

	plain := []byte("CENDORYX_CENTRAL_MASTER_KEY=test-key\nCENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:18800\n")
	if err := os.WriteFile(inPath, plain, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CENDORYX_BACKUP_PASSPHRASE", "correct-horse-battery-staple")
	if err := runEncryptBootstrap([]string{inPath, encPath}); err != nil {
		t.Fatalf("runEncryptBootstrap: %v", err)
	}

	sealed, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("test-key")) {
		t.Fatalf("encrypted file leaked plaintext master key")
	}
	var env struct {
		V          int    `json:"v"`
		Salt       string `json:"salt"`
		Ciphertext string `json:"ciphertext"`
	}
	if err := json.Unmarshal(sealed, &env); err != nil {
		t.Fatalf("unmarshal A2 envelope: %v", err)
	}
	if env.V != 1 || env.Salt == "" || env.Ciphertext == "" {
		t.Fatalf("unexpected A2 envelope: %+v", env)
	}

	if err := runDecryptBootstrap([]string{encPath, outPath}); err != nil {
		t.Fatalf("runDecryptBootstrap: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("round-trip mismatch: got %q, want %q", got, plain)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{encPath, outPath} {
			st, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if st.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode = %o, want 0600", p, st.Mode().Perm())
			}
		}
	}
}

func TestEncryptAndDecryptBootstrapWithPassphraseFile(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.conf")
	encPath := filepath.Join(dir, "out.conf.enc")
	outPath := filepath.Join(dir, "dec.conf")
	passPath := filepath.Join(dir, "pass.txt")

	plain := []byte("CENDORYX_CENTRAL_MASTER_KEY=file-key\n")
	if err := os.WriteFile(inPath, plain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(passPath, []byte("passphrase-from-file-123\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CENDORYX_BACKUP_PASSPHRASE", "")
	if err := runEncryptBootstrap([]string{"--passphrase-file", passPath, inPath, encPath}); err != nil {
		t.Fatalf("encrypt with --passphrase-file: %v", err)
	}
	if err := runDecryptBootstrap([]string{"--passphrase-file=" + passPath, encPath, outPath}); err != nil {
		t.Fatalf("decrypt with --passphrase-file: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("got %q, want %q", got, plain)
	}

	// Verify compatibility with backup.OpenBootstrap directly.
	sealed, _ := os.ReadFile(encPath)
	direct, err := backup.OpenBootstrap(sealed, "passphrase-from-file-123")
	if err != nil || !bytes.Equal(direct, plain) {
		t.Fatalf("OpenBootstrap mismatch: err=%v, got=%q", err, direct)
	}
}

func TestBootstrapCryptoRejectsArgvPassphraseAndWeakInputs(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.conf")
	encPath := filepath.Join(dir, "out.conf.enc")
	outPath := filepath.Join(dir, "dec.conf")
	if err := os.WriteFile(inPath, []byte("k=v\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const secret = "super-secret-value-not-to-echo"
	for _, args := range [][]string{
		{"--passphrase", secret, inPath, encPath},
		{"--passphrase=" + secret, inPath, encPath},
		{"-passphrase", secret, inPath, encPath},
		{inPath, encPath, "--passphrase", secret},
	} {
		err := runEncryptBootstrap(args)
		if err == nil {
			t.Fatalf("expected error for encrypt-bootstrap %v", args)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error echoed secret value: %v", err)
		}
		if _, statErr := os.Stat(encPath); !os.IsNotExist(statErr) {
			t.Fatalf("encPath should not exist on rejected argv")
		}
	}

	for _, args := range [][]string{
		{"--passphrase", secret, encPath, outPath},
		{"--passphrase=" + secret, encPath, outPath},
	} {
		err := runDecryptBootstrap(args)
		if err == nil {
			t.Fatalf("expected error for decrypt-bootstrap %v", args)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error echoed secret value: %v", err)
		}
	}

	// Short / empty passphrases fail closed.
	for _, short := range []string{"", "   ", "too-short", "   11chars   "} {
		t.Setenv("CENDORYX_BACKUP_PASSPHRASE", short)
		if err := runEncryptBootstrap([]string{inPath, encPath}); err == nil {
			t.Fatalf("expected error for short passphrase %q", short)
		}
	}

	// Wrong passphrase does not write output file.
	t.Setenv("CENDORYX_BACKUP_PASSPHRASE", "valid-passphrase-123")
	if err := runEncryptBootstrap([]string{inPath, encPath}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CENDORYX_BACKUP_PASSPHRASE", "wrong-passphrase-123")
	if err := runDecryptBootstrap([]string{encPath, outPath}); err == nil {
		t.Fatal("expected decrypt failure with wrong passphrase")
	}
	if _, statErr := os.Stat(outPath); !os.IsNotExist(statErr) {
		t.Fatal("outPath must not be created on wrong passphrase")
	}
}

func TestBootstrapCryptoPassphraseFileGuards(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.conf")
	encPath := filepath.Join(dir, "out.conf.enc")
	if err := os.WriteFile(inPath, []byte("k=v\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	realPass := filepath.Join(dir, "real.pass")
	if err := os.WriteFile(realPass, []byte("passphrase-from-file-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkPass := filepath.Join(dir, "link.pass")
	if err := os.Symlink(realPass, linkPass); err == nil {
		if err := runEncryptBootstrap([]string{"--passphrase-file", linkPass, inPath, encPath}); err == nil {
			t.Fatal("expected symlink --passphrase-file to be rejected")
		}
	}

	if runtime.GOOS != "windows" {
		loosePass := filepath.Join(dir, "loose.pass")
		if err := os.WriteFile(loosePass, []byte("passphrase-from-file-123\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := runEncryptBootstrap([]string{"--passphrase-file", loosePass, inPath, encPath}); err == nil {
			t.Fatal("expected loose-permission --passphrase-file to be rejected")
		}

		// Also verify --passphrase-fd on Unix.
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.WriteString("passphrase-from-fd-12345\n"); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		if err := runEncryptBootstrap([]string{"--passphrase-fd", strconv.Itoa(int(r.Fd())), inPath, encPath}); err != nil {
			_ = r.Close()
			t.Fatalf("encrypt with --passphrase-fd: %v", err)
		}
		_ = r.Close()

		r2, w2, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w2.WriteString("passphrase-from-fd-12345\n"); err != nil {
			t.Fatal(err)
		}
		_ = w2.Close()
		decPath := filepath.Join(dir, "fd-dec.conf")
		if err := runDecryptBootstrap([]string{"--passphrase-fd", strconv.Itoa(int(r2.Fd())), encPath, decPath}); err != nil {
			_ = r2.Close()
			t.Fatalf("decrypt with --passphrase-fd: %v", err)
		}
		_ = r2.Close()
	}
}
