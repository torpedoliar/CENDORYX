package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// handleGetDevice returns the full, tenant-scoped read model for a single device. The
// operator identity (current_shift) is redacted unless the session's role holds
// custody.read; every role still learns holder_present (ADR 0047).
func handleGetDevice(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	// The route is only registered for stores implementing DeviceDetailReader, so the
	// narrowing assertion would be dead code here.
	detail := opts.Devices.(store.DeviceDetailReader)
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
	published, _ := publishedPolicyFor(ctx, opts.AgentPolicy, s.TenantID, d.GroupID)
	dto := toDeviceDTO(d, published, viewFor(s.Role), opts.Now())
	writeJSON(w, http.StatusOK, dto)
}
