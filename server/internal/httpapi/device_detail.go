package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// handleGetDevice returns the full, tenant-scoped read model for a single device. The
// operator identity (current_shift) is redacted unless the session's role holds
// custody.read; every role still learns holder_present (ADR 0047).
func handleGetDevice(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	detail, ok := opts.Devices.(store.DeviceDetailReader)
	if !ok {
		writeJSON(w, http.StatusNotImplemented, statusResponse{Status: "not_implemented", Reason: "single-device read is unavailable"})
		return
	}
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	d, err := detail.GetDevice(ctx, s.TenantID, id)
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device not found"})
			return
		}
		writeStoreError(w, "read device", err)
		return
	}
	dto := toDeviceDTO(d, auth.Role(s.Role).Can(auth.CapCustodyRead))
	writeJSON(w, http.StatusOK, dto)
}
