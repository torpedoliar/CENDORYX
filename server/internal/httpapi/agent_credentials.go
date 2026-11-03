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

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// renewRequest carries a fresh PKCS#10 for the device's (existing) key. Rekey is a later
// step; renewal here keeps the same Keystore key and rotates the certificate (ADR 0032 §3).
type renewRequest struct {
	CSRDER string `json:"csr_der"`
}

type renewResponse struct {
	Certificate string `json:"certificate"`
	ExpiresAt   string `json:"expires_at"`
}

// handleRenewCredential replaces the device's client certificate with a newly signed one.
// Authentication is the current device credential (mTLS certificate or, during the sunset,
// the bearer); the old credential is revoked by IssueDeviceCertificate in the same store
// transaction, so there is never a window with two live certificates.
func handleRenewCredential(w http.ResponseWriter, r *http.Request, opts Options, dev store.EnrolledDevice) {
	if opts.DeviceIssuer == nil {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable", Reason: "certificate issuance is not configured"})
		return
	}
	var req renewRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with csr_der"})
		return
	}
	csrDER, err := base64.StdEncoding.DecodeString(req.CSRDER)
	if err != nil || len(csrDER) == 0 {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "csr_der must be base64"})
		return
	}
	issued, err := opts.DeviceIssuer.IssueClientCert(csrDER, dev.DeviceID, opts.Now())
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "invalid csr"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := opts.Enrollment.IssueDeviceCertificate(ctx, dev.TenantID, dev.DeviceID, store.DeviceCertificate{
		CertDER: issued.CertDER, SerialHex: issued.SerialHex, NotBefore: issued.NotBefore, NotAfter: issued.NotAfter,
		PublicKeySHA: issued.PublicKeySHA,
	}, opts.Now()); err != nil {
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
