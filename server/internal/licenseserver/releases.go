package licenseserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

const (
	maxManifestUploadBytes int64 = 2 << 20
	maxReleaseUploadBytes  int64 = 1024 << 20 // 1 GiB per upload
	releaseTransferTimeout       = 15 * time.Minute
)

func extendTransferDeadlines(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(d)
	if err := rc.SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Debug("extend transfer read deadline", "error", err)
	}
	if err := rc.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Debug("extend transfer write deadline", "error", err)
	}
}

func checkDownloadIPRateLimit(w http.ResponseWriter, r *http.Request, opts Options) bool {
	if opts.DownloadLimiter == nil {
		return true
	}
	if ok, retry := opts.DownloadLimiter.Take("dl:ip:" + clientIP(r, opts)); !ok {
		writeRateLimited(w, retry, "too many release download requests; try again later")
		return false
	}
	return true
}

func checkDownloadInstanceRateLimit(w http.ResponseWriter, opts Options, instID string) bool {
	if opts.DownloadLimiter == nil || instID == "" {
		return true
	}
	if ok, retry := opts.DownloadLimiter.Take("dl:inst:" + instID); !ok {
		writeRateLimited(w, retry, "too many release download requests; try again later")
		return false
	}
	return true
}

func checkDownloadRateLimit(w http.ResponseWriter, r *http.Request, opts Options, instID string) bool {
	if !checkDownloadIPRateLimit(w, r, opts) {
		return false
	}
	return checkDownloadInstanceRateLimit(w, opts, instID)
}

func writeUploadReadError(w http.ResponseWriter, err error, fallbackReason string) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "upload exceeds maximum allowed size")
		return
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		writeError(w, http.StatusBadRequest, "incomplete_upload", "upload stream interrupted or truncated")
		return
	}
	writeError(w, http.StatusBadRequest, "invalid_request", fallbackReason)
}

func parseAllowYanked(r *http.Request) bool {
	v := strings.TrimSpace(r.URL.Query().Get("allow_yanked"))
	return v == "1" || strings.EqualFold(v, "true")
}

// checkYankedReleaseDownload gates downloads of yanked releases before any cache,
// singleflight, semaphore, or disk access.
func checkYankedReleaseDownload(w http.ResponseWriter, r *http.Request, rel ReleaseRecord, actor Operator) (proceed, forensic bool) {
	if rel.YankedAt == nil {
		return true, false
	}
	if !parseAllowYanked(r) {
		writeError(w, http.StatusForbidden, "release_yanked", "release has been yanked")
		return false, false
	}
	if actor.Role != RoleOwner {
		writeError(w, http.StatusForbidden, "forbidden", "forensic download of yanked release requires owner role")
		return false, false
	}
	return true, true
}

func releaseBundleCacheDir(storageRoot, product, version string) (string, bool) {
	if !release.ValidProduct(product) {
		return "", false
	}
	ver := strings.TrimSpace(version)
	if ver == "" || ver == "." || strings.ContainsAny(ver, "/\\") || strings.Contains(ver, "..") {
		return "", false
	}
	cacheRoot := filepath.Clean(filepath.Join(storageRoot, ".bundle-cache"))
	cacheDir := filepath.Clean(filepath.Join(cacheRoot, product, ver))
	if !strings.HasPrefix(cacheDir, cacheRoot+string(filepath.Separator)) {
		return "", false
	}
	return cacheDir, true
}

func invalidateReleaseBundleCache(ctx context.Context, opts Options, product, version string) {
	storageRoot, err := resolveReleaseStorageDir(ctx, opts)
	if err != nil {
		slog.Debug("skip release bundle cache invalidation: storage dir unavailable", "product", product, "version", version, "error", err)
		return
	}
	cacheDir, ok := releaseBundleCacheDir(storageRoot, product, version)
	if !ok {
		return
	}
	if err := os.RemoveAll(cacheDir); err != nil {
		slog.Warn("failed to invalidate release bundle cache", "product", product, "version", version, "cache_dir", cacheDir, "error", err)
	}
}

