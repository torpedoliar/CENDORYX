package updater

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

func NewHTTPHandler(eng *Engine, token string) http.Handler {
	// A successful update restarts the updater, so this is also the cleanup after one.
	eng.PruneOldDumps()
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			hdr := strings.TrimSpace(r.Header.Get("Authorization"))
			if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") ||
				subtle.ConstantTimeCompare([]byte(strings.TrimSpace(hdr[7:])), []byte(token)) != 1 {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"status": "unauthenticated", "reason": "valid updater bearer token required"})
				return
			}
			next(w, r)
		}
	}

	mux.HandleFunc("GET /v1/health", auth(func(w http.ResponseWriter, r *http.Request) {
		rbAvail, rbTo := eng.RollbackAvailable()
		writeJSON(w, http.StatusOK, map[string]any{
			"status":              "ok",
			"version":             buildinfo.Current().Version,
			"product":             eng.cfg.Product,
			"mode":                eng.cfg.Mode,
			"busy":                eng.Busy(),
			"rollback_available":  rbAvail,
			"rollback_to_version": rbTo,
			"history":             eng.History(),
		})
	}))

	mux.HandleFunc("GET /v1/history", auth(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"runs": eng.History()})
	}))

	mux.HandleFunc("POST /v1/apply", auth(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBundleBytes)
		ct := r.Header.Get("Content-Type")
		if !strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "multipart bundle upload required"})
			return
		}
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "malformed multipart form"})
			return
		}
		defer r.MultipartForm.RemoveAll()
		f, hdr, err := r.FormFile("bundle")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "bundle file field is required"})
			return
		}
		defer f.Close()

		tmpFile, err := os.CreateTemp("", "cdx-upd-in-*")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "cannot allocate staging file"})
			return
		}
		tmpPath := tmpFile.Name()
		defer func() {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}()
		n, err := io.Copy(tmpFile, f)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "failed reading uploaded bundle"})
			return
		}
		if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "seek failed"})
			return
		}

		trigger := strings.TrimSpace(r.FormValue("trigger"))
		if trigger == "" {
			trigger = "manual"
		}
		curVer := strings.TrimSpace(r.FormValue("current_version"))
		var lic *license.Payload
		if rawLic := strings.TrimSpace(r.FormValue("license_payload")); rawLic != "" {
			var lp license.Payload
			if err := json.Unmarshal([]byte(rawLic), &lp); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "malformed license_payload"})
				return
			}
			lic = &lp
		}

		if run, err := eng.refuseForDisk(r.Context(), n, trigger, curVer); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"status": run.Status, "reason": err.Error(), "run": run})
			return
		}

		if r.FormValue("async") == "1" {
			run, applyErr := eng.StartBundleAsync(r.Context(), tmpFile, n, hdr.Filename, trigger, curVer, lic)
			if applyErr != nil {
				code := http.StatusUnprocessableEntity
				if strings.Contains(applyErr.Error(), "already running") {
					code = http.StatusConflict
				}
				writeJSON(w, code, map[string]any{"status": run.Status, "reason": applyErr.Error(), "run": run})
				return
			}
			go eng.pruneWhenIdle()
			writeJSON(w, http.StatusAccepted, map[string]any{"status": run.Status, "run": run})
			return
		}

		run, applyErr := eng.ApplyBundle(r.Context(), tmpFile, n, hdr.Filename, trigger, curVer, lic)
		if applyErr != nil {
			code := http.StatusUnprocessableEntity
			if strings.Contains(applyErr.Error(), "already running") {
				code = http.StatusConflict
			}
			writeJSON(w, code, map[string]any{"status": run.Status, "reason": applyErr.Error(), "run": run})
			return
		}
		eng.PruneOldDumps()
		writeJSON(w, http.StatusOK, map[string]any{"status": run.Status, "run": run})
	}))

	// The two reads below never stop the server or start anything.
	mux.HandleFunc("GET /v1/preflight", auth(func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.ParseInt(r.URL.Query().Get("bundle_bytes"), 10, 64)
		if err != nil || n <= 0 || n > maxBundleBytes {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "bundle_bytes must be 1..1073741824"})
			return
		}
		rep, err := eng.CheckDisk(r.Context(), uint64(n), 0)
		if err != nil {
			slog.Warn("disk check", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "disk check failed"})
			return
		}
		writeJSON(w, http.StatusOK, rep)
	}))

	mux.HandleFunc("GET /v1/old-backups", auth(func(w http.ResponseWriter, r *http.Request) {
		deletable, kept, err := eng.OldDumps()
		var free uint64
		if err == nil {
			free, err = freeDiskBytes(existingFolder(eng.cfg.DataDir))
		}
		if err != nil {
			slog.Warn("list old update backups", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "cannot list update backups"})
			return
		}
		for _, a := range deletable {
			free += uint64(a.Bytes)
		}
		writeJSON(w, http.StatusOK, OldBackups{Deletable: deletable, Kept: kept, FreeAfterBytes: free})
	}))

	mux.HandleFunc("POST /v1/old-backups/delete", auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Names []string `json:"names"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || len(req.Names) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "names is required"})
			return
		}
		results, err := eng.DeleteOldDumps(req.Names)
		if errors.Is(err, backup.ErrNotDeletable) {
			writeJSON(w, http.StatusConflict, map[string]string{"status": "not_deletable", "reason": err.Error()})
			return
		}
		if err != nil {
			slog.Warn("delete old update backups", "error", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "cannot delete update backups"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": results})
	}))

	mux.HandleFunc("POST /v1/rollback", auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Trigger string `json:"trigger"`
			Async   bool   `json:"async"`
		}
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "application/json") {
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil && err != io.EOF {
				writeJSON(w, http.StatusBadRequest, map[string]string{"status": "invalid_request", "reason": "malformed json body"})
				return
			}
		} else {
			req.Trigger = r.FormValue("trigger")
			req.Async = r.FormValue("async") == "1"
		}
		if !req.Async && r.URL.Query().Get("async") == "1" {
			req.Async = true
		}
		trigger := strings.TrimSpace(req.Trigger)
		if trigger == "" {
			trigger = "rollback"
		}

		if req.Async {
			run, rbErr := eng.StartRollbackAsync(r.Context(), trigger)
			if rbErr != nil {
				code := http.StatusUnprocessableEntity
				if strings.Contains(rbErr.Error(), "already running") {
					code = http.StatusConflict
				}
				writeJSON(w, code, map[string]any{"status": run.Status, "reason": rbErr.Error(), "run": run})
				return
			}
			writeJSON(w, http.StatusAccepted, map[string]any{"status": run.Status, "run": run})
			return
		}

		run, rbErr := eng.Rollback(r.Context(), trigger)
		if rbErr != nil {
			code := http.StatusUnprocessableEntity
			if strings.Contains(rbErr.Error(), "already running") {
				code = http.StatusConflict
			}
			writeJSON(w, code, map[string]any{"status": run.Status, "reason": rbErr.Error(), "run": run})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": run.Status, "run": run})
	}))

	return mux
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
