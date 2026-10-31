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
}

type statusResponse struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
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

type adminDTO struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	TenantID    string `json:"tenant_id"`
}

type loginResponse struct {
	Admin     adminDTO `json:"admin"`
	ExpiresAt string   `json:"expires_at"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	TOTPCode string `json:"totp_code"`
}

// New builds the router. Authenticated product routes exist only when Auth is set.
func New(opts Options) http.Handler {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 8 * time.Hour
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case opts.Auth != nil && opts.Devices != nil:
			writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Reason: "authenticated read API; write operations are not implemented"})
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
		mux.HandleFunc("OPTIONS /v1/devices", func(w http.ResponseWriter, r *http.Request) {
			if !allowDevOrigin(w, r) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	return mux
}

func toAdminDTO(s store.Session) adminDTO {
	return adminDTO{ID: s.AdminID, Email: s.Email, DisplayName: s.DisplayName, Role: s.Role, TenantID: s.TenantID}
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

func handleLogin(w http.ResponseWriter, r *http.Request, opts Options) {
	var req loginRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with email, password and totp_code"})
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// One generic failure answer: never reveal whether the email exists.
	admin, err := opts.Auth.FindAdminByEmail(ctx, email)
	if err != nil && !errors.Is(err, store.ErrAdminNotFound) {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	stored := auth.DecoyHash
	if err == nil {
		stored = admin.PasswordHash
	}
	passwordOK, verr := auth.VerifyPassword(stored, req.Password)
	if verr != nil && !errors.Is(verr, auth.ErrInvalidHash) {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	if err != nil || !passwordOK || !admin.Active {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "invalid credentials or code"})
		return
	}
	if terr := auth.VerifyTOTP(admin.TOTPSecret, req.TOTPCode, opts.Now()); terr != nil {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "invalid credentials or code"})
		return
	}
	if _, ok := auth.ParseRole(admin.Role); !ok {
		writeJSON(w, http.StatusUnauthorized, statusResponse{Status: "unauthenticated", Reason: "invalid credentials or code"})
		return
	}

	token, hash, err := auth.NewSessionToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	expires := opts.Now().Add(opts.SessionTTL)
	if err := opts.Auth.CreateSession(ctx, admin.TenantID, admin.ID, hash, expires); err != nil {
		writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: secureCookie(r), Expires: expires, MaxAge: int(opts.SessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, loginResponse{
		Admin:     adminDTO{ID: admin.ID, Email: admin.Email, DisplayName: admin.DisplayName, Role: admin.Role, TenantID: admin.TenantID},
		ExpiresAt: expires.UTC().Format(time.RFC3339),
	})
}

func handleLogout(w http.ResponseWriter, r *http.Request, opts Options) {
	if cookie, err := r.Cookie(SessionCookie); err == nil && cookie.Value != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if err := opts.Auth.RevokeSession(ctx, auth.HashToken(cookie.Value)); err != nil {
			writeJSON(w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-out failed"})
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secureCookie(r),
	})
	w.WriteHeader(http.StatusNoContent)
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
		allowDevOrigin(w, r)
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

// allowDevOrigin echoes back a loopback development origin. It never permits credentials.
func allowDevOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host != "localhost" && host != "127.0.0.1" {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Vary", "Origin")
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