const orphanStagingMaxAge = 1 * time.Hour

// CleanupOrphanReleaseDirs removes stale .staging-* directories older than 1 hour from
// the configured release storage directory at startup, without touching .bundle-cache.
func CleanupOrphanReleaseDirs(ctx context.Context, opts Options) {
	storageRoot, err := resolveReleaseStorageDir(ctx, opts)
	if err != nil {
		return
	}
	if err := cleanupOrphanReleaseDirs(storageRoot, orphanStagingMaxAge, opts.now()); err != nil {
		slog.Warn("startup orphan release directory cleanup failed", "storage_dir", storageRoot, "error", err)
	}
}

func cleanupOrphanReleaseDirs(storageRoot string, maxAge time.Duration, now time.Time) error {
	if strings.TrimSpace(storageRoot) == "" {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	entries, err := os.ReadDir(storageRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, de := range entries {
		name := de.Name()
		if !de.IsDir() || name == ".bundle-cache" || !strings.HasPrefix(name, ".staging-") {
			continue
		}
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		if now.Sub(info.ModTime()) > maxAge {
			full := filepath.Join(storageRoot, name)
			if rerr := os.RemoveAll(full); rerr != nil {
				slog.Warn("failed to remove stale release staging directory", "dir", full, "error", rerr)
			} else {
				slog.Info("removed stale release staging directory", "dir", full)
			}
		}
	}
	return nil
}

func registerReleaseAnd2FARoutes(mux *http.ServeMux, opts Options) {
	// Optional 2FA management (owner or the operator themselves)
	mux.Handle("POST /v1/operators/{id}/2fa/setup", requireWriteOrigin(opts, requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid operator id")
			return
		}
		if actor.Role != RoleOwner && actor.ID != id {
			writeError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
			return
		}
		target, err := opts.Store.GetOperator(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "operator not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load operator")
			return
		}
		sec, err := auth.NewTOTPSecret()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to generate 2FA secret")
			return
		}
		uri := fmt.Sprintf("otpauth://totp/Cendoryx%%20License%%20Server:%s?secret=%s&issuer=Cendoryx+License+Server", url.QueryEscape(target.Email), sec)
		writeJSON(w, http.StatusOK, map[string]string{
			"totp_secret": sec,
			"otpauth_uri": uri,
		})
	})))

	mux.Handle("POST /v1/operators/{id}/2fa/enable", requireWriteOrigin(opts, requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid operator id")
			return
		}
		if actor.Role != RoleOwner && actor.ID != id {
			writeError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
			return
		}
		var req struct {
			TOTPSecret string `json:"totp_secret"`
			TOTPCode   string `json:"totp_code"`
			Password   string `json:"password"`
			// CurrentTOTPCode proves the factor already on the account during a self-service
			// rotation, so the new code cannot be the only factor the caller knows.
			CurrentTOTPCode string `json:"current_totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		target, err := opts.Store.GetOperator(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "operator not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load operator")
			return
		}
		now := opts.now()
		// Fresh proof by the acting principal (not the target, whose password an owner
		// cannot know): a stolen session alone must not change the factor posture.
		if !operatorPasswordMatches(actor, req.Password) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "current password is required")
			return
		}
		if actor.ID == id {
			if target.TOTPSecretSealed != "" {
				if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, target, req.CurrentTOTPCode, now); err != nil {
					if errors.Is(err, auth.ErrInvalidTOTP) {
						writeError(w, http.StatusBadRequest, "invalid_request", "the current authenticator code is required to rotate the factor")
						return
					}
					writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
					return
				}
			}
		} else {
			if actor.TOTPSecretSealed == "" {
				writeError(w, http.StatusForbidden, "totp_required", "actor must have 2FA enabled to configure another operator's 2FA")
				return
			}
			if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, actor, req.CurrentTOTPCode, now); err != nil {
				if errors.Is(err, auth.ErrInvalidTOTP) {
					writeError(w, http.StatusUnauthorized, "unauthenticated", "valid authenticator code is required")
					return
				}
				writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
				return
			}
		}
		sec := strings.TrimSpace(req.TOTPSecret)
		if sec == "" || auth.VerifyTOTP(sec, req.TOTPCode, now) != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid 2FA secret and 6-digit authenticator code are required")
			return
		}
		sealed, err := opts.Box.Seal([]byte(sec), operatorTOTPLabel(target.Email))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to seal 2FA secret")
			return
		}
		op, err := opts.Store.UpdateOperator(r.Context(), id, OperatorUpdate{TOTPSecretSealed: &sealed}, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to enable 2FA")
			return
		}
		// A pre-change credential must not outlive the change.
		_ = opts.Store.RevokeOperatorSessions(r.Context(), id)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "operator.2fa_enable", TargetType: "operator", TargetID: op.ID,
			Details: mustAuditJSON(map[string]any{"email": op.Email}),
		})
		writeJSON(w, http.StatusOK, map[string]any{"operator": op})
	})))

	mux.Handle("POST /v1/operators/{id}/2fa/disable", requireWriteOrigin(opts, requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid operator id")
			return
		}
		if actor.Role != RoleOwner && actor.ID != id {
			writeError(w, http.StatusForbidden, "forbidden", "insufficient permissions")
			return
		}
		var req struct {
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		target, err := opts.Store.GetOperator(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "operator not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load operator")
			return
		}
		if target.Role == RoleOwner || target.Role == RoleOperator {
			writeError(w, http.StatusForbidden, "forbidden", "2FA cannot be disabled for privileged roles")
			return
		}
		if !operatorPasswordMatches(actor, req.Password) {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "current password is required")
			return
		}
		now := opts.now()
		if actor.TOTPSecretSealed != "" {
			if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, actor, req.TOTPCode, now); err != nil {
				if errors.Is(err, auth.ErrInvalidTOTP) {
					writeError(w, http.StatusUnauthorized, "unauthenticated", "valid authenticator code is required")
					return
				}
				writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
				return
			}
		}
		empty := ""
		op, err := opts.Store.UpdateOperator(r.Context(), id, OperatorUpdate{TOTPSecretSealed: &empty}, now)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "operator not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to disable 2FA")
			return
		}
		_ = opts.Store.RevokeOperatorSessions(r.Context(), id)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "operator.2fa_disable", TargetType: "operator", TargetID: op.ID,
			Details: mustAuditJSON(map[string]any{"email": op.Email}),
		})
		writeJSON(w, http.StatusOK, map[string]any{"operator": op})
	})))

	// Release publisher API tokens (owner only)
	mux.Handle("GET /v1/release-tokens", requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		list, err := opts.Store.ListReleaseTokens(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list release tokens")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"tokens": list})
	}))

	mux.Handle("POST /v1/release-tokens", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			Label string `json:"label"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		label := strings.TrimSpace(req.Label)
		if label == "" || len(label) > 120 {
			writeError(w, http.StatusBadRequest, "invalid_request", "label (1..120 chars) is required")
			return
		}
		rawToken, prefix, hash, err := generateReleaseToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to generate release token")
			return
		}
		now := opts.now()
		tok, err := opts.Store.CreateReleaseToken(r.Context(), label, prefix, hash, actor.ID, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to store release token")
			return
		}
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "release_token.create", TargetType: "release_token", TargetID: tok.ID,
			Details: mustAuditJSON(map[string]any{"label": tok.Label, "prefix": tok.TokenPrefix}),
		})
		writeJSON(w, http.StatusCreated, map[string]any{
			"raw_token": rawToken,
			"token":     tok,
		})
	})))

	mux.Handle("POST /v1/release-tokens/{id}/revoke", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid token id")
			return
		}
		tok, err := opts.Store.RevokeReleaseToken(r.Context(), id, actor.ID, actor.Email, opts.now())
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "release token not found")
		case errors.Is(err, ErrAlreadyRevoked):
			writeError(w, http.StatusConflict, "already_revoked", "release token already revoked")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to revoke release token")
		default:
			writeJSON(w, http.StatusOK, map[string]any{"token": tok})
		}
	})))

	// Signed releases catalog & upload
	mux.Handle("GET /v1/releases", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		product := strings.TrimSpace(r.URL.Query().Get("product"))
		if product != "" && !release.ValidProduct(product) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid product filter")
			return
		}
		list, err := opts.Store.ListReleases(r.Context(), product)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list releases")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"releases": list})
	}))

	mux.Handle("POST /v1/releases", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleUploadRelease(w, r, opts)
	})))

	mux.Handle("GET /v1/releases/{id}/manifest", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
			return
		}
		rel, err := opts.Store.GetRelease(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "release not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load release")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("%s-%s.manifest.json", rel.Product, rel.Version)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rel.Manifest)
	}))

	mux.Handle("GET /v1/releases/{id}/artifacts/{filename}", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		if !checkDownloadRateLimit(w, r, opts, "") {
			return
		}
		id := ids.Normalize(r.PathValue("id"))
		fname := r.PathValue("filename")
		if !ids.IsUUID(id) || !release.SafeFilename(fname) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id or filename")
			return
		}
		rel, err := opts.Store.GetRelease(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "release not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load release")
			return
		}
		proceed, forensic := checkYankedReleaseDownload(w, r, rel, actor)
		if !proceed {
			return
		}
		m, ok := verifyStoredReleaseManifest(w, opts, rel.Manifest)
		if !ok {
			return
		}
		storageRoot, err := resolveReleaseStorageDir(r.Context(), opts)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "storage_unavailable", err.Error())
			return
		}
		var spec *release.ArtifactSpec
		for i := range m.Artifacts {
			if m.Artifacts[i].Filename == fname && m.Artifacts[i].Kind != "docker" {
				spec = &m.Artifacts[i]
				break
			}
		}
		if spec == nil {
			writeError(w, http.StatusNotFound, "not_found", "artifact not in release")
			return
		}
		full := filepath.Join(storageRoot, filepath.FromSlash(rel.StorageRelDir), fname)
		if err := release.VerifyArtifactFile(*spec, full, m.Android); err != nil {
			writeError(w, http.StatusInternalServerError, "integrity_error", "stored artifact failed integrity check")
			return
		}
		if forensic {
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: opts.now(),
				ActorType:  "operator",
				ActorID:    actor.ID,
				ActorLabel: actor.Email,
				Action:     "release.yanked_download",
				TargetType: "release",
				TargetID:   rel.ID,
				Details: mustAuditJSON(map[string]any{
					"release_id": rel.ID,
					"product":    rel.Product,
					"version":    rel.Version,
					"filename":   fname,
					"actor":      actor.Email,
				}),
			})
		}
		extendTransferDeadlines(w, releaseTransferTimeout)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
		http.ServeFile(w, r, full)
	}))

	mux.Handle("POST /v1/releases/{id}/promote", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
			return
		}
		var req struct {
			Channel string `json:"channel"`
		}
		if err := decodeOptionalJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		channel := strings.TrimSpace(req.Channel)
		if channel == "" {
			channel = release.ChannelStable
		}
		if !release.ValidChannel(channel) {
			writeError(w, http.StatusBadRequest, "invalid_request", "channel must be pilot or stable")
			return
		}
		rel, err := opts.Store.PromoteRelease(r.Context(), id, channel, actor.Email)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "release not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to promote release")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"release": rel})
	})))

	mux.Handle("POST /v1/releases/{id}/yank", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
			return
		}
		var req struct {
			Reason string `json:"reason"`
		}
		if err := decodeOptionalJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if len(req.Reason) > 500 || len(strings.TrimSpace(req.Reason)) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "yank reason must be <= 500 chars")
			return
		}
		rel, err := opts.Store.YankRelease(r.Context(), id, req.Reason, actor.Email, opts.now())
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "release not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to yank release")
			return
		}
		invalidateReleaseBundleCache(r.Context(), opts, rel.Product, rel.Version)
		writeJSON(w, http.StatusOK, map[string]any{"release": rel})
	})))

	mux.Handle("POST /v1/releases/{id}/unyank", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
			return
		}
		rel, err := opts.Store.UnyankRelease(r.Context(), id, actor.Email)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "release not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to unyank release")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"release": rel})
	})))

	mux.Handle("GET /v1/releases/{id}/bundle", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		if !checkDownloadRateLimit(w, r, opts, "") {
			return
		}
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid release id")
			return
		}
		target := strings.TrimSpace(r.URL.Query().Get("target"))
		if !validBundleTarget(target) {
			writeError(w, http.StatusBadRequest, "invalid_request", "target must be one of linux-amd64, linux-arm64, windows-x64, docker-amd64, docker-arm64")
			return
		}
		rel, err := opts.Store.GetRelease(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "release not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load release")
			return
		}
		proceed, forensic := checkYankedReleaseDownload(w, r, rel, actor)
		if !proceed {
			return
		}
		m, ok := verifyStoredReleaseManifest(w, opts, rel.Manifest)
		if !ok {
			return
		}
		selected := filterArtifactsForTarget(m.Artifacts, target)
		if len(selected) == 0 {
			writeError(w, http.StatusNotFound, "not_found", "target artifacts not available in release")
			return
		}
		m.Artifacts = selected
		extendTransferDeadlines(w, releaseTransferTimeout)
		bundleFile, err := stageFilteredReleaseTarGz(r.Context(), opts, rel, m, target)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "bundle_error", err.Error())
			return
		}
		defer func() { _ = bundleFile.Close() }()
		if forensic {
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: opts.now(),
				ActorType:  "operator",
				ActorID:    actor.ID,
				ActorLabel: actor.Email,
				Action:     "release.yanked_download",
				TargetType: "release",
				TargetID:   rel.ID,
				Details: mustAuditJSON(map[string]any{
					"release_id": rel.ID,
					"product":    rel.Product,
					"version":    rel.Version,
					"target":     target,
					"actor":      actor.Email,
				}),
			})
		}
		fname := fmt.Sprintf("%s-%s-%s.tar.gz", rel.Product, rel.Version, target)
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
		http.ServeContent(w, r, fname, rel.ReleasedAt, bundleFile)
	}))
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	err := decodeJSON(w, r, dst)
	if err != nil && strings.Contains(err.Error(), "EOF") {
		return nil
	}
	return err
}

