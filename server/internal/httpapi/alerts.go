package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type alertDTO struct {
	ID             string  `json:"id"`
	TenantID       string  `json:"tenant_id"`
	DeviceID       *string `json:"device_id,omitempty"`
	Type           string  `json:"type"`
	Severity       string  `json:"severity"`
	Status         string  `json:"status"`
	Summary        string  `json:"summary"`
	RaisedAt       string  `json:"raised_at"`
	AcknowledgedAt *string `json:"acknowledged_at,omitempty"`
	ResolvedAt     *string `json:"resolved_at,omitempty"`
	// Device and site names travel with the list only.
	DeviceName *string `json:"device_name,omitempty"`
	SiteID     *string `json:"site_id,omitempty"`
	SiteName   *string `json:"site_name,omitempty"`
}

type listAlertsResponse struct {
	Alerts        []alertDTO `json:"alerts"`
	NextPageToken string     `json:"next_page_token"`
}

func toAlertDTO(a store.Alert) alertDTO {
	d := alertDTO{ID: a.ID, TenantID: a.TenantID, DeviceID: a.DeviceID, Type: a.Type, Severity: a.Severity,
		Status: a.Status, Summary: a.Summary, RaisedAt: a.RaisedAt.UTC().Format(time.RFC3339),
		DeviceName: a.DeviceName, SiteID: a.SiteID, SiteName: a.SiteName}
	if a.AcknowledgedAt != nil {
		s := a.AcknowledgedAt.UTC().Format(time.RFC3339)
		d.AcknowledgedAt = &s
	}
	if a.ResolvedAt != nil {
		s := a.ResolvedAt.UTC().Format(time.RFC3339)
		d.ResolvedAt = &s
	}
	return d
}

func handleListAlerts(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	status := q.Get("status")
	if status != "" && status != "open" && status != "acknowledged" && status != "resolved" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "status must be open, acknowledged or resolved"})
		return
	}
	filter := store.AlertFilter{Status: status, Type: q.Get("type"), SiteID: q.Get("site_id"), InstanceAdmin: s.InstanceAdmin}
	if filter.SiteID != "" && !ids.IsUUID(filter.SiteID) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "site_id must be a UUID"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Alerts.ListAlerts(ctx, s.TenantID, filter, pageSize, q.Get("page_token"))
	if err != nil {
		writeStoreError(w, "list alerts", err)
		return
	}
	out := listAlertsResponse{Alerts: make([]alertDTO, 0, len(page.Alerts)), NextPageToken: page.NextToken}
	for _, a := range page.Alerts {
		out.Alerts = append(out.Alerts, alertFor(s, a))
	}
	writeJSON(w, http.StatusOK, out)
}

func handleGetAlert(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "alert not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	a, err := opts.Alerts.GetAlert(ctx, s.TenantID, id)
	if err != nil {
		if errors.Is(err, store.ErrAlertNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "alert not found"})
			return
		}
		writeStoreError(w, "read alert", err)
		return
	}
	if !mayReadAlert(w, s, a) {
		return
	}
	writeJSON(w, http.StatusOK, alertFor(s, a))
}

// mayReadAlert keeps the server's update reminders (update.*) to the server admin; the list
// hides them in the store, and these are the routes that reach one by id. To anyone else such
// an id does not exist.
func mayReadAlert(w http.ResponseWriter, s store.Session, a store.Alert) bool {
	if s.InstanceAdmin || !strings.HasPrefix(a.Type, "update.") {
		return true
	}
	writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "alert not found"})
	return false
}

// alertFor is the alert as this role may see it: an employee number needs custody.read.
func alertFor(s store.Session, a store.Alert) alertDTO {
	if !auth.Role(s.Role).Can(auth.CapCustodyRead) {
		a = a.WithoutEmployee()
	}
	return toAlertDTO(a)
}

// handleAcknowledgeAlert is the first write operation: open -> acknowledged, idempotent,
// and refused once resolved. The CSRF guard runs in front of it.
func handleAcknowledgeAlert(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	tenantID := s.TenantID
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "alert not found"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !s.InstanceAdmin {
		// Read first: an acknowledgement writes, and the server's own alerts are not theirs.
		a, err := opts.Alerts.GetAlert(ctx, tenantID, id)
		switch {
		case errors.Is(err, store.ErrAlertNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "alert not found"})
			return
		case err != nil:
			writeStoreError(w, "read alert", err)
			return
		case !mayReadAlert(w, s, a):
			return
		}
	}
	a, err := opts.Alerts.AcknowledgeAlert(ctx, tenantID, id, opts.Now(), store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrAlertNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "alert not found"})
		case errors.Is(err, store.ErrAlertResolved):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "alert is already resolved"})
		default:
			writeStoreError(w, "acknowledge alert", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, alertFor(s, a))
}
