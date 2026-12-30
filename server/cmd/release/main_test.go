package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/release"
)

func signFixture(t *testing.T) (dist, work, keyPath, pubOut string) {
	t.Helper()
	root := t.TempDir()
	work = filepath.Join(root, "work")
	dist = filepath.Join(root, "dist")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dist, 0o755); err != nil {
		t.Fatal(err)
	}
	keyPath = filepath.Join(work, "test-signing.key")
	pubOut = filepath.Join(work, "test-signing.pub")
	if err := runKeygen([]string{"-key-id", "r1", "-priv-out", keyPath, "-pub-out", pubOut}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dist, "cendoryx-0.6.0-linux-amd64-online.tar.gz"), []byte("pkg"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dist, work, keyPath, pubOut
}

func readManifest(t *testing.T, path string) release.Manifest {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m release.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRunSignNotesFileAndSecurityFlag(t *testing.T) {
	dist, work, keyPath, pubOut := signFixture(t)
	notesPath := filepath.Join(work, "notes.txt")
	body := "[id]\nPembaruan dipandu | Layar menuntun sampai selesai.\n[en]\nGuided update | Screen guides to the end.\n"
	if err := os.WriteFile(notesPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(work, "manifest.json")
	if err := runSign([]string{"-version", "0.6.0", "-channel", "stable", "-dir", dist, "-key", keyPath, "-out", out,
		"-notes-file", notesPath, "-security", "-released-at", "2026-12-30T12:00:00Z"}); err != nil {
		t.Fatalf("runSign: %v", err)
	}
	m := readManifest(t, out)
	if m.Notes != "[security]\n"+body {
		t.Fatalf("Notes = %q", m.Notes)
	}
	parsed, err := release.ParseNotes(m.Notes)
	if err != nil || !parsed.Security || len(parsed.ID) != 1 || len(parsed.EN) != 1 {
		t.Fatalf("ParseNotes(signed) = %+v err=%v", parsed, err)
	}
	if err := runVerify([]string{"-manifest", out, "-dir", dist, "-pub", pubOut}); err != nil {
		t.Fatalf("runVerify: %v", err)
	}
}

func TestRunSignRejectsBadNotesFormat(t *testing.T) {
	dist, work, keyPath, _ := signFixture(t)
	bad := filepath.Join(work, "bad.txt")
	if err := os.WriteFile(bad, []byte("[id]\njudul tanpa pipa\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(work, "bad.json")
	err := runSign([]string{"-version", "0.6.0", "-channel", "stable", "-dir", dist, "-key", keyPath, "-out", out, "-notes-file", bad})
	if err == nil {
		t.Fatal("runSign accepted malformed notes")
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("manifest written despite bad notes: %v", statErr)
	}

	tooLong := strings.Repeat("n", release.MaxNotesLen+1)
	if err := runSign([]string{"-version", "0.6.0", "-channel", "stable", "-dir", dist, "-key", keyPath, "-out", out, "-notes", tooLong}); err == nil {
		t.Fatal("runSign accepted notes over 8192 chars")
	}
}

func TestRunSignKeepsLegacyNotesVerbatim(t *testing.T) {
	dist, work, keyPath, pubOut := signFixture(t)
	out := filepath.Join(work, "legacy.json")
	if err := runSign([]string{"-version", "0.6.0", "-channel", "stable", "-dir", dist, "-key", keyPath, "-out", out,
		"-notes", "Cendoryx release 0.6.0 (stable)", "-released-at", "2026-12-30T12:00:00Z"}); err != nil {
		t.Fatalf("runSign legacy: %v", err)
	}
	m := readManifest(t, out)
	if m.Notes != "Cendoryx release 0.6.0 (stable)" {
		t.Fatalf("legacy Notes changed: %q", m.Notes)
	}
	if err := runVerify([]string{"-manifest", out, "-dir", dist, "-pub", pubOut}); err != nil {
		t.Fatalf("runVerify legacy: %v", err)
	}
}
