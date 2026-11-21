package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerDeviceRetireRoute mounts DELETE /v1/devices/{id} (migration 0038). DELETE retires:
// the row and its history stay, the device leaves the fleet and can enroll again with a new
// token. Only stores implementing DeviceRetirer get the route.
func registerDeviceRetireRoute(mux *http.ServeMux, opts Options) {
	retirer, ok := opts.Devices.(store.DeviceRetirer)
	if !ok {
		return
	}
	mux.Handle("DELETE /v1/devices/{id}", requireWriteOrigin(requireCap(opts, auth.CapDevicesRetire, "role cannot retire devices", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
		out, err := retirer.RetireDevice(ctx, s.TenantID, r.PathValue("id"), actor, opts.Now())
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, out)
		case errors.Is(err, store.ErrDeviceNotFound):
			deviceNotFound(w)
		case errors.Is(err, store.ErrDeviceRetired):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "retired", Reason: "device is already retired"})
		default:
			writeStoreError(w, "retire device", err)
		}
	}), opts))
}
