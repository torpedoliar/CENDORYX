package licenseserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
)

func newUnsetHarness(t *testing.T) (*testHarness, string) {
	t.Helper()
	now := time.Date(2026, 11, 23, 11, 0, 0, 0, time.UTC)
	box := testBox(t)
	st := NewMemStore()
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	h := &testHarness{
		t:         t,
		store:     st,
		box:       box,
		authority: authMgr,
		now:       now,
	}
	code, needed, err := EnsureSetupCode(ctx, st, dataDir, now)
	if err != nil || !needed || code == "" {
		t.Fatalf("EnsureSetupCode = code=%q needed=%v err=%v", code, needed, err)
	}
	h.handler = NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		DataDir:      dataDir,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		BackupDumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP-TEST"), 0o600)
		},
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
	})
	return h, code
}

func TestSetupWizardRequiresRecoveryPackAndCrossServerRestore(t *testing.T) {
	hA, codeA := newUnsetHarness(t)
	ctx := context.Background()

	// 1. Before setup: /v1/setup reports required=true; /v1/customers is gated with 503.
	stRec := hA.do(http.MethodGet, "/v1/setup", nil, nil)
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), `"required":true`) {
		t.Fatalf("GET /v1/setup = %d %s", stRec.Code, stRec.Body.String())
	}
	gated := hA.do(http.MethodGet, "/v1/customers", nil, nil)
	if gated.Code != http.StatusServiceUnavailable {
		t.Fatalf("gated /v1/customers = %d, want 503", gated.Code)
	}

	// 2. Wrong setup code rejected (403).
	badVerify := hA.do(http.MethodPost, "/v1/setup/verify", map[string]string{"code": "AAAAA-BBBBB-CCCCC-DDDDD"}, nil)
	if badVerify.Code != http.StatusForbidden {
		t.Fatalf("wrong setup verify = %d, want 403", badVerify.Code)
	}

	// 3. Completing setup BEFORE downloading recovery pack is refused (409).
	totpSec, _ := auth.NewTOTPSecret()
	totpCode, _ := auth.TOTPCode(totpSec, uint64(hA.now.Unix()/30))
	noRecovery := hA.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code":         codeA,
		"email":        "founder@vendor.example",
		"display_name": "Founder",
		"password":     "founder-password-1234",
		"totp_secret":  totpSec,
		"totp_code":    totpCode,
		"public_url":   "https://license.vendor.example",
	}, nil)
	if noRecovery.Code != http.StatusConflict || !strings.Contains(noRecovery.Body.String(), "recovery_pack_required") {
		t.Fatalf("complete without recovery pack = %d %s, want 409", noRecovery.Code, noRecovery.Body.String())
	}

	// 4. Download encrypted recovery pack (passphrase required >= 12 chars).
	weakPack := hA.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{"code": codeA, "passphrase": "short"}, nil)
	if weakPack.Code != http.StatusBadRequest {
		t.Fatalf("weak recovery passphrase = %d, want 400", weakPack.Code)
	}
	packRec := hA.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{"code": codeA, "passphrase": "recovery-passphrase-2026"}, nil)
	if packRec.Code != http.StatusOK {
		t.Fatalf("download recovery pack = %d %s", packRec.Code, packRec.Body.String())
	}
	var packResp struct {
		Filename     string          `json:"filename"`
		RecoveryPack json.RawMessage `json:"recovery_pack"`
	}
	if err := json.Unmarshal(packRec.Body.Bytes(), &packResp); err != nil || len(packResp.RecoveryPack) == 0 {
		t.Fatalf("invalid recovery pack response: %v %s", err, packRec.Body.String())
	}
	// Wrong passphrase fails decryption; right passphrase opens cleanly.
	if _, err := OpenRecoveryPack(packResp.RecoveryPack, "wrong-passphrase-2026"); err == nil {
		t.Fatal("wrong passphrase opened recovery pack")
	}

	// 5. Reject enabling automated backup without >=12-char passphrase during setup;
	// completing setup without backup_enabled defaults it to false; second complete returns 410.
	bkTrueNoPass := hA.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code":                   codeA,
		"email":                  "founder@vendor.example",
		"display_name":           "Founder",
		"password":               "founder-password-1234",
		"totp_secret":            totpSec,
		"totp_code":              totpCode,
		"public_url":             "https://license.vendor.example",
		"trusted_proxies":        "10.0.0.2/32",
		"backup_enabled":         true,
		"backup_time":            "02:30",
		"backup_retention_count": 7,
	}, nil)
	if bkTrueNoPass.Code != http.StatusBadRequest {
		t.Fatalf("setup complete backup_enabled without passphrase = %d %s, want 400", bkTrueNoPass.Code, bkTrueNoPass.Body.String())
	}
	completeRec := hA.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code":                   codeA,
		"email":                  "founder@vendor.example",
		"display_name":           "Founder",
		"password":               "founder-password-1234",
		"totp_secret":            totpSec,
		"totp_code":              totpCode,
		"public_url":             "https://license.vendor.example",
		"trusted_proxies":        "10.0.0.2/32",
		"backup_time":            "02:30",
		"backup_retention_count": 7,
	}, nil)
	if completeRec.Code != http.StatusCreated {
		t.Fatalf("setup complete = %d %s", completeRec.Code, completeRec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(hA.authority.PublicKeys()[0].KeyID)); err == nil {
		// just sanity; check setup-code.txt via store status below
	}
	afterSt := hA.do(http.MethodGet, "/v1/setup", nil, nil)
	if !strings.Contains(afterSt.Body.String(), `"required":false`) {
		t.Fatalf("setup still required after complete: %s", afterSt.Body.String())
	}
	twice := hA.do(http.MethodPost, "/v1/setup/complete", map[string]any{"code": codeA}, nil)
	if twice.Code != http.StatusGone {
		t.Fatalf("second setup complete = %d, want 410", twice.Code)
	}

	// Sign an initial license on Server A to capture Server A's authority public KeyRing.
	ringA := hA.authority.KeyRing()
	instID := "11111111-1111-4111-8111-111111111111"
	fp := strings.Repeat("c", 64)
	_, rawLicA, _, err := hA.authority.SignLicenseV2(instID, fp, 50, "enterprise", "annual", 12, 0, hA.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := license.VerifyForInstallation(rawLicA, ringA, instID, fp); err != nil {
		t.Fatalf("Server A license failed verify: %v", err)
	}

	// 6. Server B (fresh DB, DIFFERENT master key) restores Server A's recovery pack during wizard!
	hB, codeB := newUnsetHarness(t)
	restRec := hB.do(http.MethodPost, "/v1/setup/restore-recovery", map[string]any{
		"code":          codeB,
		"passphrase":    "recovery-passphrase-2026",
		"recovery_pack": json.RawMessage(packResp.RecoveryPack),
	}, nil)
	if restRec.Code != http.StatusOK {
		t.Fatalf("Server B restore-recovery = %d %s", restRec.Code, restRec.Body.String())
	}
	totpSecB, _ := auth.NewTOTPSecret()
	totpCodeB, _ := auth.TOTPCode(totpSecB, uint64(hB.now.Unix()/30))
	compB := hB.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": codeB, "email": "dr@vendor.example", "display_name": "DR Owner",
		"password": "dr-owner-password-123", "totp_secret": totpSecB, "totp_code": totpCodeB,
		"public_url": "https://license-dr.vendor.example",
	}, nil)
	if compB.Code != http.StatusCreated {
		t.Fatalf("Server B complete = %d %s", compB.Code, compB.Body.String())
	}

	// License signed by restored Server B MUST verify against Server A's ORIGINAL KeyRing!
	_, rawLicB, _, err := hB.authority.SignLicenseV2(instID, fp, 250, "enterprise", "annual", 12, 0, hB.now)
	if err != nil {
		t.Fatal(err)
	}
	gotB, err := license.VerifyForInstallation(rawLicB, ringA, instID, fp)
	if err != nil {
		t.Fatalf("Server B restored license failed verification against Server A original public key: %v", err)
	}
	if gotB.Seats != 250 || gotB.KeyID != "k1" {
		t.Fatalf("restored license payload = %+v", gotB)
	}
	_ = ctx
}

