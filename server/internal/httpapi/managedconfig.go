package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/managedconfig"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func registerManagedConfigRoutes(mux *http.ServeMux, opts Options) {
	db, ok := opts.Policies.(interface {
		ReplaceManagedConfigSchemas(context.Context, string, string, []managedconfig.Schema) error
		ListManagedConfigSchemas(context.Context, string, string, string, string) ([]store.ManagedConfigSchema, string, error)
	})
	if !ok {
		return
	}
	if opts.Enrollment != nil {
		mux.Handle("POST /v1/agent/managed-config/schemas", requireDevice(opts, func(w http.ResponseWriter, r *http.Request, d store.EnrolledDevice) {
			if len(deviceCertDER(r)) == 0 {
				writeJSON(w, 401, statusResponse{Status: "unauthenticated", Reason: "client certificate required"})
				return
			}
			var body struct {
				Schemas []managedconfig.Schema `json:"schemas"`
			}
			if !decodeBody(w, r, managedconfig.MaxBody, &body, "invalid schema snapshot") {
				return
			}
			if err := managedconfig.ValidateSnapshot(body.Schemas); err != nil {
				writeJSON(w, 400, statusResponse{Status: "invalid_request", Reason: err.Error()})
				return
			}
			if err := db.ReplaceManagedConfigSchemas(r.Context(), d.TenantID, d.DeviceID, body.Schemas); err != nil {
				if errors.Is(err, store.ErrDeviceNotFound) {
					writeJSON(w, 404, statusResponse{Status: "not_found", Reason: "device not found"})
					return
				}
				writeStoreError(w, "save managed config schemas", err)
				return
			}
			w.WriteHeader(204)
		}))
	}
	if opts.Auth != nil {
		mux.Handle("GET /v1/policies/{id}/managed-config/schemas", requireCap(opts, auth.CapPoliciesWrite, "role cannot edit policies", func(w http.ResponseWriter, r *http.Request, s store.Session) {
			q := r.URL.Query()
			schemas, next, err := db.ListManagedConfigSchemas(r.Context(), s.TenantID, r.PathValue("id"), q.Get("device_id"), q.Get("page_token"))
			if err != nil {
				writePolicyError(w, "list managed config schemas", err)
				return
			}
			writeJSON(w, 200, map[string]any{"schemas": schemas, "next_page_token": next})
		}))
	}
}
