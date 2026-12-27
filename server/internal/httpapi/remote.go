package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/remote"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type startRemoteSessionRequest struct {
	MaxIdleSeconds int `json:"max_idle_seconds"`
}

type startRemoteSessionResponse struct {
	SessionID      string `json:"session_id"`
	CommandID      string `json:"command_id"`
	WSPath         string `json:"ws_path"`
	StopPath       string `json:"stop_path"`
	MaxIdleSeconds int    `json:"max_idle_seconds"`
}

func registerRemoteRoutes(mux *http.ServeMux, opts Options) {
	if opts.Remote == nil || opts.RemoteHub == nil {
		return
	}
	if opts.Auth != nil {
		const reason = "role cannot control remote sessions"
		mux.Handle("POST /v1/devices/{id}/remote-sessions", requireWriteOrigin(requireCap(opts, auth.CapRemoteControl, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleStartRemoteSession(w, r, opts, s)
		}), opts))
		mux.Handle("POST /v1/devices/{id}/remote-sessions/{sid}/stop", requireWriteOrigin(requireCap(opts, auth.CapRemoteControl, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleStopRemoteSession(w, r, opts, s)
		}), opts))
		mux.Handle("GET /v1/devices/{id}/remote-sessions/{sid}/ws", requireCap(opts, auth.CapRemoteControl, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			handleViewerRemoteWS(w, r, opts, s)
		}))
	}
	if opts.Enrollment != nil {
		mux.Handle("GET /v1/agent/remote-sessions/{sid}/ws", requireDevice(opts, func(w http.ResponseWriter, r *http.Request, dev store.EnrolledDevice) {
			handleAgentRemoteWS(w, r, opts, dev)
		}))
	}
}

func handleStartRemoteSession(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if !editionGate(opts, w, r, s, "remote_view") {
		return
	}
	deviceID := r.PathValue("id")
	if !ids.IsUUID(deviceID) {
		deviceNotFound(w)
		return
	}
	dn := ids.Normalize(deviceID)
	var req startRemoteSessionRequest
	if r.Body != nil {
		dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
		if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			invalid(w, "body must be valid JSON")
			return
		}
	}
	if req.MaxIdleSeconds == 0 {
		req.MaxIdleSeconds = store.DefaultRemoteIdleSeconds
	}
	if opts.RemoteHub.HasDevice(dn) {
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: store.ErrRemoteSessionConflict.Error()})
		return
	}

	actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
	sess, cmd, err := opts.Remote.CreateRemoteSession(r.Context(), s.TenantID, dn, req.MaxIdleSeconds, actor, opts.Now())
	if err != nil {
		var ve *store.CommandValidationError
		switch {
		case errors.As(err, &ve):
			invalid(w, ve.Reason)
		case errors.Is(err, store.ErrDeviceNotFound):
			deviceNotFound(w)
		case errors.Is(err, store.ErrDeviceRetired):
			writeJSON(w, http.StatusConflict, statusResponse{Status: "retired", Reason: "device is retired"})
		default:
			writeStoreError(w, "start remote session", err)
		}
		return
	}
	if err := opts.RemoteHub.Reserve(s.TenantID, dn, sess.ID, req.MaxIdleSeconds); err != nil {
		_, _ = opts.Remote.FinishRemoteSession(r.Context(), s.TenantID, sess.ID, "conflict_race", actor, opts.Now())
		writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: err.Error()})
		return
	}

	basePath := "/v1/devices/" + dn + "/remote-sessions/" + sess.ID
	writeJSON(w, http.StatusCreated, startRemoteSessionResponse{
		SessionID:      sess.ID,
		CommandID:      cmd.ID,
		WSPath:         basePath + "/ws",
		StopPath:       basePath + "/stop",
		MaxIdleSeconds: req.MaxIdleSeconds,
	})
}

