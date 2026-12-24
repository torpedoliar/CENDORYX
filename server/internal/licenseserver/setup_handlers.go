package licenseserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
)

func isSetupPending(ctx context.Context, opts Options) (bool, SetupState, error) {
	count, err := opts.Store.CountOperators(ctx)
	if err != nil {
		return false, SetupState{}, err
	}
	st, err := opts.Store.GetSetupState(ctx)
	if err != nil {
		return false, SetupState{}, err
	}
	if count > 0 || st.CompletedAt != nil {
		return false, st, nil
	}
	return true, st, nil
}

func withSetupGate(opts Options, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p == "/healthz" || p == "/readyz" || p == "/v1/version" ||
			p == "/v1/setup" || strings.HasPrefix(p, "/v1/setup/") ||
			!strings.HasPrefix(p, "/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		pending, _, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to check setup state")
			return
		}
		if pending {
			writeError(w, http.StatusServiceUnavailable, "setup_required", "complete the first-run setup wizard first")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func takeSetupLimit(w http.ResponseWriter, r *http.Request, opts Options) bool {
	if opts.LoginLimiter == nil {
		return true
	}
	if ok, retry := opts.LoginLimiter.Take("setup:" + clientIP(r, opts)); !ok {
		writeTooManyRequests(w, retry)
		return false
	}
	return true
}

func registerSetupRoutes(mux *http.ServeMux, opts Options) {
	mux.HandleFunc("GET /v1/setup", func(w http.ResponseWriter, r *http.Request) {
		pending, st, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to inspect setup state")
			return
		}
		resp := SetupStatus{
			Required:               pending,
			TotpSkipAvailable:      pending,
			RecoveryPackDownloaded: st.RecoveryPackDownloadedAt != nil,
		}
		if pending && opts.Authority != nil {
			resp.PublicKeys = opts.Authority.PublicKeys()
		}
		if pending {
			resp.PublicURL = opts.PublicURL
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.Handle("POST /v1/setup/totp", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !takeSetupLimit(w, r, opts) {
			return
		}
		pending, _, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to inspect setup state")
			return
		}
		if !pending {
			writeError(w, http.StatusGone, "setup_complete", "setup has already been completed")
			return
		}
		var req struct {
			Email string `json:"email"`
		}
		if r.ContentLength > 0 {
			_ = decodeJSON(w, r, &req)
		}
		sec, err := auth.NewTOTPSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to generate TOTP secret")
			return
		}
		label := strings.TrimSpace(req.Email)
		if label == "" {
			label = "owner@cendoryx-license-server"
		}
		uri := fmt.Sprintf("otpauth://totp/Cendoryx%%20License%%20Server:%s?secret=%s&issuer=Cendoryx+License+Server", url.QueryEscape(label), sec)
		writeJSON(w, http.StatusOK, map[string]string{
			"totp_secret": sec,
			"otpauth_uri": uri,
		})
	})))

	mux.Handle("POST /v1/setup/verify", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !takeSetupLimit(w, r, opts) {
			return
		}
		pending, st, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to inspect setup state")
			return
		}
		if !pending {
			writeError(w, http.StatusGone, "setup_complete", "setup has already been completed")
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if !verifySetupCodeHash(req.Code, st.CodeHash) {
			writeError(w, http.StatusForbidden, "invalid_code", "setup code is not valid")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
	})))

	mux.Handle("POST /v1/setup/recovery-pack", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !takeSetupLimit(w, r, opts) {
			return
		}
		pending, st, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to inspect setup state")
			return
		}
		if !pending {
			writeError(w, http.StatusGone, "setup_complete", "setup has already been completed")
			return
		}
		var req struct {
			Code       string `json:"code"`
			Passphrase string `json:"passphrase"`
			PublicURL  string `json:"public_url"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if !verifySetupCodeHash(req.Code, st.CodeHash) {
			writeError(w, http.StatusForbidden, "invalid_code", "setup code is not valid")
			return
		}
		now := opts.now()
		packBytes, err := opts.Authority.ExportRecoveryPack(req.Passphrase, req.PublicURL, now)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if err := opts.Store.MarkRecoveryPackDownloaded(r.Context(), now); err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to record recovery pack download")
			return
		}
		tsJSON, _ := json.Marshal(now.UTC().Format(time.RFC3339))
		staleFalse, _ := json.Marshal(false)
		_ = opts.Store.PutServerSettings(r.Context(), map[string][]byte{
			SettingLastRecoveryPackAt: tsJSON,
			SettingRecoveryPackStale:  staleFalse,
		}, "setup", now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "setup", ActorID: "wizard", ActorLabel: "setup-wizard",
			Action: "setup.recovery_pack_downloaded", TargetType: "authority_key", TargetID: opts.Authority.ActiveKeyID(),
			Details: mustAuditJSON(map[string]any{"key_count": len(opts.Authority.PublicKeys())}),
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"filename":      "cendoryx-license-recovery-pack.json",
			"recovery_pack": json.RawMessage(packBytes),
		})
	})))

	mux.Handle("POST /v1/setup/restore-recovery", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !takeSetupLimit(w, r, opts) {
			return
		}
		pending, st, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to inspect setup state")
			return
		}
		if !pending {
			writeError(w, http.StatusGone, "setup_complete", "setup has already been completed")
			return
		}
		var req struct {
			Code         string          `json:"code"`
			Passphrase   string          `json:"passphrase"`
			RecoveryPack json.RawMessage `json:"recovery_pack"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if !verifySetupCodeHash(req.Code, st.CodeHash) {
			writeError(w, http.StatusForbidden, "invalid_code", "setup code is not valid")
			return
		}
		now := opts.now()
		payload, err := opts.Authority.ImportRecoveryPack(r.Context(), req.RecoveryPack, req.Passphrase, now)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if err := opts.Store.MarkRecoveryPackDownloaded(r.Context(), now); err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to record recovery pack restore")
			return
		}
		tsJSON, _ := json.Marshal(now.UTC().Format(time.RFC3339))
		staleFalse, _ := json.Marshal(false)
		_ = opts.Store.PutServerSettings(r.Context(), map[string][]byte{
			SettingLastRecoveryPackAt: tsJSON,
			SettingRecoveryPackStale:  staleFalse,
		}, "setup", now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "setup", ActorID: "wizard", ActorLabel: "setup-wizard",
			Action: "setup.recovery_pack_restored", TargetType: "authority_key", TargetID: opts.Authority.ActiveKeyID(),
			Details: mustAuditJSON(map[string]any{"restored_keys": len(payload.Keys), "active_key_id": opts.Authority.ActiveKeyID()}),
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"restored_keys": len(payload.Keys),
			"active_key_id": opts.Authority.ActiveKeyID(),
			"public_url":    payload.PublicURL,
			"public_keys":   opts.Authority.PublicKeys(),
		})
	})))

	mux.Handle("POST /v1/setup/complete", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !takeSetupLimit(w, r, opts) {
			return
		}
		pending, st, err := isSetupPending(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to inspect setup state")
			return
		}
		if !pending {
			writeError(w, http.StatusGone, "setup_complete", "setup has already been completed")
			return
		}
		var req struct {
			Code        string `json:"code"`
			Email       string `json:"email"`
			DisplayName string `json:"display_name"`
			Password    string `json:"password"`
			TOTPSecret  string `json:"totp_secret"`
			TOTPCode    string `json:"totp_code"`
			// SkipTOTPEnrollment is the explicit first-owner "skip for now" choice (MDM #225).
			// Only honored in this first-install handler, together with a valid setup code and
			// the mandatory recovery-pack gate; any TOTP material in the same request wins.
			SkipTOTPEnrollment   bool    `json:"skip_totp_enrollment"`
			PublicURL            *string `json:"public_url"`
			TrustedProxies       *string `json:"trusted_proxies"`
			SMTPAddr             *string `json:"smtp_addr"`
			SMTPFrom             *string `json:"smtp_from"`
			SMTPUser             *string `json:"smtp_user"`
			SMTPPassword         *string `json:"smtp_password"`
			AlertEmailTo         *string `json:"alert_email_to"`
			TelegramBotToken     *string `json:"telegram_bot_token"`
			TelegramChatID       *string `json:"telegram_chat_id"`
			ReleaseStorageDir    *string `json:"release_storage_dir"`
			BackupEnabled        *bool   `json:"backup_enabled"`
			BackupTime           *string `json:"backup_time"`
			BackupDir            *string `json:"backup_dir"`
			BackupRetentionCount *int    `json:"backup_retention_count"`
			BackupPassphrase     *string `json:"backup_passphrase"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}

		// Perform all cheap checks (setup code, recovery pack gate, input format, TOTP,
		// settings validation) BEFORE running Argon2id password hashing (L12 CPU DoS guard).
		if !verifySetupCodeHash(req.Code, st.CodeHash) {
			writeError(w, http.StatusForbidden, "invalid_code", "setup code is not valid")
			return
		}
		if st.RecoveryPackDownloadedAt == nil {
			writeError(w, http.StatusConflict, "recovery_pack_required", "encrypted recovery pack must be downloaded or restored before completing setup")
			return
		}
		email := auth.NormalizeEmail(req.Email)
		if !strings.Contains(email, "@") || len(email) > 254 || strings.TrimSpace(req.DisplayName) == "" || len(req.DisplayName) > 200 {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid email and display_name (1..200 chars) are required")
			return
		}
		now := opts.now()
		totpSecret := strings.TrimSpace(req.TOTPSecret)
		totpCode := strings.TrimSpace(req.TOTPCode)
		skipTOTP := false
		var sealedTOTP string
		if totpSecret == "" && totpCode == "" && req.SkipTOTPEnrollment {
			// MDM #225: explicit skip is honored only here — first-run setup of the first
			// owner, after the setup-code and recovery-pack gates above. The deferral is
			// stored atomically with the operator row by CompleteSetup; every step-up and
			// other-account factor operation still fail-closes for this account.
			skipTOTP = true
		} else {
			if totpSecret == "" || totpCode == "" {
				writeError(w, http.StatusBadRequest, "invalid_request", "owner account requires 2FA TOTP enrollment")
				return
			}
			if auth.VerifyTOTP(totpSecret, totpCode, now) != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "valid 2FA TOTP secret and 6-digit code are required")
				return
			}
			sealed, err := opts.Box.Seal([]byte(totpSecret), operatorTOTPLabel(email))
			if err != nil {
				writeError(w, http.StatusInternalServerError, "error", "failed to seal 2FA secret")
				return
			}
			sealedTOTP = sealed
		}

		// An empty field must not erase the address the installer configured.
		if opts.PublicURL != "" && (req.PublicURL == nil || strings.TrimSpace(*req.PublicURL) == "") {
			req.PublicURL = &opts.PublicURL
		}

		initialSettings, _, err := validateAndPrepareSettingsPatch(SettingsPatch{
			PublicURL:            req.PublicURL,
			TrustedProxies:       req.TrustedProxies,
			SMTPAddr:             req.SMTPAddr,
			SMTPFrom:             req.SMTPFrom,
			SMTPUser:             req.SMTPUser,
			SMTPPassword:         req.SMTPPassword,
			AlertEmailTo:         req.AlertEmailTo,
			TelegramBotToken:     req.TelegramBotToken,
			TelegramChatID:       req.TelegramChatID,
			ReleaseStorageDir:    req.ReleaseStorageDir,
			BackupEnabled:        req.BackupEnabled,
			BackupTime:           req.BackupTime,
			BackupDir:            req.BackupDir,
			BackupRetentionCount: req.BackupRetentionCount,
			BackupPassphrase:     req.BackupPassphrase,
		}, opts.Box, opts.BootstrapPath, false, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}

		passHash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}

		op, err := opts.Store.CompleteSetup(r.Context(), OperatorCreate{
			Email:              email,
			DisplayName:        req.DisplayName,
			Role:               RoleOwner,
			PasswordHash:       passHash,
			TOTPSecretSealed:   sealedTOTP,
			SkipTOTPEnrollment: skipTOTP,
		}, initialSettings, now)
		if errors.Is(err, ErrDuplicate) {
			writeError(w, http.StatusGone, "setup_complete", "setup has already been completed")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to complete setup")
			return
		}
		if req.TrustedProxies != nil {
			if nets, perr := ParseTrustedProxies(*req.TrustedProxies); perr == nil {
				opts.trustedProxies.set(nets)
			}
		}
		RemoveSetupCodeFile(opts.DataDir)
		writeJSON(w, http.StatusCreated, map[string]any{
			"status":   "completed",
			"operator": op,
		})
	})))
}

func verifySetupCodeHash(code string, storedHash []byte) bool {
	if len(storedHash) == 0 || normalizeSetupCode(code) == "" {
		return false
	}
	got := hashSetupCode(code)
	return subtle.ConstantTimeCompare(got, storedHash) == 1
}
