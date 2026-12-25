package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// handleListDeviceLocations mirrors a device's recorded location fixes (T10) for the
// dashboard's device detail. Read-only, tenant-scoped by the session, devices.read gated.
func handleListDeviceLocations(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	reader := opts.Devices.(store.DeviceLocationReader)
	deviceID := r.PathValue("id")
	limit := 200
	if raw := r.URL.Query().Get("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 && n <= 500 {
			limit = n
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	locations, err := reader.ListDeviceLocations(ctx, s.TenantID, deviceID, limit)
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) || errors.Is(err, store.ErrInvalidTenant) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device not found"})
			return
		}
		writeStoreError(w, "read device locations", err)
		return
	}
	out := locationsResponse{DeviceID: deviceID, Locations: locations}
	if locations == nil {
		out.Locations = []store.DeviceLocation{}
	}
	writeJSON(w, http.StatusOK, out)
}

type locationsResponse struct {
	DeviceID  string                 `json:"device_id"`
	Locations []store.DeviceLocation `json:"locations"`
}

// registerDeviceLocationsRoute wires the location history read when the store implements
// the optional reader (same registration discipline as the device detail read).
func registerDeviceLocationsRoute(mux *http.ServeMux, opts Options) {
	if _, ok := opts.Devices.(store.DeviceLocationReader); !ok {
		return
	}
	mux.Handle("GET /v1/devices/{id}/locations", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		if !requireEdition(opts, w, r, s, "location") {
			return
		}
		handleListDeviceLocations(w, r, opts, s)
	}))
}
