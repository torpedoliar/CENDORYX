package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func TestRestoreRecoveryPackCLINewMasterKeyAndHygiene(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbURL, pool := testpg.CentralDB(t, ctx, true)
	st := licenseserver.NewPGStore(pool)

	keyA, _ := secretbox.NewKey()
	boxA, _ := secretbox.New(keyA)
	keyB, _ := secretbox.NewKey()
	boxB, _ := secretbox.New(keyB)
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	authA, err := licenseserver.LoadOrInitAuthority(ctx, st, boxA, now)
	if err != nil {
		t.Fatalf("LoadOrInitAuthority(boxA): %v", err)
	}
	passHash, _ := auth.HashPassword("cli-recovery-owner-pass")
	totpSec, _ := auth.NewTOTPSecret()
	sealedTOTP, _ := boxA.Seal([]byte(totpSec), "operator_totp:cli-owner@vendor.example")
	op, err := st.CreateOperator(ctx, licenseserver.OperatorCreate{
		Email: "cli-owner@vendor.example", DisplayName: "CLI Owner", Role: licenseserver.RoleOwner,
		PasswordHash: passHash, TOTPSecretSealed: sealedTOTP,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	bkSettingVal := fmt.Sprintf("bk-%d", now.UnixNano())
	sealedBk, _ := boxA.Seal([]byte(bkSettingVal), "ls_setting:"+licenseserver.SettingBackupPassphrase)
	if err := st.PutServerSettings(ctx, map[string][]byte{
		licenseserver.SettingBackupPassphrase: []byte(`{"sealed":"` + sealedBk + `"}`),
	}, op.Email, now); err != nil {
		t.Fatal(err)
	}

	cust, _ := st.CreateCustomer(ctx, licenseserver.CustomerInput{Name: "CLI Cust"}, op.ID, op.Email, now)
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256(pub)
	fp := hex.EncodeToString(sum[:])
	instID := "33333333-3333-4333-8333-333333333333"
	codeHash := sha256.Sum256([]byte("CDX-CLIA-CLIB-CLIC"))
	_, _ = st.CreateActivationCode(ctx, licenseserver.ActivationCodeCreate{
		CustomerID: cust.ID, CodeHash: hex.EncodeToString(codeHash[:]), CodePrefix: "CDX-CLIA",
		Seats: 10, Edition: "enterprise", Term: "annual", DurationMonths: 12,
		ExpiresAt: now.Add(time.Hour), CreatedBy: op.ID, ActorLabel: op.Email,
	}, now)
	_, _, err = st.RedeemActivationCode(ctx, hex.EncodeToString(codeHash[:]), licenseserver.ActivationPayload{
		InstanceID: instID, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp,
	}, "127.0.0.1", now, func(c licenseserver.ActivationCode) (licenseserver.IssuedLicense, error) {
		lf, raw, kid, err := authA.SignLicenseV2(instID, fp, c.Seats, c.Edition, c.Term, c.DurationMonths, 0, now)
		if err != nil {
			return licenseserver.IssuedLicense{}, err
		}
		return licenseserver.IssuedLicense{
			InstallationID: instID, KeyID: kid, FormatVersion: 2,
			Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
			IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt,
			SignedFile: raw, IssuedBy: op.ID,
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	recPass := fmt.Sprintf("rec-%d", now.UnixNano())
	packBytes, err := authA.ExportRecoveryPack(recPass, "", now)
	if err != nil {
		t.Fatal(err)
	}
	packPath := filepath.Join(dir, "recovery.json")
	if err := os.WriteFile(packPath, packBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	confB := filepath.Join(dir, "b.conf")
	confContent := "CENDORYX_CENTRAL_DATABASE_URL=" + dbURL + "\nCENDORYX_CENTRAL_MASTER_KEY=" + base64.StdEncoding.EncodeToString(keyB) + "\nCENDORYX_CENTRAL_LISTEN_ADDR=127.0.0.1:18800\n"
	if err := os.WriteFile(confB, []byte(confContent), 0o600); err != nil {
		t.Fatal(err)
	}
	passFile := filepath.Join(dir, "rec.pass")
	if err := os.WriteFile(passFile, []byte(recPass+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Reject literal --passphrase in argv without echoing secret.
	var out bytes.Buffer
	err = runRestoreRecoveryPack(confB, []string{"--file", packPath, "--passphrase", recPass}, &out)
	if err == nil || strings.Contains(err.Error(), recPass) {
		t.Fatalf("expected --passphrase argv rejection without secret echo, got err=%v", err)
	}

	// --verify-only validates pack without touching DB.
	out.Reset()
	if err := runRestoreRecoveryPack("", []string{"--verify-only", "--file", packPath, "--passphrase-file", passFile}, &out); err != nil {
		t.Fatalf("--verify-only failed: %v", err)
	}
	if !strings.Contains(out.String(), "Verified recovery pack") {
		t.Fatalf("unexpected verify output: %q", out.String())
	}

	t.Setenv("CENDORYX_RECOVERY_PASSPHRASE", "wrong-recovery-passphrase")
	if err := runRestoreRecoveryPack("", []string{"--verify-only", "--file", packPath}, &out); err == nil {
		t.Fatal("expected --verify-only with wrong passphrase to fail")
	}

	// Without --reset-unreadable-secrets, new master key recovery fails cleanly before mutating DB.
	t.Setenv("CENDORYX_RECOVERY_PASSPHRASE", recPass)
	if err := runRestoreRecoveryPack(confB, []string{"--file", packPath}, &out); !errors.Is(err, licenseserver.ErrUnreadableSecretsRequireReset) {
		t.Fatalf("expected ErrUnreadableSecretsRequireReset, got %v", err)
	}

	// With --reset-unreadable-secrets, recovery succeeds, prints secret-free summary, and LoadOrInitAuthority works.
	out.Reset()
	if err := runRestoreRecoveryPack(confB, []string{"--file", packPath, "--reset-unreadable-secrets"}, &out); err != nil {
		t.Fatalf("restore-recovery-pack --reset-unreadable-secrets failed: %v", err)
	}
	summary := out.String()
	if !strings.Contains(summary, "Restored 1 authority keys") || !strings.Contains(summary, "Reset 1 unreadable operator 2FA secret(s)") {
		t.Fatalf("unexpected summary: %q", summary)
	}
	if strings.Contains(summary, recPass) || strings.Contains(summary, totpSec) || strings.Contains(summary, bkSettingVal) {
		t.Fatalf("summary leaked secret material: %q", summary)
	}

	if _, err := licenseserver.LoadOrInitAuthority(ctx, st, boxB, now); err != nil {
		t.Fatalf("LoadOrInitAuthority(boxB) after CLI recovery: %v", err)
	}
	gotOp, err := st.GetOperator(ctx, op.ID)
	if err != nil || gotOp.TOTPEnabled {
		t.Fatalf("operator TOTP should be cleared: %+v, err=%v", gotOp, err)
	}
}
