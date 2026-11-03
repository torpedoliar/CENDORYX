package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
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
	// CSRDER is an optional base64 PKCS#10 request; when present the server issues a
	// short-lived mTLS client certificate for the device's key (ADR 0032 §3).
	CSRDER string `json:"csr_der"`
	// KeySecurityLevel is the platform-reported key level; recorded as a client claim.
	KeySecurityLevel string `json:"key_security_level"`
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
	// CSRDER travels inside the nested device object as the Android agent sends it; it is
	// folded into the canonical top-level field below.
	CSRDER           string `json:"csr_der"`
	KeySecurityLevel string `json:"key_security_level"`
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
	if r.CSRDER == "" {
		r.CSRDER = d.CSRDER
	}
	if r.KeySecurityLevel == "" {
		r.KeySecurityLevel = d.KeySecurityLevel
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
	// Certificate is the issued mTLS client certificate (PEM) when the enrollment carried
	// a CSR. Once present, the bearer Credential above is already revoked (one live
	// credential per device), so the agent must pin its identity on the certificate.
	Certificate          string `json:"certificate,omitempty"`
	CertificateExpiresAt string `json:"certificate_expires_at,omitempty"`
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
	resp := enrollResponse{
		DeviceID: out.DeviceID, TenantID: out.TenantID, GroupID: out.GroupID,
		Credential: out.Credential, CredentialExpiresAt: out.CredentialUntil.UTC().Format(time.RFC3339),
		Rotated: out.Rotated,
	}
	if req.CSRDER != "" && opts.DeviceIssuer != nil {
		// ADR 0032 §3: bootstrap-certificate flow. The bearer was just issued by EnrollDevice;
		// IssueDeviceCertificate revokes it and makes the certificate the one live credential.
		csrDER, err := base64.StdEncoding.DecodeString(req.CSRDER)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "csr_der must be base64"})
			return
		}
		issued, err := opts.DeviceIssuer.IssueClientCert(csrDER, out.DeviceID, opts.Now())
		if err != nil {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "invalid csr"})
			return
		}
		if err := opts.Enrollment.IssueDeviceCertificate(ctx, out.TenantID, out.DeviceID, store.DeviceCertificate{
			CertDER: issued.CertDER, SerialHex: issued.SerialHex, NotBefore: issued.NotBefore, NotAfter: issued.NotAfter,
			PublicKeySHA: issued.PublicKeySHA, KeySecurityLevel: validKeyLevel(req.KeySecurityLevel),
		}, opts.Now()); err != nil {
			slog.Error("persist device certificate failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "enrollment failed"})
			return
		}
		resp.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issued.CertDER}))
		resp.CertificateExpiresAt = issued.NotAfter.UTC().Format(time.RFC3339)
		// The bearer was revoked by the issuance: do not hand a dead secret back to the agent.
		resp.Credential = ""
		resp.CredentialExpiresAt = ""
	} else if req.CSRDER != "" {
		// No Device Issuing CA configured: degrade gracefully to a bearer enrollment rather
		// than strand a handset; the operator must configure the CA to get certificates.
		slog.Warn("enrollment carried a CSR but no Device Issuing CA is configured; issuing bearer only", "client", client)
	}
	writeJSON(w, http.StatusCreated, resp)
}

// denyEnrollment keeps the response identical whatever the reason, and logs the real one.
func denyEnrollment(w http.ResponseWriter, opts Options, reason, client string) {
	slog.Info("enrollment refused", "reason", reason, "client", client)
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "enrollment was refused"})
}

// validKeyLevel whitelists the platform key level; anything else is recorded as unknown
// rather than trusted (ADR 0032 §1: the level is a claim, not proof).
func validKeyLevel(v string) string {
	switch v {
	case "software", "trusted_environment", "strong_box":
		return v
	}
	return ""
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}
