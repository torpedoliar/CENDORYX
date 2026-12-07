package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// registerLicenseRoutes exposes license status and lets instance admins install
// entitlement signed by a trusted authority. The dashboard cannot mint it.
func registerLicenseRoutes(mux *http.ServeMux, opts Options) {
	if lc := opts.LicenseLifecycle; lc != nil {
		mux.Handle("GET /v1/instance/license/request", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
			file, err := licenseserver.ExportOfflineRequest(lc.Identity.Current(), lc.Version, opts.Now())
			if err != nil {
				writeJSON(w, 409, statusResponse{Status: "license_unavailable", Reason: err.Error()})
				return
			}
			w.Header().Set("Content-Disposition", `attachment; filename="cendoryx-license-request.json"`)
			writeJSON(w, 200, file)
		}))
		mux.Handle("POST /v1/instance/license", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			var in struct {
				Action         string          `json:"action"`
				URL            string          `json:"url"`
				Code           string          `json:"code"`
				File           json.RawMessage `json:"file"`
				ConfirmOffline bool            `json:"confirm_offline"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&in); err != nil {
				writeJSON(w, 400, statusResponse{Status: "invalid_request"})
				return
			}
			audit := store.SettingsAudit{TenantID: s.TenantID, Actor: store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}}
			if err := lc.ApplyWithOptions(r.Context(), in.Action, in.URL, in.Code, in.File, audit, opts.Now(), licenseserver.ApplyOptions{ConfirmOffline: in.ConfirmOffline}); err != nil {
				if errors.Is(err, licenseserver.ErrOfflineSwitchConfirmRequired) {
					writeJSON(w, http.StatusConflict, statusResponse{Status: "offline_confirmation_required", Reason: err.Error()})
					return
				}
				writeJSON(w, 422, statusResponse{Status: "license_error", Reason: err.Error()})
				return
			}
			w.WriteHeader(204)
		}), opts))
	}
	if opts.License == nil {
		return
	}
	mux.Handle("GET /v1/license", requireCap(opts, auth.CapDevicesRead, "role cannot read the license", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		state, err := opts.License.LicenseState(ctx, s.TenantID)
		configured := opts.hasLicenseEnforcement()
		if err != nil {
			if errors.Is(err, store.ErrManagedLicenseInvalid) {
				out := licenseStateDTO{
					Configured:      configured,
					OverrideIgnored: opts.LicenseOverrideIgnored,
					State:           "invalid",
					ErrorReason:     licenseErrorReason(err),
				}
				if pg, ok := opts.License.(*store.PG); ok {
					if n, cntErr := pg.CountInstallationDevices(ctx); cntErr == nil {
						out.DevicesUsed = n
					}
				}
				if lc := opts.LicenseLifecycle; lc != nil {
					out.Managed = s.InstanceAdmin
					if s.InstanceAdmin {
						if status, stErr := lc.Status(ctx); stErr == nil {
							out.ServerURL, out.LastCheckIn = status.URL, status.LastCheckIn
						}
					}
				}
				writeJSON(w, http.StatusOK, out)
				return
			}
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "could not read the license"})
			return
		}
		out := licenseStateDTO{Configured: configured, OverrideIgnored: opts.LicenseOverrideIgnored}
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
		if lc := opts.LicenseLifecycle; lc != nil {
			out.Managed = s.InstanceAdmin
			if status, err := lc.Status(ctx); err == nil {
				if s.InstanceAdmin {
					out.ServerURL, out.LastCheckIn = status.URL, status.LastCheckIn
				}
				out.Warn = status.Unreachable && state.Record != nil && state.Record.ExpiresAt != nil && !state.Record.ExpiresAt.After(opts.Now().Add(licenseserver.ExpiringSoonWindow))
				if status.Revoked {
					out.State = "revoked"
				}
			}
		}
		writeJSON(w, http.StatusOK, out)
	}))
}

type licenseStateDTO struct {
	Managed          bool       `json:"managed,omitempty"`
	ServerURL        string     `json:"server_url,omitempty"`
	LastCheckIn      *time.Time `json:"last_check_in,omitempty"`
	Warn             bool       `json:"server_warning,omitempty"`
	Configured       bool       `json:"configured"`
	OverrideIgnored  bool       `json:"override_ignored,omitempty"`
	State            string     `json:"state"`
	ErrorReason      string     `json:"error_reason,omitempty"`
	FormatVersion    int        `json:"format_version,omitempty"`
	KeyID            string     `json:"key_id,omitempty"`
	InstanceID       string     `json:"instance_id,omitempty"`
	Edition          string     `json:"edition,omitempty"`
	Term             string     `json:"term,omitempty"`
	Seats            int        `json:"seats,omitempty"`
	DevicesUsed      int        `json:"devices_used"`
	ExpiresAt        *string    `json:"expires_at,omitempty"`
	MaintenanceUntil *string    `json:"maintenance_until,omitempty"`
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

func licenseErrorReason(err error) string {
	switch {
	case errors.Is(err, license.ErrUnknownKeyID):
		return "untrusted_key"
	case errors.Is(err, license.ErrBadSignature):
		return "invalid_signature"
	case errors.Is(err, license.ErrInstanceMismatch):
		return "instance_mismatch"
	case errors.Is(err, license.ErrFingerprintMismatch):
		return "fingerprint_mismatch"
	case errors.Is(err, license.ErrMalformed):
		return "malformed_license"
	default:
		return "verification_failed"
	}
}
