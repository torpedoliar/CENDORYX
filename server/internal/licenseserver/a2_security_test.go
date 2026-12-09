package licenseserver

import (
	"archive/zip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
)

func TestTOTPReplayRejected(t *testing.T) {
	h := newTestHarness(t)
	code, err := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}

	// First sign-in with this 30s code succeeds.
	okRec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": h.ownerPass, "totp_code": code,
	}, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("first login = %d %s", okRec.Code, okRec.Body.String())
	}

	// Replaying the exact same code within the same 30s window is rejected.
	replayRec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": h.ownerPass, "totp_code": code,
	}, nil)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replay login = %d %s, want 401", replayRec.Code, replayRec.Body.String())
	}

	// Earlier time step is also rejected even within +/-1 drift window.
	prevCode, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Add(-30*time.Second).Unix()/30))
	prevRec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": h.ownerPass, "totp_code": prevCode,
	}, nil)
	if prevRec.Code != http.StatusUnauthorized {
		t.Fatalf("earlier step login = %d %s, want 401", prevRec.Code, prevRec.Body.String())
	}

	// Next 30s time step is accepted.
	h.advance(30 * time.Second)
	nextCode, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	nextRec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": h.ownerEmail, "password": h.ownerPass, "totp_code": nextCode,
	}, nil)
	if nextRec.Code != http.StatusOK {
		t.Fatalf("next step login = %d %s, want 200", nextRec.Code, nextRec.Body.String())
	}
}

func TestRecoveryPackRequiresStepUp(t *testing.T) {
	h := newTestHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// Missing password -> 401 + denied audit.
	h.advance(30 * time.Second)
	code1, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	noPass := h.do(http.MethodPost, "/v1/recovery-pack", map[string]string{
		"passphrase": "recovery-pack-passphrase-1",
		"totp_code":  code1,
	}, ownerCookie)
	if noPass.Code != http.StatusUnauthorized {
		t.Fatalf("missing password = %d, want 401", noPass.Code)
	}

	// Wrong TOTP -> 401 + denied audit.
	badTOTP := h.do(http.MethodPost, "/v1/recovery-pack", map[string]string{
		"passphrase": "recovery-pack-passphrase-1",
		"password":   h.ownerPass,
		"totp_code":  "000000",
	}, ownerCookie)
	if badTOTP.Code != http.StatusUnauthorized {
		t.Fatalf("wrong totp = %d, want 401", badTOTP.Code)
	}

	// Replay of previously consumed TOTP -> 401.
	h.advance(30 * time.Second)
	code2, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	okRec := h.do(http.MethodPost, "/v1/recovery-pack", map[string]string{
		"passphrase": "recovery-pack-passphrase-1",
		"password":   h.ownerPass,
		"totp_code":  code2,
	}, ownerCookie)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "recovery_pack") {
		t.Fatalf("valid step-up recovery pack = %d %s", okRec.Code, okRec.Body.String())
	}
	replayRec := h.do(http.MethodPost, "/v1/recovery-pack", map[string]string{
		"passphrase": "recovery-pack-passphrase-1",
		"password":   h.ownerPass,
		"totp_code":  code2,
	}, ownerCookie)
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replay totp recovery pack = %d, want 401", replayRec.Code)
	}

	aud, err := h.store.ListAudit(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	deniedCount := 0
	for _, e := range aud {
		if e.Action == "authority_key.recovery_pack_denied" {
			deniedCount++
		}
	}
	if deniedCount < 3 {
		t.Fatalf("expected >= 3 recovery_pack_denied audits, got %d", deniedCount)
	}
}