func validBundleTarget(target string) bool {
	switch target {
	case "linux-amd64", "linux-arm64", "windows-x64", "docker-amd64", "docker-arm64":
		return true
	default:
		return false
	}
}

func filterArtifactsForTarget(artifacts []release.ArtifactSpec, target string) []release.ArtifactSpec {
	var primary, apks []release.ArtifactSpec
	for _, a := range artifacts {
		if a.Kind == "apk" {
			apks = append(apks, a)
			continue
		}
		if a.Kind == "docker" {
			continue
		}
		switch target {
		case "linux-amd64":
			if a.OS == "linux" && a.Arch == "amd64" && a.Kind != "docker-archive" {
				primary = append(primary, a)
			}
		case "linux-arm64":
			if a.OS == "linux" && a.Arch == "arm64" && a.Kind != "docker-archive" {
				primary = append(primary, a)
			}
		case "windows-x64":
			if a.OS == "windows" || a.Kind == "msi" {
				primary = append(primary, a)
			}
		case "docker-amd64":
			if a.Kind == "docker-archive" && a.Arch == "amd64" {
				primary = append(primary, a)
			}
		case "docker-arm64":
			if a.Kind == "docker-archive" && a.Arch == "arm64" {
				primary = append(primary, a)
			}
		}
	}
	if len(primary) == 0 {
		return nil
	}
	return append(primary, apks...)
}

