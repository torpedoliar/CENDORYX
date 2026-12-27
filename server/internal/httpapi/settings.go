package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Per-tenant settings (T13). The owner edits the offline threshold and the alert
// destinations; the transport credentials stay deployment configuration, so this surface
// can never exfiltrate the relay's secrets. GET is readable by any signed-in role (the
// dashboard shows the effective values); PUT needs settings.write and the CSRF origin guard.
func registerSettingsRoutes(mux *http.ServeMux, opts Options) {
	if opts.Settings == nil || opts.Auth == nil {
		return
	}
	mux.Handle("GET /v1/settings", requireCap(opts, auth.CapDevicesRead, "role cannot read settings", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleGetSettings(w, r, opts, s.TenantID)
	}))
	mux.Handle("PUT /v1/settings", requireWriteOrigin(requireCap(opts, auth.CapSettingsWrite, "role cannot change settings", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handlePutSettings(w, r, opts, s)
	}), opts))
}

// settingsDTO documents the null/empty contract: null means "use the deployment default"
// (for recipients only while DefaultRecipientsApply), while an empty string disables that
// channel for the tenant.
type settingsDTO struct {
	OfflineThresholdMinutes        *int    `json:"offline_threshold_minutes"`
	AlertEmailTo                   *string `json:"alert_email_to"`
	AlertTelegramChatID            *string `json:"alert_telegram_chat_id"`
	DefaultOfflineThresholdMinutes int     `json:"default_offline_threshold_minutes"`
	// DefaultRecipientsApply is false when a null recipient sends nothing (several companies).
	DefaultRecipientsApply bool   `json:"default_recipients_apply"`
	UpdatedBy              string `json:"updated_by,omitempty"`
	UpdatedAt              string `json:"updated_at,omitempty"`
}

type settingsPutRequest struct {
	OfflineThresholdMinutes *int    `json:"offline_threshold_minutes"`
	AlertEmailTo            *string `json:"alert_email_to"`
	AlertTelegramChatID     *string `json:"alert_telegram_chat_id"`
}

func settingsDTOOf(s store.TenantSettings) settingsDTO {
	out := settingsDTO{
		OfflineThresholdMinutes:        s.OfflineThresholdMinutes,
		AlertEmailTo:                   s.AlertEmailTo,
		AlertTelegramChatID:            s.AlertTelegramChatID,
		DefaultOfflineThresholdMinutes: int(store.DeviceOfflineThreshold / time.Minute),
		DefaultRecipientsApply:         !s.SeveralTenants,
		UpdatedBy:                      s.UpdatedBy,
	}
	if !s.UpdatedAt.IsZero() {
		out.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return out
}

func handleGetSettings(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	s, err := opts.Settings.GetTenantSettings(ctx, tenantID)
	if err != nil {
		writeStoreError(w, "read settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settingsDTOOf(s))
}

func handlePutSettings(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	var req settingsPutRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be a settings object"})
		return
	}
	// Mirror the column CHECK in a message that names the field, so a bad value is a 400
	// instead of a 500 from the database.
	if req.OfflineThresholdMinutes != nil && (*req.OfflineThresholdMinutes < 5 || *req.OfflineThresholdMinutes > 1440) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "offline_threshold_minutes must be between 5 and 1440"})
		return
	}
	if req.AlertEmailTo != nil && *req.AlertEmailTo != "" {
		addr, err := mail.ParseAddress(*req.AlertEmailTo)
		if err != nil || !strings.Contains(addr.Address, "@") || len(addr.Address) > 320 {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "alert_email_to must be a valid email address"})
			return
		}
		trimmed := strings.TrimSpace(addr.Address)
		req.AlertEmailTo = &trimmed
	}
	if req.AlertTelegramChatID != nil && *req.AlertTelegramChatID != "" {
		v := strings.TrimSpace(*req.AlertTelegramChatID)
		if len(v) > 64 || strings.ContainsAny(v, " \t\r\n") {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "alert_telegram_chat_id must be one token (no spaces, at most 64 chars)"})
			return
		}
		req.AlertTelegramChatID = &v
	}
	actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	saved, err := opts.Settings.UpsertTenantSettings(ctx, s.TenantID, store.TenantSettings{
		OfflineThresholdMinutes: req.OfflineThresholdMinutes,
		AlertEmailTo:            req.AlertEmailTo,
		AlertTelegramChatID:     req.AlertTelegramChatID,
	}, opts.Now(), actor)
	if err != nil {
		if errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "tenant scope is not configured correctly"})
			return
		}
		writeStoreError(w, "save settings", err)
		return
	}
	writeJSON(w, http.StatusOK, settingsDTOOf(saved))
}
