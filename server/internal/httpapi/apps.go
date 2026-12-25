package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// App Catalog (Fase 2): the dashboard uploads an APK, the catalog lists it, and an
// `install_app` command points the agent at /v1/agent/apps/{id}/apk. The bytes live on disk
// under the configured directory; the server never trusts a client-supplied path, and the
// agent verifies the SHA-256 before installing.
const (
	// MaxAPKBytes bounds one upload. APKs are tens of megabytes; 100 MiB leaves room
	// without letting one request fill the disk.
	MaxAPKBytes = 100 << 20
	// maxApkFieldBytes bounds the small form fields around the file.
	maxApkFieldBytes = 1 << 10
	// MaxVersionNameLength mirrors the column check.
	MaxVersionNameLength = 64
)

// packageNameRE is Android's applicationId shape: dot-separated segments starting with a
// letter, each a letter/digit/underscore.
var packageNameRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

// registerAppRoutes mounts the catalog. The dashboard half needs Auth; the agent download
// half needs the device credential path (Enrollment), so each half is gated separately.
func registerAppRoutes(mux *http.ServeMux, opts Options) {
	if opts.Apps == nil {
		return
	}
	if opts.Auth != nil {
		mux.Handle("GET /v1/apps", requireCap(opts, auth.CapDevicesRead, "role cannot read app releases", func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleListApps(w, r, opts, s.TenantID)
		}))
		mux.Handle("GET /v1/apps/{id}/apk", requireCap(opts, auth.CapDevicesRead, "role cannot read app releases", func(w http.ResponseWriter, r *http.Request, s store.Session) {
			serveAPKRelease(w, r, opts, s.TenantID, r.PathValue("id"))
		}))
		mux.Handle("POST /v1/apps", requireWriteOrigin(requireCap(opts, auth.CapDevicesManage, "role cannot upload app releases", func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleUploadApp(w, r, opts, s)
		}), opts))
		mux.Handle("POST /v1/apps/{id}/kiosk-approval", requireWriteOrigin(requireCap(opts, auth.CapPoliciesPublish, "role cannot approve app releases for kiosk", func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleKioskApproval(w, r, opts, s)
		}), opts))
	}
	if opts.Enrollment != nil {
		mux.Handle("GET /v1/agent/apps/{id}/apk", requireDevice(opts, func(w http.ResponseWriter, r *http.Request, dev store.EnrolledDevice) {
			serveAPKRelease(w, r, opts, dev.TenantID, r.PathValue("id"))
		}))
	}
}

type appReleaseDTO struct {
	ID                  string   `json:"id"`
	Package             string   `json:"package"`
	VersionName         string   `json:"version_name"`
	VersionCode         int64    `json:"version_code"`
	Channel             string   `json:"channel"`
	SHA256              string   `json:"sha256"`
	SizeBytes           int64    `json:"size_bytes"`
	MinSDK              *int     `json:"min_sdk,omitempty"`
	TargetSDK           *int     `json:"target_sdk,omitempty"`
	SupportedABIs       []string `json:"supported_abis"`
	SigningCertSHA256   *string  `json:"signing_cert_sha256,omitempty"`
	SignatureScheme     *int     `json:"signature_scheme,omitempty"`
	HasLauncherActivity *bool    `json:"has_launcher_activity,omitempty"`
	ApprovedForKiosk    bool     `json:"approved_for_kiosk"`
	ApprovedAt          *string  `json:"approved_at,omitempty"`
	CreatedAt           string   `json:"created_at"`
}

