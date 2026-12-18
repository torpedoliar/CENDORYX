package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type effectiveLicenseResolver interface {
	ResolveEffectiveLicense(ctx context.Context, tenantID string, now time.Time) store.EffectiveLicense
}

func optsNow(opts Options) time.Time {
	if opts.Now != nil {
		return opts.Now().UTC()
	}
	return time.Now().UTC()
}

// resolveEffectiveLicense is the single canonical license evaluation path in httpapi.
func resolveEffectiveLicense(ctx context.Context, opts Options, tenantID string) store.EffectiveLicense {
	now := optsNow(opts)
	if !opts.hasLicenseEnforcement() {
		eff := store.EffectiveLicense{
			Status:       store.LicenseStatusNone,
			Configured:   false,
			EffectiveNow: now,
		}
		if opts.License != nil {
			if rec, err := opts.License.GetLicense(ctx, tenantID); err == nil && rec != nil {
				var lp license.Payload
				if json.Unmarshal(rec.Payload, &lp) == nil && lp.Edition != "" {
					eff.Record = rec
					eff.Payload = &lp
				}
			}
		}
		return eff
	}

	if resolver, ok := opts.License.(effectiveLicenseResolver); ok {
		return resolver.ResolveEffectiveLicense(ctx, tenantID, now)
	}

	// Fallback path for in-memory test doubles implementing store.LicenseStore.
	var conn store.LicenseConnectionSummary
	if lc := opts.LicenseLifecycle; lc != nil {
		if status, stErr := lc.Status(ctx); stErr == nil {
			conn = store.LicenseConnectionSummary{
				URL:           status.URL,
				LastCheckIn:   status.LastCheckIn,
				Unreachable:   status.Unreachable,
				Revoked:       status.Revoked,
				RevokedAt:     status.RevokedAt,
				RevokedReason: status.RevokedReason,
			}
		}
	}

	rec, err := opts.License.GetLicense(ctx, tenantID)
	if err != nil {
		if errors.Is(err, store.ErrLicenseInvalid) {
			return store.EffectiveLicense{
				Status:           store.LicenseStatusInvalid,
				Configured:       true,
				StrictUnlicensed: opts.LicensePolicy.StrictUnlicensed,
				Error:            err,
				EffectiveNow:     license.EffectiveTime(now, time.Time{}, time.Time{}, conn.LastCheckIn),
				Connection:       conn,
			}
		}
		return store.EffectiveLicense{
			Status:           store.LicenseStatusUnavailable,
			Configured:       true,
			StrictUnlicensed: opts.LicensePolicy.StrictUnlicensed,
			Error:            fmt.Errorf("%w: %v", store.ErrLicenseReadUnavailable, err),
			EffectiveNow:     license.EffectiveTime(now, time.Time{}, time.Time{}, conn.LastCheckIn),
			Connection:       conn,
		}
	}
	if rec == nil {
		st := store.LicenseStatusUnlicensed
		if conn.Revoked {
			st = store.LicenseStatusRevoked
		}
		return store.EffectiveLicense{
			Status:           st,
			Configured:       true,
			StrictUnlicensed: opts.LicensePolicy.StrictUnlicensed,
			EffectiveNow:     license.EffectiveTime(now, time.Time{}, time.Time{}, conn.LastCheckIn),
			Connection:       conn,
		}
	}

	var lp license.Payload
	if json.Unmarshal(rec.Payload, &lp) != nil {
		return store.EffectiveLicense{
			Status:           store.LicenseStatusInvalid,
			Configured:       true,
			StrictUnlicensed: opts.LicensePolicy.StrictUnlicensed,
			Error:            &store.ManagedLicenseInvalidError{Err: license.ErrMalformed},
			EffectiveNow:     license.EffectiveTime(now, time.Time{}, time.Time{}, conn.LastCheckIn),
			Connection:       conn,
		}
	}
	legacyV1 := lp.EffectiveFormatVersion() < 2
	if legacyV1 && opts.LicensePolicy.RejectStoredV1 {
		return store.EffectiveLicense{
			Status:           store.LicenseStatusInvalid,
			Configured:       true,
			LegacyV1:         true,
			StrictUnlicensed: opts.LicensePolicy.StrictUnlicensed,
			Error:            &store.ManagedLicenseInvalidError{Err: license.ErrLegacyV1Cutoff},
			EffectiveNow:     license.EffectiveTime(now, time.Time{}, lp.IssuedAt, conn.LastCheckIn),
			Connection:       conn,
		}
	}
	effNow := license.EffectiveTime(now, time.Time{}, lp.IssuedAt, conn.LastCheckIn)
	st := store.LicenseStatusValid
	if conn.Revoked {
		st = store.LicenseStatusRevoked
	} else {
		switch lp.Evaluate(effNow, true) {
		case license.StateGrace:
			st = store.LicenseStatusGrace
		case license.StateExpired:
			st = store.LicenseStatusExpired
		}
	}
	return store.EffectiveLicense{
		Status:           st,
		Configured:       true,
		Record:           rec,
		Payload:          &lp,
		LegacyV1:         legacyV1,
		StrictUnlicensed: opts.LicensePolicy.StrictUnlicensed,
		EffectiveNow:     effNow,
		Connection:       conn,
	}
}

