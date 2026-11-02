package httpapi

import (
	"context"
	"net/http"
	"time"
)

// commandSummaryDTO answers the dashboard's status strip without loading every command.
// Every status is always present (zero included), so the page never renders a missing key
// as an unknown state.
type commandSummaryDTO struct {
	Queued       int `json:"queued"`
	Sent         int `json:"sent"`
	Acknowledged int `json:"acknowledged"`
	Succeeded    int `json:"succeeded"`
	Failed       int `json:"failed"`
	Cancelled    int `json:"cancelled"`
	Expired      int `json:"expired"`
	Total        int `json:"total"`
}

// handleCommandSummary counts the session tenant's commands per status. The tenant comes
// from the session (requireCap), never from the request.
func handleCommandSummary(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	s, err := opts.Expiry.CommandSummary(ctx, tenantID)
	if err != nil {
		writeStoreError(w, "command summary", err)
		return
	}
	writeJSON(w, http.StatusOK, commandSummaryDTO{
		Queued: s.Queued, Sent: s.Sent, Acknowledged: s.Acknowledged,
		Succeeded: s.Succeeded, Failed: s.Failed, Cancelled: s.Cancelled,
		Expired: s.Expired, Total: s.Total,
	})
}
