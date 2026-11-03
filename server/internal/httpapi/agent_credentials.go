package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/attestation"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// renewRequest carries a fresh PKCS#10 for the device's new key plus, when the server can
// verify it, the attestation chain for that key (ADR 0032 §2/§3): the agent asks for a
// renewal nonce first, bakes it into the Keystore key, and sends chain + nonce together.
type renewRequest struct {
	CSRDER           string `json:"csr_der"`
	RenewalNonce     string `json:"renewal_nonce"`
	AttestationChain string `json:"attestation_chain"`
}

type renewResponse struct {
	Certificate string `json:"certificate"`
	ExpiresAt   string `json:"expires_at"`
}

// renewBeginResponse tells the agent whether the server can verify an attestation for the
// renewed key, and carries the one-time nonce when it can.
type renewBeginResponse struct {
	RenewalNonce        string `json:"renewal_nonce,omitempty"`
	ExpiresAt           string `json:"expires_at,omitempty"`
	AttestationRequired bool   `json:"attestation_required"`
}

// handleRenewCredentialBegin issues the attestation nonce for a renewed key (ADR 0032 §2).
// The caller is already device-authenticated over mTLS; without attestation roots the
// answer simply says so and the agent renews unattested, exactly as before.
func handleRenewCredentialBegin(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	if opts.AttestationRoots == nil {
		writeJSON(w, http.StatusOK, renewBeginResponse{AttestationRequired: false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	nonce, until, err := opts.Enrollment.BeginDeviceNonce(ctx, dev.TenantID, dev.DeviceID, opts.Now())
	if err != nil {
		slog.Error("issue renewal nonce failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "renewal failed"})
		return
	}
	writeJSON(w, http.StatusOK, renewBeginResponse{RenewalNonce: nonce, ExpiresAt: until.UTC().Format(time.RFC3339), AttestationRequired: true})
}

// handleRenewCredential replaces the device's client certificate with a newly signed one.
// Authentication is the current device credential (mTLS certificate or, during the sunset,
// the bearer); the old credential is revoked by IssueDeviceCertificate in the same store
// transaction, so there is never a window with two live certificates. When the agent sends
// an attestation chain, the nonce is consumed and the chain verified BEFORE the new
// credential is persisted — a refused attestation leaves the working identity untouched.
func handleRenewCredential(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	if opts.DeviceIssuer == nil {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "certificate issuance is not configured"})
		return
	}
	var req renewRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 64<<10))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with csr_der"})
		return
	}
	csrDER, err := base64.StdEncoding.DecodeString(req.CSRDER)
	if err != nil || len(csrDER) == 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "csr_der must be base64"})
		return
	}
	// Attestation of the renewed key (ADR 0032 §2/§3): consume the nonce and verify the
	// chain against the configured roots before any credential changes hands.
	var attested *attestation.Result
	if req.AttestationChain != "" {
		switch {
		case opts.AttestationRoots == nil:
			slog.Warn("renewal carried an attestation chain but no attestation roots are configured; ignoring it", "device", dev.DeviceID)
		case req.RenewalNonce == "":
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation requires a renewal_nonce"})
			return
		default:
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			if err := opts.Enrollment.ConsumeDeviceNonce(ctx, dev.TenantID, dev.DeviceID, req.RenewalNonce, opts.Now()); err != nil {
				cancel()
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "renewal nonce is invalid or expired"})
				return
			}
			cancel()
			chain, err := parsePEMChain(req.AttestationChain)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation chain is malformed"})
				return
			}
			res, err := attestation.Verify(chain, opts.AttestationRoots, []byte(req.RenewalNonce), opts.Now())
			if err != nil {
				slog.Warn("renewal attestation refused", "device", dev.DeviceID, "error", err)
				writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "attestation was refused"})
				return
			}
			if !checkAttestationStatus(opts, chain, "renew") {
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
	issued, err := opts.DeviceIssuer.IssueClientCert(csrDER, dev.DeviceID, opts.Now())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "invalid csr"})
		return
	}
	cert := store.DeviceCertificate{
		CertDER: issued.CertDER, SerialHex: issued.SerialHex, NotBefore: issued.NotBefore, NotAfter: issued.NotAfter,
		PublicKeySHA: issued.PublicKeySHA,
	}
	if attested != nil {
		// The verified attestation wins over any client claim (same as enrollment).
		cert.KeySecurityLevel = attested.KeySecurityLevel
		cert.Attestation = attestationJSON(attested)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := opts.Enrollment.IssueDeviceCertificate(ctx, dev.TenantID, dev.DeviceID, cert, opts.Now()); err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeJSON(w, http.StatusNotFound, statusResponse{Status: "not_found", Reason: "device is no longer enrolled"})
			return
		}
		slog.Error("renew device certificate failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "renewal failed"})
		return
	}
	writeJSON(w, http.StatusOK, renewResponse{
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issued.CertDER})),
		ExpiresAt:   issued.NotAfter.UTC().Format(time.RFC3339),
	})
}