func handleStopRemoteSession(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	deviceID, sid := r.PathValue("id"), r.PathValue("sid")
	if !ids.IsUUID(deviceID) || !ids.IsUUID(sid) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session not found"})
		return
	}
	dn, sn := ids.Normalize(deviceID), ids.Normalize(sid)
	sess, err := opts.Remote.GetRemoteSession(r.Context(), s.TenantID, sn)
	if err != nil || sess.DeviceID != dn {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session not found"})
		return
	}
	// Finish before stopping the relay: its callback would otherwise record a system actor.
	actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
	_, _ = opts.Remote.FinishRemoteSession(r.Context(), s.TenantID, sn, "admin_stop", actor, opts.Now())
	opts.RemoteHub.Stop(sn, "admin_stop")
	writeJSON(w, http.StatusOK, statusResponse{Status: "ended"})
}

func handleViewerRemoteWS(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	if !editionGate(opts, w, r, s, "remote_view") {
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		allow, _ := opts.corsFor(origin)
		if !allow {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "origin is not allowed"})
				return
			}
		}
	}
	deviceID, sid := r.PathValue("id"), r.PathValue("sid")
	if !ids.IsUUID(deviceID) || !ids.IsUUID(sid) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session not found"})
		return
	}
	dn, sn := ids.Normalize(deviceID), ids.Normalize(sid)
	sess, err := opts.Remote.GetRemoteSession(r.Context(), s.TenantID, sn)
	if err != nil || sess.DeviceID != dn || sess.Status == store.RemoteStatusEnded {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session is closed or unknown"})
		return
	}
	if err := opts.RemoteHub.CanAttachViewer(s.TenantID, dn, sn); err != nil {
		if errors.Is(err, remote.ErrViewerAlreadyAttached) {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: err.Error()})
			return
		}
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session is not open"})
		return
	}
	c, err := remote.AcceptWS(w, r)
	if err != nil {
		invalid(w, err.Error())
		return
	}
	// Revalidate the viewer's principal inside the relay: a hijacked WebSocket never runs
	// middleware again, so a revoked session or a dropped role must be able to end the
	// stream. The lookup uses the same cookie token the upgrade presented.
	cookie, _ := r.Cookie(SessionCookie)
	authorize := func(ctx context.Context) error {
		if cookie == nil || cookie.Value == "" {
			return store.ErrSessionInvalid
		}
		cur, err := opts.Auth.LookupSession(ctx, auth.HashToken(cookie.Value))
		if err != nil {
			return err
		}
		if cur.AdminID != s.AdminID || cur.TenantID != s.TenantID || !auth.Role(cur.Role).Can(auth.CapRemoteControl) {
			return store.ErrSessionInvalid
		}
		return nil
	}
	// The dashboard's Stop closes this socket, often before its POST /stop arrives.
	left := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		actor := store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}
		_, _ = opts.Remote.FinishRemoteSession(ctx, s.TenantID, sn, "viewer_closed", actor, opts.Now())
	}
	if err := opts.RemoteHub.AttachViewer(s.TenantID, dn, sn, c, authorize, left); err != nil {
		_ = c.Close(remote.ClosePolicy, err.Error())
	}
}

func handleAgentRemoteWS(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	sid := r.PathValue("sid")
	if !ids.IsUUID(sid) {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session not found"})
		return
	}
	sn := ids.Normalize(sid)
	sess, err := opts.Remote.GetRemoteSession(r.Context(), dev.TenantID, sn)
	if err != nil || sess.DeviceID != dev.DeviceID || sess.Status == store.RemoteStatusEnded {
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session is closed or unknown"})
		return
	}
	if err := opts.RemoteHub.CanAttachAgent(dev.TenantID, dev.DeviceID, sn); err != nil {
		if errors.Is(err, remote.ErrAgentAlreadyAttached) {
			writeJSON(w, http.StatusConflict, statusResponse{Status: "conflict", Reason: err.Error()})
			return
		}
		writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "remote session is not open"})
		return
	}
	c, err := remote.AcceptWS(w, r)
	if err != nil {
		invalid(w, err.Error())
		return
	}
	_ = opts.Remote.MarkRemoteSessionActive(r.Context(), dev.TenantID, sn, "", opts.Now())
	releaseAgentSlot(r) // the relay lasts as long as the session
	if err := opts.RemoteHub.AttachAgent(dev.TenantID, dev.DeviceID, sn, c); err != nil {
		_ = c.Close(remote.ClosePolicy, err.Error())
	}
}
