package licenseserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

func cookieOf(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	t.Fatal("missing session cookie")
	return nil
}

func mustSecret(t *testing.T) string {
	t.Helper()
	sec, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	return sec
}

// Changing an account's second-factor posture is an authentication change, so the acting
// principal must prove itself (ADR 0061 item 4 hardening). Without the password a stolen
// session alone could weaken the account.
func TestOperatorTwoFactorRequiresFreshProof(t *testing.T) {
	h, code := newUnsetHarness(t)

	pack := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{
		"code": code, "passphrase": "recovery-passphrase-2026",
	}, nil)
	if pack.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", pack.Code, pack.Body.String())
	}
	ownerSecret := mustSecret(t)
	ownerCode, _ := auth.TOTPCode(ownerSecret, uint64(h.now.Unix()/30))
	comp := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": code, "email": "founder-2fa@vendor.example", "display_name": "Founder",
		"password": "founder-password-1234", "totp_secret": ownerSecret, "totp_code": ownerCode,
	}, nil)
	if comp.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", comp.Code, comp.Body.String())
	}
	ownerCookie := cookieOf(t, h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "founder-2fa@vendor.example", "password": "founder-password-1234", "totp_code": ownerCode,
	}, nil))

	// Viewer may be created without 2FA; owner/operator require enable_2fa=true.
	opRec := h.do(http.MethodPost, "/v1/operators", map[string]any{
		"email": "viewer-2fa@vendor.example", "display_name": "Viewer", "role": RoleViewer, "password": "viewer-password-1234",
	}, ownerCookie)
	if opRec.Code != http.StatusCreated {
		t.Fatalf("create viewer = %d %s", opRec.Code, opRec.Body.String())
	}
	var opResp struct {
		Operator Operator `json:"operator"`
	}
	if err := json.Unmarshal(opRec.Body.Bytes(), &opResp); err != nil {
		t.Fatal(err)
	}
	opPath := "/v1/operators/" + opResp.Operator.ID

	setup := h.do(http.MethodPost, opPath+"/2fa/setup", map[string]any{}, ownerCookie)
	if setup.Code != http.StatusOK {
		t.Fatalf("setup 2fa = %d %s", setup.Code, setup.Body.String())
	}
	var totp struct {
		Secret string `json:"totp_secret"`
	}
	if err := json.Unmarshal(setup.Body.Bytes(), &totp); err != nil || totp.Secret == "" {
		t.Fatalf("setup body = %s", setup.Body.String())
	}
	h.advance(30 * time.Second)
	validCode, _ := auth.TOTPCode(totp.Secret, uint64(h.now.Unix()/30))
	ownerActorCode, _ := auth.TOTPCode(ownerSecret, uint64(h.now.Unix()/30))

	// The owner acting on another account proves with the OWNER's password and TOTP.
	if rec := h.do(http.MethodPost, opPath+"/2fa/enable", map[string]string{
		"totp_secret": totp.Secret, "totp_code": validCode, "current_totp_code": ownerActorCode,
	}, ownerCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("enable without a password = %d, want 401", rec.Code)
	}
	if rec := h.do(http.MethodPost, opPath+"/2fa/enable", map[string]string{
		"totp_secret": totp.Secret, "totp_code": validCode, "password": "wrong-password", "current_totp_code": ownerActorCode,
	}, ownerCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("enable with a wrong password = %d, want 401", rec.Code)
	}
	if rec := h.do(http.MethodPost, opPath+"/2fa/enable", map[string]string{
		"totp_secret": totp.Secret, "totp_code": validCode, "password": "founder-password-1234",
	}, ownerCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("enable without actor TOTP = %d, want 401", rec.Code)
	}
	okEnable := h.do(http.MethodPost, opPath+"/2fa/enable", map[string]string{
		"totp_secret": totp.Secret, "totp_code": validCode, "password": "founder-password-1234", "current_totp_code": ownerActorCode,
	}, ownerCookie)
	if okEnable.Code != http.StatusOK || !strings.Contains(okEnable.Body.String(), `"totp_enabled":true`) {
		t.Fatalf("enable with proof = %d %s", okEnable.Code, okEnable.Body.String())
	}

	// Disable is equally gated (password + actor TOTP) for viewers.
	h.advance(30 * time.Second)
	ownerActorCode2, _ := auth.TOTPCode(ownerSecret, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, opPath+"/2fa/disable", map[string]any{"totp_code": ownerActorCode2}, ownerCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("disable without a password = %d, want 401", rec.Code)
	}
	okDisable := h.do(http.MethodPost, opPath+"/2fa/disable", map[string]string{
		"password": "founder-password-1234", "totp_code": ownerActorCode2,
	}, ownerCookie)
	if okDisable.Code != http.StatusOK || !strings.Contains(okDisable.Body.String(), `"totp_enabled":false`) {
		t.Fatalf("disable with proof = %d %s", okDisable.Code, okDisable.Body.String())
	}
}