// registerLicenseRoutes exposes license status and lets instance admins install
// entitlement signed by a trusted authority. The dashboard cannot mint it.
func registerLicenseRoutes(mux *http.ServeMux, opts Options) {
	if lc := opts.LicenseLifecycle; lc != nil {
		mux.Handle("GET /v1/instance/license/request", requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
			file, err := licenseserver.ExportOfflineRequest(lc.Identity.Current(), lc.Version, optsNow(opts))
			if err != nil {
				writeJSON(w, 409, statusResponse{Status: "license_unavailable", Reason: err.Error()})
				return
			}
			w.Header().Set("Content-Disposition", `attachment; filename="cendoryx-license-request.json"`)
			writeJSON(w, 200, file)
		}))
		mux.Handle("POST /v1/instance/license", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			var in struct {
				Action                       string          `json:"action"`
				URL                          string          `json:"url"`
				Code                         string          `json:"code"`
				File                         json.RawMessage `json:"file"`
				ConfirmOffline               bool            `json:"confirm_offline"`
				ExpectedAuthorityFingerprint string          `json:"expected_authority_fingerprint"`
			}
			d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
			d.DisallowUnknownFields()
			if err := d.Decode(&in); err != nil {
				writeJSON(w, 400, statusResponse{Status: "invalid_request"})
				return
			}
			audit := store.SettingsAudit{TenantID: s.TenantID, Actor: store.AuditActor{Kind: "admin", Identifier: s.Email, ID: s.AdminID}}
			err := lc.ApplyWithOptions(r.Context(), in.Action, in.URL, in.Code, in.File, audit, optsNow(opts), licenseserver.ApplyOptions{
				ConfirmOffline:               in.ConfirmOffline,
				ExpectedAuthorityFingerprint: in.ExpectedAuthorityFingerprint,
			})
			if err == nil {
				w.WriteHeader(204)
				return
			}
			writeApplyLicenseError(w, in.Action, err)
		}), opts))
	}
	if lc := opts.LicenseLifecycle; lc != nil {
		// "Check now": a bounded, synchronous signed check-in. Same RBAC/origin guard as the other
		// license actions; Lifecycle.CheckNow also throttles repeat calls. The response carries a
		// result code and a fixed message only, never the server URL or error text.
		mux.Handle("POST /v1/instance/license/check-now", requireWriteOrigin(requireInstanceAdmin(opts, func(w http.ResponseWriter, r *http.Request, _ store.Session) {
			out, err := lc.CheckNow(r.Context())
			switch {
			case err == nil:
				writeJSON(w, http.StatusOK, out)
			case errors.Is(err, licenseserver.ErrNotConnected):
				writeJSON(w, http.StatusConflict, statusResponse{Status: "not_connected", Reason: "Instalasi ini tidak terhubung ke License Server (mode offline)."})
			case errors.Is(err, licenseserver.ErrCheckInThrottled):
				w.Header().Set("Retry-After", "10")
				writeJSON(w, http.StatusTooManyRequests, statusResponse{Status: "rate_limited", Reason: "Tunggu beberapa detik sebelum memeriksa lagi."})
			default:
				slog.Warn("manual license check-in not run", "error", err)
				writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "Pemeriksaan tidak dapat dijalankan."})
			}
		}), opts))
	}
	if opts.License == nil {
		return
	}
	mux.Handle("GET /v1/license", requireCap(opts, auth.CapDevicesRead, "role cannot read the license", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		eff := resolveEffectiveLicense(ctx, opts, s.TenantID)
		_, writesBlocked := opts.writeBlockedReason(eff)
		out := licenseStateDTO{
			Configured:       eff.Configured,
			OverrideIgnored:  opts.LicenseOverrideIgnored,
			State:            string(eff.Status),
			LegacyV1:         eff.LegacyV1,
			StrictUnlicensed: eff.StrictUnlicensed,
			WritesBlocked:    writesBlocked,
		}
		if pg, ok := opts.License.(*store.PG); ok {
			if n, cntErr := pg.CountInstallationDevices(ctx); cntErr == nil {
				out.DevicesUsed = n
			}
		} else if eff.Record != nil {
			if st, stErr := opts.License.LicenseState(ctx, s.TenantID); stErr == nil {
				out.DevicesUsed = st.DevicesUsed
			}
		}
		if s.InstanceAdmin {
			if opts.LicenseLifecycle != nil {
				out.Managed = true
				if status, stErr := opts.LicenseLifecycle.Status(ctx); stErr == nil {
					out.ServerURL, out.LastCheckIn = status.URL, status.LastCheckIn
					out.LastResult = status.LastResult
					out.LastCheckInAt = status.LastAttemptAt
					if out.LastCheckInAt == nil {
						out.LastCheckInAt = status.LastCheckIn
					}
					if interval := licenseserver.CheckInInterval(status); interval > 0 {
						out.CheckInIntervalSeconds = int(interval.Seconds())
					}
					if eff.Status == store.LicenseStatusRevoked {
						out.RevokedAt = status.RevokedAt
						out.RevokedReason = status.RevokedReason
					}
					opts.LicenseLifecycle.RequestCheckInIfStale(status)
				} else if eff.Connection.URL != "" || eff.Connection.LastCheckIn != nil || eff.Connection.Revoked {
					out.ServerURL, out.LastCheckIn = eff.Connection.URL, eff.Connection.LastCheckIn
					if eff.Status == store.LicenseStatusRevoked {
						out.RevokedAt = eff.Connection.RevokedAt
						out.RevokedReason = eff.Connection.RevokedReason
					}
				}
			} else if eff.Connection.URL != "" || eff.Connection.LastCheckIn != nil || eff.Connection.Revoked {
				out.ServerURL, out.LastCheckIn = eff.Connection.URL, eff.Connection.LastCheckIn
				if eff.Status == store.LicenseStatusRevoked {
					out.RevokedAt = eff.Connection.RevokedAt
					out.RevokedReason = eff.Connection.RevokedReason
				}
			}
		}

		switch eff.Status {
		case store.LicenseStatusInvalid:
			out.ErrorReason = licenseErrorReason(eff.Error)
			writeJSON(w, http.StatusOK, out)
			return
		case store.LicenseStatusUnavailable:
			out.ErrorReason = "unavailable"
			writeJSON(w, http.StatusOK, out)
			return
		}

		if eff.Payload != nil && eff.Record != nil {
			lp := *eff.Payload
			out.Edition = lp.Edition
			out.Term = lp.Term
			out.Seats = lp.Seats
			out.FormatVersion = lp.EffectiveFormatVersion()
			out.KeyID = lp.KeyID
			if out.KeyID == "" {
				out.KeyID = eff.Record.KeyID
			}
			if lp.ExpiresAt != nil {
				e := lp.ExpiresAt.UTC().Format(time.RFC3339)
				out.ExpiresAt = &e
			}
			if lp.MaintenanceUntil != nil {
				m := lp.MaintenanceUntil.UTC().Format(time.RFC3339)
				out.MaintenanceUntil = &m
			}
			out.InstanceID = eff.Record.InstanceID
			if !lp.IssuedAt.IsZero() {
				ia := lp.IssuedAt.UTC().Format(time.RFC3339)
				out.IssuedAt = &ia
			}
			out.Warn = eff.Connection.Unreachable && lp.ExpiresAt != nil && !lp.ExpiresAt.After(eff.EffectiveNow.Add(licenseserver.ExpiringSoonWindow))
		}
		writeJSON(w, http.StatusOK, out)
	}))
}

