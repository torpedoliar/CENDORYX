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
	"unicode/utf8"

	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Application inventory (roadmap Fase 1): the agent reports the installed packages, the
// server replaces the device's snapshot, the dashboard reads it. Bounded and whitelisted
// like every other agent payload — the server never stores shapes it has not defined.

type inventoryApp struct {
	Package           string   `json:"package"`
	VersionName       string   `json:"version_name"`
	VersionCode       int64    `json:"version_code"`
	System            bool     `json:"system"`
	Label             string   `json:"label"`
	Launchable        *bool    `json:"launchable"`
	Categories        []string `json:"categories"`
	DefaultCategories []string `json:"default_categories"`
}

type inventoryRequest struct {
	Apps []inventoryApp `json:"apps"`
}

type inventoryResponse struct {
	Stored int `json:"stored"`
}

const (
	maxInventoryApps     = 500
	maxInventoryLabelLen = 200
)

func validateInventoryCategories(raw []string, field string) ([]string, map[string]bool, string) {
	if len(raw) > len(policyrules.KioskCategories) {
		return nil, nil, field + " exceeds maximum category count"
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, cat := range raw {
		if !policyrules.IsValidKioskCategory(cat) {
			return nil, nil, field + " contains unsupported category"
		}
		if seen[cat] {
			continue
		}
		seen[cat] = true
		out = append(out, cat)
	}
	return out, seen, ""
}

// handleAgentInventory replaces one device's application inventory.
func handleAgentInventory(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req inventoryRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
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
		label := sanitizeDisplay(strings.TrimSpace(a.Label))
		if utf8.RuneCountInString(label) > maxInventoryLabelLen {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "app label exceeds 200 characters"})
			return
		}
		cats, catSet, catErr := validateInventoryCategories(a.Categories, "categories")
		if catErr != "" {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: catErr})
			return
		}
		defCats, _, defErr := validateInventoryCategories(a.DefaultCategories, "default_categories")
		if defErr != "" {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: defErr})
			return
		}
		for _, dc := range defCats {
			if !catSet[dc] {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "default_categories must be a subset of categories"})
				return
			}
		}
		apps = append(apps, store.AppInfo{
			Package:           pkg,
			VersionName:       a.VersionName,
			VersionCode:       a.VersionCode,
			System:            a.System,
			Label:             label,
			Launchable:        a.Launchable,
			Categories:        cats,
			DefaultCategories: defCats,
		})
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
	Package           string   `json:"package"`
	VersionName       string   `json:"version_name,omitempty"`
	VersionCode       int64    `json:"version_code,omitempty"`
	System            bool     `json:"system"`
	Label             string   `json:"label,omitempty"`
	Launchable        *bool    `json:"launchable,omitempty"`
	Categories        []string `json:"categories"`
	DefaultCategories []string `json:"default_categories"`
}

type appsResponse struct {
	Apps       []appDTO `json:"apps"`
	Count      int      `json:"count"`
	ReportedAt string   `json:"reported_at,omitempty"`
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
	var latestReported time.Time
	for _, a := range apps {
		cats := a.Categories
		if cats == nil {
			cats = []string{}
		}
		defCats := a.DefaultCategories
		if defCats == nil {
			defCats = []string{}
		}
		if !a.ReportedAt.IsZero() && a.ReportedAt.After(latestReported) {
			latestReported = a.ReportedAt
		}
		out.Apps = append(out.Apps, appDTO{
			Package:           a.Package,
			VersionName:       a.VersionName,
			VersionCode:       a.VersionCode,
			System:            a.System,
			Label:             a.Label,
			Launchable:        a.Launchable,
			Categories:        cats,
			DefaultCategories: defCats,
		})
	}
	if !latestReported.IsZero() {
		out.ReportedAt = latestReported.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, out)
}
