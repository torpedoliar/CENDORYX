package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	defaultPageSize = 25
	maxPageSize     = 100
	DemoModeHeader  = "X-Cendoryx-Mode"
	DemoModeValue   = "demo-unauthenticated"
	SessionCookie   = "cendoryx_session"
)

// Options wires the API. When Auth is set, product endpoints require a session and
// ignore every client-supplied tenant. Devices alone keeps the unauthenticated demo
// path for local development (see ADR 0018).
type Options struct {
	Devices    store.Reader
	TenantID   string
	Auth       store.AuthStore
	SessionTTL time.Duration
	Now        func() time.Time

	// LoginPolicy decides when repeated failures start delaying an address. An
	// unusable value falls back to auth.DefaultLoginPolicy.
	LoginPolicy auth.LoginPolicy
	// LoginLimiter bounds failures per client. Nil disables that layer, which is
	// only appropriate for tests.
	LoginLimiter *ratelimit.Limiter
	// TrustProxy makes the sign-in limiter read the first X-Forwarded-For entry.
	// Leave it off unless a reverse proxy overwrites that header.
	TrustProxy bool
	// ClientIP overrides how the caller is identified; tests use it.
	ClientIP func(*http.Request) string
	// AllowedOrigins are the dashboard origins allowed to call the API with the session
	// cookie. Empty means same-origin only; the demo API keeps its loopback rule.
	AllowedOrigins []string
	// Taxonomy resolves tenant, site and group names. Mounted only with Auth, because
	// every route here takes its tenant from the session.
	Taxonomy store.TaxonomyReader
	// Alerts backs the read and acknowledge endpoints. Mounted only with Auth.
	Alerts store.AlertStore
	Audit  store.AuditStore
}

type statusResponse struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// RetryAfterSeconds is set when a failure just started or extended a lock, so
	// a person knows to wait instead of trying a sixth password.
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
}

type deviceDTO struct {
	ID                   string   `json:"id"`
	TenantID             string   `json:"tenant_id"`
	SiteID               string   `json:"site_id"`
	GroupID              string   `json:"group_id"`
	Name                 string   `json:"name"`
	Platform             string   `json:"platform"`
	ConnectionState      string   `json:"connection_state"`
	ComplianceState      string   `json:"compliance_state"`
	AttentionReasons     []string `json:"attention_reasons"`
	LastSeenAt           *string  `json:"last_seen_at,omitempty"`
	SerialNumber         *string  `json:"serial_number,omitempty"`
	BatteryPercent       *int     `json:"battery_percent,omitempty"`
	AppliedPolicyVersion *uint64  `json:"applied_policy_version,omitempty"`
}

type listDevicesResponse struct {
	Devices       []deviceDTO `json:"devices"`
	NextPageToken string      `json:"next_page_token"`
	Mode          string      `json:"mode,omitempty"`
}

// New builds the router. Authenticated product routes exist only when Auth is set.
func New(opts Options) http.Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 8 * time.Hour
	}
	if !opts.LoginPolicy.Valid() {
		opts.LoginPolicy = auth.DefaultLoginPolicy
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case opts.Auth != nil && opts.Devices != nil:
			writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Reason: "authenticated API; the only write is acknowledging alerts"})
		case opts.Devices != nil:
			writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Reason: "demo read API only; authentication is not implemented"})
		default:
			writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "not_ready", Reason: "database, authentication and agent gateway are not configured"})
		}
	})

	if opts.Auth != nil {
		mux.HandleFunc("POST /v1/auth/login", func(w http.ResponseWriter, r *http.Request) { handleLogin(w, r, opts) })
		mux.HandleFunc("POST /v1/auth/logout", func(w http.ResponseWriter, r *http.Request) { handleLogout(w, r, opts) })
		mux.Handle("GET /v1/auth/me", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			writeJSON(w, http.StatusOK, loginResponse{Admin: toAdminDTO(s), ExpiresAt: s.ExpiresAt.UTC().Format(time.RFC3339)})
		}))
	}
	if opts.Alerts != nil && opts.Auth != nil {
		canAck := func(w http.ResponseWriter, s store.Session) bool {
			if !auth.Role(s.Role).Can(auth.CapAlertsAck) {
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot acknowledge alerts"})
				return false
			}
			return true
		}
		canRead := func(w http.ResponseWriter, s store.Session) bool {
			if !auth.Role(s.Role).Can(auth.CapAlertsRead) {
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot read alerts"})
				return false
			}
			return true
		}
		mux.Handle("GET /v1/alerts", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canRead(w, s) {
				handleListAlerts(w, r, opts, s.TenantID)
			}
		}))
		mux.Handle("GET /v1/alerts/{id}", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canRead(w, s) {
				handleGetAlert(w, r, opts, s.TenantID)
			}
		}))
		// The only mutation: acknowledging an alert. The origin guard sits in front of the
		// session so a cross-site request is dropped before any credentialed work happens.
		mux.Handle("POST /v1/alerts/{id}/acknowledge", requireWriteOrigin(requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canAck(w, s) {
				handleAcknowledgeAlert(w, r, opts, s)
			}
		}), opts))
	}
	if opts.Audit != nil && opts.Auth != nil {
		// The audit trail is readable by the roles that own it; RLS still pins the tenant.
		mux.Handle("GET /v1/audit-events", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canReadAudit(w, s) {
				handleListAuditEvents(w, r, opts, s.TenantID)
			}
		}))
	}
	if opts.Taxonomy != nil && opts.Auth != nil {
		canRead := func(w http.ResponseWriter, s store.Session) bool {
			if !auth.Role(s.Role).Can(auth.CapDevicesRead) {
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot read devices"})
				return false
			}
			return true
		}
		mux.Handle("GET /v1/tenant", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canRead(w, s) {
				handleTenant(w, r, opts, s.TenantID)
			}
		}))
		mux.Handle("GET /v1/sites", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canRead(w, s) {
				handleListSites(w, r, opts, s.TenantID)
			}
		}))
		mux.Handle("GET /v1/groups", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if canRead(w, s) {
				handleListGroups(w, r, opts, s.TenantID)
			}
		}))
	}
	if opts.Devices != nil && opts.Auth != nil {
		mux.Handle("GET /v1/devices", requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
			if !auth.Role(s.Role).Can(auth.CapDevicesRead) {
				writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "role cannot read devices"})
				return
			}
			handleListDevices(w, r, opts, s.TenantID, false)
		}))
	} else if opts.Devices != nil {
		mux.HandleFunc("GET /v1/devices", func(w http.ResponseWriter, r *http.Request) {
			handleListDevices(w, r, opts, opts.TenantID, true)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	return withCORS(mux, opts)
}

// requireSession resolves the session cookie and hands the identity to the handler.
func requireSession(opts Options, next func(http.ResponseWriter, *http.Request, store.Session)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookie)
		if err != nil || cookie.Value == "" {
			writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "sign in required"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		sess, err := opts.Auth.LookupSession(ctx, auth.HashToken(cookie.Value))
		if err != nil {
			if errors.Is(err, store.ErrSessionInvalid) {
				writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "session is invalid or expired"})
				return
			}
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "session lookup failed"})
			return
		}
		next(w, r, sess)
	})
}

