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
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/agentapk"
	"github.com/cendoryx/cendoryx/server/internal/apkinfo"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// AgentAPKPath is where the setup wizard of a factory-reset device downloads the agent.
const AgentAPKPath = "/agent/cendoryx-agent.apk"

type agentAPKDTO struct {
	Present           bool   `json:"present"`
	Package           string `json:"package,omitempty"`
	VersionCode       int64  `json:"version_code,omitempty"`
	VersionName       string `json:"version_name,omitempty"`
	SHA256            string `json:"sha256,omitempty"`
	SizeBytes         int64  `json:"size_bytes,omitempty"`
	SignatureChecksum string `json:"signature_checksum,omitempty"`
	SignatureScheme   int    `json:"signature_scheme,omitempty"`
	UploadedAt        string `json:"uploaded_at,omitempty"`
	UploadedBy        string `json:"uploaded_by,omitempty"`
	DownloadURL       string `json:"download_url,omitempty"`
	// CatalogRelease is set when the upload was also published to the update catalog.
	CatalogRelease string `json:"catalog_release_id,omitempty"`
	CatalogNote    string `json:"catalog_note,omitempty"`
}

func registerAgentAPKRoutes(mux *http.ServeMux, opts Options) {
	if opts.AgentAPK == nil {
		return
	}
	// Public on purpose: the setup wizard has no credential. The bytes are the same for
	// everyone and the QR's signature checksum is what makes them safe to install.
	serve := func(w http.ResponseWriter, r *http.Request) { handleServeAgentAPK(w, r, opts) }
	mux.HandleFunc("GET "+AgentAPKPath, serve)
	mux.HandleFunc("HEAD "+AgentAPKPath, serve)
	if opts.Auth == nil {
		return
	}
	mux.Handle("GET /v1/instance/agent-apk", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
		writeJSON(w, http.StatusOK, agentAPKView(r, opts))
	}))
	mux.Handle("POST /v1/instance/agent-apk", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleUploadAgentAPK(w, r, opts, s)
	}), opts))
}

func agentAPKView(r *http.Request, opts Options) agentAPKDTO {
	m, ok := opts.AgentAPK.Current()
	if !ok {
		return agentAPKDTO{}
	}
	return agentAPKDTO{Present: true, Package: m.Package, VersionCode: m.VersionCode, VersionName: m.VersionName,
		SHA256: m.SHA256, SizeBytes: m.SizeBytes, SignatureChecksum: m.SignatureChecksum, SignatureScheme: m.SignatureScheme,
		UploadedAt: formatTime(m.UploadedAt), UploadedBy: m.UploadedBy, DownloadURL: agentAPKURL(r, opts)}
}

// agentAPKURL is the download location written into new QR codes: the dashboard URL from
// the network settings (the HTTPS name the proxy holds a public certificate for), or, when
// absent, derived only from direct TLS, a declared trusted proxy peer, or a loopback dev peer.
func agentAPKURL(r *http.Request, opts Options) string {
	base := ""
	if opts.Network != nil {
		base = strings.TrimRight(opts.Network.DashboardURL(), "/")
	}
	if base == "" {
		if r == nil {
			return ""
		}
		trusted := opts.isTrustedProxyPeer(r)
		scheme := "http"
		if opts.forwardedScheme(r) {
			scheme = "https"
		}
		var host string
		switch {
		case trusted:
			if fwd := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0]); isSafeHeaderHost(fwd) {
				host = fwd
			} else if isSafeHeaderHost(r.Host) {
				host = r.Host
			}
		case r.TLS != nil:
			if isSafeHeaderHost(r.Host) {
				host = r.Host
			}
		case isLoopbackPeer(r.RemoteAddr) && isLoopbackHeaderHost(r.Host):
			host = strings.TrimSpace(r.Host)
		}
		if host == "" {
			return ""
		}
		base = scheme + "://" + strings.ToLower(host)
	}
	return base + AgentAPKPath
}

func isSafeHeaderHost(raw string) bool {
	h := strings.TrimSpace(raw)
	if h == "" || len(h) > 255 {
		return false
	}
	for i := 0; i < len(h); i++ {
		b := h[i]
		if b <= 0x20 || b >= 0x7f || b == '/' || b == '\\' || b == '@' || b == '?' || b == '#' || b == '\'' || b == '"' {
			return false
		}
	}
	return true
}

