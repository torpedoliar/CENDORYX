package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerPolicyExpiryRoutes mounts the two endpoints ADR 0036 adds: the agent's read-only
// policy fetch and the dashboard's command-status summary. It is called once from
// registerAgentRoutes so the shared routes.go only gains one line; both routes stay behind
// their own credential (device credential / session) and are absent when their store is.
func registerPolicyExpiryRoutes(mux *http.ServeMux, opts Options) {
	if opts.AgentPolicy != nil && opts.Enrollment != nil {
		mux.Handle("GET /v1/agent/policy", requireDeviceOrReleasing(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
			handleAgentPolicy(w, req, opts, dev)
		}))
	}
	if opts.Expiry != nil && opts.Auth != nil {
		mux.Handle("GET /v1/commands/summary", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, req *http.Request, s store.Session) {
			handleCommandSummary(w, req, opts, s.TenantID)
		}))
	}
}

// agentPolicyDTO is the whole published policy, verbatim. Rules stay a JSON object rather
// than a string: the agent should not have to double-decode its own configuration.
type agentPolicyDTO struct {
	PolicyID           string                            `json:"policy_id"`
	Version            int                               `json:"version"`
	PublishedAt        string                            `json:"published_at"`
	Rules              json.RawMessage                   `json:"rules"`
	KioskPrerequisites []store.KioskPrerequisiteHydrated `json:"kiosk_prerequisites,omitempty"`
}

// emptyAgentPolicy is "no restrictions": the agent reverts every category it had applied.
func emptyAgentPolicy(now time.Time) agentPolicyDTO {
	return agentPolicyDTO{
		PolicyID:    "00000000-0000-0000-0000-000000000000",
		Version:     store.NoPolicyVersion,
		PublishedAt: now.UTC().Format(time.RFC3339),
		Rules:       json.RawMessage("{}"),
	}
}

// handleAgentPolicy answers the agent with the policy that applies to its own group. The
// tenant and the group come from the authenticated device row; a query parameter or body
// naming a tenant is simply never read. A group with no published policy answers an empty
// policy so the agent lifts what an earlier group applied (ADR 0067); a 204 would keep it.
func handleAgentPolicy(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if dev.Releasing {
		writeJSON(w, http.StatusOK, emptyAgentPolicy(opts.Now()))
		return
	}
	pol, err := opts.AgentPolicy.PublishedPolicyForGroup(ctx, dev.TenantID, dev.GroupID)
	if err != nil {
		if errors.Is(err, store.ErrNoPublishedPolicy) {
			writeJSON(w, http.StatusOK, emptyAgentPolicy(opts.Now()))
			return
		}
		slog.Error("read the device's policy failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not read the policy"})
		return
	}
	rules := json.RawMessage(pol.Rules)
	if len(rules) == 0 {
		rules = json.RawMessage("{}")
	}
	writeJSON(w, http.StatusOK, agentPolicyDTO{
		PolicyID:           pol.PolicyID,
		Version:            pol.Version,
		PublishedAt:        pol.PublishedAt.UTC().Format(time.RFC3339),
		Rules:              rules,
		KioskPrerequisites: pol.KioskPrerequisites,
	})
}
