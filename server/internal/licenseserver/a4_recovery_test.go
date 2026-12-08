package licenseserver

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

func runNewMasterKeyRecoverySuite(t *testing.T, newStore func(t *testing.T) Store) {
	t.Helper()
	ctx := context.Background()
	st := newStore(t)
	boxA := testBox(t)
	boxB := testBox(t)
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// 1. Initialize authority under boxA, rotate to k2, create operator + sealed settings, issue licenses under k1 & k2.
	authA, err := LoadOrInitAuthority(ctx, st, boxA, now)
	if err != nil {
		t.Fatalf("LoadOrInitAuthority(boxA): %v", err)
	}

	passHash, err := auth.HashPassword("recovery-owner-pass-2026")
	if err != nil {
		t.Fatal(err)
	}
	totpSec, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	ownerEmail := "dr-owner@vendor.example"
	sealedTOTP, err := boxA.Seal([]byte(totpSec), operatorTOTPLabel(ownerEmail))
	if err != nil {
		t.Fatal(err)
	}
	smtpVal := newUUIDString()
	tgVal := newUUIDString()
	bkVal := newUUIDString()
	pubURLJSON, _ := json.Marshal("https://license.vendor.example")
	initSettings := map[string][]byte{
		SettingPublicURL: pubURLJSON,
	}
	for _, item := range []struct {
		key string
		val string
	}{
		{SettingSMTPPassword, smtpVal},
		{SettingTelegramBotToken, tgVal},
		{SettingBackupPassphrase, bkVal},
	} {
		ct, err := boxA.Seal([]byte(item.val), "ls_setting:"+item.key)
		if err != nil {
			t.Fatalf("seal %s: %v", item.key, err)
		}
		b, _ := json.Marshal(sealedSetting{Sealed: ct})
		initSettings[item.key] = b
	}
	op, err := st.CompleteSetup(ctx, OperatorCreate{
		Email:            ownerEmail,
		DisplayName:      "DR Owner",
		Role:             RoleOwner,
		PasswordHash:     passHash,
		TOTPSecretSealed: sealedTOTP,
	}, initSettings, now)
	if err != nil {
		t.Fatalf("CompleteSetup: %v", err)
	}
	_, tokHash, err := auth.NewSessionToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, op.ID, tokHash, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}

	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: "DR Customer"}, op.ID, op.Email, now)
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256(pub)
	fp := hex.EncodeToString(sum[:])
	instID := newUUIDString()

	// Issue under k1 via activation code.
	rawCode := "CDX-DRAAA-BBBB2-CCCC3"
	_, err = st.CreateActivationCode(ctx, ActivationCodeCreate{
		CustomerID:     cust.ID,
		CodeHash:       sha256HexString(rawCode),
		CodePrefix:     "CDX-DRAA",
		Label:          "DR",
		Seats:          25,
		Edition:        "enterprise",
		Term:           "annual",
		DurationMonths: 12,
		ExpiresAt:      now.Add(24 * time.Hour),
		CreatedBy:      op.ID,
		ActorLabel:     op.Email,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	_, licK1, err := st.RedeemActivationCode(ctx, sha256HexString(rawCode), ActivationPayload{
		InstanceID:     instID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           "DR MDM",
		Platform:       "linux",
		ServerVersion:  "0.2.0",
	}, "192.0.2.10", now, func(code ActivationCode) (IssuedLicense, error) {
		lf, raw, kid, err := authA.SignLicenseV2(instID, fp, code.Seats, code.Edition, code.Term, code.DurationMonths, 0, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: instID, KeyID: kid, FormatVersion: 2,
			Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
			IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt,
			SignedFile: raw, IssuedBy: op.ID,
		}, nil
	})
	if err != nil {
		t.Fatalf("RedeemActivationCode: %v", err)
	}

	// Rotate to k2 and issue second license under k2.
	if _, err := authA.RotateKey(ctx, now.Add(time.Minute)); err != nil {
		t.Fatalf("RotateKey: %v", err)
	}
	lf2, raw2, kid2, err := authA.SignLicenseV2(instID, fp, 50, "enterprise", "annual", 12, 0, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	licK2, err := st.IssueLicense(ctx, IssuedLicense{
		InstallationID: instID, KeyID: kid2, FormatVersion: 2,
		Seats: lf2.License.Seats, Edition: lf2.License.Edition, Term: lf2.License.Term,
		IssuedAt: lf2.License.IssuedAt, ExpiresAt: lf2.License.ExpiresAt,
		SignedFile: raw2, IssuedBy: op.ID,
	}, fp, op.ID, op.Email, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("IssueLicense k2: %v", err)
	}

	recPass := newUUIDString()
	packBytes, err := authA.ExportRecoveryPack(recPass, "https://license.vendor.example", now.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("ExportRecoveryPack: %v", err)
	}

	// 2. Old master key restore succeeds cleanly without clearing readable secrets.
	recSame, err := NewAuthorityForRecovery(st, boxA)
	if err != nil {
		t.Fatalf("NewAuthorityForRecovery(boxA): %v", err)
	}
	repSame, err := recSame.ImportRecoveryPackWithOptions(ctx, packBytes, recPass, RecoveryOptions{ResetUnreadableSecrets: false}, now.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("ImportRecoveryPackWithOptions(same box): %v", err)
	}
	if len(repSame.ResetOperators) != 0 || len(repSame.ClearedSettings) != 0 {
		t.Fatalf("same-key recovery unexpectedly reset secrets: %+v", repSame)
	}

	// 3. New master key: LoadOrInitAuthority must fail closed; NewAuthorityForRecovery succeeds.
	if _, err := LoadOrInitAuthority(ctx, st, boxB, now); !errors.Is(err, secretbox.ErrWrongKey) {
		t.Fatalf("LoadOrInitAuthority(boxB) = %v, want ErrWrongKey", err)
	}
	recB, err := NewAuthorityForRecovery(st, boxB)
	if err != nil {
		t.Fatalf("NewAuthorityForRecovery(boxB): %v", err)
	}

	snapshotKeysBefore, _ := st.ListAuthorityKeys(ctx)
	snapshotOpBefore, _ := st.GetOperator(ctx, op.ID)
	snapshotSetBefore, _ := st.GetAllServerSettings(ctx)

	assertUnchanged := func(label string) {
		t.Helper()
		keysNow, _ := st.ListAuthorityKeys(ctx)
		if len(keysNow) != len(snapshotKeysBefore) || keysNow[0].PrivateKeySealed != snapshotKeysBefore[0].PrivateKeySealed {
			t.Fatalf("%s: authority keys mutated on failed recovery", label)
		}
		opNow, _ := st.GetOperator(ctx, op.ID)
		if opNow.TOTPSecretSealed != snapshotOpBefore.TOTPSecretSealed {
			t.Fatalf("%s: operator TOTP mutated on failed recovery", label)
		}
		setNow, _ := st.GetAllServerSettings(ctx)
		if !bytes.Equal(setNow[SettingBackupPassphrase], snapshotSetBefore[SettingBackupPassphrase]) {
			t.Fatalf("%s: backup passphrase mutated on failed recovery", label)
		}
	}

	// 4. Invalid recovery inputs fail cleanly with zero partial mutation.
	if _, err := recB.ImportRecoveryPackWithOptions(ctx, packBytes, "wrong-passphrase-2026", RecoveryOptions{ResetUnreadableSecrets: true}, now); err == nil {
		t.Fatal("expected bad passphrase to fail")
	}
	assertUnchanged("bad passphrase")

	if _, err := recB.ImportRecoveryPackWithOptions(ctx, []byte("{corrupt"), recPass, RecoveryOptions{ResetUnreadableSecrets: true}, now); err == nil {
		t.Fatal("expected corrupt pack to fail")
	}
	assertUnchanged("corrupt pack")

	// Tampered inner pub/priv mismatch and duplicate key_id.
	otherAuth, _ := LoadOrInitAuthority(ctx, NewMemStore(), boxB, now)
	otherPack, _ := otherAuth.ExportRecoveryPack(recPass, "", now)
	if _, err := recB.ImportRecoveryPackWithOptions(ctx, otherPack, recPass, RecoveryOptions{ResetUnreadableSecrets: true}, now); !errors.Is(err, ErrRecoveryKeyMismatch) {
		t.Fatalf("wrong authority pack err = %v, want ErrRecoveryKeyMismatch", err)
	}
	assertUnchanged("key mismatch against license_issued")

	// Missing --reset-unreadable-secrets fails cleanly before mutating authority keys or anything else.
	if _, err := recB.ImportRecoveryPackWithOptions(ctx, packBytes, recPass, RecoveryOptions{ResetUnreadableSecrets: false}, now); !errors.Is(err, ErrUnreadableSecretsRequireReset) {
		t.Fatalf("missing reset flag err = %v, want ErrUnreadableSecretsRequireReset", err)
	}
	assertUnchanged("missing --reset-unreadable-secrets")

	// Craft a pack with pub/priv mismatch inside payload.
	decPayload, err := OpenRecoveryPack(packBytes, recPass)
	if err != nil {
		t.Fatal(err)
	}
	badPubPayload := decPayload
	badPubPayload.Keys = append([]RecoveryKeyEntry{}, decPayload.Keys...)
	badPubPayload.Keys[0].PublicKey = otherAuth.PublicKeys()[0].PublicKey
	badPubPack, _ := SealRecoveryPack(badPubPayload, recPass)
	if _, err := recB.ImportRecoveryPackWithOptions(ctx, badPubPack, recPass, RecoveryOptions{ResetUnreadableSecrets: true}, now); err == nil {
		t.Fatal("expected inner key mismatch to fail")
	}
	assertUnchanged("inner pub/priv mismatch")

	dupPayload := decPayload
	dupPayload.Keys = append([]RecoveryKeyEntry{}, decPayload.Keys...)
	dupPayload.Keys[1].KeyID = dupPayload.Keys[0].KeyID
	dupPayload.Keys[1].Active = false
	dupPack, _ := SealRecoveryPack(dupPayload, recPass)
	if _, err := recB.ImportRecoveryPackWithOptions(ctx, dupPack, recPass, RecoveryOptions{ResetUnreadableSecrets: true}, now); err == nil {
		t.Fatal("expected duplicate key_id to fail")
	}
	assertUnchanged("duplicate key_id")

	// 5. Recovery with --reset-unreadable-secrets succeeds atomically and reloads LoadOrInitAuthority under boxB.
	repB, err := recB.ImportRecoveryPackWithOptions(ctx, packBytes, recPass, RecoveryOptions{ResetUnreadableSecrets: true}, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("ImportRecoveryPackWithOptions(reset=true): %v", err)
	}
	if len(repB.ResetOperators) != 1 || repB.ResetOperators[0] != ownerEmail {
		t.Fatalf("ResetOperators = %v, want [%s]", repB.ResetOperators, ownerEmail)
	}
	wantCleared := []string{SettingBackupPassphrase, SettingSMTPPassword, SettingTelegramBotToken}
	if len(repB.ClearedSettings) != len(wantCleared) {
		t.Fatalf("ClearedSettings = %v, want %v", repB.ClearedSettings, wantCleared)
	}
	for i, w := range wantCleared {
		if repB.ClearedSettings[i] != w {
			t.Fatalf("ClearedSettings[%d] = %q, want %q", i, repB.ClearedSettings[i], w)
		}
	}

	// LoadOrInitAuthority under boxB now succeeds and preserves k1 + k2 and issued license history.
	loadedB, err := LoadOrInitAuthority(ctx, st, boxB, now.Add(6*time.Minute))
	if err != nil {
		t.Fatalf("LoadOrInitAuthority(boxB) post-recovery: %v", err)
	}
	if loadedB.ActiveKeyID() != "k2" || len(loadedB.PublicKeys()) != 2 {
		t.Fatalf("post-recovery keys = %+v, active=%q", loadedB.PublicKeys(), loadedB.ActiveKeyID())
	}
	gotInst, err := st.GetInstallation(ctx, instID, now.Add(6*time.Minute))
	if err != nil || gotInst.LatestLicense == nil || gotInst.LatestLicense.ID != licK2.ID || gotInst.LatestLicense.KeyID != "k2" {
		t.Fatalf("post-recovery installation = %+v, err=%v", gotInst, err)
	}
	if _, err := license.VerifyForInstallation(licK1.SignedFile, loadedB.KeyRing(), instID, fp); err != nil {
		t.Fatalf("historical k1 license failed verification post-recovery: %v", err)
	}

	// Old session revoked, encrypted settings cleared, non-secret public_url preserved.
	if _, err := st.LookupSession(ctx, tokHash, now.Add(6*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pre-recovery session should be revoked, got err=%v", err)
	}
	pubSet, err := readPublicSettings(ctx, st, "")
	if err != nil {
		t.Fatal(err)
	}
	if pubSet.PublicURL != "https://license.vendor.example" {
		t.Fatalf("PublicURL = %q, want preserved", pubSet.PublicURL)
	}
	if pubSet.SMTPPasswordSet || pubSet.TelegramBotTokenSet || pubSet.BackupPassphraseSet {
		t.Fatalf("encrypted settings should be cleared: %+v", pubSet)
	}

	// Audit entries are present and secret-free.
	audits, err := st.ListAudit(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	var saw2FAReset, sawPackRestored bool
	for _, a := range audits {
		raw := string(a.Details)
		for _, forbidden := range []string{totpSec, smtpVal, tgVal, bkVal, recPass} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("audit entry %s leaked secret %q: %s", a.Action, forbidden, raw)
			}
		}
		if a.Action == "operator.2fa_reset" {
			saw2FAReset = true
		}
		if a.Action == "authority_key.recovery_pack_restored" {
			sawPackRestored = true
		}
	}
	if !saw2FAReset || !sawPackRestored {
		t.Fatalf("missing audit actions: 2fa_reset=%v pack_restored=%v", saw2FAReset, sawPackRestored)
	}

	// Operator whose TOTP was reset gets totp_enrollment_required=true on password login and can re-enroll.
	handler := NewHandler(Options{Store: st, Authority: loadedB, Box: boxB, Now: func() time.Time { return now.Add(6 * time.Minute) }})
	loginBody, _ := json.Marshal(map[string]string{"email": ownerEmail, "password": "recovery-owner-pass-2026"})
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, httptest.NewRequest(http.MethodPost, "/v1/auth/login", bytes.NewReader(loginBody)))
	if loginRec.Code != http.StatusOK || !strings.Contains(loginRec.Body.String(), `"totp_enrollment_required":true`) {
		t.Fatalf("post-recovery login = %d %s", loginRec.Code, loginRec.Body.String())
	}
}

func TestRecoveryWithNewMasterKeyMemStore(t *testing.T) {
	runNewMasterKeyRecoverySuite(t, func(*testing.T) Store { return NewMemStore() })
}

func TestRecoveryWithNewMasterKeyPGStore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runNewMasterKeyRecoverySuite(t, func(t *testing.T) Store {
		_, pool := testpg.CentralDB(t, ctx, true)
		return NewPGStore(pool)
	})
}