func isLoopbackPeer(remoteAddr string) bool {
	peer := canonicalHost(remoteAddr)
	addr, err := netip.ParseAddr(peer)
	return err == nil && addr.Unmap().IsLoopback()
}

func isLoopbackHeaderHost(raw string) bool {
	if !isSafeHeaderHost(raw) {
		return false
	}
	h := strings.TrimSpace(raw)
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	h = strings.Trim(strings.ToLower(h), "[]")
	if h == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(h)
	return err == nil && addr.Unmap().IsLoopback()
}

// provisioningAPK is what a new token carries: the managed APK when one is uploaded, else
// the static configuration (CENDORYX_AGENT_APK_URL, dev and older deployments).
func provisioningAPK(r *http.Request, opts Options) (string, string) {
	if opts.AgentAPK != nil {
		if m, ok := opts.AgentAPK.Current(); ok {
			return agentAPKURL(r, opts), m.SignatureChecksum
		}
	}
	return opts.AgentAPKURL, opts.AgentAPKSignatureChecksum
}

func handleServeAgentAPK(w http.ResponseWriter, r *http.Request, opts Options) {
	m, ok := opts.AgentAPK.Current()
	if !ok {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "no agent APK has been uploaded"})
		return
	}
	f, err := os.Open(opts.AgentAPK.Path())
	if err != nil {
		slog.Error("agent apk unavailable", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "the agent APK is unavailable"})
		return
	}
	defer f.Close()
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Minute))
	}
	w.Header().Set("Content-Type", "application/vnd.android.package-archive")
	w.Header().Set("X-Cendoryx-Sha256", m.SHA256)
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, agentapk.FileName, m.UploadedAt, f)
}

// handleUploadAgentAPK streams the upload to a staged file, reads the manifest and the
// signing certificate from it, and only then replaces the served APK. An unsigned APK, or
// one for another package, never replaces a working one.
func handleUploadAgentAPK(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if rc := http.NewResponseController(w); rc != nil {
		_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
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
	staged := ""
	defer func() {
		if staged != "" {
			_ = os.Remove(staged)
		}
	}()
	channel := "stable"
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
		switch part.FormName() {
		case "channel":
			raw, _ := io.ReadAll(io.LimitReader(part, 64))
			channel = strings.TrimSpace(string(raw))
			_ = part.Close()
		case "apk":
			if staged != "" {
				_ = part.Close()
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "exactly one apk part is allowed"})
				return
			}
			f, ferr := os.CreateTemp(opts.AgentAPK.Dir(), ".upload-*.tmp")
			if ferr != nil {
				_ = part.Close()
				slog.Error("agent apk staging", "error", ferr)
				writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "agent APK storage is unavailable"})
				return
			}
			staged = f.Name()
			h := sha256.New()
			n, cerr := io.Copy(io.MultiWriter(f, h), io.LimitReader(part, MaxAPKBytes+1))
			_ = part.Close()
			closeErr := f.Close()
			if cerr != nil || closeErr != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "apk upload was interrupted"})
				return
			}
			if n > MaxAPKBytes {
				writeJSON(w, http.StatusRequestEntityTooLarge, statusResponse{Status: "invalid_request", Reason: fmt.Sprintf("apk must be at most %d MiB", MaxAPKBytes>>20)})
				return
			}
			size, sum = n, hex.EncodeToString(h.Sum(nil))
		default:
			_ = part.Close()
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "unknown form field " + strconv.Quote(part.FormName())})
			return
		}
	}
	if channel != "none" && channel != "pilot" && channel != "stable" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "channel must be none, pilot or stable"})
		return
	}
	if staged == "" || size == 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the apk part is required"})
		return
	}
	info, err := parseStagedAPK(staged, size)
	switch {
	case errors.Is(err, apkinfo.ErrUnsigned):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the APK is not signed with APK Signature Scheme v2 or v3; sign the release build first"})
		return
	case err != nil:
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the file is not a readable APK"})
		return
	}
	want := opts.AgentPackage
	if want == "" {
		want = "id.cendoryx.agent"
	}
	if info.Package != want {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "the APK is " + info.Package + ", not the Cendoryx agent (" + want + ")"})
		return
	}
	meta := agentapk.Meta{Package: info.Package, VersionCode: info.VersionCode, VersionName: sanitizeDisplay(info.VersionName),
		SHA256: sum, SizeBytes: size, SignatureChecksum: info.SignatureChecksum(), SignatureScheme: info.Scheme,
		UploadedAt: opts.Now().UTC(), UploadedBy: s.Email}
	certHex := info.SigningCertSHA256Hex()
	scheme := info.Scheme
	launchable := info.HasLauncherActivity
	// The update catalog gets its own copy first, so a failed catalog write leaves the
	// served APK untouched and the admin can simply retry.
	releaseID, note := "", ""
	if channel != "none" {
		releaseID, note = publishAgentToCatalog(r.Context(), opts, s, staged, meta, channel, info.MinSDK, info.TargetSDK, info.SupportedABIs, &certHex, &scheme, &launchable)
	}
	if err := opts.AgentAPK.Replace(staged, meta); err != nil {
		slog.Error("agent apk replace", "error", err)
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "the current APK is being downloaded; try again in a minute"})
		return
	}
	staged = ""
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if opts.Audit != nil {
		if err := opts.Audit.RecordAdminAudit(ctx, s.TenantID, sessionActor(s), "agent_apk.upload", map[string]string{
			"package": meta.Package, "version_code": strconv.FormatInt(meta.VersionCode, 10), "sha256": meta.SHA256,
			"signature_checksum": meta.SignatureChecksum, "catalog_release_id": releaseID,
		}, opts.Now()); err != nil {
			slog.Warn("agent apk audit failed", "error", err)
		}
	}
	out := agentAPKView(r, opts)
	out.CatalogRelease, out.CatalogNote = releaseID, note
	writeJSON(w, http.StatusCreated, out)
}

