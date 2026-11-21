package httpapi

// Sign-in handling: the auth endpoints, the per-attempt throttle bookkeeping and the
// client identity used by the limiter. Read together with ADR 0019 (sessions),
// ADR 0020 (throttling) and ADR 0021 (one email normalisation rule).

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type adminDTO struct {
	ID          string `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	TenantID    string `json:"tenant_id"`
	// InstanceAdmin tells the dashboard to offer the installation settings (Task 2).
	InstanceAdmin bool `json:"instance_admin"`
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

func toAdminDTO(s store.Session) adminDTO {
	return adminDTO{ID: s.AdminID, Email: s.Email, DisplayName: s.DisplayName, Role: s.Role, TenantID: s.TenantID, InstanceAdmin: s.InstanceAdmin}
}

// handleLogin charges the caller's budget, then verifies password, code and role before
// creating a session and setting the cookie.
func handleLogin(w http.ResponseWriter, r *http.Request, opts Options) {
	now := opts.Now()
	client := clientKey(r, opts)
	// The per-client budget is checked first: it is the cheapest layer and it must
	// also slow down requests that never reach the credential work.
	if opts.LoginLimiter != nil {
		if ok, retry := opts.LoginLimiter.Take(client); !ok {
			writeTooManyRequests(w, retry)
			return
		}
	}
	var req loginRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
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
	state, terr := a.opts.Auth.LoginThrottleState(ctx, a.key)
	if terr != nil {
		a.serverError("sign-in throttling is unavailable", terr)
		return
	}
	if state.LockedAt(a.now) {
		writeTooManyRequests(a.w, state.LockedUntil.Sub(a.now))
		return
	}

	// One generic failure answer: never reveal whether the address exists.
	admin, err := a.opts.Auth.FindAdminByEmail(ctx, a.email)
	if err != nil && !errors.Is(err, store.ErrAdminNotFound) {
		a.serverError("sign-in lookup failed", err)
		return
	}
	stored := auth.DecoyHash
	if err == nil {
		stored = admin.PasswordHash
	}
	passwordOK, verr := auth.VerifyPassword(stored, req.Password)
	if verr != nil && !errors.Is(verr, auth.ErrInvalidHash) {
		a.serverError("password verification is misconfigured", verr)
		return
	}
	if err != nil || !passwordOK || !admin.Active {
		a.reject(ctx)
		return
	}
	// ADR 0051: TOTP is opt-in per administrator. A blank secret means the password alone
	// authenticates. An empty code for an account that DOES hold a secret is a distinct
	// answer so the client can show the code step only when one is truly needed; saying so
	// after a correct password reveals nothing to someone who does not already know it.
	if admin.TOTPSecret != "" {
		if strings.TrimSpace(req.TOTPCode) == "" {
			writeJSON(a.w, http.StatusUnauthorized, statusResponse{Status: "totp_required", Reason: "two-factor code required"})
			return
		}
		if terr := auth.VerifyTOTP(admin.TOTPSecret, req.TOTPCode, a.now); terr != nil {
			a.reject(ctx)
			return
		}
	}
	if _, ok := auth.ParseRole(admin.Role); !ok {
		a.reject(ctx)
		return
	}

	token, hash, err := auth.NewSessionToken()
	if err != nil {
		a.serverError("creating a session token failed", err)
		return
	}
	expires := a.now.Add(a.opts.sessionTTL())
	if err := a.opts.Auth.CreateSession(ctx, admin.TenantID, admin.ID, hash, expires); err != nil {
		a.serverError("creating a session failed", err)
		return
	}
	// ADR 0025: a successful sign-in is an admin action and lands in the audit trail. The
	// session and the audit row cannot share a transaction here, so the sign-in fails
	// closed: without its audit row the fresh session is revoked and the caller gets an
	// error. Failed attempts carry no trustworthy tenant and stay in the throttle table.
	if a.opts.Audit != nil {
		actor := store.AuditActor{Kind: "admin", Identifier: admin.Email, ID: admin.ID}
		details := map[string]string{"client": a.client, "two_factor": strconv.FormatBool(admin.TOTPSecret != "")}
		if err := a.opts.Audit.RecordAdminAudit(ctx, admin.TenantID, actor, "admin.login", details, a.now); err != nil {
			if rerr := a.opts.Auth.RevokeSession(ctx, hash); rerr != nil {
				slog.Error("revoking an unaudited session failed", "error", rerr)
			}
			a.serverError("recording the sign-in audit failed", err)
			return
		}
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
		Secure: secureCookie(a.r, a.opts), Expires: expires, MaxAge: int(a.opts.sessionTTL().Seconds()),
	})
	writeJSON(a.w, http.StatusOK, loginResponse{
		Admin:     adminDTO{ID: admin.ID, Email: admin.Email, DisplayName: admin.DisplayName, Role: admin.Role, TenantID: admin.TenantID, InstanceAdmin: admin.InstanceAdmin},
		ExpiresAt: expires.UTC().Format(time.RFC3339),
	})
}

// serverError answers a fault on our side and returns the attempt charge, so an outage
// does not drain every client's budget. The client learns nothing about the cause.
func (a *loginAttempt) serverError(reason string, err error) {
	if a.opts.LoginLimiter != nil {
		a.opts.LoginLimiter.Refund(a.client)
	}
	slog.Error(reason, "error", err)
	writeJSON(a.w, http.StatusInternalServerError, statusResponse{Status: "error", Reason: "sign-in failed"})
}

// reject answers a failed credential check. The attempt was already charged against the
// caller's budget when the request entered; here it is also recorded against the
// address, which may start or extend a lock. The message stays identical whether or not
// the address exists.
func (a *loginAttempt) reject(ctx context.Context) {
	body := statusResponse{Status: "unauthenticated", Reason: "invalid credentials or code"}
	// The store returns the exact count after applying the window, so the schedule
	// is computed here, once, from a number this attempt cannot have guessed.
	state, err := a.opts.Auth.RecordLoginFailure(ctx, a.key, a.now, a.opts.loginPolicy().Window)
	if err != nil {
		// The attempt is already refused; losing the counter must not change that.
		slog.Error("recording a failed sign-in failed", "error", err)
		writeJSON(a.w, http.StatusUnauthorized, body)
		return
	}
	if lockFor := a.opts.loginPolicy().Lockout(state.Failures); lockFor > 0 {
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
//
// The forwarded entry is used only when it parses as an IP address. Two reasons: junk
// would otherwise become an arbitrarily large map key (a header is up to 1 MiB, and the
// limiter keeps thousands of keys), and two spellings of the same IPv6 address would
// otherwise give one client two budgets. Anything unparseable falls back to the peer
// address, so a broken proxy weakens the layer instead of removing it.
func clientKey(r *http.Request, opts Options) string {
	if opts.ClientIP != nil {
		return opts.ClientIP(r)
	}
	// A TLS connection was terminated by this process, so no proxy stands in front of it
	// (the device listener): any forwarded header there is the client's own invention.
	if r.TLS == nil {
		// Trusted proxy addresses (Task 3) win over the hop count: they hold however the
		// chain in front of the API changes, and a direct caller can never spoof them.
		if nets := opts.trustedProxies(); len(nets) > 0 {
			return proxiedClient(r, nets)
		}
		if opts.TrustProxy {
			if ip := forwardedClient(r.Header.Values("X-Forwarded-For"), opts.TrustProxyHops); ip != "" {
				return ip
			}
		}
	}
	return canonicalHost(r.RemoteAddr)
}

// forwardedClient picks the address the trusted proxies saw. Every proxy APPENDS the peer
// it received the request from, so with N trusted proxies in front of the API the client
// is the N-th entry from the right; everything left of it is client-controlled and is
// never used (taking the first entry let a client mint a fresh limiter budget per
// request). hops < 1 is treated as one proxy. Too few entries or junk yields "".
func forwardedClient(headers []string, hops int) string {
	if hops < 1 {
		hops = 1
	}
	var entries []string
	for _, h := range headers {
		entries = append(entries, strings.Split(h, ",")...)
	}
	idx := len(entries) - hops
	if idx < 0 || len(entries) == 0 {
		return ""
	}
	if ip := net.ParseIP(strings.TrimSpace(entries[idx])); ip != nil {
		return ip.String()
	}
	return ""
}

// canonicalHost strips the port and normalises an IP, so the same peer always maps to
// the same key.
func canonicalHost(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return host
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
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secureCookie(r, opts),
	})
	w.WriteHeader(http.StatusNoContent)
}
