package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Register /v1/auth/2fa endpoints (ADR 0051): a signed-in administrator can read their
// second-factor state, enroll TOTP, or turn it off. Enabling and disabling both require the
// current password, so a stolen session cookie alone cannot change the account's posture.
func registerAccountSecurityRoutes(mux *http.ServeMux, opts Options) {
	if opts.Auth == nil {
		return
	}
	mux.Handle("GET /v1/auth/2fa", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleGet2FA(w, r, opts, s)
	}))
	mux.Handle("POST /v1/auth/2fa/begin", requireWriteOrigin(requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleBegin2FA(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/auth/2fa/confirm", requireWriteOrigin(requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleConfirm2FA(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/auth/2fa/disable", requireWriteOrigin(requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleDisable2FA(w, r, opts, s)
	}), opts))
}

type twoFactorState struct {
	TwoFactorEnabled bool `json:"two_factor_enabled"`
}

type beginTwoFactorRequest struct {
	Password string `json:"password"`
}
type beginTwoFactorResponse struct {
	Secret     string `json:"secret"`
	OtpauthURI string `json:"otpauth_uri"`
}

type confirmTwoFactorRequest struct {
	Secret   string `json:"secret"`
	Code     string `json:"code"`
	Password string `json:"password"`
}

type disableTwoFactorRequest struct {
	Password string `json:"password"`
}

func handleGet2FA(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	c := twoFactorEnabledChecker{ctx: ctx, opts: opts}
	admin, err := c.ownAdmin(s.Email)
	if err != nil {
		if errors.Is(err, store.ErrAdminNotFound) {
			writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "sign in required"})
			return
		}
		writeStoreError(w, "read 2fa state", err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorState{TwoFactorEnabled: admin.TOTPSecret != ""})
}

// ownAdmin resolves the caller's own record by the session email, so the second factor
// being managed is always the one for the account that is signed in.
type twoFactorEnabledChecker struct {
	ctx  context.Context
	opts Options
}

func (c twoFactorEnabledChecker) ownAdmin(email string) (store.Admin, error) {
	return c.opts.Auth.FindAdminByEmail(c.ctx, email)
}

// passwordMatches re-checks the caller's password so enable/disable cannot ride on a
// stolen session cookie alone. It returns the resolved admin record on success.
func verifyOwnPassword(ctx context.Context, opts Options, email, password string) (store.Admin, bool) {
	admin, err := opts.Auth.FindAdminByEmail(ctx, email)
	if err != nil {
		return store.Admin{}, false
	}
	if passwordOK, verr := auth.VerifyPassword(admin.PasswordHash, password); verr != nil || !passwordOK || !admin.Active {
		return store.Admin{}, false
	}
	return admin, true
}

func handleBegin2FA(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req beginTwoFactorRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with a password"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	admin, ok := verifyOwnPassword(ctx, opts, s.Email, req.Password)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthorized", Reason: "password did not match"})
		return
	}
	if admin.TOTPSecret != "" {
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "two-factor is already enabled"})
		return
	}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "secret generation failed"})
		return
	}
	uri := "otpauth://totp/" + url.PathEscape("Cendoryx:"+s.Email) + "?secret=" + secret + "&issuer=" + url.QueryEscape("Cendoryx") + "&algorithm=SHA1&digits=6&period=30"
	writeJSON(w, http.StatusOK, beginTwoFactorResponse{Secret: secret, OtpauthURI: uri})
}

func handleConfirm2FA(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req confirmTwoFactorRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.Password == "" || strings.TrimSpace(req.Secret) == "" || strings.TrimSpace(req.Code) == "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with password, secret and code"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	admin, ok := verifyOwnPassword(ctx, opts, s.Email, req.Password)
	if !ok || admin.ID != s.AdminID {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthorized", Reason: "password did not match"})
		return
	}
	if err := auth.VerifyTOTP(strings.TrimSpace(req.Secret), strings.TrimSpace(req.Code), opts.Now()); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the code does not match the secret"})
		return
	}
	// Reject when the account was enrolled in the meantime.
	// Conditional write: only an account that still has NO factor may be enrolled, so two
	// concurrent confirms cannot overwrite each other's secret between the read and the
	// write. The store's zero value means "still disabled"; anything else is a conflict.
	if _, err := opts.Auth.EnableAdminTOTP(ctx, admin.ID, strings.TrimSpace(req.Secret), sessionActor(s)); err != nil {
		if errors.Is(err, store.ErrTOTPAlreadyEnabled) {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "two-factor is already enabled"})
			return
		}
		writeStoreError(w, "enable 2fa", err)
		return
	}
	// The session that enabled the factor was just revoked; the client must sign in again
	// with the code, so the response carries only the new state.
	writeJSON(w, http.StatusOK, twoFactorState{TwoFactorEnabled: true})
}

func handleDisable2FA(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req disableTwoFactorRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with a password"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	admin, ok := verifyOwnPassword(ctx, opts, s.Email, req.Password)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthorized", Reason: "password did not match"})
		return
	}
	if admin.TOTPSecret == "" {
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "two-factor is already disabled"})
		return
	}
	if _, err := opts.Auth.DisableAdminTOTP(ctx, admin.ID, sessionActor(s)); err != nil {
		writeStoreError(w, "disable 2fa", err)
		return
	}
	writeJSON(w, http.StatusOK, twoFactorState{TwoFactorEnabled: false})
}