func parseStagedAPK(path string, size int64) (apkinfo.Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return apkinfo.Info{}, err
	}
	defer f.Close()
	return apkinfo.Parse(f, size)
}

// publishAgentToCatalog copies the APK into the admin's tenant catalog on channel, so the
// self-update path (heartbeat agent_update) offers it to enrolled devices. A version that is
// already in the catalog is reported, not an error.
func publishAgentToCatalog(ctx context.Context, opts Options, s store.Session, staged string, m agentapk.Meta, channel string, minSDK, targetSDK *int, abis []string, certHex *string, scheme *int, launchable *bool) (string, string) {
	if opts.Apps == nil || opts.APKDir == "" {
		return "", "the update catalog is not configured on this server"
	}
	tenantDir := filepath.Join(opts.APKDir, ids.Normalize(s.TenantID))
	if err := os.MkdirAll(tenantDir, 0o700); err != nil {
		slog.Error("agent apk catalog dir", "error", err)
		return "", "the update catalog is unavailable"
	}
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	stored := hex.EncodeToString(raw[:]) + ".apk"
	final := filepath.Join(tenantDir, stored)
	if err := copyFile(staged, final); err != nil {
		slog.Error("agent apk catalog copy", "error", err)
		return "", "the update catalog is unavailable"
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rel, err := opts.Apps.CreateAPKRelease(cctx, store.APKRelease{TenantID: s.TenantID, Package: m.Package,
		VersionName: m.VersionName, VersionCode: m.VersionCode, SHA256: m.SHA256, SizeBytes: m.SizeBytes,
		StoredName: stored, Channel: channel, MinSDK: minSDK, TargetSDK: targetSDK, SupportedABIs: abis,
		SigningCertSHA256: certHex, SignatureScheme: scheme, HasLauncherActivity: launchable}, sessionActor(s), opts.Now())
	if err != nil {
		_ = os.Remove(final)
		if errors.Is(err, store.ErrReleaseExists) {
			return "", "this version code is already in the update catalog"
		}
		slog.Error("agent apk catalog row", "error", err)
		return "", "the update catalog is unavailable"
	}
	return rel.ID, ""
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}
