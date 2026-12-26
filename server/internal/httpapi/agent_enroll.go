package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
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

	"github.com/cendoryx/cendoryx/server/internal/attestation"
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
	// EnrollmentNonce + AttestationChain bind the CSR key to a server-issued challenge.
	EnrollmentNonce  string `json:"enrollment_nonce"`
	AttestationChain string `json:"attestation_chain"`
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
	EnrollmentNonce  string `json:"enrollment_nonce"`
	AttestationChain string `json:"attestation_chain"`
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
	if r.EnrollmentNonce == "" {
		r.EnrollmentNonce = d.EnrollmentNonce
	}
	if r.AttestationChain == "" {
		r.AttestationChain = d.AttestationChain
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
	if !enrollAllowed(w, r, opts, "enroll") {
		return
	}
	raw := bearerToken(r)
	if raw == "" {
		denyEnrollment(w, opts, "missing_token", "token", client, "", "", "")
		return
	}
	var req enrollRequest
	// Unknown fields are tolerated on purpose: the agent contract may only grow (ADR 0031),
	// and a future agent sending one extra field must not fail enrollment.
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
	if err := dec.Decode(&req); err != nil {
		denyEnrollment(w, opts, "malformed_body", "token", client, "", "", "")
		return
	}
	req = req.normalise()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Attestation (ADR 0032 §1–2): when the agent proves its key was created for a
	// server-issued nonce, the nonce is consumed and the chain verified before any token
	// use is spent. Without configured roots the chain is ignored rather than half-trusted.
	var attested *attestation.Result
	if req.AttestationChain != "" {
		switch {
		case opts.AttestationRoots == nil:
			slog.Warn("enrollment carried an attestation chain but no attestation roots are configured; ignoring it", "client", client)
		case req.CSRDER == "":
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation requires a csr_der"})
			return
		case req.EnrollmentNonce == "":
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation requires an enrollment_nonce"})
			return
		default:
			if err := opts.Enrollment.ConsumeEnrollmentNonce(ctx, raw, req.EnrollmentNonce, opts.Now()); err != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "enrollment nonce is invalid or expired"})
				return
			}
			chain, err := parsePEMChain(req.AttestationChain)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation chain is malformed"})
				return
			}
			res, err := attestation.Verify(chain, opts.AttestationRoots, []byte(req.EnrollmentNonce), opts.Now())
			if err != nil {
				slog.Warn("attestation refused", "client", client, "error", err)
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation was refused"})
				return
			}
			if !checkAttestationStatus(opts, chain, "enroll") {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation was refused"})
				return
			}
			if err := sameKeyAsCSR(chain[0], req.CSRDER); err != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation key does not match the csr"})
				return
			}
			attested = &res
		}
	}

	manufacturer, osVersion, sdkInt := hardwareFacts(req)
	out, err := opts.Enrollment.EnrollDevice(ctx, raw, store.EnrollmentRequest{
		DeviceKey: req.DeviceKey, Platform: req.Platform, SerialNumber: req.SerialNumber, Model: req.Model,
		Manufacturer: manufacturer, OsVersion: osVersion, SdkInt: sdkInt,
	}, opts.Now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrDeviceAlreadyEnrolled):
			// The handset is enrolled through a different token: an operator must unenroll first.
			denyEnrollment(w, opts, "device_already_enrolled", "device", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrDeviceKeyInvalid):
			denyEnrollment(w, opts, "invalid_device_key", "token", client, "", "", "")
		case errors.Is(err, store.ErrDeviceSerialConflict):
			denyEnrollment(w, opts, "device_serial_conflict", "device", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrEditionNotIncluded):
			// No token, so nothing is queued: the rejection table has no code for this.
			denyEnrollment(w, opts, "edition_not_included", "license", client, "", "", "")
		case errors.Is(err, store.ErrSeatLimitReached):
			// ADR 0050: a full license is the same 403 as any other refusal, not a 500.
			denyEnrollment(w, opts, "seat_limit_reached", "license", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrLicenseExpired):
			denyEnrollment(w, opts, "license_expired", "license", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrLicenseRevoked):
			denyEnrollment(w, opts, "license_revoked", "license", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrLicenseRequired):
			denyEnrollment(w, opts, "license_required", "license", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrLicenseInvalid):
			denyEnrollment(w, opts, "license_invalid", "license", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrDeviceCredentialInUse):
			denyEnrollment(w, opts, "device_credential_in_use", "device", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrDeviceSiteMismatch):
			denyEnrollment(w, opts, "device_site_mismatch", "device", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrEnrollmentNotFound):
			denyEnrollment(w, opts, "token_not_found", "token", client, "", "", "")
		case errors.Is(err, store.ErrEnrollmentExpired):
			denyEnrollment(w, opts, "token_expired", "token", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrEnrollmentRevoked):
			denyEnrollment(w, opts, "token_revoked", "token", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrEnrollmentExhausted):
			denyEnrollment(w, opts, "token_exhausted", "token", client, raw, req.SerialNumber, req.DeviceKey)
		case errors.Is(err, store.ErrGroupNotFound):
			denyEnrollment(w, opts, "group_not_found", "token", client, raw, req.SerialNumber, req.DeviceKey)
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
		cert := store.DeviceCertificate{
			CertDER: issued.CertDER, SerialHex: issued.SerialHex, NotBefore: issued.NotBefore, NotAfter: issued.NotAfter,
			PublicKeySHA: issued.PublicKeySHA, KeySecurityLevel: validKeyLevel(req.KeySecurityLevel),
		}
		if attested != nil {
			// The verified attestation wins over the client's claim.
			cert.KeySecurityLevel = attested.KeySecurityLevel
			cert.Attestation = attestationJSON(attested)
		}
		if err := opts.Enrollment.IssueDeviceCertificate(ctx, out.TenantID, out.DeviceID, cert, opts.Now()); err != nil {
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

// handleEnrollmentResult answers "accepted", "refused" (with the same category a refused
// enrollment carries) or "pending" for the token's holder. An unknown token is "pending".
// "possible" on a pending answer is a refusal that may belong to another handset.
func handleEnrollmentResult(w http.ResponseWriter, r *http.Request, opts Options, results store.EnrollmentResulter) {
	if !enrollAllowed(w, r, opts, "result") {
		return
	}
	var req struct {
		SerialNumber string `json:"serial_number"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<10)).Decode(&req); err != nil || req.SerialNumber == "" {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with serial_number"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := results.EnrollmentResult(ctx, bearerToken(r), req.SerialNumber, opts.Now())
	if err != nil {
		slog.Error("read enrollment result failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not read the result"})
		return
	}
	out := struct {
		Result   string `json:"result"`
		Category string `json:"category,omitempty"`
		Possible string `json:"possible,omitempty"`
	}{Result: "pending", Possible: res.Possible}
	switch {
	case res.Accepted:
		out.Result, out.Possible = "accepted", ""
	case res.Refused != "":
		out.Result, out.Category, out.Possible = "refused", res.Refused, ""
	}
	writeJSON(w, http.StatusOK, out)
}

// enrollAllowed charges the global ceiling, then the bucket of this token (Task 3). The
// token hash is the key, not the address: through a stream proxy every device arrives from
// the proxy's address, and a site enrolls through one NAT. A guesser minting a new token
// per attempt is stopped by the ceiling (and a 256-bit token is not guessable anyway).
// begin and enroll have separate buckets so one enrollment costs one unit of each.
func enrollAllowed(w http.ResponseWriter, r *http.Request, opts Options, step string) bool {
	refuse := func(retry time.Duration) bool {
		secs := secondsFor(retry)
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSON(w, http.StatusTooManyRequests, statusResponse{Status: "rate_limited", Reason: "too many enrollment attempts", RetryAfterSeconds: secs})
		return false
	}
	if opts.EnrollCeiling != nil {
		if ok, retry := opts.EnrollCeiling.Take(step); !ok {
			return refuse(retry)
		}
	}
	if opts.EnrollLimiter != nil {
		key := step + ":" + hex.EncodeToString(store.HashEnrollmentToken(bearerToken(r)))
		if ok, retry := opts.EnrollLimiter.Take(key); !ok {
			if opts.EnrollCeiling != nil {
				opts.EnrollCeiling.Refund(step)
			}
			return refuse(retry)
		}
	}
	return true
}

type enrollRefusalResponse struct {
	Status   string `json:"status"`
	Reason   string `json:"reason"`
	Category string `json:"category,omitempty"`
}

// denyEnrollment keeps the wire response identical across token errors, exposes only a
// coarse post-token category, writes the HTTP 403 immediately, and enqueues known-token
// refusals onto the bounded async queue so 403 responses never wait on DB writes.
func denyEnrollment(w http.ResponseWriter, opts Options, reasonCode, category, client, rawToken, serialNumber, deviceKey string) {
	slog.Info("enrollment refused", "reason", reasonCode, "category", category, "client", client)
	writeJSON(w, http.StatusForbidden, enrollRefusalResponse{
		Status:   "forbidden",
		Reason:   "enrollment was refused",
		Category: category,
	})
	if rawToken != "" && opts.RefusalQueue != nil {
		opts.RefusalQueue.Enqueue(rawToken, category, reasonCode, serialNumber, deviceKey, opts.Now())
	}
}

// validKeyLevel whitelists the platform key level; anything else is recorded as unknown
// rather than trusted (ADR 0032 §1: the level is a claim, not proof).
// beginEnrollResponse is the one-time challenge the agent feeds to setAttestationChallenge.
type beginEnrollResponse struct {
	EnrollmentNonce string `json:"enrollment_nonce"`
	ExpiresAt       string `json:"expires_at"`
	// AttestationRequired tells the agent the server can verify a chain, so it should
	// generate its key with the nonce as the attestation challenge.
	AttestationRequired bool `json:"attestation_required"`
}

// handleAgentEnrollBegin issues the attestation nonce for a token (ADR 0032 §2). It is
// rate-limited like enrollment and answers every token problem with the generic refusal.
func handleAgentEnrollBegin(w http.ResponseWriter, r *http.Request, opts Options) {
	client := clientKey(r, opts)
	if !enrollAllowed(w, r, opts, "begin") {
		return
	}
	raw := bearerToken(r)
	if raw == "" {
		denyEnrollment(w, opts, "missing_token", "token", client, "", "", "")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	nonce, until, err := opts.Enrollment.BeginEnrollmentNonce(ctx, raw, opts.Now())
	if err != nil {
		switch {
		case errors.Is(err, store.ErrEnrollmentRevoked):
			denyEnrollment(w, opts, "token_revoked", "token", client, raw, "", "")
		case errors.Is(err, store.ErrEnrollmentExpired):
			denyEnrollment(w, opts, "token_expired", "token", client, raw, "", "")
		case errors.Is(err, store.ErrEnrollmentNotFound):
			denyEnrollment(w, opts, "token_not_found", "token", client, "", "", "")
		default:
			slog.Error("issue enrollment nonce failed", "error", err)
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "enrollment failed"})
		}
		return
	}
	writeJSON(w, http.StatusOK, beginEnrollResponse{
		EnrollmentNonce: nonce, ExpiresAt: until.UTC().Format(time.RFC3339),
		AttestationRequired: opts.AttestationRoots != nil,
	})
}

// parsePEMChain reads one or more certificates from a PEM bundle (leaf first).
func parsePEMChain(pemText string) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	rest := []byte(pemText)
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, cert)
	}
	if len(out) == 0 {
		return nil, errors.New("no certificates in the chain")
	}
	return out, nil
}

// sameKeyAsCSR ensures the attested leaf carries the key the CSR asked to certify.
func sameKeyAsCSR(leaf *x509.Certificate, csrBase64 string) error {
	der, err := base64.StdEncoding.DecodeString(csrBase64)
	if err != nil {
		return err
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return err
	}
	leafKey, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil {
		return err
	}
	csrKey, err := x509.MarshalPKIXPublicKey(csr.PublicKey)
	if err != nil {
		return err
	}
	if len(leafKey) != len(csrKey) {
		return errors.New("key mismatch")
	}
	for i := range leafKey {
		if leafKey[i] != csrKey[i] {
			return errors.New("key mismatch")
		}
	}
	return nil
}

// attestationJSON records the verified facts (never the raw chain).
func attestationJSON(res *attestation.Result) string {
	m := map[string]any{
		"security_level":      res.KeySecurityLevel,
		"attestation_version": res.AttestationVersion,
		"keymaster_version":   res.KeymasterVersion,
	}
	if res.VerifiedBootState != nil {
		m["verified_boot_state"] = *res.VerifiedBootState
	}
	if res.DeviceLocked != nil {
		m["device_locked"] = *res.DeviceLocked
	}
	b, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return string(b)
}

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

// hardwareFacts folds the nested device facts into the enrollment request: the dashboard
// should show what the handset really is, not just the model string from the QR payload.
func hardwareFacts(req enrollRequest) (manufacturer, osVersion string, sdkInt *int) {
	if req.Device == nil {
		return "", "", nil
	}
	f := req.Device
	if f.Manufacturer != "" {
		manufacturer = f.Manufacturer
	}
	if f.AndroidRelease != "" {
		osVersion = f.AndroidRelease
	}
	if f.AndroidSDKInt != 0 {
		sdk := f.AndroidSDKInt
		sdkInt = &sdk
	}
	return manufacturer, osVersion, sdkInt
}
