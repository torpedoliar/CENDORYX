package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// maxPolicyBody bounds a draft save. Policies are a few kilobytes of settings; anything
// near this is a mistake or an attack, not a policy.
const maxPolicyBody = 64 << 10

type policyDTO struct {
	ID               string `json:"id"`
	GroupID          string `json:"group_id"`
	Name             string `json:"name"`
	Revision         int64  `json:"revision"`
	PublishedVersion *int   `json:"published_version,omitempty"`
	HasDraft         bool   `json:"has_draft"`
	CreatedAt        string `json:"created_at"`
	UpdatedAt        string `json:"updated_at"`
}

type policyVersionDTO struct {
	ID            string          `json:"id"`
	VersionNumber int             `json:"version_number"`
	State         string          `json:"state"`
	Rules         json.RawMessage `json:"rules"`
	PublishedAt   *string         `json:"published_at,omitempty"`
	CreatedAt     string          `json:"created_at"`
}

type policyDetailDTO struct {
	policyDTO
	Versions []policyVersionDTO `json:"versions"`
}

type listPoliciesResponse struct {
	Policies      []policyDTO `json:"policies"`
	NextPageToken string      `json:"next_page_token"`
}

// saveDraftRequest carries the revision the editor last read; a stale one is a 409.
type saveDraftRequest struct {
	Revision *int64          `json:"revision"`
	Rules    json.RawMessage `json:"rules"`
}

type publishRequest struct {
	Revision *int64 `json:"revision"`
}

type kioskPreflightRequest struct {
	Rules json.RawMessage `json:"rules"`
}

type kioskPreflightErrorResponse struct {
	Status    string                     `json:"status"`
	Reason    string                     `json:"reason"`
	Preflight store.KioskPreflightReport `json:"preflight"`
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func toPolicyDTO(p store.Policy) policyDTO {
	return policyDTO{ID: p.ID, GroupID: p.GroupID, Name: p.Name, Revision: p.Revision, PublishedVersion: p.PublishedVersion,
		HasDraft: p.HasDraft, CreatedAt: formatTime(p.CreatedAt), UpdatedAt: formatTime(p.UpdatedAt)}
}

func toPolicyDetailDTO(d store.PolicyDetail) policyDetailDTO {
	out := policyDetailDTO{policyDTO: toPolicyDTO(d.Policy), Versions: make([]policyVersionDTO, 0, len(d.Versions))}
	for _, v := range d.Versions {
		dto := policyVersionDTO{ID: v.ID, VersionNumber: v.VersionNumber, State: v.State, Rules: json.RawMessage(v.Rules), CreatedAt: formatTime(v.CreatedAt)}
		if len(dto.Rules) == 0 {
			dto.Rules = json.RawMessage("{}")
		}
		if v.PublishedAt != nil {
			s := formatTime(*v.PublishedAt)
			dto.PublishedAt = &s
		}
		out.Versions = append(out.Versions, dto)
	}
	return out
}

func registerPolicyRoutes(mux *http.ServeMux, opts Options) {
	if opts.Policies == nil || opts.Auth == nil {
		return
	}
	const readReason = "role cannot read devices"
	mux.Handle("GET /v1/policies", requireCap(opts, auth.CapDevicesRead, readReason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListPolicies(w, r, opts, s.TenantID)
	}))
	mux.Handle("GET /v1/policies/{id}", requireCap(opts, auth.CapDevicesRead, readReason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleGetPolicy(w, r, opts, s.TenantID)
	}))
	mux.Handle("PUT /v1/policies/{id}/draft", requireWriteOrigin(requireCap(opts, auth.CapPoliciesWrite, "role cannot edit policies", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleSaveDraft(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/policies/{id}/kiosk-preflight", requireWriteOrigin(requireCap(opts, auth.CapPoliciesWrite, "role cannot edit policies", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleKioskPreflight(w, r, opts, s)
	}), opts))
	mux.Handle("POST /v1/policies/{id}/publish", requireWriteOrigin(requireCap(opts, auth.CapPoliciesPublish, "role cannot publish policies", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handlePublishPolicy(w, r, opts, s)
	}), opts))
}