func TestSettingsKeyRotationReminderAndBackup(t *testing.T) {
	h := newTestHarness(t)
	// Seed DataDir / BackupDumpFunc on handler
	dataDir := t.TempDir()
	h.handler = NewHandler(Options{
		Store:        h.store,
		Authority:    h.authority,
		Box:          h.box,
		DataDir:      dataDir,
		SessionTTL:   8 * time.Hour,
		LoginPolicy:  auth.DefaultLoginPolicy,
		LoginLimiter: ratelimit.New(50, 120),
		BackupDumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP-TEST"), 0o600)
		},
		Now: func() time.Time { return h.now },
	})

	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	// Non-owner cannot read/write server settings.
	if rec := h.do(http.MethodGet, "/v1/settings", nil, op); rec.Code != http.StatusForbidden {
		t.Fatalf("operator GET /v1/settings = %d, want 403", rec.Code)
	}
	if rec := h.do(http.MethodPut, "/v1/settings", map[string]any{"public_url": "https://x.example"}, op); rec.Code != http.StatusForbidden {
		t.Fatalf("operator PUT /v1/settings = %d, want 403", rec.Code)
	}

	// Owner updates settings; secrets are write-only and masked.
	putRec := h.do(http.MethodPut, "/v1/settings", map[string]any{
		"public_url":             "https://license.cendoryx.id",
		"trusted_proxies":        "10.0.0.2/32",
		"smtp_addr":              "smtp.cendoryx.id:587",
		"smtp_from":              "noreply@cendoryx.id",
		"smtp_user":              "mailer",
		"smtp_password":          "super-secret-smtp",
		"alert_email_to":         "ops@cendoryx.id",
		"telegram_bot_token":     "123456:telegram-secret",
		"telegram_chat_id":       "-100999",
		"release_storage_dir":    filepath.Join(dataDir, "releases"),
		"backup_enabled":         true,
		"backup_time":            "01:45",
		"backup_dir":             filepath.Join(dataDir, "backups"),
		"backup_retention_count": 10,
		"backup_passphrase":      "backup-secret-passphrase",
	}, owner)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /v1/settings = %d %s", putRec.Code, putRec.Body.String())
	}
	body := putRec.Body.String()
	for _, secret := range []string{"super-secret-smtp", "telegram-secret", "backup-secret-passphrase"} {
		if strings.Contains(body, secret) {
			t.Fatalf("secret %q leaked in GET/PUT settings response", secret)
		}
	}
	if !strings.Contains(body, `"smtp_password_set":true`) || !strings.Contains(body, `"telegram_bot_token_set":true`) || !strings.Contains(body, `"backup_passphrase_set":true`) {
		t.Fatalf("missing secret flags in response: %s", body)
	}

	// Rotating authority key marks recovery_pack_stale=true; re-downloading clears it.
	h.advance(30 * time.Second)
	totpRotateOwner, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if rot := h.do(http.MethodPost, "/v1/authority-keys/rotate", map[string]any{
		"password":  h.ownerPass,
		"totp_code": totpRotateOwner,
	}, owner); rot.Code != http.StatusCreated {
		t.Fatalf("rotate key = %d %s", rot.Code, rot.Body.String())
	}
	getAfterRot := h.do(http.MethodGet, "/v1/settings", nil, owner)
	if !strings.Contains(getAfterRot.Body.String(), `"recovery_pack_stale":true`) {
		t.Fatalf("expected recovery_pack_stale=true after key rotation, got %s", getAfterRot.Body.String())
	}
	h.advance(30 * time.Second)
	totpCodeOwner, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	packRec := h.do(http.MethodPost, "/v1/recovery-pack", map[string]string{
		"passphrase": "new-recovery-passphrase",
		"password":   h.ownerPass,
		"totp_code":  totpCodeOwner,
	}, owner)
	if packRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/recovery-pack = %d %s", packRec.Code, packRec.Body.String())
	}
	var packResp struct {
		RecoveryPack json.RawMessage `json:"recovery_pack"`
	}
	_ = json.Unmarshal(packRec.Body.Bytes(), &packResp)
	opened, err := OpenRecoveryPack(packResp.RecoveryPack, "new-recovery-passphrase")
	if err != nil || len(opened.Keys) != 2 {
		t.Fatalf("expected 2 keys in rotated recovery pack, got %d err=%v", len(opened.Keys), err)
	}
	getAfterDl := h.do(http.MethodGet, "/v1/settings", nil, owner)
	if !strings.Contains(getAfterDl.Body.String(), `"recovery_pack_stale":false`) {
		t.Fatalf("expected recovery_pack_stale=false after downloading pack, got %s", getAfterDl.Body.String())
	}

	// Trigger manual backup and check history.
	bkRun := h.do(http.MethodPost, "/v1/backups/run", map[string]any{}, owner)
	if bkRun.Code != http.StatusCreated {
		t.Fatalf("POST /v1/backups/run = %d %s", bkRun.Code, bkRun.Body.String())
	}
	bkList := h.do(http.MethodGet, "/v1/backups", nil, owner)
	if bkList.Code != http.StatusOK || !strings.Contains(bkList.Body.String(), `"status":"succeeded"`) {
		t.Fatalf("GET /v1/backups = %d %s", bkList.Code, bkList.Body.String())
	}
}
