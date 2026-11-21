package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// File push (roadmap T9): the admin uploads a file, gets its digest back, and dispatches
// push_file naming it. The bytes live under the APK storage root as <sha256>.bin — content
// addressed, so an identical re-upload is a no-op overwrite of identical bytes. The agent
// downloads through its own credential and re-verifies the digest on device.
var fileSHARe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// MaxPushFileBytes caps one upload at the same ceiling an APK has: the agent's download
// path enforces the same bound, so a bigger file would never reach a device anyway.
const MaxPushFileBytes = 100 << 20

func registerFileRoutes(mux *http.ServeMux, opts Options) {
	if opts.APKDir == "" {
		return
	}
	mux.Handle("POST /v1/files", requireWriteOrigin(requireCap(opts, auth.CapDevicesManage, "role cannot upload push files", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		if !editionGate(opts, w, r, s, "file_push") {
			return
		}
		handleUploadFile(w, r, opts, s)
	}), opts))
	mux.Handle("GET /v1/agent/files/{sha}", requireDevice(opts, func(w http.ResponseWriter, r *http.Request, dev store.EnrolledDevice) {
		sha := r.PathValue("sha")
		if !fileSHARe.MatchString(sha) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "file digest must be 64 hex characters"})
			return
		}
		// The bytes live under the tenant's subdirectory, matching the upload path; a device
		// can only fetch what an admin pushed into ITS tenant (requireDevice binds the id,
		// this join binds the fence).
		path := filepath.Join(opts.APKDir, "files", dev.TenantID, sha+".bin")
		f, err := os.Open(path)
		if err != nil {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "file not found"})
			return
		}
		defer f.Close()
		// A download is a long WRITE: the server-wide 10 s WriteTimeout would cut any file
		// that takes longer over factory Wi-Fi.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Minute))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Cendoryx-Sha256", sha)
		_, _ = io.Copy(w, f)
	}))
}

// handleUploadFile streams one multipart upload (field "file") and answers with the
// digest, size and the agent URL the push_file payload carries.
func handleUploadFile(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	// Extend both deadlines BEFORE reading: the 10 s server timeouts would otherwise cut a
	// slow upload mid-body or drop the reply. The part is streamed straight to the tenant
	// directory — never spooled to /tmp, which is read-only in the production container.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(10 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(11 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, MaxPushFileBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be multipart/form-data"})
		return
	}
	var file io.Reader
	for {
		part, perr := mr.NextPart()
		if perr != nil {
			break
		}
		if part.FormName() == "file" {
			file = part
			break
		}
		_ = part.Close()
	}
	if file == nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "a file part is required"})
		return
	}
	tenantDir := filepath.Join(opts.APKDir, "files", s.TenantID)
	if err := os.MkdirAll(tenantDir, 0o755); err != nil {
		slog.Error("push file storage", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "file storage is unavailable"})
		return
	}
	tmp, err := os.CreateTemp(tenantDir, ".upload-*.tmp")
	if err != nil {
		slog.Error("push file temp", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "file storage is unavailable"})
		return
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpPath) }
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(file, MaxPushFileBytes+1))
	if err != nil || n > MaxPushFileBytes {
		cleanup()
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "file exceeds the 100 MiB limit"})
		return
	}
	if n == 0 {
		cleanup()
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "file is empty"})
		return
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "file storage is unavailable"})
		return
	}
	sha := hex.EncodeToString(sum.Sum(nil))
	final := filepath.Join(tenantDir, sha+".bin")
	created := false
	if _, err := os.Stat(final); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(tmpPath, final); err != nil {
			slog.Error("push file rename", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "file storage is unavailable"})
			return
		}
		created = true
	} else {
		_ = os.Remove(tmpPath) // identical bytes already stored
	}
	// The upload itself is audited (ADR 0025): which admin pushed what digest. The audit
	// IS the record — the bytes are content-addressed and carry no row of their own. A file
	// write and a database row cannot share a transaction, so the upload fails closed: when
	// the audit row cannot be written, bytes this request stored are removed and the admin
	// gets an error, so no file is ever servable without its audit trail.
	auditCtx, auditCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer auditCancel()
	if err := opts.Audit.RecordAdminAudit(auditCtx, s.TenantID, store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}, "file.upload", map[string]string{"sha256": sha, "size_bytes": strconv.FormatInt(n, 10)}, time.Now().UTC()); err != nil {
		slog.Error("file upload audit", "error", err)
		if created {
			_ = os.Remove(final)
		}
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "upload could not be recorded"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"sha256":     sha,
		"size_bytes": n,
		"url":        "/v1/agent/files/" + sha,
	})
}