// The self path additionally requires the current authenticator code when a factor is
// already set, in a field separate from the code that validates a new secret.
func TestSelfTwoFactorRotationRequiresBothCodes(t *testing.T) {
	h, code := newUnsetHarness(t)

	if rec := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{
		"code": code, "passphrase": "recovery-passphrase-2026",
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d", rec.Code)
	}
	// Setup with 2FA already enabled for the founder: the setup code route accepts it.
	setupSecret := mustSecret(t)
	code1, _ := auth.TOTPCode(setupSecret, uint64(h.now.Unix()/30))
	comp := h.do(http.MethodPost, "/v1/setup/complete", map[string]any{
		"code": code, "email": "self-2fa@vendor.example", "display_name": "Self", "password": "self-password-1234",
		"totp_secret": setupSecret, "totp_code": code1,
	}, nil)
	if comp.Code != http.StatusCreated {
		t.Fatalf("setup with 2fa = %d %s", comp.Code, comp.Body.String())
	}
	selfCookie := cookieOf(t, h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "self-2fa@vendor.example", "password": "self-password-1234", "totp_code": code1,
	}, nil))
	var me struct {
		Operator Operator `json:"operator"`
	}
	if rec := h.do(http.MethodGet, "/v1/auth/me", nil, selfCookie); rec.Code != http.StatusOK {
		t.Fatalf("me = %d %s", rec.Code, rec.Body.String())
	} else if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil || me.Operator.ID == "" {
		t.Fatalf("me body = %s", rec.Body.String())
	}
	selfPath := "/v1/operators/" + me.Operator.ID

	h.advance(30 * time.Second)
	rotated := mustSecret(t)
	rotatedCode, _ := auth.TOTPCode(rotated, uint64(h.now.Unix()/30))
	currentCode, _ := auth.TOTPCode(setupSecret, uint64(h.now.Unix()/30))

	// New code alone, even with the password, must not rotate the factor.
	if rec := h.do(http.MethodPost, selfPath+"/2fa/enable", map[string]string{
		"totp_secret": rotated, "totp_code": rotatedCode, "password": "self-password-1234",
	}, selfCookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("rotate without the current code = %d, want 400", rec.Code)
	}
	ok := h.do(http.MethodPost, selfPath+"/2fa/enable", map[string]string{
		"totp_secret": rotated, "totp_code": rotatedCode,
		"current_totp_code": currentCode, "password": "self-password-1234",
	}, selfCookie)
	if ok.Code != http.StatusOK {
		t.Fatalf("rotate with both codes = %d %s", ok.Code, ok.Body.String())
	}

	// The change revoked the actor's sessions: the old cookie no longer works.
	if rec := h.do(http.MethodGet, "/v1/auth/me", nil, selfCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session after rotation = %d, want 401", rec.Code)
	}
	// And the new factor is the rotated one.
	newCode, _ := auth.TOTPCode(rotated, uint64(h.now.Unix()/30))
	if rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "self-2fa@vendor.example", "password": "self-password-1234", "totp_code": newCode,
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("login with the rotated factor = %d %s", rec.Code, rec.Body.String())
	}
}
