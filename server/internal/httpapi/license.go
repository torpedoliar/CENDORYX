package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerLicenseRoutes mounts the dashboard's license card (roadmap Fase 3). Read-only:
// activation is the CLI's job, so the HTTP surface can never mint entitlement.
func registerLicenseRoutes(mux *http.ServeMux, opts Options) {
	if opts.License == nil {
		return
	}
	mux.Handle("GET /v1/license", requireCap(opts, auth.CapDevicesRead, "role cannot read the license", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		state, err := opts.License.LicenseState(ctx, s.TenantID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not read the license"})
			return
		}
		configured := opts.hasLicenseEnforcement()
		out := licenseStateDTO{Configured: configured}
		if state.Record != nil {
			var lp license.Payload
			if json.Unmarshal(state.Record.Payload, &lp) == nil {
				out.Edition = lp.Edition
				out.Term = lp.Term
				out.Seats = lp.Seats
				out.FormatVersion = lp.FormatVersion
				if out.FormatVersion == 0 {
					out.FormatVersion = state.Record.FormatVersion
				}
				if out.FormatVersion == 0 {
					out.FormatVersion = 1
				}
				out.KeyID = lp.KeyID
				if out.KeyID == "" {
					out.KeyID = state.Record.KeyID
				}
				if lp.ExpiresAt != nil {
					e := lp.ExpiresAt.UTC().Format(time.RFC3339)
					out.ExpiresAt = &e
				}
				if lp.MaintenanceUntil != nil {
					m := lp.MaintenanceUntil.UTC().Format(time.RFC3339)
					out.MaintenanceUntil = &m
				}
			}
			out.InstanceID = state.Record.InstanceID
			out.DevicesUsed = state.DevicesUsed
			switch lp.Evaluate(opts.Now(), configured) {
			case license.StateValid:
				out.State = "valid"
			case license.StateGrace:
				out.State = "grace"
			case license.StateExpired:
				out.State = "expired"
			default:
				out.State = "none"
			}
		} else {
			out.State = "unlicensed"
		}
		writeJSON(w, http.StatusOK, out)
	}))
}

type licenseStateDTO struct {
	Configured       bool    `json:"configured"`
	State            string  `json:"state"`
	FormatVersion    int     `json:"format_version,omitempty"`
	KeyID            string  `json:"key_id,omitempty"`
	InstanceID       string  `json:"instance_id,omitempty"`
	Edition          string  `json:"edition,omitempty"`
	Term             string  `json:"term,omitempty"`
	Seats            int     `json:"seats,omitempty"`
	DevicesUsed      int     `json:"devices_used"`
	ExpiresAt        *string `json:"expires_at,omitempty"`
	MaintenanceUntil *string `json:"maintenance_until,omitempty"`
}

// editionGate refuses a write when the installation's activated license does not include
// the feature (editions.md). No license or no trusted key = dev mode: everything allowed.
func editionGate(opts Options, w http.ResponseWriter, r *http.Request, s store.Session, feature string) bool {
	if !opts.hasLicenseEnforcement() {
		return true
	}
	rec, err := opts.License.GetLicense(r.Context(), s.TenantID)
	if err != nil || rec == nil {
		return true
	}
	var lp license.Payload
	if json.Unmarshal(rec.Payload, &lp) != nil {
		return true
	}
	if license.HasFeature(lp.Edition, feature) {
		return true
	}
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "the " + lp.Edition + " edition does not include this feature"})
	return false
}
