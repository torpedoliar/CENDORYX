package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// handleGetDevice returns the full, tenant-scoped read model for a single device.
func handleGetDevice(w http.ResponseWriter, r *http.Request, opts Options, tenantID string) {
	detail, ok := opts.Devices.(store.DeviceDetailReader)
	if !ok {
		writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "not_implemented", Reason: "single-device read is unavailable"})
		return
	}
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	d, err := detail.GetDevice(ctx, tenantID, id)
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device not found"})
			return
		}
		writeStoreError(w, "read device", err)
		return
	}
	dto := toDeviceDTO(d)
	writeJSON(w, http.StatusOK, dto)
}
