package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerOperatorsRoutes mounts the operator CRUD (wave task 16A). All five verbs sit
// behind people.manage (owner/admin/operator-manager): operators are the people named in
// custody records, so managing them is a people decision, not a device one. Writes also
// pass the origin guard (ADR 0024) and every write records an audit row in the same
// transaction. The tenant always comes from the session; pin_verifier never appears in a
// request or a response.
func registerOperatorsRoutes(mux *http.ServeMux, opts Options) {
	if opts.Devices == nil || opts.Auth == nil {
		return
	}
	if _, ok := opts.Devices.(store.OperatorStore); !ok {
		return
	}
	const reason = "role cannot manage operators"
	mux.Handle("GET /v1/operators", requireCap(opts, auth.CapPeopleManage, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListOperators(w, r, opts, s)
	}))
	mux.Handle("POST /v1/operators", requireWriteOrigin(requireCap(opts, auth.CapPeopleManage, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleCreateOperator(w, r, opts, s)
	}), opts))
	mux.Handle("PATCH /v1/operators/{id}", requireWriteOrigin(requireCap(opts, auth.CapPeopleManage, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleUpdateOperator(w, r, opts, s)
	}), opts))
	mux.Handle("DELETE /v1/operators/{id}", requireWriteOrigin(requireCap(opts, auth.CapPeopleManage, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleDeleteOperator(w, r, opts, s)
	}), opts))
}

type operatorDTO struct {
	ID                string  `json:"id"`
	TenantID          string  `json:"tenant_id"`
	SiteID            string  `json:"site_id"`
	EmployeeID        string  `json:"employee_id"`
	Name              string  `json:"name"`
	Department        *string `json:"department,omitempty"`
	PreferredLanguage *string `json:"preferred_language,omitempty"`
	Active            bool    `json:"active"`
	CreatedAt         string  `json:"created_at"`
}

func toOperatorDTO(o store.Operator) operatorDTO {
	return operatorDTO{
		ID: o.ID, TenantID: o.TenantID, SiteID: o.SiteID, EmployeeID: o.EmployeeID,
		Name: o.Name, Department: o.Department, PreferredLanguage: o.PreferredLanguage,
		Active: o.Active, CreatedAt: o.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func handleListOperators(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	// The route is only registered for OperatorStore (which embeds OperatorReader); the
	// narrowing assertion cannot fail here.
	store_ := opts.Devices.(store.OperatorReader)
	pageSize, err := parsePageSize(r.URL.Query().Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := store_.ListOperators(ctx, s.TenantID, r.URL.Query().Get("site_id"), pageSize, r.URL.Query().Get("page_token"))
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	out := struct {
		Operators     []operatorDTO `json:"operators"`
		NextPageToken string        `json:"next_page_token"`
	}{Operators: make([]operatorDTO, 0, len(page.Operators)), NextPageToken: page.NextToken}
	for _, o := range page.Operators {
		out.Operators = append(out.Operators, toOperatorDTO(o))
	}
	writeJSON(w, http.StatusOK, out)
}

// operatorInput is the create body; employee_id and name are required, everything else is
// optional. pin_verifier is not accepted: PINs are set out of band (ADR 0009), and the API
// must never grow a path that carries one.
type operatorInput struct {
	SiteID            string `json:"site_id"`
	EmployeeID        string `json:"employee_id"`
	Name              string `json:"name"`
	Department        string `json:"department"`
	PreferredLanguage string `json:"preferred_language"`
	Active            *bool  `json:"active"`
}

func handleCreateOperator(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	// Shift Mode is a Professional+ feature (editions.md); the gate only binds when a
	// license is actually configured — dev mode stays open, honestly labelled.
	if !editionGate(opts, w, r, s, "shift_mode") {
		return
	}

	store_ := opts.Devices.(store.OperatorStore)
	var in operatorInput
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be a known operator object"})
		return
	}
	op, why := buildOperator(in)
	if why != "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: why})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	created, err := store_.CreateOperator(ctx, s.TenantID, op, sessionActor(s), opts.Now())
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toOperatorDTO(created))
}

func handleUpdateOperator(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	// Shift Mode is a Professional+ feature (editions.md); the gate only binds when a
	// license is actually configured — dev mode stays open, honestly labelled.
	if !editionGate(opts, w, r, s, "shift_mode") {
		return
	}

	store_ := opts.Devices.(store.OperatorStore)
	var in struct {
		Name              *string `json:"name"`
		Department        *string `json:"department"`
		PreferredLanguage *string `json:"preferred_language"`
		Active            *bool   `json:"active"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be a known operator patch"})
		return
	}
	patch := store.OperatorPatch{Department: in.Department, PreferredLanguage: in.PreferredLanguage, Active: in.Active}
	if in.Name != nil {
		name := store.NormalizeOperatorInput(*in.Name, 128)
		if name == nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "name must be 1..128 characters"})
			return
		}
		patch.Name = name
	}
	if in.PreferredLanguage != nil {
		lang := store.NormalizeOperatorInput(*in.PreferredLanguage, 16)
		patch.PreferredLanguage = lang
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	updated, err := store_.UpdateOperator(ctx, s.TenantID, r.PathValue("id"), patch, sessionActor(s), opts.Now())
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toOperatorDTO(updated))
}

func handleDeleteOperator(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	// Shift Mode is a Professional+ feature (editions.md); the gate only binds when a
	// license is actually configured — dev mode stays open, honestly labelled.
	if !editionGate(opts, w, r, s, "shift_mode") {
		return
	}

	store_ := opts.Devices.(store.OperatorStore)
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := store_.DeleteOperator(ctx, s.TenantID, r.PathValue("id"), sessionActor(s), opts.Now()); err != nil {
		writeOperatorError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

func buildOperator(in operatorInput) (store.Operator, string) {
	if !ids.IsUUID(in.SiteID) {
		return store.Operator{}, "site_id must be a UUID"
	}
	employee := store.NormalizeOperatorInput(in.EmployeeID, 64)
	if employee == nil {
		return store.Operator{}, "employee_id must be 1..64 characters"
	}
	name := store.NormalizeOperatorInput(in.Name, 128)
	if name == nil {
		return store.Operator{}, "name must be 1..128 characters"
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	return store.Operator{
		SiteID: in.SiteID, EmployeeID: *employee, Name: *name,
		Department:        store.NormalizeOperatorInput(in.Department, 64),
		PreferredLanguage: store.NormalizeOperatorInput(in.PreferredLanguage, 16),
		Active:            active,
	}, ""
}

func writeOperatorError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrOperatorExists):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "an operator with this employee id already exists"})
	case errors.Is(err, store.ErrOperatorNotFound):
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "operator not found"})
	case errors.Is(err, store.ErrOperatorInUse):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: "the operator has custody history and cannot be deleted"})
	case errors.Is(err, store.ErrInvalidToken):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
	case errors.Is(err, store.ErrInvalidFilter):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "filter is malformed"})
	case errors.Is(err, store.ErrInvalidTenant):
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "tenant scope is not configured correctly"})
	default:
		writeStoreError(w, "operator write", err)
	}
}