func toAppReleaseDTO(r store.APKRelease) appReleaseDTO {
	ch := r.Channel
	if ch == "" {
		ch = "stable"
	}
	abis := r.SupportedABIs
	if abis == nil {
		abis = []string{}
	}
	var approvedAt *string
	if r.ApprovedAt != nil {
		s := r.ApprovedAt.UTC().Format(time.RFC3339)
		approvedAt = &s
	}
	return appReleaseDTO{
		ID:                  r.ID,
		Package:             r.Package,
		VersionName:         r.VersionName,
		VersionCode:         r.VersionCode,
		Channel:             ch,
		SHA256:              r.SHA256,
		SizeBytes:           r.SizeBytes,
		MinSDK:              r.MinSDK,
		TargetSDK:           r.TargetSDK,
		SupportedABIs:       abis,
		SigningCertSHA256:   r.SigningCertSHA256,
		SignatureScheme:     r.SignatureScheme,
		HasLauncherActivity: r.HasLauncherActivity,
		ApprovedForKiosk:    r.ApprovedForKiosk,
		ApprovedAt:          approvedAt,
		CreatedAt:           r.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func handleListApps(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	pageSize, err := parsePageSize(r.URL.Query().Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Apps.ListAPKReleases(ctx, tenantID, pageSize, r.URL.Query().Get("page_token"))
	if err != nil {
		if errors.Is(err, store.ErrInvalidToken) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
			return
		}
		writeStoreError(w, "list app releases", err)
		return
	}
	out := struct {
		Releases      []appReleaseDTO `json:"releases"`
		NextPageToken string          `json:"next_page_token"`
	}{Releases: make([]appReleaseDTO, 0, len(page.Releases)), NextPageToken: page.NextToken}
	for _, rel := range page.Releases {
		out.Releases = append(out.Releases, toAppReleaseDTO(rel))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleUploadApp streams one multipart upload: the small fields are collected, the file is
// copied to a temp file while its SHA-256 is computed, and only a validated, complete upload
// is renamed into place and recorded. The declared size is never trusted; the copy is
// capped at MaxAPKBytes.
func handleUploadApp(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if !editionGate(opts, w, r, s, "app_catalog") {
		return
	}
	if opts.APKDir == "" {
		writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "not_implemented", Reason: "app catalog storage is not configured"})
		return
	}
	// The server's global ReadTimeout (10 s) is far too small for a 100 MiB upload; this
	// route extends its own connection deadline. Best-effort: a wrapper without support
	// leaves the global deadline in place.
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
		// The reply comes after the whole body: without a matching write deadline a slow
		// upload is stored but its 201 is dropped, and the retry then hits 409.
		_ = rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be multipart/form-data"})
		return
	}
	reader, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed multipart body"})
		return
	}
	tenantDir := filepath.Join(opts.APKDir, ids.Normalize(s.TenantID))
	if err := os.MkdirAll(tenantDir, 0o700); err != nil {
		slog.Error("app catalog directory", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app catalog storage is unavailable"})
		return
	}
	fields := map[string]string{}
	var tmp *os.File
	tmpPath := ""
	cleanupTmp := func() {
		if tmp != nil {
			_ = tmp.Close()
		}
		if tmpPath != "" {
			_ = os.Remove(tmpPath)
		}
	}
	defer cleanupTmp()
	var size int64
	var sum string
	for {
		part, perr := reader.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed multipart body"})
			return
		}
		switch name := part.FormName(); name {
		case "package", "version_name", "version_code", "channel":
			raw, rerr := io.ReadAll(io.LimitReader(part, maxApkFieldBytes+1))
			if rerr != nil || len(raw) > maxApkFieldBytes {
				_ = part.Close()
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: name + " is too long"})
				return
			}
			fields[name] = strings.TrimSpace(string(raw))
		case "apk":
			if tmp != nil {
				_ = part.Close()
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "exactly one apk part is allowed"})
				return
			}
			f, ferr := os.CreateTemp(tenantDir, ".upload-*.tmp")
			if ferr != nil {
				_ = part.Close()
				slog.Error("app catalog temp file", "error", ferr)
				writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app catalog storage is unavailable"})
				return
			}
			tmp, tmpPath = f, f.Name()
			hasher := sha256.New()
			n, cerr := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(part, MaxAPKBytes+1))
			_ = part.Close()
			if cerr != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "apk upload was interrupted"})
				return
			}
			if n > MaxAPKBytes {
				writeJSON(w, http.StatusRequestEntityTooLarge, statusResponse{Status: "invalid_request", Reason: fmt.Sprintf("apk must be at most %d MiB", MaxAPKBytes>>20)})
				return
			}
			size, sum = n, hex.EncodeToString(hasher.Sum(nil))
		default:
			_ = part.Close()
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "unknown form field " + strconv.Quote(name)})
			return
		}
	}
	pkg := fields["package"]
	if !packageNameRE.MatchString(pkg) || len(pkg) > 200 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "package must be a valid application id"})
		return
	}
	versionName := sanitizeDisplay(fields["version_name"])
	if len(versionName) > MaxVersionNameLength {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "version_name must be at most 64 characters"})
		return
	}
	versionCode, err := strconv.ParseInt(fields["version_code"], 10, 64)
	if err != nil || versionCode < 1 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "version_code must be a positive integer"})
		return
	}
	if tmp == nil || size == 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the apk part is required"})
		return
	}
	// The release identity comes from the bytes, so a typed field can never publish a
	// package/version the file does not carry (the agent self-update lane reads this table).
	info, perr := parseStagedAPK(tmpPath, size)
	if perr != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the uploaded file is not a readable APK"})
		return
	}
	if info.Package != pkg || info.VersionCode != versionCode {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "package and version_code must match the APK manifest"})
		return
	}
	// The agent package is published only by the validated instance-admin route, which also
	// parses the manifest and records the signing certificate.
	reserved := opts.AgentPackage
	if reserved == "" {
		reserved = "id.cendoryx.agent"
	}
	if pkg == reserved {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the agent package is published through the instance agent-APK route"})
		return
	}
	if info.VersionName != "" && versionName == "" {
		versionName = sanitizeDisplay(info.VersionName)
	}
	if err := tmp.Sync(); err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app catalog storage is unavailable"})
		return
	}
	if err := tmp.Close(); err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app catalog storage is unavailable"})
		return
	}
	tmp = nil
	// The stored name is server-generated and unrelated to the client's filename; the temp
	// file lives in the same directory so the rename cannot cross filesystems.
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app catalog storage is unavailable"})
		return
	}
	stored := hex.EncodeToString(raw[:]) + ".apk"
	final := filepath.Join(tenantDir, stored)
	// The bytes move into place BEFORE the row is written: a crash between the two leaves
	// an orphan file (harmless, no row points at it), never a row whose bytes are missing.
	if err := os.Rename(tmpPath, final); err != nil {
		slog.Error("app catalog rename", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app catalog storage is unavailable"})
		return
	}
	tmpPath = ""
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	actor := sessionActor(s)
	certHex := info.SigningCertSHA256Hex()
	scheme := info.Scheme
	launchable := info.HasLauncherActivity
	release, err := opts.Apps.CreateAPKRelease(ctx, store.APKRelease{
		TenantID: s.TenantID, Package: pkg, VersionName: versionName, VersionCode: versionCode,
		SHA256: sum, SizeBytes: size, StoredName: stored, Channel: fields["channel"],
		MinSDK: info.MinSDK, TargetSDK: info.TargetSDK, SupportedABIs: info.SupportedABIs,
		SigningCertSHA256: &certHex, SignatureScheme: &scheme, HasLauncherActivity: &launchable,
	}, actor, opts.Now())
	if err != nil {
		// The row did not land, so the bytes must not either.
		_ = os.Remove(final)
		if errors.Is(err, store.ErrReleaseExists) {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "an apk with this package and version code already exists"})
			return
		}
		writeStoreError(w, "create app release", err)
		return
	}
	writeJSON(w, http.StatusCreated, toAppReleaseDTO(release))
}

