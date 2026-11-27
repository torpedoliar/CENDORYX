package updater

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

func NewHTTPHandler(eng *Engine, token string) http.Handler {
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
		r.Body = http.MaxBytesReader(w, r.Body, 1024<<20)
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
		writeJSON(w, http.StatusOK, map[string]any{"status": run.Status, "run": run})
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
