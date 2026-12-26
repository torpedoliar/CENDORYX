package httpapi

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cendoryx/cendoryx/server/internal/ids"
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
	// Names of what still exists, read at request time (3-19).
	ActorName string              `json:"actor_name,omitempty"`
	Targets   []store.AuditTarget `json:"targets"`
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
	targets := e.Targets
	if targets == nil {
		targets = []store.AuditTarget{}
	}
	return auditEventDTO{
		ID:              e.ID,
		DeviceID:        e.DeviceID,
		ActorType:       e.ActorType,
		ActorIdentifier: e.ActorIdentifier,
		Action:          e.Action,
		Details:         details,
		OccurredAt:      e.OccurredAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		ActorName:       e.ActorName,
		Targets:         targets,
	}
}

// parseAuditFilter reads ?actor=&target=&from=&to= (times are RFC 3339; to is exclusive).
func parseAuditFilter(q url.Values) (store.AuditFilter, error) {
	f := store.AuditFilter{Actor: strings.TrimSpace(q.Get("actor")), Target: strings.TrimSpace(q.Get("target"))}
	if len(f.Actor) > 320 || !utf8.ValidString(f.Actor) || strings.ContainsRune(f.Actor, 0) {
		return f, errors.New("actor is not valid")
	}
	if f.Target != "" && !ids.IsUUID(f.Target) {
		return f, errors.New("target must be a UUID")
	}
	for name, dst := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if raw := q.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return f, errors.New(name + " must be an RFC 3339 time")
			}
			*dst = t
		}
	}
	return f, nil
}

// handleListAuditEvents pages the audit trail. The tenant always comes from the session.
func handleListAuditEvents(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	pageSize, err := parsePageSize(r.URL.Query().Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	filter, err := parseAuditFilter(r.URL.Query())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	page, err := opts.Audit.ListAuditEvents(r.Context(), tenantID, filter, pageSize, r.URL.Query().Get("page_token"))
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
