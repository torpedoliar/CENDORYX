package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// requireDevice authenticates the agent by its device credential, never by a cookie. Every
// failure is the same 401 so a caller cannot tell an unknown credential from a revoked one.
func requireDevice(opts Options, next func(http.ResponseWriter, *http.Request, store.EnrolledDevice)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := bearerToken(r)
		if raw == "" {
			writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "device credential required"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		dev, err := opts.Enrollment.AuthenticateDevice(ctx, raw, opts.Now())
		if err != nil {
			if !errors.Is(err, store.ErrDeviceUnauthenticated) {
				slog.Error("device authentication failed", "error", err)
			}
			writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "device credential required"})
			return
		}
		next(w, r, dev)
	})
}

type heartbeatRequest struct {
	BatteryPercent    *int   `json:"battery_percent"`
	StorageFreeBytes  *int64 `json:"storage_free_bytes"`
	AgentVersion      string `json:"agent_version"`
	PolicyVersionSeen *int64 `json:"policy_version_seen"`
}

func handleAgentHeartbeat(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req heartbeatRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	if err := dec.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed body"})
		return
	}
	if req.BatteryPercent != nil && (*req.BatteryPercent < 0 || *req.BatteryPercent > 100) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "battery_percent must be 0..100"})
		return
	}
	if req.StorageFreeBytes != nil && *req.StorageFreeBytes < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "storage_free_bytes must not be negative"})
		return
	}
	if req.PolicyVersionSeen != nil && *req.PolicyVersionSeen < 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "policy_version_seen must not be negative"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	err := opts.Agent.RecordHeartbeat(ctx, dev.TenantID, dev.DeviceID, store.Heartbeat{
		BatteryPercent: req.BatteryPercent, StorageFreeBytes: req.StorageFreeBytes, AgentVersion: req.AgentVersion,
		PolicyVersionSeen: uint64Ptr(req.PolicyVersionSeen),
	}, opts.Now())
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device is no longer enrolled"})
			return
		}
		slog.Error("record heartbeat failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "heartbeat failed"})
		return
	}
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}

type agentCommandDTO struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload"`
	CreatedAt string         `json:"created_at"`
	ExpiresAt string         `json:"expires_at"`
}

type claimCommandsResponse struct {
	Commands []agentCommandDTO `json:"commands"`
}

func toAgentCommandDTO(c store.AgentCommand) agentCommandDTO {
	payload := c.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	return agentCommandDTO{ID: c.ID, Type: c.Type, Payload: payload,
		CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: c.ExpiresAt.UTC().Format(time.RFC3339)}
}

// handleClaimCommands hands over queued work and marks it sent, so a second poll does not
// deliver it again while the agent is executing it.
func handleClaimCommands(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "limit must be a positive integer"})
			return
		}
		if n > 50 {
			n = 50
		}
		limit = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	cmds, err := opts.Agent.ClaimCommands(ctx, dev.TenantID, dev.DeviceID, limit, opts.Now())
	if err != nil {
		slog.Error("claim commands failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not fetch commands"})
		return
	}
	out := claimCommandsResponse{Commands: make([]agentCommandDTO, 0, len(cmds))}
	for _, c := range cmds {
		out.Commands = append(out.Commands, toAgentCommandDTO(c))
	}
	writeJSON(w, http.StatusOK, out)
}

type ackRequest struct {
	Result string `json:"result"`
	Reason string `json:"reason"`
}

// handleAckCommand records what the device says happened. Only a command this device was
// handed can be acknowledged, and only once.
func handleAckCommand(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	var req ackRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 4<<10))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "malformed body"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	c, err := opts.Agent.AcknowledgeCommand(ctx, dev.TenantID, dev.DeviceID, r.PathValue("id"), req.Result, req.Reason, opts.Now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrCommandResult):
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "result must be succeeded or failed"})
		case errors.Is(err, store.ErrCommandNotFound):
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "command not found for this device"})
		default:
			slog.Error("acknowledge command failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not record the result"})
		}
		return
	}
	writeJSON(w, http.StatusOK, toAgentCommandDTO(c))
}

func uint64Ptr(v *int64) *uint64 {
	if v == nil {
		return nil
	}
	n := uint64(*v)
	return &n
}
