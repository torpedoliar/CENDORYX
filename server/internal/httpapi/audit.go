package httpapi

import (
	"net/http"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// auditEventDTO is one row of the trail as the dashboard reads it.
type auditEventDTO struct {
	ID              string         `json:"id"`
	DeviceID        *string        `json:"device_id,omitempty"`
	ActorType       string         `json:"actor_type"`
	ActorIdentifier string         `json:"actor_identifier"`
	Action          string         `json:"action"`
	Details         map[string]any `json:"details"`
	OccurredAt      string         `json:"occurred_at"`
}

type listAuditResponse struct {
	Events        []auditEventDTO `json:"events"`
	NextPageToken string          `json:"next_page_token"`
}

func toAuditEventDTO(e store.AuditEvent) auditEventDTO {
	details := e.Details
	if details == nil {
		details = map[string]any{}
	}
	return auditEventDTO{
		ID:              e.ID,
		DeviceID:        e.DeviceID,
		ActorType:       e.ActorType,
		ActorIdentifier: e.ActorIdentifier,
		Action:          e.Action,
		Details:         details,
		OccurredAt:      e.OccurredAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
}

// handleListAuditEvents pages the audit trail. The tenant always comes from the session.
func handleListAuditEvents(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	pageSize, err := parsePageSize(r.URL.Query().Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	page, err := opts.Audit.ListAuditEvents(r.Context(), tenantID, pageSize, r.URL.Query().Get("page_token"))
	if err != nil {
		writeStoreError(w, "list audit events", err)
		return
	}
	out := listAuditResponse{Events: make([]auditEventDTO, 0, len(page.Events)), NextPageToken: page.NextToken}
	for _, e := range page.Events {
		out.Events = append(out.Events, toAuditEventDTO(e))
	}
	writeJSON(w, http.StatusOK, out)
}

// canReadAudit fails closed like the other capability checks.
func canReadAudit(w http.ResponseWriter, s store.Session) bool {
	if auth.Role(s.Role).Can(auth.CapAuditRead) {
		return true
	}
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "this role cannot read the audit log"})
	return false
}
