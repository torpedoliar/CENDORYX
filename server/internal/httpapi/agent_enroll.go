package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// enrollRequest accepts two shapes on purpose. The canonical one is flat; the nested
// {"device": {...}} shape is what the Android agent (stream D) already sends, and refusing
// it would have made the two halves of the product disagree. device_key is required in
// both; when the agent cannot produce one yet it may fall back to the hardware serial, which
// is the interim identity of ADR 0033.
type enrollRequest struct {
	DeviceKey    string      `json:"device_key"`
	Platform     string      `json:"platform"`
	SerialNumber string      `json:"serial_number"`
	Model        string      `json:"model"`
	Device       *agentFacts `json:"device"`
}

type agentFacts struct {
	DeviceKey      string `json:"device_key"`
	Platform       string `json:"platform"`
	SerialNumber   string `json:"serial_number"`
	Model          string `json:"model"`
	Manufacturer   string `json:"manufacturer"`
	AndroidSDKInt  int    `json:"android_sdk_int"`
	AndroidRelease string `json:"android_release"`
	AgentVersion   string `json:"agent_version"`
}

// normalise folds the nested shape into the canonical fields, preferring explicit ones.
func (r enrollRequest) normalise() enrollRequest {
	if r.Device == nil {
		return r
	}
	d := *r.Device
	if r.DeviceKey == "" {
		r.DeviceKey = d.DeviceKey
	}
	if r.Platform == "" {
		r.Platform = d.Platform
	}
	if r.SerialNumber == "" {
		r.SerialNumber = d.SerialNumber
	}
	if r.Model == "" {
		r.Model = d.Model
	}
	// The agent does not mint a device_key yet. Deriving it from the serial keeps it stable
	// across retries and opaque on the wire, and avoids the length/charset limits that a raw
	// hardware serial ("S123") would trip.
	if r.DeviceKey == "" && d.SerialNumber != "" {
		sum := sha256.Sum256([]byte(d.SerialNumber))
		r.DeviceKey = "sn-" + hex.EncodeToString(sum[:])
	}
	return r
}

type enrollResponse struct {
	DeviceID            string `json:"device_id"`
	TenantID            string `json:"tenant_id"`
	GroupID             string `json:"group_id"`
	Credential          string `json:"credential"`
	CredentialExpiresAt string `json:"credential_expires_at"`
	Rotated             bool   `json:"rotated"`
}

// handleAgentEnroll is the one unauthenticated product endpoint: the agent holds a one-time
// enrollment token, not a session. Every refusal answers 403 with the same body, so a
// caller cannot tell a wrong token from an expired, revoked or used-up one (ADR 0029); the
// detail stays in the server log.
func handleAgentEnroll(w http.ResponseWriter, r *http.Request, opts Options) {
	client := clientKey(r, opts)
	if opts.EnrollLimiter != nil {
		if ok, retry := opts.EnrollLimiter.Take(client); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())))
			writeJSON(w, http.StatusTooManyRequests, statusResponse{Status: "rate_limited", Reason: "too many enrollment attempts", RetryAfterSeconds: int(retry.Seconds())})
			return
		}
	}
	raw := bearerToken(r)
	if raw == "" {
		denyEnrollment(w, opts, "missing token", client)
		return
	}
	var req enrollRequest
	// Unknown fields are tolerated on purpose: the agent contract may only grow (ADR 0031),
	// and a future agent sending one extra field must not fail enrollment.
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
	if err := dec.Decode(&req); err != nil {
		denyEnrollment(w, opts, "malformed body", client)
		return
	}
	req = req.normalise()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := opts.Enrollment.EnrollDevice(ctx, raw, store.EnrollmentRequest{
		DeviceKey: req.DeviceKey, Platform: req.Platform, SerialNumber: req.SerialNumber, Model: req.Model,
	}, opts.Now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrDeviceAlreadyEnrolled):
			// The handset is enrolled through a different token: an operator must unenroll first.
			denyEnrollment(w, opts, "device already enrolled", client)
		case errors.Is(err, store.ErrDeviceKeyInvalid):
			denyEnrollment(w, opts, "invalid device_key", client)
		case errors.Is(err, store.ErrDeviceSerialConflict):
			denyEnrollment(w, opts, "serial already in use", client)
		case errors.Is(err, store.ErrEnrollmentNotFound), errors.Is(err, store.ErrEnrollmentExpired),
			errors.Is(err, store.ErrEnrollmentRevoked), errors.Is(err, store.ErrEnrollmentExhausted),
			errors.Is(err, store.ErrGroupNotFound):
			denyEnrollment(w, opts, "token rejected", client)
		default:
			slog.Error("enrollment failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "enrollment failed"})
		}
		return
	}
	writeJSON(w, http.StatusCreated, enrollResponse{
		DeviceID: out.DeviceID, TenantID: out.TenantID, GroupID: out.GroupID,
		Credential: out.Credential, CredentialExpiresAt: out.CredentialUntil.UTC().Format(time.RFC3339),
		Rotated: out.Rotated,
	})
}

// denyEnrollment keeps the response identical whatever the reason, and logs the real one.
func denyEnrollment(w http.ResponseWriter, opts Options, reason, client string) {
	slog.Info("enrollment refused", "reason", reason, "client", client)
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "enrollment was refused"})
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}