func handleListPolicies(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Policies.ListPolicies(ctx, tenantID, pageSize, q.Get("page_token"))
	if err != nil {
		writeStoreError(w, "list policies", err)
		return
	}
	out := listPoliciesResponse{Policies: make([]policyDTO, 0, len(page.Policies)), NextPageToken: page.NextToken}
	for _, p := range page.Policies {
		out.Policies = append(out.Policies, toPolicyDTO(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func handleGetPolicy(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writePolicyNotFound(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	d, err := opts.Policies.GetPolicy(ctx, tenantID, id)
	if err != nil {
		writePolicyError(w, "read policy", err)
		return
	}
	writeJSON(w, http.StatusOK, toPolicyDetailDTO(d))
}

func handleSaveDraft(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writePolicyNotFound(w)
		return
	}
	var req saveDraftRequest
	if !decodeBody(w, r, maxPolicyBody, &req, "body must be JSON with revision and rules") {
		return
	}
	if req.Revision == nil || *req.Revision < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "revision is required"})
		return
	}
	rules, ok := compactObject(req.Rules)
	if !ok {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "rules must be a JSON object"})
		return
	}
	// The rule schema is the contract the agent enforces against (ADR 0041): a rule the
	// agent cannot apply must never even reach a draft.
	if err := policyrules.Validate(rules); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "rules rejected: " + err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if !keepsPaidParts(ctx, w, opts, s.TenantID, id, rules) {
		return
	}
	d, err := opts.Policies.SaveDraft(ctx, s.TenantID, id, *req.Revision, rules, opts.Now(), sessionActor(s))
	if err != nil {
		writePolicyError(w, "save policy draft", err)
		return
	}
	writeJSON(w, http.StatusOK, toPolicyDetailDTO(d))
}

func handlePublishPolicy(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writePolicyNotFound(w)
		return
	}
	var req publishRequest
	if !decodeBody(w, r, 4<<10, &req, "body must be JSON with revision") {
		return
	}
	if req.Revision == nil || *req.Revision < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "revision is required"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if role, ok := auth.ParseRole(s.Role); !ok || !role.Can(auth.CapPoliciesPublish) || !role.Can(auth.CapDevicesCommand) {
		detail, err := opts.Policies.GetPolicy(ctx, s.TenantID, id)
		if err != nil {
			writePolicyError(w, "publish policy", err)
			return
		}
		for _, v := range detail.Versions {
			if v.State == "draft" && policyrules.HasKioskPrerequisites(v.Rules) {
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot publish policies with kiosk prerequisites"})
				return
			}
		}
	}
	if !keepsPaidParts(ctx, w, opts, s.TenantID, id, nil) {
		return
	}
	d, err := opts.Policies.PublishPolicy(ctx, s.TenantID, id, *req.Revision, opts.Now(), sessionActor(s))
	if err != nil {
		writePolicyError(w, "publish policy", err)
		return
	}
	writeJSON(w, http.StatusOK, toPolicyDetailDTO(d))
}

func handleKioskPreflight(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	id := r.PathValue("id")
	if !ids.IsUUID(id) {
		writePolicyNotFound(w)
		return
	}
	var req kioskPreflightRequest
	if !decodeBody(w, r, maxPolicyBody, &req, "body must be JSON with optional rules") {
		return
	}
	var rules []byte
	trimmed := bytes.TrimSpace(req.Rules)
	if len(trimmed) > 0 && string(trimmed) != "null" {
		compacted, ok := compactObject(req.Rules)
		if !ok {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "rules must be a JSON object"})
			return
		}
		if err := policyrules.Validate(compacted); err != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "rules rejected: " + err.Error()})
			return
		}
		rules = compacted
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	report, err := opts.Policies.PreflightKiosk(ctx, s.TenantID, id, rules, opts.Now())
	if err != nil {
		writePolicyError(w, "kiosk preflight", err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func sessionActor(s store.Session) store.AuditActor {
	return store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
}

// decodeBody reads one bounded JSON value and refuses unknown fields, so a typo in a field
// name is an error instead of a silently ignored setting.
func decodeBody(w http.ResponseWriter, r *http.Request, limit int64, v any, reason string) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
		return false
	}
	return true
}

// compactObject accepts only a JSON object (what the jsonb CHECK requires) and returns it
// compacted.
func compactObject(raw json.RawMessage) ([]byte, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, false
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

func writePolicyNotFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "policy not found"})
}

func writePolicyError(w http.ResponseWriter, op string, err error) {
	var rulesErr *store.PolicyRulesError
	var preflightErr *store.KioskPreflightError
	switch {
	case errors.Is(err, store.ErrPolicyNotFound):
		writePolicyNotFound(w)
	case errors.As(err, &rulesErr):
		// The draft cannot become an immutable version while its rules are invalid, so a
		// publish attempt names the rule to fix instead of a generic conflict.
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "rules rejected: " + rulesErr.Reason})
	case errors.As(err, &preflightErr):
		writeJSON(w, http.StatusUnprocessableEntity, kioskPreflightErrorResponse{
			Status:    "kiosk_preflight_failed",
			Reason:    preflightErr.Reason(),
			Preflight: preflightErr.Report,
		})
	case errors.Is(err, store.ErrPolicyRevisionConflict):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "policy changed since it was read; reload and retry"})
	case errors.Is(err, store.ErrPolicyNoDraft):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "policy has no draft to publish"})
	default:
		writeStoreError(w, op, err)
	}
}