// sanitizeDisplay strips control characters from a display-only field (the version name):
// the value is shown in the dashboard and quoted into a Content-Disposition-free context,
// so it must not carry terminal junk.
func sanitizeDisplay(raw string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
}

// serveAPKRelease streams one APK from catalog storage after resolving releaseID inside tenantID.
func serveAPKRelease(w http.ResponseWriter, r *http.Request, opts Options, tenantID, releaseID string) {
	if opts.APKDir == "" {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "app release not found"})
		return
	}
	// Streaming a build takes longer than the global WriteTimeout; extend this connection.
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Minute))
	}
	release, err := opts.Apps.GetAPKRelease(r.Context(), tenantID, releaseID)
	if err != nil {
		if errors.Is(err, store.ErrReleaseNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "app release not found"})
			return
		}
		writeStoreError(w, "read app release", err)
		return
	}
	path := filepath.Join(opts.APKDir, ids.Normalize(release.TenantID), release.StoredName)
	f, err := os.Open(path)
	if err != nil {
		slog.Error("app catalog bytes unavailable", "release", release.ID, "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app release bytes are unavailable"})
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "app release bytes are unavailable"})
		return
	}
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	w.Header().Set("X-Cendoryx-Sha256", release.SHA256)
	w.Header().Set("Content-Disposition", `attachment; filename="`+release.Package+`-`+strconv.FormatInt(release.VersionCode, 10)+`.apk"`)
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, f); err != nil {
		slog.Warn("apk stream interrupted", "release", release.ID, "error", err)
	}
}

