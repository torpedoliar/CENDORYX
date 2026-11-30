package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerKioskProfileRoutes mounts GET /v1/kiosk-profiles?group_id= to power the live
// Kiosk Builder from existing group policy_version rows without a separate profile table.
func registerKioskProfileRoutes(mux *http.ServeMux, opts Options) {
	if opts.Devices == nil || opts.Auth == nil {
		return
	}
	if _, ok := opts.Devices.(store.KioskProfileReader); !ok {
		return
	}
	mux.Handle("GET /v1/kiosk-profiles", requireCap(opts, auth.CapDevicesRead, "role cannot read kiosk profiles", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleKioskProfiles(w, r, opts, s.TenantID)
	}))
}

func handleKioskProfiles(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	reader := opts.Devices.(store.KioskProfileReader)
	groupID := r.URL.Query().Get("group_id")
	if groupID != "" && !ids.IsUUID(groupID) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "group_id must be a UUID"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	profiles, err := reader.ListKioskProfiles(ctx, tenantID, groupID)
	if err != nil {
		if errors.Is(err, store.ErrGroupNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "group not found"})
			return
		}
		if errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "tenant scope is not configured correctly"})
			return
		}
		writeStoreError(w, "list kiosk profiles", err)
		return
	}
	if groupID != "" {
		writeJSON(w, http.StatusOK, profiles[0])
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Profiles []store.KioskProfile `json:"profiles"`
	}{Profiles: profiles})
}