func resolveReleaseStorageDir(ctx context.Context, opts Options) (string, error) {
	pub, err := readPublicSettings(ctx, opts.Store, opts.DataDir)
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(pub.ReleaseStorageDir)
	if dir == "" {
		return "", errors.New("release storage directory is not configured")
	}
	return dir, nil
}

const (
	errCodeReleaseKeyUnconfigured = "release_key_unconfigured"
	errMsgReleaseKeyUnconfigured  = "release verification keys are not configured"
)

func resolveReleaseKeys(opts Options) license.KeyRing {
	if opts.ReleaseKeys.Len() > 0 {
		return opts.ReleaseKeys
	}
	kr, _ := release.ResolveKeyRing("")
	return kr
}

func requireReleaseKeyRing(w http.ResponseWriter, opts Options) (license.KeyRing, bool) {
	kr := resolveReleaseKeys(opts)
	if kr.Len() == 0 {
		writeError(w, http.StatusServiceUnavailable, errCodeReleaseKeyUnconfigured, errMsgReleaseKeyUnconfigured)
		return nil, false
	}
	return kr, true
}

func verifyStoredReleaseManifest(w http.ResponseWriter, opts Options, rawManifest []byte) (release.Manifest, bool) {
	kr, ok := requireReleaseKeyRing(w, opts)
	if !ok {
		return release.Manifest{}, false
	}
	var m release.Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid_manifest", "stored release manifest is invalid")
		return release.Manifest{}, false
	}
	if err := release.VerifyManifest(m, kr); err != nil {
		writeError(w, http.StatusInternalServerError, "invalid_signature", "stored release manifest failed signature verification")
		return release.Manifest{}, false
	}
	return m, true
}

