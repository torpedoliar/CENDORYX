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

func TestResetTOTPCLIAndLoopbackCheck(t *testing.T) {
	k, _ := secretbox.NewKey()
	box, _ := secretbox.New(k)
	st := licenseserver.NewMemStore()
	ctx := context.Background()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	var buf bytes.Buffer
	if err := bootstrapOperatorWithStore(ctx, st, box, "breakglass@vendor.example", "BG Owner", licenseserver.RoleOwner, "strong-pass-1234", now, &buf); err != nil {
		t.Fatal(err)
	}
	op, err := st.GetOperatorByEmail(ctx, "breakglass@vendor.example")
	if err != nil {
		t.Fatal(err)
	}
	_, tokHash, _ := auth.NewSessionToken()
	if err := st.CreateSession(ctx, op.ID, tokHash, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}

	// Default reset-totp mints a new TOTP secret, revokes sessions, and writes cli audit.
	var resetOut bytes.Buffer
	if err := resetTOTPWithStore(ctx, st, box, "breakglass@vendor.example", false, now, &resetOut); err != nil {
		t.Fatalf("resetTOTPWithStore(false): %v", err)
	}
	if !strings.Contains(resetOut.String(), "TOTP_SECRET=") || !strings.Contains(resetOut.String(), "OTPAUTH_URI=otpauth://") {
		t.Fatalf("unexpected reset-totp output: %s", resetOut.String())
	}
	if _, err := st.LookupSession(ctx, tokHash, now); err == nil {
		t.Fatal("expected session revoked after reset-totp")
	}

	// --clear clears totp_secret_sealed and writes cli audit.
	var clearOut bytes.Buffer
	if err := resetTOTPWithStore(ctx, st, box, "breakglass@vendor.example", true, now, &clearOut); err != nil {
		t.Fatalf("resetTOTPWithStore(true): %v", err)
	}
	if !strings.Contains(clearOut.String(), "TOTP cleared") {
		t.Fatalf("unexpected clear output: %s", clearOut.String())
	}
	afterClear, err := st.GetOperator(ctx, op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterClear.TOTPEnabled || afterClear.TOTPSecretSealed != "" {
		t.Fatalf("expected cleared TOTP, got %+v", afterClear)
	}

	aud, err := st.ListAudit(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	resetAudits := 0
	for _, e := range aud {
		if e.ActorType == "cli" && e.ActorLabel == "reset-totp" && e.Action == "operator.2fa_reset" {
			resetAudits++
		}
	}
	if resetAudits != 2 {
		t.Fatalf("reset-totp audit count = %d, want 2", resetAudits)
	}

	if !isLoopbackListen("127.0.0.1:18800") || !isLoopbackListen("localhost:18800") || !isLoopbackListen("[::1]:18800") {
		t.Fatal("loopback addresses should return true")
	}
	if isLoopbackListen("0.0.0.0:18800") || isLoopbackListen("10.0.0.5:18800") {
		t.Fatal("non-loopback addresses should return false")
	}
}