func TestBackupRejectsEmptyOrShortPassphraseAndNeverWritesPlainConf(t *testing.T) {
	h := newTestHarness(t)
	tmpDir := t.TempDir()
	confDir := filepath.Join(tmpDir, "conf")
	if err := os.MkdirAll(confDir, 0o750); err != nil {
		t.Fatal(err)
	}
	confPath := filepath.Join(confDir, "license-server.conf")
	if err := os.WriteFile(confPath, []byte("CENDORYX_CENTRAL_MASTER_KEY="+"dummy-test-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(tmpDir, "backups")
	dataDir := filepath.Join(tmpDir, "data")

	h.handler = NewHandler(Options{
		Store:         h.store,
		Authority:     h.authority,
		Box:           h.box,
		DataDir:       dataDir,
		BootstrapPath: confPath,
		SessionTTL:    8 * time.Hour,
		LoginPolicy:   auth.DefaultLoginPolicy,
		LoginLimiter:  ratelimit.New(50, 120),
		BackupDumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP-TEST"), 0o600)
		},
		Now: func() time.Time { return h.now },
	})

	owner := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// Short or empty passphrase rejected with 400.
	shortDummy := "short-" + "11ch"
	for _, badVal := range []string{"", shortDummy} {
		v := badVal
		rec := h.do(http.MethodPut, "/v1/settings", SettingsPatch{BackupPassphrase: &v}, owner)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT /v1/settings bad passphrase %q = %d, want 400", badVal, rec.Code)
		}
	}

	// Path guards reject traversal, relative paths, system dirs, and bootstrap parent/same dir.
	for _, badDir := range []string{
		"relative/backups",
		backupDir + string(filepath.Separator) + ".." + string(filepath.Separator) + "escape",
		confDir,
		tmpDir, // parent of confDir
	} {
		rec := h.do(http.MethodPut, "/v1/settings", map[string]any{
			"backup_dir": badDir,
		}, owner)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT /v1/settings bad backup_dir %q = %d, want 400", badDir, rec.Code)
		}
	}
	sysDir := "/etc/cendoryx-bk"
	if runtime.GOOS == "windows" {
		sysDir = `C:\Windows\Temp\cendoryx-bk`
	}
	if rec := h.do(http.MethodPut, "/v1/settings", map[string]any{"release_storage_dir": sysDir}, owner); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /v1/settings system dir %q = %d, want 400", sysDir, rec.Code)
	}

	// RunBackup fails closed when passphrase is not configured.
	runNoPass := h.do(http.MethodPost, "/v1/backups/run", map[string]any{}, owner)
	if runNoPass.Code != http.StatusBadRequest || !strings.Contains(runNoPass.Body.String(), "backup_passphrase_required") {
		t.Fatalf("backup without passphrase = %d %s, want 400 backup_passphrase_required", runNoPass.Code, runNoPass.Body.String())
	}

	// Configure valid >= 12 char passphrase and safe backup_dir, then run backup.
	validPhrase := "dummy-test-" + "phrase-2026"
	okPut := h.do(http.MethodPut, "/v1/settings", SettingsPatch{
		BackupDir:        &backupDir,
		BackupPassphrase: &validPhrase,
	}, owner)
	if okPut.Code != http.StatusOK {
		t.Fatalf("PUT /v1/settings = %d %s", okPut.Code, okPut.Body.String())
	}
	// Cannot clear backup_passphrase back to empty.
	emptyPhrase := ""
	if clearPut := h.do(http.MethodPut, "/v1/settings", SettingsPatch{BackupPassphrase: &emptyPhrase}, owner); clearPut.Code != http.StatusBadRequest {
		t.Fatalf("clear backup_passphrase = %d, want 400", clearPut.Code)
	}

	runOK := h.do(http.MethodPost, "/v1/backups/run", map[string]any{}, owner)
	if runOK.Code != http.StatusCreated {
		t.Fatalf("POST /v1/backups/run = %d %s", runOK.Code, runOK.Body.String())
	}
	var bkRun BackupRun
	if err := json.Unmarshal(runOK.Body.Bytes(), &bkRun); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(filepath.Join(backupDir, bkRun.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["db.dump"] || !names["license-server.conf.enc"] || names["license-server.conf"] || len(names) != 2 {
		t.Fatalf("unexpected zip entries: %+v", names)
	}
}

func TestExecPgDumpOmitsPasswordFromArgs(t *testing.T) {
	dummyPrefix := "dummy-test-pg-val"
	secretPass := dummyPrefix + ":123"
	dbURL := "postgres://cendoryx_license:" + dummyPrefix + "%3A123@127.0.0.1:5432/cendoryx_central?sslmode=disable"
	outFile := filepath.Join(t.TempDir(), "out.dump")

	// Verify preparePgDumpCommand strips password from args and creates 0600 PGPASSFILE.
	cmd, cleanup, err := preparePgDumpCommand(context.Background(), "pg_dump", dbURL, outFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range cmd.Args {
		if strings.Contains(arg, secretPass) || strings.Contains(arg, dummyPrefix) {
			cleanup()
			t.Fatalf("password leaked into pg_dump args: %q", arg)
		}
	}
	var pgpassPath string
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "PGPASSFILE=") {
			pgpassPath = strings.TrimPrefix(kv, "PGPASSFILE=")
		}
	}
	if pgpassPath == "" {
		cleanup()
		t.Fatal("missing PGPASSFILE in cmd.Env")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(pgpassPath)
		if err != nil {
			cleanup()
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			cleanup()
			t.Fatalf("pgpass permissions = %o, want 0600", info.Mode().Perm())
		}
	}
	rawPgPass, err := os.ReadFile(pgpassPath)
	if err != nil {
		cleanup()
		t.Fatal(err)
	}
	if !strings.Contains(string(rawPgPass), dummyPrefix+`\:123`) {
		cleanup()
		t.Fatalf("unexpected PGPASSFILE content: %q", string(rawPgPass))
	}
	cleanup()
	if _, err := os.Stat(pgpassPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pgpass file not removed by cleanup: %v", err)
	}

	// Build a tiny native mock pg_dump binary to test execPgDump end-to-end.
	mockDir := t.TempDir()
	mockSrc := filepath.Join(mockDir, "mock_pg_dump.go")
	mockBin := filepath.Join(mockDir, "pg_dump")
	if runtime.GOOS == "windows" {
		mockBin += ".exe"
	}
	src := `package main
import (
	"fmt"
	"os"
	"strings"
)
func main() {
	out := ""
	for i := 0; i < len(os.Args); i++ {
		if os.Args[i] == "-f" && i+1 < len(os.Args) {
			out = os.Args[i+1]
		}
	}
	pgpass, err := os.ReadFile(os.Getenv("PGPASSFILE"))
	if err != nil {
		os.Exit(2)
	}
	payload := fmt.Sprintf("ARGS=%s\nPGPASS=%s", strings.Join(os.Args[1:], "|"), string(pgpass))
	if err := os.WriteFile(out, []byte(payload), 0o600); err != nil {
		os.Exit(3)
	}
}
`
	if err := os.WriteFile(mockSrc, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command("go", "build", "-o", mockBin, mockSrc)
	if buildOut, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build mock pg_dump: %v: %s", err, string(buildOut))
	}
	if err := execPgDump(context.Background(), mockBin, dbURL, outFile); err != nil {
		t.Fatalf("execPgDump: %v", err)
	}
	recorded, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Split(string(recorded), "\n")[0], dummyPrefix) {
		t.Fatalf("mock pg_dump observed password in os.Args: %s", string(recorded))
	}
	if !strings.Contains(string(recorded), "PGPASS=127.0.0.1:5432:cendoryx_central:cendoryx_license:"+dummyPrefix+`\:123`) {
		t.Fatalf("mock pg_dump did not receive expected PGPASSFILE: %s", string(recorded))
	}
}

