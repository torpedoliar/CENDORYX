package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

func TestExtractConfigFlagAndBootstrapOperator(t *testing.T) {
	cfgPath, rest := extractConfigFlag([]string{"-config", "/tmp/ls.conf", "bootstrap-operator", "--email", "a@b.c"})
	if cfgPath != "/tmp/ls.conf" || len(rest) != 3 || rest[0] != "bootstrap-operator" {
		t.Fatalf("extractConfigFlag = %q %v", cfgPath, rest)
	}

	k, _ := secretbox.NewKey()
	box, _ := secretbox.New(k)
	st := licenseserver.NewMemStore()
	var buf bytes.Buffer
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	if err := bootstrapOperatorWithStore(context.Background(), st, box, "ops@vendor.example", "Vendor Ops", licenseserver.RoleOwner, "strong-pass-1234", now, &buf); err != nil {
		t.Fatalf("bootstrapOperatorWithStore: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "TOTP_SECRET=") || !strings.Contains(out, "OTPAUTH_URI=otpauth://") {
		t.Fatalf("unexpected output: %s", out)
	}

	var totpSecret string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "TOTP_SECRET=") {
			totpSecret = strings.TrimSpace(strings.TrimPrefix(line, "TOTP_SECRET="))
		}
	}
	if _, err := auth.TOTPCode(totpSecret, uint64(now.Unix()/30)); err != nil {
		t.Fatalf("generated TOTP secret invalid: %v", err)
	}

	op, err := st.GetOperatorByEmail(context.Background(), "ops@vendor.example")
	if err != nil {
		t.Fatalf("GetOperatorByEmail: %v", err)
	}
	if op.Role != licenseserver.RoleOwner {
		t.Fatalf("role = %q, want owner", op.Role)
	}
}

func TestLoadConfigBootstrapFile(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "license-server.conf")
	mk := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	content := strings.Join([]string{
		"CENDORYX_CENTRAL_DATABASE_URL=postgres://user:pass@127.0.0.1:5432/central?sslmode=disable",
		"CENDORYX_CENTRAL_MASTER_KEY=" + mk,
		"CENDORYX_CENTRAL_LISTEN_ADDR=127.0.0.1:18899",
		"CENDORYX_CENTRAL_ALLOWED_ORIGINS=https://license.example",
	}, "\n")
	if err := os.WriteFile(conf, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CENDORYX_CENTRAL_DATABASE_URL", "")
	t.Setenv("CENDORYX_CENTRAL_MASTER_KEY", "")
	t.Setenv("CENDORYX_CENTRAL_LISTEN_ADDR", "")
	t.Setenv("CENDORYX_CENTRAL_ALLOWED_ORIGINS", "")

	cfg, loaded, err := licenseserver.LoadConfig(conf)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded != conf || cfg.ListenAddr != "127.0.0.1:18899" || len(cfg.AllowedOrigins) != 1 || cfg.AllowedOrigins[0] != "https://license.example" {
		t.Fatalf("cfg = %+v", cfg)
	}
}