type licenseStateDTO struct {
	Managed     bool       `json:"managed,omitempty"`
	ServerURL   string     `json:"server_url,omitempty"`
	LastCheckIn *time.Time `json:"last_check_in,omitempty"`
	// LastCheckInAt is the time of the most recent check-in attempt of any outcome; LastResult
	// is ok | pending_license | revoked | rejected | unreachable (empty before the first
	// attempt of this version). IssuedAt is the issued_at of the installed license. All three
	// are additive and admin-only (managed installations).
	LastCheckInAt          *time.Time `json:"last_check_in_at,omitempty"`
	LastResult             string     `json:"last_result,omitempty"`
	CheckInIntervalSeconds int        `json:"check_in_interval_seconds,omitempty"`
	IssuedAt               *string    `json:"issued_at,omitempty"`
	RevokedAt              *time.Time `json:"revoked_at,omitempty"`
	RevokedReason          string     `json:"revoked_reason,omitempty"`
	Warn                   bool       `json:"server_warning,omitempty"`
	Configured             bool       `json:"configured"`
	OverrideIgnored        bool       `json:"override_ignored,omitempty"`
	LegacyV1               bool       `json:"legacy_v1,omitempty"`
	State                  string     `json:"state"`
	ErrorReason            string     `json:"error_reason,omitempty"`
	// StrictUnlicensed is the Phase 2 policy flag: new enrollments need a license even
	// though unlicensed installs stay writable (ADR 0050). The onboarding checklist must
	// read this instead of inferring it from the edition.
	StrictUnlicensed bool `json:"strict_unlicensed,omitempty"`
	// WritesBlocked mirrors licenseWriteBlockReason for this session: expired, revoked and
	// invalid licenses turn every mutation into 403. The dashboard hides write CTAs on this
	// signal alone and never guesses from the state name.
	WritesBlocked    bool    `json:"writes_blocked,omitempty"`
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

// editionGate refuses a write when the installation's effective edition does not include
// the feature (editions.md). Dev mode (no trusted key) allows everything; expired, revoked,
// invalid, unavailable, and Phase 2 strict unlicensed licenses fall back to essential.
func editionGate(opts Options, w http.ResponseWriter, r *http.Request, s store.Session, feature string) bool {
	if !opts.hasLicenseEnforcement() {
		return true
	}
	eff := resolveEffectiveLicense(r.Context(), opts, s.TenantID)
	effEdition := eff.EffectiveEdition()
	if effEdition == "" {
		if eff.Status == store.LicenseStatusUnlicensed {
			slog.Warn("allowing feature write on unlicensed installation (Phase 1 compatibility mode)", "feature", feature, "tenant_id", s.TenantID)
		}
		return true
	}
	if license.HasFeature(effEdition, feature) {
		return true
	}
	writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "the " + effEdition + " edition does not include this feature"})
	return false
}

