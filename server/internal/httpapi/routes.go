package httpapi

import (
	"net/http"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Route registration per domain. A new domain gets its own register function (in its own
// file is fine) and one line in New; nothing here needs to change for it.

func registerAuthRoutes(mux *http.ServeMux, opts Options) {
	if opts.Auth == nil {
		return
	}
	// Sign-in and sign-out change state too (a session cookie appears or disappears), so
	// they sit behind the same origin guard as every other write: no login CSRF (an
	// attacker's page signing the victim into the attacker's account) and no forced logout.
	mux.Handle("POST /v1/auth/login", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handleLogin(w, r, opts) }), opts))
	mux.Handle("POST /v1/auth/logout", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handleLogout(w, r, opts) }), opts))
	mux.Handle("GET /v1/auth/me", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		writeJSON(w, http.StatusOK, loginResponse{Admin: toAdminDTO(s), ExpiresAt: s.ExpiresAt.UTC().Format(time.RFC3339)})
	}))
	registerAccountSecurityRoutes(mux, opts)
}

func registerAlertRoutes(mux *http.ServeMux, opts Options) {
	if opts.Alerts == nil || opts.Auth == nil {
		return
	}
	mux.Handle("GET /v1/alerts", requireCap(opts, auth.CapAlertsRead, "role cannot read alerts", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListAlerts(w, r, opts, s.TenantID)
	}))
	mux.Handle("GET /v1/alerts/{id}", requireCap(opts, auth.CapAlertsRead, "role cannot read alerts", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleGetAlert(w, r, opts, s.TenantID)
	}))
	// The origin guard sits in front of the session so a cross-site request is dropped
	// before any credentialed work happens.
	mux.Handle("POST /v1/alerts/{id}/acknowledge", requireWriteOrigin(requireCap(opts, auth.CapAlertsAck, "role cannot acknowledge alerts", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleAcknowledgeAlert(w, r, opts, s)
	}), opts))
}

func registerAuditRoutes(mux *http.ServeMux, opts Options) {
	if opts.Audit == nil || opts.Auth == nil {
		return
	}
	// The audit trail is readable by the roles that own it; RLS still pins the tenant.
	mux.Handle("GET /v1/audit-events", requireCap(opts, auth.CapAuditRead, "this role cannot read the audit log", func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListAuditEvents(w, r, opts, s.TenantID)
	}))
}

func registerTaxonomyRoutes(mux *http.ServeMux, opts Options) {
	if opts.Taxonomy == nil || opts.Auth == nil {
		return
	}
	const reason = "role cannot read devices"
	mux.Handle("GET /v1/tenant", requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleTenant(w, r, opts, s.TenantID)
	}))
	mux.Handle("GET /v1/sites", requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListSites(w, r, opts, s.TenantID)
	}))
	mux.Handle("GET /v1/groups", requireCap(opts, auth.CapDevicesRead, reason, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		handleListGroups(w, r, opts, s.TenantID)
	}))
}

func registerDeviceRoutes(mux *http.ServeMux, opts Options) {
	switch {
	case opts.Devices != nil && opts.Auth != nil:
		// Certificate health only needs an optional summary reader; the handler degrades to
		// expiries when the store cannot count credentials.
		mux.Handle("GET /v1/certificates", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, req *http.Request, s store.Session) {
			handleCertificates(w, req, opts, s)
		}))
		// The app snapshot lives in the agent store (same PG in production).
		if opts.Agent != nil {
			mux.Handle("GET /v1/devices/{id}/apps", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, req *http.Request, s store.Session) {
				handleListDeviceApps(w, req, opts, s)
			}))
		}
		if _, ok := opts.Devices.(store.DeviceDetailReader); ok {
			mux.Handle("GET /v1/devices/{id}", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, req *http.Request, s store.Session) {
				handleGetDevice(w, req, opts, s)
			}))
		}
		registerDeviceLocationsRoute(mux, opts)
		registerDeviceMoveRoute(mux, opts)
		registerDeviceRetireRoute(mux, opts)
		mux.Handle("GET /v1/devices", requireCap(opts, auth.CapDevicesRead, "role cannot read devices", func(w http.ResponseWriter, r *http.Request, s store.Session) {
			// Operator identity travels with custody.read (ADR 0046), IMEI with devices.manage.
			handleListDevices(w, r, opts, s.TenantID, false, viewFor(s.Role))
		}))
	case opts.Devices != nil:
		mux.HandleFunc("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
			// Demo path: no session exists, so no capability can be proven — the operator
			// identity stays redacted and only holder_present is emitted.
			handleListDevices(w, r, opts, opts.TenantID, true, deviceView{})
		})
	}
}

// registerAgentRoutes mounts the endpoints the agent calls. They are the only product routes
// without a session: the agent proves itself with a one-time enrollment token or a device
// credential, never with an admin cookie.
func registerAgentRoutes(mux *http.ServeMux, opts Options) {
	// The agent's policy fetch and the command-status summary live in their own file; one
	// call keeps this shared file's diff to a single added line (ADR 0036).
	registerPolicyExpiryRoutes(mux, opts)
	if opts.Enrollment == nil {
		return
	}
	mux.HandleFunc("POST /v1/agent/enroll", func(w http.ResponseWriter, req *http.Request) {
		handleAgentEnroll(w, req, opts)
	})
	// The USB script asks whether the handset really arrived, with the token it just used.
	if results, ok := opts.Enrollment.(store.EnrollmentResulter); ok {
		mux.HandleFunc("POST /v1/agent/enroll/result", func(w http.ResponseWriter, req *http.Request) {
			handleEnrollmentResult(w, req, opts, results)
		})
	}
	// The attestation nonce is issued before the key exists (ADR 0032 §2).
	mux.HandleFunc("POST /v1/agent/enroll/begin", func(w http.ResponseWriter, req *http.Request) {
		handleAgentEnrollBegin(w, req, opts)
	})
	if opts.Agent == nil {
		return
	}
	mux.Handle("POST /v1/agent/heartbeat", requireDeviceOrReleasing(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
		handleAgentHeartbeat(w, req, opts, dev)
	}))
	mux.Handle("GET /v1/agent/commands", requireDeviceOrReleasing(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
		handleClaimCommands(w, req, opts, dev)
	}))
	mux.Handle("POST /v1/agent/commands/{id}/ack", requireDevice(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
		handleAckCommand(w, req, opts, dev)
	}))
	// Doorbell long-poll and the outbox upload (ADR 0031, agent-v1 §5/§8): same identity,
	// same requireDevice, no authority of their own.
	mux.Handle("POST /v1/agent/signal", requireDeviceOrReleasing(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
		handleAgentSignal(w, req, opts, dev)
	}))
	mux.Handle("POST /v1/agent/events", requireDevice(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
		handleAgentUploadEvents(w, req, opts, dev)
	}))
	// Installed-application inventory (roadmap Fase 1): a full snapshot per report.
	mux.Handle("POST /v1/agent/inventory", requireDevice(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
		handleAgentInventory(w, req, opts, dev)
	}))
	// Renewal rotates the client certificate; the current device credential authenticates it.
	if opts.DeviceIssuer != nil {
		mux.Handle("POST /v1/agent/credentials/renew/begin", requireDevice(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
			handleRenewCredentialBegin(w, req, opts, dev)
		}))
		mux.Handle("POST /v1/agent/credentials/renew", requireDevice(opts, func(w http.ResponseWriter, req *http.Request, dev store.EnrolledDevice) {
			handleRenewCredential(w, req, opts, dev)
		}))
	}
}