type kioskApprovalRequest struct {
	Approved *bool `json:"approved"`
}

func isProtectedKioskReleasePkg(pkg, agentPkg string) bool {
	if agentPkg == "" {
		agentPkg = "id.cendoryx.agent"
	}
	return pkg == agentPkg || pkg == "id.cendoryx.agent" || pkg == "android" || pkg == "com.android.systemui"
}

func handleKioskApproval(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "app release not found"})
		return
	}
	var req kioskApprovalRequest
	if !decodeBody(w, r, 1<<10, &req, "body must be JSON with approved") {
		return
	}
	if req.Approved == nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "approved is required"})
		return
	}
	// Withdrawing an approval stays open after a downgrade.
	if *req.Approved && !editionGate(opts, w, r, s, "app_catalog") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	rel, err := opts.Apps.GetAPKRelease(ctx, s.TenantID, id)
	if err != nil {
		if errors.Is(err, store.ErrReleaseNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "app release not found"})
			return
		}
		writeStoreError(w, "read app release", err)
		return
	}
	var backfill *store.APKReleaseMetadata
	if *req.Approved {
		if isProtectedKioskReleasePkg(rel.Package, opts.AgentPackage) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "protected packages cannot be approved for kiosk prerequisites"})
			return
		}
		if opts.APKDir == "" {
			writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "not_implemented", Reason: "app catalog storage is not configured"})
			return
		}
		path := filepath.Join(opts.APKDir, ids.Normalize(rel.TenantID), rel.StoredName)
		f, err := os.Open(path)
		if err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "app release APK file is unavailable in catalog storage"})
			return
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil || stat.Size() != rel.SizeBytes {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "app release APK file size does not match catalog record"})
			return
		}
		hasher := sha256.New()
		if _, err := io.Copy(hasher, f); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "could not verify app release APK digest"})
			return
		}
		if hex.EncodeToString(hasher.Sum(nil)) != rel.SHA256 {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "app release APK SHA-256 does not match catalog record"})
			return
		}
		info, perr := apkinfo.Parse(f, stat.Size())
		switch {
		case errors.Is(perr, apkinfo.ErrUnsigned):
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "APK must be signed with APK Signature Scheme v2 or v3"})
			return
		case perr != nil:
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "APK manifest could not be parsed"})
			return
		}
		if info.Package != rel.Package || info.VersionCode != rel.VersionCode {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "APK manifest does not match catalog release"})
			return
		}
		if info.Scheme != 2 && info.Scheme != 3 {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "APK must be signed with APK Signature Scheme v2 or v3"})
			return
		}
		if !info.HasLauncherActivity {
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "invalid_release", Reason: "APK has no enabled exported launcher activity"})
			return
		}
		if rel.SigningCertSHA256 == nil || rel.HasLauncherActivity == nil {
			backfill = &store.APKReleaseMetadata{
				MinSDK:              info.MinSDK,
				TargetSDK:           info.TargetSDK,
				SupportedABIs:       info.SupportedABIs,
				SigningCertSHA256:   info.SigningCertSHA256Hex(),
				SignatureScheme:     info.Scheme,
				HasLauncherActivity: info.HasLauncherActivity,
			}
		}
	}
	updated, err := opts.Apps.UpdateAPKReleaseKioskApproval(ctx, s.TenantID, id, *req.Approved, backfill, sessionActor(s), opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrReleaseNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "app release not found"})
			return
		}
		writeStoreError(w, "update app kiosk approval", err)
		return
	}
	writeJSON(w, http.StatusOK, toAppReleaseDTO(updated))
}