// secureCookie marks the cookie Secure when the connection is TLS, or when a reverse
// proxy terminated TLS. The proxy must set X-Forwarded-Proto and strip client-supplied
// values; otherwise a direct HTTP caller could weaken the flag.
func secureCookie(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// handleListDevices serves a tenant scope decided by the caller (session or config).
func handleListDevices(w http.ResponseWriter, r *http.Request, opts Options, tenantID string, demo bool) {
	q := r.URL.Query()
	pageSize, err := parsePageSize(q.Get("page_size"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: err.Error()})
		return
	}
	filter, ferr := parseFilter(q.Get("site_id"), q.Get("group_id"))
	if ferr != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: ferr.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page, err := opts.Devices.ListDevices(ctx, tenantID, filter, pageSize, q.Get("page_token"))
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidToken):
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "page_token is not valid"})
		case errors.Is(err, store.ErrInvalidTenant):
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "tenant scope is not configured correctly"})
		default:
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "device listing failed"})
		}
		return
	}
	out := listDevicesResponse{Devices: make([]deviceDTO, 0, len(page.Devices)), NextPageToken: page.NextToken}
	if demo {
		out.Mode = DemoModeValue
		w.Header().Set(DemoModeHeader, DemoModeValue)
	}
	for _, d := range page.Devices {
		dto := deviceDTO{
			ID: d.ID, TenantID: d.TenantID, SiteID: d.SiteID, GroupID: d.GroupID, Name: d.Name,
			Platform: d.Platform, ConnectionState: d.ConnectionState, ComplianceState: d.ComplianceState,
			AttentionReasons: d.AttentionReasons, SerialNumber: d.SerialNumber,
			BatteryPercent: d.BatteryPercent, AppliedPolicyVersion: d.AppliedPolicyVersion,
		}
		if dto.AttentionReasons == nil {
			dto.AttentionReasons = []string{}
		}
		if d.LastSeenAt != nil {
			s := d.LastSeenAt.UTC().Format(time.RFC3339)
			dto.LastSeenAt = &s
		}
		out.Devices = append(out.Devices, dto)
	}
	writeJSON(w, http.StatusOK, out)
}

func parseFilter(siteID, groupID string) (store.Filter, error) {
	f := store.Filter{SiteID: strings.TrimSpace(siteID), GroupID: strings.TrimSpace(groupID)}
	if f.SiteID != "" && !ids.IsUUID(f.SiteID) {
		return store.Filter{}, errors.New("site_id must be a UUID")
	}
	if f.GroupID != "" && !ids.IsUUID(f.GroupID) {
		return store.Filter{}, errors.New("group_id must be a UUID")
	}
	return f, nil
}

func parsePageSize(raw string) (int, error) {
	if raw == "" {
		return defaultPageSize, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, errors.New("page_size must be a positive integer")
	}
	if n > maxPageSize {
		return maxPageSize, nil
	}
	return n, nil
}

// withCORS decides whether a browser page on another origin may read the response, and
// whether it may attach the session cookie.
//
// Two rules, deliberately different:
//   - an origin the operator listed may call the API with credentials, because the
//     dashboard keeps its session in an HttpOnly cookie;
//   - the demo read API additionally answers any loopback origin, but never with
//     credentials, so a stray local page cannot attach cookies to it.
//
// Anything else gets no CORS header at all (the browser then refuses to expose the
// response) and a refused preflight.
func withCORS(next http.Handler, opts Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		allow, credentials := opts.corsFor(origin)
		if !allow {
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Vary", "Origin")
		if credentials {
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// corsFor answers the policy question for one origin.
func (o Options) corsFor(origin string) (allow, credentials bool) {
	for _, allowed := range o.AllowedOrigins {
		if origin == allowed {
			return true, true
		}
	}
	if o.Devices != nil && o.Auth == nil && isLoopbackOrigin(origin) {
		return true, false
	}
	return false, false
}

// isLoopbackOrigin reports whether origin is a development page served from this machine.
func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	return host == "localhost" || host == "127.0.0.1"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
