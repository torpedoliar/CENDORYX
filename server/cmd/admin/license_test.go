package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

func TestValidatePreDBCommandRejectsKeygenAndIssue(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"cendoryx-admin"}, false},
		{[]string{"cendoryx-admin", "license"}, false},
		{[]string{"cendoryx-admin", "license", "keygen"}, false},
		{[]string{"cendoryx-admin", "license", "issue"}, false},
		{[]string{"cendoryx-admin", "license", "activate"}, true},
		{[]string{"cendoryx-admin", "license", "activate", "-file", "lic.json"}, true},
		{[]string{"cendoryx-admin", "list"}, true},
	}
	for _, tc := range cases {
		if got := validatePreDBCommand(tc.args); got != tc.want {
			t.Errorf("validatePreDBCommand(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestResolveActivateKeyRing(t *testing.T) {
	pubEmb, _, _ := ed25519.GenerateKey(rand.Reader)
	pubDev, _, _ := ed25519.GenerateKey(rand.Reader)
	bEmb := base64.StdEncoding.EncodeToString(pubEmb)
	bDev := base64.StdEncoding.EncodeToString(pubDev)

	origEmbedded := license.EmbeddedAuthorityKeys
	t.Cleanup(func() { license.EmbeddedAuthorityKeys = origEmbedded })

	// Embedded build: rejects -public and ignores env override.
	license.EmbeddedAuthorityKeys = "emb1:" + bEmb
	if _, err := resolveActivateKeyRing("dev1:"+bDev, ""); err == nil {
		t.Fatal("expected -public to be rejected when embedded keys are present")
	}
	ring, err := resolveActivateKeyRing("", "dev1:"+bDev)
	if err != nil {
		t.Fatalf("resolveActivateKeyRing with ignored env override failed: %v", err)
	}
	if !ring["emb1"].Equal(pubEmb) || ring.Len() != 1 {
		t.Fatalf("expected only embedded key emb1, got %+v", ring)
	}

	// Dev build without embedded keys: allows -public (inline and file) and env override.
	license.EmbeddedAuthorityKeys = ""
	if _, err := resolveActivateKeyRing("", ""); err == nil {
		t.Fatal("expected error when no keys are configured")
	}
	devRing, err := resolveActivateKeyRing("dev1:"+bDev, "")
	if err != nil || !devRing["dev1"].Equal(pubDev) {
		t.Fatalf("dev inline -public failed: %v %+v", err, devRing)
	}
	pubFile := filepath.Join(t.TempDir(), "dev.pub")
	if err := os.WriteFile(pubFile, []byte("dev1:"+bDev), 0o600); err != nil {
		t.Fatal(err)
	}
	fileRing, err := resolveActivateKeyRing(pubFile, "")
	if err != nil || !fileRing["dev1"].Equal(pubDev) {
		t.Fatalf("dev file -public failed: %v %+v", err, fileRing)
	}
	envRing, err := resolveActivateKeyRing("", "dev1:"+bDev)
	if err != nil || !envRing["dev1"].Equal(pubDev) {
		t.Fatalf("dev env override failed: %v %+v", err, envRing)
	}
}