func authenticateReleaseUpload(r *http.Request, opts Options) (actorType, actorID, actorLabel string, status int, msg string) {
	now := opts.now()
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		if len(authz) <= len("Bearer ") || !strings.EqualFold(authz[:7], "Bearer ") {
			return "", "", "", http.StatusUnauthorized, "invalid Authorization header"
		}
		raw := strings.TrimSpace(authz[7:])
		if raw == "" {
			return "", "", "", http.StatusUnauthorized, "empty bearer token"
		}
		sum := sha256.Sum256([]byte(raw))
		tok, err := opts.Store.AuthenticateReleaseToken(r.Context(), sum[:], now)
		if err != nil {
			return "", "", "", http.StatusUnauthorized, "invalid or revoked release token"
		}
		return "release_token", tok.ID, "token:" + tok.Label, 0, ""
	}

	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return "", "", "", http.StatusUnauthorized, "sign-in or release token required"
	}
	sess, err := opts.Store.LookupSession(r.Context(), auth.HashToken(c.Value), now)
	if err != nil {
		return "", "", "", http.StatusUnauthorized, "session invalid or expired"
	}
	if sess.Operator.Role != RoleOwner {
		return "", "", "", http.StatusForbidden, "only owner operators can upload releases"
	}
	// A deferred first-run owner has no enrolled factor; publishing signed releases is an
	// administrative mutation, so it is closed until TOTP is enabled (fail closed).
	if !sess.Operator.TOTPEnabled {
		return "", "", "", http.StatusForbidden, "2FA TOTP must be enabled before publishing releases"
	}
	return "operator", sess.Operator.ID, sess.Operator.Email, 0, ""
}

