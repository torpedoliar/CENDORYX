package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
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
	now := opts.Now()
	client := clientKey(r, opts)
	// The per-client budget is checked first: it is the cheapest layer and it must
	// also slow down requests that never reach the credential work.
	if opts.LoginLimiter != nil {
		if ok, retry := opts.LoginLimiter.Allowed(client); !ok {
			writeTooManyRequests(w, retry)
			return
		}
	}
	var req loginRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		if opts.LoginLimiter != nil {
			opts.LoginLimiter.Spend(client)
		}
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be JSON with email, password and totp_code"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// One normalised address drives both the account lookup and the throttle key, so
	// the two can never disagree about which account a request is about.
	email := auth.NormalizeEmail(req.Email)
	a := loginAttempt{w: w, r: r, opts: opts, now: now, client: client, email: email, key: auth.EmailKey(email)}
	a.run(ctx, req)
}

// loginAttempt is one sign-in try: the caller, the address being tried and the
// failures that address already carries.
type loginAttempt struct {
	w      http.ResponseWriter
	r      *http.Request
	opts   Options
	now    time.Time
	client string
	email  string
	key    []byte
}

func (a *loginAttempt) run(ctx context.Context, req loginRequest) {
	// The persisted throttle decides before any credential work, and it is keyed by
	// the submitted address alone: an address that does not exist is refused exactly
	// like a registered one, so the answer cannot be used to enumerate accounts.
	state, terr := a.opts.Auth.LoginThrottle(ctx, a.key)
	if terr != nil {
		slog.Error("sign-in throttling is unavailable", "error", terr)
		writeJSON(a.w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	if state.LockedAt(a.now) {
		writeTooManyRequests(a.w, state.LockedUntil.Sub(a.now))
		return
	}

	// One generic failure answer: never reveal whether the address exists.
	admin, err := a.opts.Auth.FindAdminByEmail(ctx, a.email)
	if err != nil && !errors.Is(err, store.ErrAdminNotFound) {
		slog.Error("sign-in lookup failed", "error", err)
		writeJSON(a.w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	stored := auth.DecoyHash
	if err == nil {
		stored = admin.PasswordHash
	}
	passwordOK, verr := auth.VerifyPassword(stored, req.Password)
	if verr != nil && !errors.Is(verr, auth.ErrInvalidHash) {
		slog.Error("password verification is misconfigured", "error", verr)
		writeJSON(a.w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	if err != nil || !passwordOK || !admin.Active {
		a.reject(ctx)
		return
	}
	if terr := auth.VerifyTOTP(admin.TOTPSecret, req.TOTPCode, a.now); terr != nil {
		a.reject(ctx)
		return
	}
	if _, ok := auth.ParseRole(admin.Role); !ok {
		a.reject(ctx)
		return
	}

	token, hash, err := auth.NewSessionToken()
	if err != nil {
		writeJSON(a.w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	expires := a.now.Add(a.opts.SessionTTL)
	if err := a.opts.Auth.CreateSession(ctx, admin.TenantID, admin.ID, hash, expires); err != nil {
		slog.Error("creating a session failed", "error", err)
		writeJSON(a.w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
		return
	}
	// The session exists; a failed reset only makes a later lockout stricter, so it
	// must not turn a successful sign-in into an error.
	if err := a.opts.Auth.ClearLoginFailures(ctx, a.key); err != nil {
		slog.Error("clearing failed sign-ins failed", "error", err)
	}
	if a.opts.LoginLimiter != nil {
		a.opts.LoginLimiter.Clear(a.client)
	}
	http.SetCookie(a.w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: secureCookie(a.r), Expires: expires, MaxAge: int(a.opts.SessionTTL.Seconds()),
	})
	writeJSON(a.w, http.StatusOK, loginResponse{
		Admin:     adminDTO{ID: admin.ID, Email: admin.Email, DisplayName: admin.DisplayName, Role: admin.Role, TenantID: admin.TenantID},
		ExpiresAt: expires.UTC().Format(time.RFC3339),
	})
}

// reject answers a failed credential check. It charges one unit of the caller's
// budget and records one failure against the address, which may start or extend a
// lock. The message stays identical whether or not the address exists.
func (a *loginAttempt) reject(ctx context.Context) {
	if a.opts.LoginLimiter != nil {
		a.opts.LoginLimiter.Spend(a.client)
	}
	body := statusResponse{Status: "unauthenticated", Reason: "invalid credentials or code"}
	// The store returns the exact count after applying the window, so the schedule
	// is computed here, once, from a number this attempt cannot have guessed.
	state, err := a.opts.Auth.RecordLoginFailure(ctx, a.key, a.now, a.opts.LoginPolicy.Window)
	if err != nil {
		// The attempt is already refused; losing the counter must not change that.
		slog.Error("recording a failed sign-in failed", "error", err)
		writeJSON(a.w, http.StatusUnauthorized, body)
		return
	}
	if lockFor := a.opts.LoginPolicy.Lockout(state.Failures); lockFor > 0 {
		if err := a.opts.Auth.LockLogin(ctx, a.key, a.now.Add(lockFor)); err != nil {
			slog.Error("locking an address after repeated failures failed", "error", err)
		} else {
			// Saying how long to wait is safe: an address that does not exist gets the
			// same answer, so this cannot reveal which addresses are registered.
			body.RetryAfterSeconds = secondsFor(lockFor)
		}
	}
	writeJSON(a.w, http.StatusUnauthorized, body)
}

// clientKey identifies the caller for the sign-in limiter. X-Forwarded-For is read
// only when the deployment declares a proxy: the header is otherwise client
// controlled, and honouring it would hand an attacker a fresh budget per request.
func clientKey(r *http.Request, opts Options) string {
	if opts.ClientIP != nil {
		return opts.ClientIP(r)
	}
	if opts.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if first = strings.TrimSpace(first); first != "" {
				return first
			}
		}
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// writeTooManyRequests refuses an attempt without saying anything about the account:
// either the caller spent its budget or the address is briefly locked.
func writeTooManyRequests(w http.ResponseWriter, retry time.Duration) {
	secs := secondsFor(retry)
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, statusResponse{
		Status:            "too_many_requests",
		Reason:            "too many failed sign-in attempts; try again later",
		RetryAfterSeconds: secs,
	})
}

// secondsFor rounds up so a caller is never told to retry while still blocked.
func secondsFor(d time.Duration) int {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		return 1
	}
	return secs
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
	// No Access-Control-Allow-Credentials: the demo endpoint is unauthenticated, and the
	// authenticated routes have no origin policy yet (ADR 0018, server/README.md).
	w.Header().Set("Vary", "Origin")
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
