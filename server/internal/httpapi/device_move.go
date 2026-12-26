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

const maxMoveGroupBody = 4 << 10

type moveDeviceGroupRequest struct {
	GroupID string `json:"group_id"`
}

// registerDeviceMoveRoute mounts PATCH /v1/devices/{id}/group for moving an active
// device between groups within the same site.
func registerDeviceMoveRoute(mux *http.ServeMux, opts Options) {
	mover, ok := opts.Devices.(store.DeviceGroupMover)
	if !ok {
		return
	}
	mux.Handle("PATCH /v1/devices/{id}/group", requireWriteOrigin(requireCap(opts, auth.CapDevicesManage, "role cannot move devices", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		deviceID := r.PathValue("id")
		if !ids.IsUUID(deviceID) {
			deviceNotFound(w)
			return
		}
		var req moveDeviceGroupRequest
		dec := json.NewDecoder(io.LimitReader(r.Body, maxMoveGroupBody))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			invalid(w, "body must be JSON with group_id")
			return
		}
		if dec.More() {
			invalid(w, "body must be a single JSON object")
			return
		}
		if !ids.IsUUID(req.GroupID) {
			invalid(w, "group_id must be a UUID")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
		d, err := mover.MoveDeviceGroup(ctx, s.TenantID, deviceID, req.GroupID, actor, opts.Now())
		switch {
		case err == nil:
			if opts.Signals != nil {
				opts.Signals.Wake(s.TenantID, ids.Normalize(deviceID))
			}
			published, _ := publishedPolicyFor(ctx, opts.AgentPolicy, s.TenantID, d.GroupID)
			writeJSON(w, http.StatusOK, toDeviceDTO(d, published, viewFor(s.Role), opts.Now()))
		case errors.Is(err, store.ErrDeviceNotFound):
			deviceNotFound(w)
		case errors.Is(err, store.ErrGroupNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "group not found"})
		case errors.Is(err, store.ErrDeviceRetired):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "retired", Reason: "device is retired; enroll it again to move it"})
		case errors.Is(err, store.ErrCrossSiteMove):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "cross_site_move_unsupported", Reason: "cannot move device to a group in another site"})
		default:
			writeStoreError(w, "move device group", err)
		}
	}), opts))
}
