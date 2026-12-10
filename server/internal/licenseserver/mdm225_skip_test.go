package licenseserver

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

// MDM #225: first-run "skip 2FA for now" — both gates stay mandatory on the skip path,
// the deferral is server-truth state on the first owner row only, every step-up and any
// other-account factor mutation still fail-closes, self-enrollment revokes the pre-change
// session and clears the deferral atomically, and a 2FA reset never revives it. Negative
// controls pin that legacy unenrolled accounts and second accounts cannot escape the gate.
func TestSetupSkipTOTPDeferral(t *testing.T) {
	h, code := newUnsetHarness(t)

	stRec := h.do(http.MethodGet, "/v1/setup", nil, nil)
	if stRec.Code != http.StatusOK || !strings.Contains(stRec.Body.String(), `"totp_skip_available":true`) {
		t.Fatalf("GET /v1/setup = %d %s, want totp_skip_available:true", stRec.Code, stRec.Body.String())
	}

	skipBody := map[string]any{
		"code":                 code,
		"email":                "founder@vendor.example",
		"display_name":         "Founder",
		"password":             "founder-password-1234",
		"skip_totp_enrollment": true,
	}

	if rec := h.do(http.MethodPost, "/v1/setup/complete", skipBody, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "recovery_pack_required") {
		t.Fatalf("skip before recovery pack = %d %s, want 409 recovery_pack_required", rec.Code, rec.Body.String())
	}

	pack := h.do(http.MethodPost, "/v1/setup/recovery-pack", map[string]string{"code": code, "passphrase": "recovery-passphrase-2026"}, nil)
	if pack.Code != http.StatusOK {
		t.Fatalf("recovery pack = %d %s", pack.Code, pack.Body.String())
	}

	badCode := map[string]any{
		"code": "AAAAA-BBBBB-CCCCC-DDDDD", "email": "founder@vendor.example", "display_name": "Founder",
		"password": "founder-password-1234", "skip_totp_enrollment": true,
	}
	if rec := h.do(http.MethodPost, "/v1/setup/complete", badCode, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("skip with wrong setup code = %d %s, want 403", rec.Code, rec.Body.String())
	}

	partial := map[string]any{
		"code": code, "email": "founder@vendor.example", "display_name": "Founder",
		"password": "founder-password-1234", "skip_totp_enrollment": true,
		"totp_secret": mustSecret(t),
	}
	if rec := h.do(http.MethodPost, "/v1/setup/complete", partial, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("skip with secret but no code = %d %s, want 400", rec.Code, rec.Body.String())
	}
	partial2 := map[string]any{
		"code": code, "email": "founder@vendor.example", "display_name": "Founder",
		"password": "founder-password-1234", "skip_totp_enrollment": true, "totp_code": "123456",
	}
	if rec := h.do(http.MethodPost, "/v1/setup/complete", partial2, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("skip with code but no secret = %d %s, want 400", rec.Code, rec.Body.String())
	}

	noFlag := map[string]any{
		"code": code, "email": "founder@vendor.example", "display_name": "Founder",
		"password": "founder-password-1234",
	}
	if rec := h.do(http.MethodPost, "/v1/setup/complete", noFlag, nil); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "owner account requires 2FA TOTP enrollment") {
		t.Fatalf("complete without skip flag or TOTP = %d %s, want 400", rec.Code, rec.Body.String())
	}

	comp := h.do(http.MethodPost, "/v1/setup/complete", skipBody, nil)
	if comp.Code != http.StatusCreated {
		t.Fatalf("skip setup complete = %d %s", comp.Code, comp.Body.String())
	}
	var compResp struct {
		Status   string   `json:"status"`
		Operator Operator `json:"operator"`
	}
	if err := json.Unmarshal(comp.Body.Bytes(), &compResp); err != nil {
		t.Fatal(err)
	}
	owner := compResp.Operator
	if owner.TOTPEnabled || !owner.TotpDeferred {
		t.Fatalf("created owner = %+v, want totp_enabled=false totp_deferred=true", owner)
	}
	stAfter := h.do(http.MethodGet, "/v1/setup", nil, nil)
	if strings.Contains(stAfter.Body.String(), `"totp_skip_available":true`) {
		t.Fatalf("skip advertised after setup completion: %s", stAfter.Body.String())
	}

	login := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "founder@vendor.example", "password": "founder-password-1234",
	}, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("deferred owner login = %d %s", login.Code, login.Body.String())
	}
	if strings.Contains(login.Body.String(), `"totp_enrollment_required":true`) || !strings.Contains(login.Body.String(), `"totp_deferred":true`) {
		t.Fatalf("deferred owner login body = %s, want totp_enrollment_required:false + totp_deferred:true", login.Body.String())
	}
	deferredCookie := cookieOf(t, login)

	me := h.do(http.MethodGet, "/v1/auth/me", nil, deferredCookie)
	if me.Code != http.StatusOK || strings.Contains(me.Body.String(), `"totp_enrollment_required":true`) {
		t.Fatalf("GET /v1/auth/me = %d %s", me.Code, me.Body.String())
	}
	if rec := h.do(http.MethodGet, "/v1/operators", nil, deferredCookie); rec.Code != http.StatusOK {
		t.Fatalf("deferred owner GET /v1/operators = %d %s, want 200", rec.Code, rec.Body.String())
	}

	prep := h.do(http.MethodPost, "/v1/authority-keys/prepare", map[string]any{
		"password": "founder-password-1234", "totp_code": "123456",
	}, deferredCookie)
	if prep.Code != http.StatusForbidden || !strings.Contains(prep.Body.String(), "totp_required") {
		t.Fatalf("deferred owner prepare key = %d %s, want 403 totp_required", prep.Code, prep.Body.String())
	}
	packDl := h.do(http.MethodPost, "/v1/recovery-pack", map[string]any{
		"passphrase": "recovery-passphrase-2026", "password": "founder-password-1234", "totp_code": "123456",
	}, deferredCookie)
	if packDl.Code != http.StatusForbidden || !strings.Contains(packDl.Body.String(), "totp_required") {
		t.Fatalf("deferred owner export recovery pack = %d %s, want 403 totp_required", packDl.Code, packDl.Body.String())
	}

	// The deferred owner cannot create ANY operator (viewer, operator, or owner): requireRole
	// refuses every non-GET route outside self-enrollment before the handler runs.
	for _, role := range []string{RoleViewer, RoleOperator, RoleOwner} {
		second := h.do(http.MethodPost, "/v1/operators", map[string]any{
			"email": "second@vendor.example", "display_name": "Second", "role": role, "password": "second-password-1234", "enable_2fa": true,
		}, deferredCookie)
		if second.Code != http.StatusForbidden || !strings.Contains(second.Body.String(), "totp_required") {
			t.Fatalf("deferred owner create %s operator = %d %s, want 403 totp_required", role, second.Code, second.Body.String())
		}
	}

	h.seedOperator("Viewer", "viewer@vendor.example", "viewer-password-1234", RoleViewer)
	legacyHash, err := auth.HashPassword("legacy-password-1234")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := h.store.CreateOperator(context.Background(), OperatorCreate{
		Email: "legacy@vendor.example", DisplayName: "Legacy", Role: RoleOwner, PasswordHash: legacyHash,
	}, h.now)
	if err != nil {
		t.Fatal(err)
	}
	if legacy.TotpDeferred {
		t.Fatalf("legacy unenrolled owner unexpectedly deferred: %+v", legacy)
	}
	legacyLogin := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "legacy@vendor.example", "password": "legacy-password-1234",
	}, nil)
	if legacyLogin.Code != http.StatusOK || !strings.Contains(legacyLogin.Body.String(), `"totp_enrollment_required":true`) {
		t.Fatalf("legacy owner login = %d %s, want 200 + totp_enrollment_required:true", legacyLogin.Code, legacyLogin.Body.String())
	}
	legacyCookie := cookieOf(t, legacyLogin)
	if rec := h.do(http.MethodGet, "/v1/customers", nil, legacyCookie); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "totp_enrollment_required") {
		t.Fatalf("legacy owner GET /v1/customers = %d %s, want 403 totp_enrollment_required", rec.Code, rec.Body.String())
	}

	viewer, err := h.store.GetOperatorByEmail(context.Background(), "viewer@vendor.example")
	if err != nil {
		t.Fatal(err)
	}
	otherEnable := h.do(http.MethodPost, "/v1/operators/"+viewer.ID+"/2fa/enable", map[string]any{
		"totp_secret": mustSecret(t), "totp_code": "123456",
		"password": "founder-password-1234", "current_totp_code": "123456",
	}, deferredCookie)
	if otherEnable.Code != http.StatusForbidden || !strings.Contains(otherEnable.Body.String(), "totp_required") {
		t.Fatalf("deferred owner enabling viewer 2FA = %d %s, want 403 totp_required", otherEnable.Code, otherEnable.Body.String())
	}
	// Other-account factor setup/disable/reset and operator PATCH are refused the same way.
	for _, tc := range []struct {
		name, method, path string
		body               any
	}{
		{"viewer 2fa setup", http.MethodPost, "/v1/operators/" + viewer.ID + "/2fa/setup", map[string]any{}},
		{"viewer 2fa disable", http.MethodPost, "/v1/operators/" + viewer.ID + "/2fa/disable", map[string]any{"password": "founder-password-1234", "totp_code": "123456"}},
		{"patch viewer", http.MethodPatch, "/v1/operators/" + viewer.ID, map[string]any{"display_name": "Renamed"}},
		{"patch self reset", http.MethodPatch, "/v1/operators/" + owner.ID, map[string]any{"reset_2fa": true, "password": "founder-password-1234", "totp_code": "123456"}},
	} {
		rec := h.do(tc.method, tc.path, tc.body, deferredCookie)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "totp_required") {
			t.Fatalf("deferred owner %s = %d %s, want 403 totp_required", tc.name, rec.Code, rec.Body.String())
		}
	}
	// Sensitive admin mutations are closed for the deferred owner at the gate too.
	for _, tc := range []struct {
		name, path string
		body       any
	}{
		{"settings put", "/v1/settings", map[string]any{"public_url": "https://evil.example"}},
		{"release token create", "/v1/release-tokens", map[string]any{"label": "x"}},
		{"release token revoke", "/v1/release-tokens/00000000-0000-4000-8000-000000000000/revoke", map[string]any{}},
		{"backup run", "/v1/backups/run", map[string]any{}},
		{"self-update apply", "/v1/self-updates/apply", map[string]any{"release_id": "00000000-0000-4000-8000-000000000000"}},
		{"customer create", "/v1/customers", map[string]any{"name": "PT X"}},
		{"activation code create", "/v1/activation-codes", map[string]any{}},
	} {
		rec := h.do(http.MethodPost, tc.path, tc.body, deferredCookie)
		if tc.name == "settings put" {
			rec = h.do(http.MethodPut, tc.path, tc.body, deferredCookie)
		}
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "totp_required") {
			t.Fatalf("deferred owner %s = %d %s, want 403 totp_required", tc.name, rec.Code, rec.Body.String())
		}
	}
	// Releasing via the session cookie is also closed (bearer tokens remain a separate path).
	upload := h.do(http.MethodPost, "/v1/releases", map[string]any{}, deferredCookie)
	if upload.Code != http.StatusForbidden || !strings.Contains(upload.Body.String(), "2FA TOTP must be enabled") {
		t.Fatalf("deferred owner release upload = %d %s, want 403", upload.Code, upload.Body.String())
	}
	// Read-only console access still works for the deferred owner.
	for _, path := range []string{"/v1/settings", "/v1/release-tokens", "/v1/backups", "/v1/self-updates", "/v1/customers"} {
		if rec := h.do(http.MethodGet, path, nil, deferredCookie); rec.Code != http.StatusOK {
			t.Fatalf("deferred owner GET %s = %d %s, want 200", path, rec.Code, rec.Body.String())
		}
	}
	// Generic store updates can never set the deferral; only CompleteSetup writes it.
	if _, err := h.store.UpdateOperator(context.Background(), legacy.ID, OperatorUpdate{TOTPSecretSealed: &[]string{""}[0]}, h.now); err != nil {
		t.Fatal(err)
	}
	gotLegacy, err := h.store.GetOperator(context.Background(), legacy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotLegacy.TotpDeferred {
		t.Fatalf("generic UpdateOperator set deferral on legacy account: %+v", gotLegacy)
	}
	if _, err := h.store.CreateOperator(context.Background(), OperatorCreate{
		Email: "sneaky@vendor.example", DisplayName: "Sneaky", Role: RoleOwner,
		PasswordHash: legacyHash, SkipTOTPEnrollment: true,
	}, h.now); err != nil {
		t.Fatal(err)
	}
	sneaky, err := h.store.GetOperatorByEmail(context.Background(), "sneaky@vendor.example")
	if err != nil {
		t.Fatal(err)
	}
	if sneaky.TotpDeferred {
		t.Fatalf("CreateOperator honored SkipTOTPEnrollment outside CompleteSetup: %+v", sneaky)
	}

	newSecret := mustSecret(t)
	h.advance(31 * time.Second)
	newCode, err := auth.TOTPCode(newSecret, uint64(h.now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	enroll := h.do(http.MethodPost, "/v1/operators/"+owner.ID+"/2fa/enable", map[string]any{
		"totp_secret": newSecret, "totp_code": newCode, "password": "founder-password-1234",
	}, deferredCookie)
	if enroll.Code != http.StatusOK {
		t.Fatalf("deferred owner self-enroll = %d %s", enroll.Code, enroll.Body.String())
	}
	var enrollResp struct {
		Operator Operator `json:"operator"`
	}
	if err := json.Unmarshal(enroll.Body.Bytes(), &enrollResp); err != nil {
		t.Fatal(err)
	}
	if !enrollResp.Operator.TOTPEnabled || enrollResp.Operator.TotpDeferred {
		t.Fatalf("after enroll = %+v, want totp_enabled=true totp_deferred=false", enrollResp.Operator)
	}
	if rec := h.do(http.MethodGet, "/v1/auth/me", nil, deferredCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session after self-enroll = %d %s, want 401", rec.Code, rec.Body.String())
	}
	stored, err := h.store.GetOperator(context.Background(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.TOTPEnabled || stored.TotpDeferred {
		t.Fatalf("stored owner after enroll = %+v, want totp_enabled=true totp_deferred=false", stored)
	}

	if rec := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "founder@vendor.example", "password": "founder-password-1234",
	}, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("enrolled owner password-only login = %d %s, want 401", rec.Code, rec.Body.String())
	}
	enrolledCookie := h.signIn("founder@vendor.example", "founder-password-1234", newSecret)

	h.advance(31 * time.Second)
	resetCode, err := auth.TOTPCode(newSecret, uint64(h.now.Unix()/30))
	if err != nil {
		t.Fatal(err)
	}
	reset := h.do(http.MethodPatch, "/v1/operators/"+owner.ID, map[string]any{
		"reset_2fa": true, "password": "founder-password-1234", "totp_code": resetCode,
	}, enrolledCookie)
	if reset.Code != http.StatusOK {
		t.Fatalf("owner reset 2fa = %d %s", reset.Code, reset.Body.String())
	}
	afterReset, err := h.store.GetOperator(context.Background(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterReset.TOTPEnabled || afterReset.TotpDeferred {
		t.Fatalf("after reset = %+v, want totp_enabled=false totp_deferred=false (no revival)", afterReset)
	}
	if rec := h.do(http.MethodGet, "/v1/auth/me", nil, enrolledCookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("session after 2FA reset = %d %s, want 401", rec.Code, rec.Body.String())
	}
	resetLogin := h.do(http.MethodPost, "/v1/auth/login", map[string]string{
		"email": "founder@vendor.example", "password": "founder-password-1234",
	}, nil)
	if resetLogin.Code != http.StatusOK || !strings.Contains(resetLogin.Body.String(), `"totp_enrollment_required":true`) || strings.Contains(resetLogin.Body.String(), `"totp_deferred":true`) {
		t.Fatalf("post-reset login = %d %s, want 200 + totp_enrollment_required:true, no deferral", resetLogin.Code, resetLogin.Body.String())
	}
	resetCookie := cookieOf(t, resetLogin)
	if rec := h.do(http.MethodGet, "/v1/customers", nil, resetCookie); rec.Code != http.StatusForbidden {
		t.Fatalf("post-reset GET /v1/customers = %d %s, want 403", rec.Code, rec.Body.String())
	}
}
