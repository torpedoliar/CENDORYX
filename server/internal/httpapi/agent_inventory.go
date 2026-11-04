package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Application inventory (roadmap Fase 1): the agent reports the installed packages, the
// server replaces the device's snapshot, the dashboard reads it. Bounded and whitelisted
// like every other agent payload — the server never stores shapes it has not defined.

type inventoryApp struct {
	Package     string `json:"package"`
	VersionName string `json:"version_name"`
	VersionCode int64  `json:"version_code"`
	System      bool   `json:"system"`
}

type inventoryRequest struct {
	Apps []inventoryApp `json:"apps"`
}

type inventoryResponse struct {
	Stored int `json:"stored"`
}

const maxInventoryApps = 500

// handleAgentInventory replaces one device's application inventory.
func handleAgentInventory(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req inventoryRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 512<<10))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with apps"})
		return
	}
	if len(req.Apps) > maxInventoryApps {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "at most 500 apps per report"})
		return
	}
	apps := make([]store.AppInfo, 0, len(req.Apps))
	for _, a := range req.Apps {
		pkg := strings.TrimSpace(a.Package)
		if pkg == "" || len(pkg) > 200 || strings.ContainsAny(pkg, " \t\r\n") {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "package name is invalid"})
			return
		}
		if len(a.VersionName) > 100 || a.VersionCode < 0 {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "app metadata is out of range"})
			return
		}
		apps = append(apps, store.AppInfo{Package: pkg, VersionName: a.VersionName, VersionCode: a.VersionCode, System: a.System})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	n, err := opts.Agent.ReplaceApps(ctx, dev.TenantID, dev.DeviceID, apps, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device is no longer enrolled"})
			return
		}
		slog.Error("inventory replace failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "inventory failed"})
		return
	}
	writeJSON(w, http.StatusOK, inventoryResponse{Stored: n})
}

type appDTO struct {
	Package     string `json:"package"`
	VersionName string `json:"version_name,omitempty"`
	VersionCode int64  `json:"version_code,omitempty"`
	System      bool   `json:"system"`
}

type appsResponse struct {
	Apps  []appDTO `json:"apps"`
	Count int      `json:"count"`
}

// handleListDeviceApps serves one device's inventory to the dashboard (devices.read).
func handleListDeviceApps(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	deviceID := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	apps, err := opts.Agent.ListApps(ctx, s.TenantID, deviceID)
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) || errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device not found"})
			return
		}
		slog.Error("list apps failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "read failed"})
		return
	}
	out := appsResponse{Apps: make([]appDTO, 0, len(apps)), Count: len(apps)}
	for _, a := range apps {
		out.Apps = append(out.Apps, appDTO{Package: a.Package, VersionName: a.VersionName, VersionCode: a.VersionCode, System: a.System})
	}
	writeJSON(w, http.StatusOK, out)
}