func licenseErrorReason(err error) string {
	switch {
	case errors.Is(err, license.ErrLegacyV1Cutoff):
		return "v1_cutoff"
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

func writeApplyLicenseError(w http.ResponseWriter, action string, err error) {
	var he *licenseserver.ServerHTTPError
	var ne net.Error
	var ue *url.Error
	switch {
	case errors.Is(err, licenseserver.ErrOfflineSwitchConfirmRequired):
		writeJSON(w, http.StatusConflict, statusResponse{Status: "offline_confirmation_required", Reason: err.Error()})
	case errors.Is(err, licenseserver.ErrAuthorityFingerprintMismatch):
		writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "authority_fingerprint_mismatch", Reason: err.Error()})
	case errors.Is(err, licenseserver.ErrUntrustedAuthority),
		(action == "switch" && errors.Is(err, license.ErrUnknownKeyID)):
		writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "untrusted_authority", Reason: err.Error()})
	case errors.As(err, &he):
		switch he.StatusCode {
		case "code_used":
			writeJSON(w, http.StatusConflict, statusResponse{Status: "code_used", Reason: he.Reason})
		case "code_expired":
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "code_expired", Reason: he.Reason})
		case "code_revoked":
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "code_revoked", Reason: he.Reason})
		case "customer_mismatch":
			writeJSON(w, http.StatusConflict, statusResponse{Status: "customer_mismatch", Reason: he.Reason})
		case "key_mismatch":
			writeJSON(w, http.StatusConflict, statusResponse{Status: "key_mismatch", Reason: he.Reason})
		case "rekey_required":
			writeJSON(w, http.StatusConflict, statusResponse{Status: "rekey_required", Reason: he.Reason})
		case "customer_inactive":
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "customer_inactive", Reason: he.Reason})
		case "rate_limited":
			writeJSON(w, http.StatusTooManyRequests, statusResponse{Status: "rate_limited", Reason: he.Reason})
		case "not_found":
			switch action {
			case "register":
				writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "registration_code_not_found", Reason: he.Reason})
			case "activate":
				writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "activation_code_not_found", Reason: he.Reason})
			case "switch":
				writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "installation_not_registered", Reason: he.Reason})
			default:
				writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "license_error", Reason: err.Error()})
			}
		case "invalid_signature":
			if action == "switch" && he.Code == http.StatusUnauthorized {
				writeJSON(w, http.StatusConflict, statusResponse{Status: "key_mismatch", Reason: he.Reason})
				return
			}
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "license_error", Reason: err.Error()})
		default:
			if he.Code >= 500 {
				writeJSON(w, http.StatusBadGateway, statusResponse{Status: "license_server_unreachable", Reason: err.Error()})
				return
			}
			writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "license_error", Reason: err.Error()})
		}
	case errors.As(err, &ne), errors.As(err, &ue), errors.Is(err, context.DeadlineExceeded):
		writeJSON(w, http.StatusBadGateway, statusResponse{Status: "license_server_unreachable", Reason: err.Error()})
	default:
		writeJSON(w, http.StatusUnprocessableEntity, statusResponse{Status: "license_error", Reason: err.Error()})
	}
}
