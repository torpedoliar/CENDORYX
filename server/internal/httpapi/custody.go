package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerCustodyRoutes mounts the live custody-history read. It is read-only and runs
// behind the session guard plus a capability of its own (custody.read, owner/admin/
// operator-manager): custody exposes operator employee ids and names, so it is not gated
// on the broader devices.read that viewers and helpdesk hold. RLS still pins the tenant.
func registerCustodyRoutes(mux *http.ServeMux, opts Options) {
	if opts.Devices == nil || opts.Auth == nil {
		return
	}
	if _, ok := opts.Devices.(store.CustodyReader); !ok {
		return
	}
	mux.Handle("GET /v1/custody/sessions", requireCap(opts, auth.CapCustodyRead, "role cannot read custody history", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		if !requireEdition(opts, w, r, s, "shift_mode") {
			return
		}
		handleListCustodySessions(w, r, opts, s.TenantID)
	}))
}

type custodySessionDTO struct {
	ID           string  `json:"id"`
	DeviceID     string  `json:"device_id"`
	DeviceName   string  `json:"device_name"`
	SiteID       string  `json:"site_id"`
	SiteTimeZone string  `json:"site_time_zone"`
	EmployeeID   string  `json:"employee_id"`
	OperatorName string  `json:"operator_name"`
	StartedAt    string  `json:"started_at"`
	EndedAt      *string `json:"ended_at"`
	CloseReason  *string `json:"close_reason"`
	Active       bool    `json:"active"`
}

type custodySessionsResponse struct {
	Sessions      []custodySessionDTO `json:"sessions"`
	NextPageToken string              `json:"next_page_token"`
}

// handleListCustodySessions returns newest-first custody history. Filters:
// device_id (UUID), employee_id (1..64 chars, no surrounding blanks), active. Only
// active=true narrows the list to open sessions; active=false and an absent active are
// both "no active filter", matching the other boolean filters in this API.
func handleListCustodySessions(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	// The route is only registered for stores implementing CustodyReader, so the
	// narrowing assertion would be dead code here.
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_size is not valid"})
		return
	}
	filter := store.CustodyFilter{}
	if v := q.Get("device_id"); v != "" {
		if !ids.IsUUID(v) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "device_id must be a UUID"})
			return
		}
		filter.DeviceID = v
	}
	if v := q.Get("employee_id"); v != "" {
		if len(v) > 64 || strings.TrimSpace(v) != v {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "employee_id must be 1..64 characters without surrounding blanks"})
			return
		}
		filter.EmployeeID = v
	}
	if v := q.Get("active"); v != "" {
		active, err := strconv.ParseBool(v)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "active must be true or false"})
			return
		}
		filter.ActiveOnly = active
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Devices.(store.CustodyReader).ListShiftSessions(ctx, tenantID, filter, pageSize, q.Get("page_token"))
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidToken):
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
		case errors.Is(err, store.ErrInvalidFilter):
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "filter is malformed"})
		default:
			writeStoreError(w, "list custody sessions", err)
		}
		return
	}
	resp := custodySessionsResponse{
		Sessions:      make([]custodySessionDTO, 0, len(page.Sessions)),
		NextPageToken: page.NextToken,
	}
	for _, s := range page.Sessions {
		dto := custodySessionDTO{
			ID:           s.ID,
			DeviceID:     s.DeviceID,
			DeviceName:   s.DeviceName,
			SiteID:       s.SiteID,
			SiteTimeZone: s.SiteTimeZone,
			EmployeeID:   s.OperatorEmployeeID,
			OperatorName: s.OperatorName,
			StartedAt:    s.StartedAt.UTC().Format(time.RFC3339),
			CloseReason:  s.CloseReason,
			Active:       s.EndedAt == nil,
		}
		if s.EndedAt != nil {
			ended := s.EndedAt.UTC().Format(time.RFC3339)
			dto.EndedAt = &ended
		}
		resp.Sessions = append(resp.Sessions, dto)
	}
	writeJSON(w, http.StatusOK, resp)
}