func handleUploadRelease(w http.ResponseWriter, r *http.Request, opts Options) {
	actorType, actorID, actorLabel, authCode, authMsg := authenticateReleaseUpload(r, opts)
	if authCode != 0 {
		code := "unauthenticated"
		if authCode == http.StatusForbidden {
			code = "forbidden"
		}
		writeError(w, authCode, code, authMsg)
		return
	}

	kr, ok := requireReleaseKeyRing(w, opts)
	if !ok {
		return
	}
	storageRoot, err := resolveReleaseStorageDir(r.Context(), opts)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "storage_unavailable", err.Error())
		return
	}
	if err := os.MkdirAll(storageRoot, 0o750); err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "cannot prepare release storage directory")
		return
	}

	extendTransferDeadlines(w, releaseTransferTimeout)
	r.Body = http.MaxBytesReader(w, r.Body, maxReleaseUploadBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "multipart/form-data is required")
		return
	}

	stagingDir, err := os.MkdirTemp(storageRoot, ".staging-*")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "cannot create staging directory")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	var rawManifest []byte
	seenFiles := map[string]struct{}{}
	var seenOrder []string
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			writeUploadReadError(w, err, "malformed multipart upload")
			return
		}
		switch part.FormName() {
		case "manifest":
			b, err := io.ReadAll(io.LimitReader(part, maxManifestUploadBytes+1))
			_ = part.Close()
			if err != nil {
				writeUploadReadError(w, err, "manifest unreadable")
				return
			}
			if int64(len(b)) > maxManifestUploadBytes {
				writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "manifest exceeds 2 MiB limit")
				return
			}
			rawManifest = b
		case "artifact":
			fname := filepath.Base(part.FileName())
			if !release.SafeFilename(fname) {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("unsafe artifact filename %q", part.FileName()))
				return
			}
			if _, dup := seenFiles[fname]; dup {
				_ = part.Close()
				writeError(w, http.StatusBadRequest, "invalid_request", fmt.Sprintf("duplicate artifact part %s", fname))
				return
			}
			seenFiles[fname] = struct{}{}
			seenOrder = append(seenOrder, fname)
			dstPath := filepath.Join(stagingDir, fname)
			f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o640)
			if err != nil {
				_ = part.Close()
				writeError(w, http.StatusInternalServerError, "storage_error", "failed to stage artifact")
				return
			}
			_, copyErr := io.Copy(f, part)
			closeErr := f.Close()
			_ = part.Close()
			if copyErr != nil {
				writeUploadReadError(w, copyErr, "failed reading artifact upload")
				return
			}
			if closeErr != nil {
				writeError(w, http.StatusInternalServerError, "storage_error", "failed saving artifact upload")
				return
			}
		default:
			_ = part.Close()
		}
	}

	if len(rawManifest) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "manifest part is required")
		return
	}
	var m release.Manifest
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_manifest", "invalid manifest JSON")
		return
	}
	if err := release.VerifyManifest(m, kr); err != nil {
		if errors.Is(err, release.ErrInvalidManifest) {
			writeError(w, http.StatusBadRequest, "invalid_manifest", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_signature", err.Error())
		return
	}
	expectedArtifacts := make(map[string]struct{}, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if a.Kind != "docker" {
			expectedArtifacts[a.Filename] = struct{}{}
		}
	}
	for _, fname := range seenOrder {
		if _, ok := expectedArtifacts[fname]; !ok {
			writeError(w, http.StatusBadRequest, "unexpected_artifact", fmt.Sprintf("artifact %q is not listed in signed manifest", fname))
			return
		}
	}
	if err := release.VerifyArtifactsDir(m, stagingDir); err != nil {
		writeError(w, http.StatusBadRequest, "artifact_mismatch", err.Error())
		return
	}

	relDir := filepath.ToSlash(filepath.Join(m.Product, m.Version))
	finalDir := filepath.Join(storageRoot, m.Product, m.Version)

	var androidPkg, androidName, androidSig string
	var androidCode int64
	if m.Android != nil {
		androidPkg = m.Android.Package
		androidCode = m.Android.VersionCode
		androidName = m.Android.VersionName
		androidSig = m.Android.SignatureChecksum
	}

	releasedAt, _ := parseRFC3339OrNow(m.ReleasedAt, opts.now())
	now := opts.now()
	rec := ReleaseRecord{
		Product:            m.Product,
		Version:            m.Version,
		Channel:            m.Channel,
		MinFromVersion:     m.MinFromVersion,
		ReleaseNotes:       m.Notes,
		ReleasedAt:         releasedAt,
		SignerKeyID:        m.Signature.KeyID,
		Verified:           true,
		AndroidPackage:     androidPkg,
		AndroidVersionCode: androidCode,
		AndroidVersionName: androidName,
		AndroidSigChecksum: androidSig,
		Manifest:           json.RawMessage(rawManifest),
		Artifacts:          m.Artifacts,
		StorageRelDir:      relDir,
		UploadedBy:         actorLabel,
	}

	type uploadFailure struct {
		httpCode int
		status   string
		reason   string
	}
	var saved ReleaseRecord
	var fail *uploadFailure
	lockErr := opts.Store.WithReleaseLock(r.Context(), m.Product, m.Version, func(lockCtx context.Context) error {
		exists, herr := opts.Store.HasRelease(lockCtx, m.Product, m.Version)
		if herr != nil {
			fail = &uploadFailure{http.StatusInternalServerError, "error", "failed to check existing release"}
			return nil
		}
		if exists {
			fail = &uploadFailure{http.StatusConflict, "duplicate", "release product/version already exists"}
			return nil
		}
		if _, statErr := os.Stat(finalDir); statErr == nil {
			slog.Warn("removing orphan release directory without database record", "product", m.Product, "version", m.Version, "dir", finalDir)
			if rerr := os.RemoveAll(finalDir); rerr != nil {
				fail = &uploadFailure{http.StatusInternalServerError, "storage_error", "failed to clean orphan release directory"}
				return nil
			}
		}
		if cacheDir, ok := releaseBundleCacheDir(storageRoot, m.Product, m.Version); ok {
			if rerr := os.RemoveAll(cacheDir); rerr != nil {
				slog.Warn("failed to clean stale release bundle cache during upload", "product", m.Product, "version", m.Version, "cache_dir", cacheDir, "error", rerr)
			}
		}
		if mkErr := os.MkdirAll(filepath.Dir(finalDir), 0o750); mkErr != nil {
			fail = &uploadFailure{http.StatusInternalServerError, "storage_error", "cannot prepare product directory"}
			return nil
		}
		if renErr := renameWithRetry(stagingDir, finalDir); renErr != nil {
			// The underlying error is logged (never returned): on Windows it distinguishes a
			// transient sharing violation from a real permission or layout problem, which the
			// generic wire message cannot.
			slog.Error("store release artifacts", "error", renErr, "staging", stagingDir, "final", finalDir)
			fail = &uploadFailure{http.StatusInternalServerError, "storage_error", "failed to store release artifacts"}
			return nil
		}
		if werr := os.WriteFile(filepath.Join(finalDir, "manifest.json"), rawManifest, 0o640); werr != nil {
			_ = os.RemoveAll(finalDir)
			fail = &uploadFailure{http.StatusInternalServerError, "storage_error", "failed to write manifest"}
			return nil
		}
		var cerr error
		saved, cerr = opts.Store.CreateRelease(lockCtx, rec, actorType, actorID, actorLabel, now)
		if cerr != nil {
			_ = os.RemoveAll(finalDir)
			switch {
			case errors.Is(cerr, ErrDuplicate):
				fail = &uploadFailure{http.StatusConflict, "duplicate", "release product/version already exists"}
			case errors.Is(cerr, ErrVersionCodeRegression):
				fail = &uploadFailure{http.StatusConflict, "version_code_regression", cerr.Error()}
			default:
				fail = &uploadFailure{http.StatusInternalServerError, "error", "failed to save release metadata"}
			}
			return nil
		}
		return nil
	})
	if lockErr != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to acquire release upload lock")
		return
	}
	if fail != nil {
		writeError(w, fail.httpCode, fail.status, fail.reason)
		return
	}
	committed = true
	writeJSON(w, http.StatusCreated, map[string]any{"release": saved})
}

func generateReleaseToken() (raw, prefix string, hash []byte, err error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", nil, err
	}
	enc := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:])
	raw = "cdxrel_" + enc
	prefix = raw[:min(14, len(raw))]
	sum := sha256.Sum256([]byte(raw))
	return raw, prefix, sum[:], nil
}

func parseRFC3339OrNow(s string, fallback time.Time) (time.Time, error) {
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return fallback, err
	}
	return ts.UTC(), nil
}
