package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Certificate health for the dashboard (ADR 0045 follow-up): when the listener leaf and the
// device issuing CA expire, and how many live mTLS credentials are near expiry. READ-ONLY;
// it never rotates anything (rotation is the runbook's job).

type certificatesResponse struct {
	ServerTLSNotAfter *string `json:"server_tls_not_after,omitempty"`
	DeviceCANotAfter  *string `json:"device_ca_not_after,omitempty"`
	LiveCredentials   *int    `json:"live_credentials,omitempty"`
	ExpiringSoon      *int    `json:"expiring_soon,omitempty"`
	ExpiringSoonDays  int     `json:"expiring_soon_days,omitempty"`
	Expired           *int    `json:"expired,omitempty"`
}

func handleCertificates(w http.ResponseWriter, r *http.Request, opts Options, s store.Session) {
	out := certificatesResponse{}
	if opts.NetworkStatus != nil {
		// Managed PKI (Task 3): the leaf renews itself, so read the live values.
		st := opts.NetworkStatus()
		if st.LeafNotAfter != nil {
			opts.ServerTLSNotAfter = st.LeafNotAfter
		}
		if st.DeviceCANotAfter != nil {
			opts.DeviceCANotAfter = st.DeviceCANotAfter
		}
	}
	if opts.ServerTLSNotAfter != nil {
		v := opts.ServerTLSNotAfter.UTC().Format(time.RFC3339)
		out.ServerTLSNotAfter = &v
	}
	if opts.DeviceCANotAfter != nil {
		v := opts.DeviceCANotAfter.UTC().Format(time.RFC3339)
		out.DeviceCANotAfter = &v
	}
	reader, ok := opts.Devices.(store.CredentialSummaryReader)
	if !ok {
		writeJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	summary, err := reader.CredentialExpirySummary(ctx, s.TenantID)
	if err != nil {
		slog.Error("credential expiry summary failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "read failed"})
		return
	}
	out.LiveCredentials = &summary.Live
	out.ExpiringSoon = &summary.ExpiringSoon
	out.ExpiringSoonDays = store.CredentialSoonDays
	out.Expired = &summary.Expired
	writeJSON(w, http.StatusOK, out)
}