func TestMandatory2FAAndResetFlow(t *testing.T) {
	h := newTestHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// 1. POST /v1/operators rejects owner and operator with enable_2fa=false.
	for _, role := range []string{RoleOwner, RoleOperator} {
		rec := h.do(http.MethodPost, "/v1/operators", map[string]any{
			"email": "no2fa-" + role + "@vendor.example", "display_name": "No2FA", "role": role,
			"password": "valid-password-1234", "enable_2fa": false,
		}, ownerCookie)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "totp_required") {
			t.Fatalf("create %s without 2fa = %d %s, want 400 totp_required", role, rec.Code, rec.Body.String())
		}
	}

	// 2. Pre-A2 operator without 2FA can sign in with password only, gets totp_enrollment_required=true,
	// and is restricted strictly to self 2FA enrollment + /v1/auth/me + /v1/auth/logout.
	legacyPassHash, _ := auth.HashPassword("legacy-op-pass-1234")
	legacyOp, err := h.store.CreateOperator(context.Background(), OperatorCreate{
		Email: "legacy-op@vendor.example", DisplayName: "Legacy Op", Role: RoleOperator, PasswordHash: legacyPassHash,
	}, h.now)
	if err != nil {
		t.Fatal(err)
	}
	legacyLogin := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "legacy-op@vendor.example", "password": "legacy-op-pass-1234",
	}, nil)
	if legacyLogin.Code != http.StatusOK || !strings.Contains(legacyLogin.Body.String(), `"totp_enrollment_required":true`) {
		t.Fatalf("legacy login = %d %s", legacyLogin.Code, legacyLogin.Body.String())
	}
	legacyCookie := cookieOf(t, legacyLogin)
	if me := h.do(http.MethodGet, "/v1/auth/me", nil, legacyCookie); me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"totp_enrollment_required":true`) {
		t.Fatalf("legacy /v1/auth/me = %d %s", me.Code, me.Body.String())
	}
	if blocked := h.do(http.MethodGet, "/v1/customers", nil, legacyCookie); blocked.Code != http.StatusForbidden || !strings.Contains(blocked.Body.String(), "totp_enrollment_required") {
		t.Fatalf("legacy GET /v1/customers = %d %s, want 403 totp_enrollment_required", blocked.Code, blocked.Body.String())
	}

	// Self enrollment succeeds and revokes old session.
	setup2FA := h.do(http.MethodPost, "/v1/operators/"+legacyOp.ID+"/2fa/setup", map[string]any{}, legacyCookie)
	if setup2FA.Code != http.StatusOK {
		t.Fatalf("legacy 2fa/setup = %d %s", setup2FA.Code, setup2FA.Body.String())
	}
	var setupResp struct {
		Secret string `json:"totp_secret"`
	}
	_ = json.Unmarshal(setup2FA.Body.Bytes(), &setupResp)
	legacyCode, _ := auth.TOTPCode(setupResp.Secret, uint64(h.now.Unix()/30))
	enRec := h.do(http.MethodPost, "/v1/operators/"+legacyOp.ID+"/2fa/enable", map[string]string{
		"totp_secret": setupResp.Secret, "totp_code": legacyCode, "password": "legacy-op-pass-1234",
	}, legacyCookie)
	if enRec.Code != http.StatusOK {
		t.Fatalf("legacy 2fa/enable = %d %s", enRec.Code, enRec.Body.String())
	}
	if oldSess := h.do(http.MethodGet, "/v1/auth/me", nil, legacyCookie); oldSess.Code != http.StatusUnauthorized {
		t.Fatalf("old session after self-enroll = %d, want 401", oldSess.Code)
	}
	newLegacyCookie := h.signIn("legacy-op@vendor.example", "legacy-op-pass-1234", setupResp.Secret)
	if allowed := h.do(http.MethodGet, "/v1/customers", nil, newLegacyCookie); allowed.Code != http.StatusOK {
		t.Fatalf("enrolled operator GET /v1/customers = %d %s", allowed.Code, allowed.Body.String())
	}

	// 3. /2fa/disable is rejected 403 for owner and operator.
	h.advance(30 * time.Second)
	ownerStepCode, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if disOp := h.do(http.MethodPost, "/v1/operators/"+legacyOp.ID+"/2fa/disable", map[string]string{
		"password": h.ownerPass, "totp_code": ownerStepCode,
	}, ownerCookie); disOp.Code != http.StatusForbidden {
		t.Fatalf("disable operator 2FA = %d %s, want 403", disOp.Code, disOp.Body.String())
	}

	// 4. PATCH /v1/operators/{id} reset_2fa requires step-up, does NOT return totp_secret/otpauth_uri,
	// clears totp_secret_sealed, revokes target sessions, and writes operator.2fa_reset audit.
	badReset := h.do(http.MethodPatch, "/v1/operators/"+legacyOp.ID, map[string]any{
		"reset_2fa": true,
	}, ownerCookie)
	if badReset.Code != http.StatusUnauthorized {
		t.Fatalf("reset_2fa without step-up = %d, want 401", badReset.Code)
	}

	okReset := h.do(http.MethodPatch, "/v1/operators/"+legacyOp.ID, map[string]any{
		"reset_2fa": true,
		"password":  h.ownerPass,
		"totp_code": ownerStepCode,
	}, ownerCookie)
	if okReset.Code != http.StatusOK {
		t.Fatalf("reset_2fa with step-up = %d %s", okReset.Code, okReset.Body.String())
	}
	if strings.Contains(okReset.Body.String(), "totp_secret") || strings.Contains(okReset.Body.String(), "otpauth_uri") {
		t.Fatalf("reset_2fa leaked TOTP secret to caller: %s", okReset.Body.String())
	}
	if !strings.Contains(okReset.Body.String(), `"totp_enabled":false`) {
		t.Fatalf("reset_2fa did not clear totp_enabled: %s", okReset.Body.String())
	}
	if revokedSess := h.do(http.MethodGet, "/v1/auth/me", nil, newLegacyCookie); revokedSess.Code != http.StatusUnauthorized {
		t.Fatalf("target session after reset_2fa = %d, want 401", revokedSess.Code)
	}
	// Target must re-enroll on next login.
	reLogin := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "legacy-op@vendor.example", "password": "legacy-op-pass-1234",
	}, nil)
	if reLogin.Code != http.StatusOK || !strings.Contains(reLogin.Body.String(), `"totp_enrollment_required":true`) {
		t.Fatalf("target re-login after reset_2fa = %d %s", reLogin.Code, reLogin.Body.String())
	}

	// 5. Last active owner cannot be demoted or deactivated via HTTP -> 409 last_owner.
	ops, _ := h.store.ListOperators(context.Background())
	var ownerID string
	for _, op := range ops {
		if op.Email == h.ownerEmail {
			ownerID = op.ID
		}
	}
	h.advance(30 * time.Second)
	ownerStepCode2, _ := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	demoteLast := h.do(http.MethodPatch, "/v1/operators/"+ownerID, map[string]any{
		"role":      RoleOperator,
		"password":  h.ownerPass,
		"totp_code": ownerStepCode2,
	}, ownerCookie)
	if demoteLast.Code != http.StatusConflict || !strings.Contains(demoteLast.Body.String(), "last_owner") {
		t.Fatalf("demote last owner = %d %s, want 409 last_owner", demoteLast.Code, demoteLast.Body.String())
	}

	aud, _ := h.store.ListAudit(context.Background(), 20)
	foundResetAudit := false
	for _, e := range aud {
		if e.Action == "operator.2fa_reset" && e.TargetID == legacyOp.ID {
			foundResetAudit = true
		}
	}
	if !foundResetAudit {
		t.Fatal("missing operator.2fa_reset audit entry")
	}
}

func TestSetupCompleteChecksCodeBeforeArgon2AndRateLimits(t *testing.T) {
	now := time.Date(2026, 11, 23, 11, 0, 0, 0, time.UTC)
	box := testBox(t)
	st := NewMemStore()
	ctx := context.Background()
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	if _, _, err := EnsureSetupCode(ctx, st, dataDir, now); err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Options{
		Store:        st,
		Authority:    authMgr,
		Box:          box,
		DataDir:      dataDir,
		LoginLimiter: ratelimit.New(2, 2),
		Now:          func() time.Time { return now },
	})

	doReq := func(path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.10:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Wrong setup code returns 403 immediately (even with invalid/empty password) before Argon2.
	rec1 := doReq("/v1/setup/complete", map[string]any{
		"code":         "AAAAA-BBBBB-CCCCC-DDDDD",
		"email":        "founder@vendor.example",
		"display_name": "Founder",
		"password":     "valid-password-1234",
	})
	if rec1.Code != http.StatusForbidden {
		t.Fatalf("wrong setup code = %d, want 403", rec1.Code)
	}
	rec2 := doReq("/v1/setup/totp", map[string]any{"email": "founder@vendor.example"})
	if rec2.Code != http.StatusOK {
		t.Fatalf("second setup mutation = %d, want 200", rec2.Code)
	}
	// Third setup mutation hits rate limiter (burst=2).
	rec3 := doReq("/v1/setup/complete", map[string]any{"code": "AAAAA-BBBBB-CCCCC-DDDDD"})
	if rec3.Code != http.StatusTooManyRequests {
		t.Fatalf("third setup mutation = %d, want 429", rec3.Code)
	}
}

func TestIsSecureCookie(t *testing.T) {
	plainReq := httptest.NewRequest(http.MethodPost, "http://license.example/v1/auth/login", nil)
	if isSecureCookie(plainReq, Options{}) {
		t.Fatal("plain HTTP without flags should not mark cookie Secure")
	}
	if !isSecureCookie(plainReq, Options{CookieSecure: true}) {
		t.Fatal("CookieSecure=true should mark cookie Secure")
	}
	if !isSecureCookie(plainReq, Options{PublicURL: "https://license.example"}) {
		t.Fatal("https PublicURL should mark cookie Secure")
	}
	fwdReq := httptest.NewRequest(http.MethodPost, "http://license.example/v1/auth/login", nil)
	fwdReq.Header.Set("X-Forwarded-Proto", "https")
	if isSecureCookie(fwdReq, Options{}) {
		t.Fatal("untrusted X-Forwarded-Proto: https without trusted proxy must not mark cookie Secure")
	}
	trustedNets, err := ParseTrustedProxies("192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	if !isSecureCookie(fwdReq, Options{TrustedProxies: trustedNets}) {
		t.Fatal("X-Forwarded-Proto: https from trusted proxy should mark cookie Secure")
	}
	if !isSecureCookie(fwdReq, Options{TrustProxy: true}) {
		t.Fatal("legacy TrustProxy=true with X-Forwarded-Proto: https should mark cookie Secure")
	}
	tlsReq := httptest.NewRequest(http.MethodPost, "https://license.example/v1/auth/login", nil)
	tlsReq.TLS = &tls.ConnectionState{}
	if !isSecureCookie(tlsReq, Options{}) {
		t.Fatal("TLS request should mark cookie Secure")
	}
}

func TestOperatorPromotionStepUpAndSecretFreeAudit(t *testing.T) {
	h := newTestHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)
	opCookie := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	// Look up the non-owner operator's ID.
	listRec := h.do(http.MethodGet, "/v1/operators", nil, ownerCookie)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/operators = %d %s", listRec.Code, listRec.Body.String())
	}
	var opsResp struct {
		Operators []Operator `json:"operators"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &opsResp); err != nil {
		t.Fatal(err)
	}
	var opID string
	for _, op := range opsResp.Operators {
		if op.Email == h.opEmail {
			opID = op.ID
		}
	}
	if opID == "" {
		t.Fatal("target operator not found")
	}

	// 1. Promoting operator -> owner without step-up credentials MUST be rejected (401)
	// and must record a secret-free audit entry.
	noStep := h.do(http.MethodPatch, "/v1/operators/"+opID, map[string]any{
		"role": RoleOwner,
	}, ownerCookie)
	if noStep.Code != http.StatusUnauthorized {
		t.Fatalf("promote without step-up = %d %s, want 401", noStep.Code, noStep.Body.String())
	}

	// 2. Promoting with valid password + invalid TOTP code MUST also fail 401 and audit denial.
	wrongTOTP := "000000"
	badTOTP := h.do(http.MethodPatch, "/v1/operators/"+opID, map[string]any{
		"role":      RoleOwner,
		"password":  h.ownerPass,
		"totp_code": wrongTOTP,
	}, ownerCookie)
	if badTOTP.Code != http.StatusUnauthorized {
		t.Fatalf("promote with bad TOTP = %d %s, want 401", badTOTP.Code, badTOTP.Body.String())
	}

	auditRec := h.do(http.MethodGet, "/v1/audit", nil, ownerCookie)
	if auditRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/audit = %d %s", auditRec.Code, auditRec.Body.String())
	}
	auditBody := auditRec.Body.String()
	if !strings.Contains(auditBody, "operator.step_up_denied") {
		t.Fatalf("expected operator.step_up_denied audit entry, got %s", auditBody)
	}
	for _, secret := range []string{h.ownerPass, h.opPass, h.ownerTOTP, h.opTOTP, wrongTOTP} {
		if strings.Contains(auditBody, secret) {
			t.Fatalf("secret %q leaked into audit log: %s", secret, auditBody)
		}
	}

	// 3. Valid password + fresh TOTP code promotes cleanly and revokes target sessions.
	h.advance(30 * time.Second)
	freshCode, err := auth.TOTPCode(h.ownerTOTP, uint64(h.now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	okProm := h.do(http.MethodPatch, "/v1/operators/"+opID, map[string]any{
		"role":      RoleOwner,
		"password":  h.ownerPass,
		"totp_code": freshCode,
	}, ownerCookie)
	if okProm.Code != http.StatusOK {
		t.Fatalf("promote with valid step-up = %d %s, want 200", okProm.Code, okProm.Body.String())
	}
	if !strings.Contains(okProm.Body.String(), `"role":"owner"`) {
		t.Fatalf("expected promoted role=owner, got %s", okProm.Body.String())
	}
	if check := h.do(http.MethodGet, "/v1/auth/me", nil, opCookie); check.Code != http.StatusUnauthorized {
		t.Fatalf("target operator session after promotion = %d, want 401", check.Code)
	}
}

func TestRunBackupFailsWhenBootstrapMissingOrUnreadable(t *testing.T) {
	h := newTestHarness(t)
	tmp := t.TempDir()
	backupDir := filepath.Join(tmp, "backups")
	missingConf := filepath.Join(tmp, "does-not-exist", "license-server.conf")
	passVal := "synthetic-bk-pass-" + "2026"
	sealedPass, err := h.box.Seal([]byte(passVal), "ls_setting:"+SettingBackupPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	rawSealed, _ := json.Marshal(sealedSetting{Sealed: sealedPass})
	rawDir, _ := json.Marshal(backupDir)
	if err := h.store.PutServerSettings(context.Background(), map[string][]byte{
		SettingBackupPassphrase: rawSealed,
		SettingBackupDir:        rawDir,
	}, h.ownerEmail, h.now); err != nil {
		t.Fatal(err)
	}

	_, err = RunBackup(context.Background(), Options{
		Store:         h.store,
		Box:           h.box,
		DataDir:       filepath.Join(tmp, "data"),
		BootstrapPath: missingConf,
		BackupDumpFunc: func(_ context.Context, outFile string) error {
			return os.WriteFile(outFile, []byte("PGDMP-TEST"), 0o600)
		},
		Now: func() time.Time { return h.now },
	}, "manual")
	if err == nil || !strings.Contains(err.Error(), "bootstrap") {
		t.Fatalf("expected explicit error for missing BootstrapPath, got %v", err)
	}
}

func TestExecPgDumpRejectsUnsafeDSNAndRedactsErrors(t *testing.T) {
	outFile := filepath.Join(t.TempDir(), "out.dump")
	secretTok := "synth-secret-pg-" + "999"

	badDSNs := []struct {
		name string
		dsn  string
	}{
		{"empty", ""},
		{"keyword_value", "host=127.0.0.1 dbname=cendoryx_central user=u password=" + secretTok},
		{"malformed_url", "postgres://u:" + secretTok + "@[invalid/db"},
		{"non_postgres_scheme", "mysql://u:" + secretTok + "@127.0.0.1:3306/db"},
		{"query_password", "postgres://u@127.0.0.1:5432/db?password=" + secretTok},
		{"query_passfile", "postgres://u@127.0.0.1:5432/db?passfile=/tmp/pgpass"},
		{"missing_host_with_creds", "postgres://u:" + secretTok + "@/db"},
		{"missing_dbname_with_creds", "postgres://u:" + secretTok + "@127.0.0.1:5432/"},
		{"query_host_override_with_creds", "postgres://u:" + secretTok + "@127.0.0.1:5432/db?host=/tmp"},
		{"trailing_newline_in_dsn", "postgres://u:" + secretTok + "@127.0.0.1:5432/db\n"},
		{"embedded_newline_in_dsn", "postgres://u:" + secretTok + "\n*:*:*:*@127.0.0.1:5432/db"},
	}
	for _, tc := range badDSNs {
		_, cleanup, err := preparePgDumpCommand(context.Background(), "pg_dump", tc.dsn, outFile)
		cleanup()
		if err == nil {
			t.Fatalf("%s: expected error for unsafe DSN, got nil", tc.name)
		}
		if strings.Contains(err.Error(), secretTok) || (tc.dsn != "" && strings.Contains(err.Error(), tc.dsn)) {
			t.Fatalf("%s: error leaked raw DSN/secret: %v", tc.name, err)
		}
	}

	// Verify execPgDump sanitizes failing pg_dump stderr/output so secrets and raw DSN never appear.
	mockDir := t.TempDir()
	mockSrc := filepath.Join(mockDir, "fail_pg_dump.go")
	mockBin := filepath.Join(mockDir, "pg_dump")
	if runtime.GOOS == "windows" {
		mockBin += ".exe"
	}
	failSrc := `package main
import (
	"fmt"
	"os"
)
func main() {
	dsn := os.Getenv("TEST_RAW_DSN")
	pass := os.Getenv("TEST_SECRET_TOK")
	fmt.Fprintf(os.Stderr, "pg_dump: error: failed connecting to %s with secret %s\n", dsn, pass)
	os.Exit(1)
}`
	if err := os.WriteFile(mockSrc, []byte(failSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command("go", "build", "-o", mockBin, mockSrc)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build failing mock pg_dump: %v: %s", err, string(out))
	}
	rawDSN := "postgres://cendoryx_license:" + secretTok + "@127.0.0.1:5432/cendoryx_central?sslmode=disable"
	t.Setenv("TEST_RAW_DSN", rawDSN)
	t.Setenv("TEST_SECRET_TOK", secretTok)
	err := execPgDump(context.Background(), mockBin, rawDSN, outFile)
	if err == nil {
		t.Fatal("expected error from failing mock pg_dump")
	}
	if strings.Contains(err.Error(), secretTok) || strings.Contains(err.Error(), rawDSN) {
		t.Fatalf("execPgDump leaked secret/raw DSN in error: %v", err)
	}
}

func TestBackupDisabledDefaultAndPassphraseGate(t *testing.T) {
	h := newTestHarness(t)
	ownerCookie := h.signIn(h.ownerEmail, h.ownerPass, h.ownerTOTP)

	// 1. Default backup_enabled is false when unconfigured.
	getInit := h.do(http.MethodGet, "/v1/settings", nil, ownerCookie)
	if getInit.Code != http.StatusOK || !strings.Contains(getInit.Body.String(), `"backup_enabled":false`) {
		t.Fatalf("initial GET /v1/settings = %d %s, want backup_enabled:false", getInit.Code, getInit.Body.String())
	}

	// 2. Enabling backup_enabled=true via PUT /v1/settings without passphrase MUST return 400.
	enable := true
	badEnable := h.do(http.MethodPut, "/v1/settings", SettingsPatch{BackupEnabled: &enable}, ownerCookie)
	if badEnable.Code != http.StatusBadRequest {
		t.Fatalf("PUT /v1/settings enable without passphrase = %d %s, want 400", badEnable.Code, badEnable.Body.String())
	}

	// 3. Setting >=12-char passphrase alongside backup_enabled=true succeeds.
	validPass := "synthetic-bk-pass-" + "2026"
	okEnable := h.do(http.MethodPut, "/v1/settings", SettingsPatch{
		BackupEnabled:    &enable,
		BackupPassphrase: &validPass,
	}, ownerCookie)
	if okEnable.Code != http.StatusOK || !strings.Contains(okEnable.Body.String(), `"backup_enabled":true`) {
		t.Fatalf("PUT /v1/settings enable with passphrase = %d %s", okEnable.Code, okEnable.Body.String())
	}

	// 4. Existing installation with pre-existing backup_enabled=true stays active and writable
	// for unrelated settings even if no passphrase row exists yet.
	h2 := newTestHarness(t)
	owner2 := h2.signIn(h2.ownerEmail, h2.ownerPass, h2.ownerTOTP)
	trueJSON, _ := json.Marshal(true)
	if err := h2.store.PutServerSettings(context.Background(), map[string][]byte{
		SettingBackupEnabled: trueJSON,
	}, h2.ownerEmail, h2.now); err != nil {
		t.Fatal(err)
	}
	pub := "https://license-existing.example"
	upd := h2.do(http.MethodPut, "/v1/settings", SettingsPatch{
		PublicURL:     &pub,
		BackupEnabled: &enable,
	}, owner2)
	if upd.Code != http.StatusOK || !strings.Contains(upd.Body.String(), `"backup_enabled":true`) {
		t.Fatalf("updating existing installation with active backup = %d %s", upd.Code, upd.Body.String())
	}
}
