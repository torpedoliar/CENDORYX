package licenseserver

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

const SessionCookie = "cendoryx_license_session"

type Options struct {
	Store           Store
	Authority       *Authority
	Box             *secretbox.Box
	ReleaseKeys     license.KeyRing
	DataDir         string
	BootstrapPath   string
	DatabaseURL     string
	PgDumpPath      string
	BackupDumpFunc  func(context.Context, string) error
	AllowedOrigins  []string
	TrustProxy      bool
	TrustProxyHops  int
	TrustedProxies  []netip.Prefix
	trustedProxies  *trustedProxyCache
	CookieSecure    bool
	PublicURL       string
	SessionTTL      time.Duration
	LoginPolicy     auth.LoginPolicy
	LoginLimiter    *ratelimit.Limiter
	DownloadLimiter *ratelimit.Limiter
	// RegistrationLimiter bounds unauthenticated registration attempts per client IP.
	RegistrationLimiter  *ratelimit.Limiter
	ReadinessStaleWindow time.Duration
	Now                  func() time.Time
	CheckReady           func(context.Context) error
	UpdaterURL           string
	UpdaterToken         string
}

type trustedProxyCache struct {
	mu   sync.RWMutex
	nets []netip.Prefix
}

func (c *trustedProxyCache) get() []netip.Prefix {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.nets) == 0 {
		return nil
	}
	out := make([]netip.Prefix, len(c.nets))
	copy(out, c.nets)
	return out
}

func (c *trustedProxyCache) set(nets []netip.Prefix) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(nets) == 0 {
		c.nets = nil
		return
	}
	cp := make([]netip.Prefix, len(nets))
	copy(cp, nets)
	c.nets = cp
}

func (o Options) effectiveTrustedProxies() []netip.Prefix {
	if o.trustedProxies != nil {
		return o.trustedProxies.get()
	}
	return o.TrustedProxies
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now().UTC()
	}
	return time.Now().UTC()
}

func (o Options) sessionTTL() time.Duration {
	if o.SessionTTL > 0 {
		return o.SessionTTL
	}
	return 8 * time.Hour
}

func (o Options) loginPolicy() auth.LoginPolicy {
	if o.LoginPolicy.Valid() {
		return o.LoginPolicy
	}
	return auth.DefaultLoginPolicy
}

func (o Options) readinessStaleWindow() time.Duration {
	if o.ReadinessStaleWindow > 0 {
		return o.ReadinessStaleWindow
	}
	return ReadinessStaleWindow
}

func NewHandler(opts Options) http.Handler {
	if opts.LoginLimiter == nil {
		opts.LoginLimiter = ratelimit.New(15, 30)
	}
	if opts.DownloadLimiter == nil {
		opts.DownloadLimiter = ratelimit.New(12, 30)
	}
	if opts.RegistrationLimiter == nil {
		opts.RegistrationLimiter = ratelimit.New(10, 20)
	}
	opts.trustedProxies = &trustedProxyCache{}
	if len(opts.TrustedProxies) > 0 {
		opts.trustedProxies.set(opts.TrustedProxies)
	}
	if opts.Store != nil {
		if pub, err := readPublicSettings(context.Background(), opts.Store, opts.DataDir); err == nil && pub.TrustedProxies != "" {
			if nets, perr := ParseTrustedProxies(pub.TrustedProxies); perr == nil {
				opts.trustedProxies.set(nets)
			}
		}
	}
	if len(opts.effectiveTrustedProxies()) == 0 && opts.TrustProxy {
		slog.Warn("CENDORYX_CENTRAL_TRUST_PROXY hop mode is deprecated; configure network.trusted_proxies with explicit IP/CIDR entries")
	}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if opts.CheckReady != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			if err := opts.CheckReady(ctx); err != nil {
				writeError(w, http.StatusServiceUnavailable, "not_ready", "database unavailable")
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("GET /v1/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, buildinfo.Current())
	})

	// Auth routes (2FA mandatory)
	mux.Handle("POST /v1/auth/login", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleLogin(w, r, opts)
	})))
	mux.Handle("POST /v1/auth/logout", requireWriteOrigin(opts, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleLogout(w, r, opts)
	})))
	mux.Handle("GET /v1/auth/me", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, op Operator) {
		writeJSON(w, http.StatusOK, map[string]any{
			"operator":                 op,
			"totp_enrollment_required": op.Role != RoleViewer && !op.TOTPEnabled && !op.TotpDeferred,
		})
	}))

	// Operator management (owner only)
	mux.Handle("GET /v1/operators", requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		ops, err := opts.Store.ListOperators(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list operators")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"operators": ops})
	}))
	mux.Handle("POST /v1/operators", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			Email       string `json:"email"`
			DisplayName string `json:"display_name"`
			Role        string `json:"role"`
			Password    string `json:"password"`
			Enable2FA   bool   `json:"enable_2fa"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		email := auth.NormalizeEmail(req.Email)
		if !strings.Contains(email, "@") || len(email) > 254 || strings.TrimSpace(req.DisplayName) == "" || len(req.DisplayName) > 200 {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid email and display_name (1..200 chars) are required")
			return
		}
		if !ValidRole(req.Role) {
			writeError(w, http.StatusBadRequest, "invalid_request", "role must be owner, operator, or viewer")
			return
		}
		if (req.Role == RoleOwner || req.Role == RoleOperator) && !req.Enable2FA {
			writeError(w, http.StatusBadRequest, "totp_required", "2FA TOTP is mandatory for owner and operator roles")
			return
		}
		passHash, err := auth.HashPassword(req.Password)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		var totpSecret, sealed string
		if req.Enable2FA {
			sec, err := auth.NewTOTPSecret()
			if err != nil {
				writeError(w, http.StatusInternalServerError, "error", "failed to generate 2FA secret")
				return
			}
			s, err := opts.Box.Seal([]byte(sec), operatorTOTPLabel(email))
			if err != nil {
				writeError(w, http.StatusInternalServerError, "error", "failed to seal 2FA secret")
				return
			}
			totpSecret, sealed = sec, s
		}
		now := opts.now()
		op, err := opts.Store.CreateOperator(r.Context(), OperatorCreate{
			Email:            email,
			DisplayName:      req.DisplayName,
			Role:             req.Role,
			PasswordHash:     passHash,
			TOTPSecretSealed: sealed,
		}, now)
		if errors.Is(err, ErrDuplicate) {
			writeError(w, http.StatusConflict, "duplicate", "operator email already exists")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to create operator")
			return
		}
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "operator.create", TargetType: "operator", TargetID: op.ID,
			Details: mustAuditJSON(map[string]any{"email": op.Email, "role": op.Role, "totp_enabled": op.TOTPEnabled}),
		})
		resp := map[string]any{"operator": op}
		if totpSecret != "" {
			resp["totp_secret"] = totpSecret
			resp["otpauth_uri"] = fmt.Sprintf("otpauth://totp/Cendoryx%%20License%%20Server:%s?secret=%s&issuer=Cendoryx+License+Server", url.QueryEscape(op.Email), totpSecret)
		}
		writeJSON(w, http.StatusCreated, resp)
	})))
	mux.Handle("PATCH /v1/operators/{id}", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid operator id")
			return
		}
		var req struct {
			DisplayName *string `json:"display_name"`
			Role        *string `json:"role"`
			Active      *bool   `json:"active"`
			Reset2FA    bool    `json:"reset_2fa"`
			Password    string  `json:"password"`
			TOTPCode    string  `json:"totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if req.Role != nil && !ValidRole(*req.Role) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid role")
			return
		}
		if req.DisplayName != nil && (strings.TrimSpace(*req.DisplayName) == "" || len(*req.DisplayName) > 200) {
			writeError(w, http.StatusBadRequest, "invalid_request", "display_name must be 1..200 chars")
			return
		}
		if id == actor.ID && req.Active != nil && !*req.Active {
			writeError(w, http.StatusConflict, "invalid_operation", "cannot deactivate your own operator account")
			return
		}
		existing, err := opts.Store.GetOperator(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "operator not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load operator")
			return
		}
		now := opts.now()
		needsStepUp := req.Reset2FA || (req.Role != nil && *req.Role == RoleOwner) || (existing.Role == RoleOwner && (req.Role != nil || req.Active != nil))
		if needsStepUp {
			denyStepUpAudit := func(reason string) {
				details := map[string]any{
					"reason":      reason,
					"target_role": existing.Role,
					"reset_2fa":   req.Reset2FA,
				}
				if req.Role != nil {
					details["requested_role"] = *req.Role
				}
				if req.Active != nil {
					details["requested_active"] = *req.Active
				}
				_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
					OccurredAt: now,
					ActorType:  "operator",
					ActorID:    actor.ID,
					ActorLabel: actor.Email,
					Action:     "operator.step_up_denied",
					TargetType: "operator",
					TargetID:   existing.ID,
					Details:    mustAuditJSON(details),
				})
			}
			if !operatorPasswordMatches(actor, req.Password) {
				denyStepUpAudit("invalid_password")
				writeError(w, http.StatusUnauthorized, "unauthenticated", "current password is required")
				return
			}
			if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, actor, req.TOTPCode, now); err != nil {
				if errors.Is(err, auth.ErrInvalidTOTP) {
					denyStepUpAudit("invalid_totp")
					writeError(w, http.StatusUnauthorized, "unauthenticated", "valid authenticator code is required")
					return
				}
				writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
				return
			}
		}
		upd := OperatorUpdate{DisplayName: req.DisplayName, Role: req.Role, Active: req.Active}
		if req.Reset2FA {
			empty := ""
			upd.TOTPSecretSealed = &empty
		}
		op, err := opts.Store.UpdateOperator(r.Context(), id, upd, now)
		if errors.Is(err, ErrLastOwner) {
			writeError(w, http.StatusConflict, "last_owner", err.Error())
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "operator not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to update operator")
			return
		}
		if req.Reset2FA {
			_ = opts.Store.RevokeOperatorSessions(r.Context(), id)
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
				Action: "operator.2fa_reset", TargetType: "operator", TargetID: op.ID,
				Details: mustAuditJSON(map[string]any{"email": op.Email, "role": op.Role, "active": op.Active}),
			})
		} else {
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
				Action: "operator.update", TargetType: "operator", TargetID: op.ID,
				Details: mustAuditJSON(map[string]any{"role": op.Role, "active": op.Active}),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"operator": op})
	})))

	// Customers
	mux.Handle("GET /v1/customers", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		list, err := opts.Store.ListCustomers(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list customers")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"customers": list})
	}))
	mux.Handle("POST /v1/customers", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req CustomerInput
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if strings.TrimSpace(req.Name) == "" || len(req.Name) > 200 {
			writeError(w, http.StatusBadRequest, "invalid_request", "customer name is required (<= 200 chars)")
			return
		}
		if len(req.Notes) > 2000 {
			writeError(w, http.StatusBadRequest, "invalid_request", "customer notes must be <= 2000 chars")
			return
		}
		if len(req.ContactName) > 200 || len(req.ContactEmail) > 254 {
			writeError(w, http.StatusBadRequest, "invalid_request", "contact_name (<= 200) and contact_email (<= 254) length exceeded")
			return
		}
		if utf8.RuneCountInString(trimmedOr(req.SupportName, "")) > 100 || utf8.RuneCountInString(trimmedOr(req.SupportPhone, "")) > 40 {
			writeError(w, http.StatusBadRequest, "invalid_request", "support_name (<= 100) and support_phone (<= 40) length exceeded")
			return
		}
		c, err := opts.Store.CreateCustomer(r.Context(), req, actor.ID, actor.Email, opts.now())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to create customer")
			return
		}
		writeJSON(w, http.StatusCreated, c)
	})))
	mux.Handle("PATCH /v1/customers/{id}", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid customer id")
			return
		}
		var req CustomerInput
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if len(req.Name) > 200 {
			writeError(w, http.StatusBadRequest, "invalid_request", "customer name must be <= 200 chars")
			return
		}
		if len(req.Notes) > 2000 {
			writeError(w, http.StatusBadRequest, "invalid_request", "customer notes must be <= 2000 chars")
			return
		}
		if len(req.ContactName) > 200 || len(req.ContactEmail) > 254 {
			writeError(w, http.StatusBadRequest, "invalid_request", "contact_name (<= 200) and contact_email (<= 254) length exceeded")
			return
		}
		if utf8.RuneCountInString(trimmedOr(req.SupportName, "")) > 100 || utf8.RuneCountInString(trimmedOr(req.SupportPhone, "")) > 40 {
			writeError(w, http.StatusBadRequest, "invalid_request", "support_name (<= 100) and support_phone (<= 40) length exceeded")
			return
		}
		c, err := opts.Store.UpdateCustomer(r.Context(), id, req, actor.ID, actor.Email, opts.now())
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "customer not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to update customer")
			return
		}
		writeJSON(w, http.StatusOK, c)
	})))

	// Activation codes (operator/owner)
	mux.Handle("GET /v1/activation-codes", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		list, err := opts.Store.ListActivationCodes(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list activation codes")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"activation_codes": list})
	}))
	mux.Handle("POST /v1/activation-codes", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			CustomerID     string `json:"customer_id"`
			Label          string `json:"label"`
			Seats          int    `json:"seats"`
			Edition        string `json:"edition"`
			Term           string `json:"term"`
			DurationMonths int    `json:"duration_months"`
			ValidHours     int    `json:"valid_hours"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		custID := ids.Normalize(req.CustomerID)
		if !ids.IsUUID(custID) || req.Seats < 1 || req.Seats > 1_000_000 || !license.Editions[req.Edition] || !license.Terms[req.Term] {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid customer_id, seats (1..1000000), edition, and term are required")
			return
		}
		if len(req.Label) > 120 {
			writeError(w, http.StatusBadRequest, "invalid_request", "activation code label must be <= 120 chars")
			return
		}
		months := req.DurationMonths
		if months <= 0 {
			if req.Term == "monthly" {
				months = 1
			} else {
				months = 12
			}
		}
		if months > 120 {
			writeError(w, http.StatusBadRequest, "invalid_request", "duration_months must be <= 120")
			return
		}
		validHours := req.ValidHours
		if validHours <= 0 {
			validHours = 72
		}
		if validHours > 24*365 {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid_hours must be <= 8760")
			return
		}
		rawCode, err := generateActivationCode()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to generate code")
			return
		}
		now := opts.now()
		ac, err := opts.Store.CreateActivationCode(r.Context(), ActivationCodeCreate{
			CustomerID:     custID,
			CodeHash:       sha256HexString(normalizeActivationCode(rawCode)),
			CodePrefix:     rawCode[:9],
			Label:          req.Label,
			Seats:          req.Seats,
			Edition:        req.Edition,
			Term:           req.Term,
			DurationMonths: months,
			ExpiresAt:      now.Add(time.Duration(validHours) * time.Hour),
			CreatedBy:      actor.ID,
			ActorLabel:     actor.Email,
		}, now)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "customer not found")
			return
		}
		if errors.Is(err, ErrCustomerInactive) {
			writeError(w, http.StatusConflict, "customer_inactive", "customer is inactive")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to create activation code")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"code":            rawCode,
			"activation_code": ac,
		})
	})))
	mux.Handle("POST /v1/activation-codes/{id}/revoke", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid activation code id")
			return
		}
		ac, err := opts.Store.RevokeActivationCode(r.Context(), id, actor.ID, actor.Email, opts.now())
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "activation code not found")
		case errors.Is(err, ErrCodeUsed):
			writeError(w, http.StatusConflict, "code_used", "activation code already redeemed")
		case errors.Is(err, ErrAlreadyRevoked):
			writeError(w, http.StatusConflict, "already_revoked", "activation code already revoked")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to revoke activation code")
		default:
			writeJSON(w, http.StatusOK, ac)
		}
	})))

	// Installations & license issuance/revocation
	mux.Handle("GET /v1/installations", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		list, err := opts.Store.ListInstallations(r.Context(), opts.now())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list installations")
			return
		}
		reports, err := opts.Store.ListUpdateReports(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list installations")
			return
		}
		byInstallation := reportsByInstallation(reports)
		for i := range list {
			_, _, list[i].UpdateFailed = failedCustomerUpdate(list[i], byInstallation[list[i].ID])
		}
		writeJSON(w, http.StatusOK, map[string]any{"installations": redactInstallationsSignedFile(list)})
	}))
	mux.Handle("GET /v1/customers/{id}/installations", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid customer id")
			return
		}
		cust, err := opts.Store.GetCustomer(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "customer not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load customer")
			return
		}
		list, err := opts.Store.ListCustomerInstallations(r.Context(), id, opts.now())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list installations")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"customer": cust, "installations": redactInstallationsSignedFile(list)})
	}))
	// Activity is bound to (installation, customer) in the store query: the customer id comes
	// from the caller (URL) but the row only exists if that pair really belongs together, so a
	// viewer of one customer can never read another customer's trail by guessing ids.
	mux.Handle("GET /v1/installations/{id}/activity", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		customerID := ids.Normalize(r.URL.Query().Get("customer_id"))
		if !ids.IsUUID(id) || !ids.IsUUID(customerID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid installation and customer ids are required")
			return
		}
		inst, err := opts.Store.GetInstallation(r.Context(), id, opts.now())
		if errors.Is(err, ErrNotFound) || (err == nil && inst.CustomerID != customerID) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found for that customer")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		acts, err := opts.Store.ListInstallationActivity(r.Context(), id, customerID, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list activity")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"installation": redactInstallationSignedFile(inst), "activity": acts})
	}))
	mux.Handle("GET /v1/installations/{id}", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		inst, err := opts.Store.GetInstallation(r.Context(), id, opts.now())
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		writeJSON(w, http.StatusOK, redactInstallationSignedFile(inst))
	}))
	mux.Handle("POST /v1/installations/{id}/clear-warning", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		err := opts.Store.ClearDuplicateWarning(r.Context(), id, actor.ID, actor.Email, opts.now())
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to clear warning")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})))
	mux.Handle("POST /v1/installations/{id}/rekey", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		var req struct {
			Password       string                 `json:"password"`
			TOTPCode       string                 `json:"totp_code"`
			Reason         string                 `json:"reason"`
			CustomerID     string                 `json:"customer_id"`
			OfflineRequest *OfflineLicenseRequest `json:"offline_request"`
			PublicKey      string                 `json:"public_key"`
			KeyFingerprint string                 `json:"key_fingerprint"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if actor.TOTPSecretSealed == "" {
			writeError(w, http.StatusForbidden, "totp_required", "2FA TOTP must be enabled before rekeying installations")
			return
		}
		now := opts.now()
		denyAudit := func(denyReason string) {
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
				Action: "installation.rekey_denied", TargetType: "installation", TargetID: id,
				Details: mustAuditJSON(map[string]any{"reason": denyReason}),
			})
		}
		if !operatorPasswordMatches(actor, req.Password) {
			denyAudit("invalid_password")
			writeError(w, http.StatusUnauthorized, "unauthenticated", "current password is required")
			return
		}
		if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, actor, req.TOTPCode, now); err != nil {
			if errors.Is(err, auth.ErrInvalidTOTP) {
				denyAudit("invalid_totp")
				writeError(w, http.StatusUnauthorized, "unauthenticated", "valid authenticator code is required")
				return
			}
			writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" || len(req.Reason) > 500 || len(reason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "reason is required (1..500 chars)")
			return
		}
		custID := ""
		if strings.TrimSpace(req.CustomerID) != "" {
			custID = ids.Normalize(req.CustomerID)
			if !ids.IsUUID(custID) {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid customer_id")
				return
			}
		}
		var pubKey, keyFP string
		if req.OfflineRequest != nil {
			off := *req.OfflineRequest
			off.InstanceID = ids.Normalize(off.InstanceID)
			off.KeyFingerprint = strings.ToLower(strings.TrimSpace(off.KeyFingerprint))
			if off.InstanceID != id {
				writeError(w, http.StatusBadRequest, "invalid_request", "offline_request instance_id must match installation id")
				return
			}
			if _, err := VerifyOfflineRequest(off, now); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", "offline request verification failed: "+err.Error())
				return
			}
			pubKey = strings.TrimSpace(off.PublicKey)
			keyFP = off.KeyFingerprint
		} else {
			if _, err := parseEd25519PublicAndFingerprint(req.PublicKey, req.KeyFingerprint); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			pubKey = strings.TrimSpace(req.PublicKey)
			keyFP = strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
		}
		updated, rekeySet, err := opts.Store.RekeyInstallationWithSet(r.Context(), id, custID, pubKey, keyFP, reason, actor.ID, actor.Email, now, opts.Authority.SignLicenseV3)
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "installation or customer not found")
		case errors.Is(err, ErrCustomerInactive):
			writeError(w, http.StatusConflict, "customer_inactive", "customer is inactive")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to rekey installation")
		default:
			_ = rekeySet
			writeJSON(w, http.StatusOK, updated)
		}
	})))
	mux.Handle("POST /v1/installations/{id}/license-plan", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		var req struct {
			PlanRequest
			Kind string `json:"kind"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		switch req.Kind {
		case "":
		case LicenseKindTrial:
			if req.Action == "" {
				req.Action = "trial"
			}
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "kind must be empty or trial")
			return
		}
		plan, err := opts.Store.PlanLicenseChange(r.Context(), id, req.PlanRequest, opts.now())
		if err != nil {
			writePlanError(w, err, "failed to compute license plan")
			return
		}
		writeJSON(w, http.StatusOK, plan)
	})))
	mux.Handle("POST /v1/installations/{id}/licenses", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		var req struct {
			LicenseChangeExecRequest
			Kind     string `json:"kind"`
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		switch req.Kind {
		case "":
		case LicenseKindTrial:
			if req.Action == "" {
				req.Action = "trial"
			}
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "kind must be empty or trial")
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "license.issue_denied", "installation", id, now) {
			return
		}
		res, err := opts.Store.ExecuteLicenseChange(r.Context(), id, req.LicenseChangeExecRequest, opts.Authority.SignLicenseV3, opts.Authority.SignLicenseV2Payload, actor.ID, actor.Email, now)
		if err != nil {
			writePlanError(w, err, "failed to execute license change")
			return
		}
		writeLicenseChangeResult(w, http.StatusCreated, res)
	})))
	mux.Handle("POST /v1/installations/{id}/packages/{package_id}/void", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		pkgID := ids.Normalize(r.PathValue("package_id"))
		if !ids.IsUUID(id) || !ids.IsUUID(pkgID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation or package id")
			return
		}
		var req struct {
			VoidPackageExecRequest
			Reason   string `json:"reason"`
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" || len(reason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "void reason is required (1..500 chars)")
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "license.void_denied", "installation", id, now) {
			return
		}
		res, err := opts.Store.VoidInstallationPackage(r.Context(), id, pkgID, reason, req.VoidPackageExecRequest, opts.Authority.SignLicenseV3, actor.ID, actor.Email, now)
		if err != nil {
			writePlanError(w, err, "failed to void installation package")
			return
		}
		writeLicenseChangeResult(w, http.StatusOK, res)
	})))
	mux.Handle("GET /v1/installations/{id}/packages", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		now := opts.now()
		inst, err := opts.Store.GetInstallation(r.Context(), id, now)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		latestSet, err := opts.Store.LatestLicenseSet(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load latest license set")
			return
		}
		pkgs, err := opts.Store.ListLicensePackages(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list installation packages")
			return
		}
		writeJSON(w, http.StatusOK, BuildInstallationPackagesView(inst, latestSet, pkgs, now))
	}))
	mux.Handle("GET /v1/installations/{id}/license-sets", requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		if _, err := opts.Store.GetInstallation(r.Context(), id, opts.now()); err != nil {
			if errors.Is(err, ErrNotFound) {
				writeError(w, http.StatusNotFound, "not_found", "installation not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		sets, err := opts.Store.ListLicenseSets(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list license sets")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sets": sets})
	}))
	mux.Handle("GET /v1/installations/{id}/license-sets/latest", requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		if _, err := opts.Store.GetInstallation(r.Context(), id, opts.now()); err != nil {
			if errors.Is(err, ErrNotFound) {
				writeError(w, http.StatusNotFound, "not_found", "installation not found")
				return
			}
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		latest, err := opts.Store.LatestLicenseSet(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load latest license set")
			return
		}
		if latest == nil {
			writeError(w, http.StatusNotFound, "not_found", "no license set issued for installation")
			return
		}
		writeJSON(w, http.StatusOK, latest)
	}))
	mux.Handle("GET /v1/licenses", requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		q := r.URL.Query()
		custID := strings.TrimSpace(q.Get("customer_id"))
		if custID != "" {
			custID = ids.Normalize(custID)
			if !ids.IsUUID(custID) {
				writeError(w, http.StatusBadRequest, "invalid_request", "invalid customer_id")
				return
			}
		}
		status := strings.TrimSpace(q.Get("status"))
		switch status {
		case "", "aktif", "dicabut", "digantikan", "kedaluwarsa", "terpasang", "terbit_belum_diambil":
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid status filter")
			return
		}
		delivery := strings.TrimSpace(q.Get("delivery_state"))
		switch delivery {
		case "", "terpasang", "terbit_belum_diambil", "dicabut", "digantikan", "kedaluwarsa":
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid delivery_state filter")
			return
		}
		expiring := strings.TrimSpace(q.Get("expiring"))
		switch expiring {
		case "", "30d", "expired", "perpetual":
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid expiring filter")
			return
		}
		limit := 50
		if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 200 {
				writeError(w, http.StatusBadRequest, "invalid_request", "limit must be between 1 and 200")
				return
			}
			limit = n
		}
		offset := 0
		if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 {
				writeError(w, http.StatusBadRequest, "invalid_request", "offset must be >= 0")
				return
			}
			offset = n
		}
		search := strings.TrimSpace(q.Get("q"))
		if search == "" {
			search = strings.TrimSpace(q.Get("search"))
		}
		page, err := opts.Store.ListLicenses(r.Context(), GlobalLicenseFilter{
			Status:        status,
			DeliveryState: delivery,
			CustomerID:    custID,
			Expiring:      expiring,
			Query:         search,
			Limit:         limit,
			Offset:        offset,
		}, opts.now())
		if err != nil {
			slog.Error("list licenses failed", "error", err)
			writeError(w, http.StatusInternalServerError, "error", "failed to list licenses")
			return
		}
		writeJSON(w, http.StatusOK, page)
	}))
	// License history/detail. Operator role (not viewer): the detail carries the signed file.
	mux.Handle("GET /v1/installations/{id}/licenses", requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid installation id")
			return
		}
		now := opts.now()
		if _, err := opts.Store.GetInstallation(r.Context(), id, now); errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "installation not found")
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		list, err := opts.Store.ListInstallationLicenses(r.Context(), id)
		if err != nil {
			slog.Error("list licenses failed", "error", err)
			writeError(w, http.StatusInternalServerError, "error", "failed to list licenses")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"licenses": licenseViews(list, now, false)})
	}))
	loadLicense := func(w http.ResponseWriter, r *http.Request) (IssuedLicense, bool) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid license id")
			return IssuedLicense{}, false
		}
		lic, err := opts.Store.GetLicense(r.Context(), id)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "license not found")
			return IssuedLicense{}, false
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load license")
			return IssuedLicense{}, false
		}
		return lic, true
	}
	mux.Handle("GET /v1/licenses/{id}", requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		lic, ok := loadLicense(w, r)
		if !ok {
			return
		}
		now := opts.now()
		inst, err := opts.Store.GetInstallation(r.Context(), lic.InstallationID, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load installation")
			return
		}
		all, err := opts.Store.ListInstallationLicenses(r.Context(), lic.InstallationID)
		if err != nil {
			slog.Error("list licenses failed", "error", err)
			writeError(w, http.StatusInternalServerError, "error", "failed to list licenses")
			return
		}
		view := LicenseView{IssuedLicense: lic, Status: "digantikan"}
		for _, v := range licenseViews(all, now, true) {
			if v.ID == lic.ID {
				view = v
			}
		}
		// Delivery as the MDM would see it for THIS license: installed once the MDM reported an
		// issued_at at or after it; a license that is not the latest is never "waiting" to be picked up.
		delivery := "digantikan"
		switch view.Status {
		case "dicabut":
			delivery = "dicabut"
		case "kedaluwarsa":
			delivery = "kedaluwarsa"
		case "aktif":
			delivery = deliveryState(Installation{LatestLicense: &lic, InstalledIssuedAt: inst.InstalledIssuedAt})
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"license": view,
			"installation": map[string]any{
				"id": inst.ID, "name": inst.Name, "customer_id": inst.CustomerID, "customer_name": inst.CustomerName,
				"last_check_in_at": inst.LastCheckinAt, "installed_issued_at": inst.InstalledIssuedAt,
			},
			"delivery_state": delivery,
			"history":        licenseHistory(view),
		})
	}))
	mux.Handle("GET /v1/licenses/{id}/file", requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		lic, ok := loadLicense(w, r)
		if !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="license-`+lic.ID+`.json"`)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(lic.SignedFile)
	}))
	mux.Handle("POST /v1/licenses/{id}/revoke", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid license id")
			return
		}
		var req struct {
			Reason   string `json:"reason"`
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "license.revoke_denied", "license", id, now) {
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" || len(reason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "revocation reason is required (1..500 chars)")
			return
		}
		lic, err := opts.Store.RevokeLicense(r.Context(), id, reason, actor.ID, actor.Email, now)
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "license not found")
		case errors.Is(err, ErrAlreadyRevoked):
			writeError(w, http.StatusConflict, "already_revoked", "license already revoked")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to revoke license")
		default:
			writeJSON(w, http.StatusOK, lic)
		}
	})))

	// Offline request signing
	mux.Handle("POST /v1/offline/sign", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			CustomerID           string                `json:"customer_id"`
			Seats                int                   `json:"seats"`
			Edition              string                `json:"edition"`
			Term                 string                `json:"term"`
			Months               int                   `json:"months"`
			MaintenanceMonths    int                   `json:"maintenance_months"`
			AcknowledgeDowngrade bool                  `json:"acknowledge_downgrade"`
			ExpectedPlanHash     string                `json:"expected_plan_hash"`
			ExpectedFormat       int                   `json:"expected_format_version"`
			ConfirmRekey         bool                  `json:"confirm_rekey"` // accepted for JSON compat and strictly ignored
			RekeyReason          string                `json:"rekey_reason"`  // accepted for JSON compat and strictly ignored
			Password             string                `json:"password"`
			TOTPCode             string                `json:"totp_code"`
			Request              OfflineLicenseRequest `json:"request"`
			// Preview answers what signing would produce; it writes nothing and needs no step-up.
			Preview bool `json:"preview"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		custID := ids.Normalize(req.CustomerID)
		if !ids.IsUUID(custID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid customer_id is required")
			return
		}
		now := opts.now()
		req.Request.InstanceID = ids.Normalize(req.Request.InstanceID)
		req.Request.KeyFingerprint = strings.ToLower(strings.TrimSpace(req.Request.KeyFingerprint))
		if _, err := VerifyOfflineRequest(req.Request, now); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "offline request signature verification failed: "+err.Error())
			return
		}
		existing, gErr := opts.Store.GetInstallation(r.Context(), req.Request.InstanceID, now)
		if gErr != nil && !errors.Is(gErr, ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "error", "failed to look up installation")
			return
		}
		// A 0.3.0+ MDM holds v3 sets and refuses v2, also after this database lost its row.
		// server_version is covered by the request signature.
		v3 := (gErr == nil && existing.SupportsV3) || mdmSupportsV3(req.Request.ServerVersion)
		format := 2
		if v3 {
			format = license.SetFormatVersion
		}
		// The preview named one format. If the record changed since, refuse before step-up so the
		// operator looks again.
		if !req.Preview && req.ExpectedFormat != 0 && req.ExpectedFormat != format {
			writeError(w, http.StatusConflict, "plan_changed", "status instalasi berubah setelah pratinjau; muat ulang pratinjau sebelum menerbitkan")
			return
		}
		if v3 {
			if gErr != nil {
				if err := ValidateV2LicenseParams(req.Seats, req.Edition, req.Term, req.Months, req.MaintenanceMonths); err != nil {
					writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
					return
				}
			}
			// Step-up only after the cheap request checks: it consumes the TOTP step, so a
			// rejected request must not burn the operator's code.
			if !req.Preview && !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "license.offline_sign_denied", "installation", req.Request.InstanceID, now) {
				return
			}
			pkgs, lErr := opts.Store.ListLicensePackages(r.Context(), req.Request.InstanceID)
			if lErr != nil {
				writeError(w, http.StatusInternalServerError, "error", "failed to inspect installation packages")
				return
			}
			var activeBase *LicensePackageRecord
			for i := range pkgs {
				if pkgs[i].EndedAt == nil && pkgs[i].Kind == license.PackageKindBase {
					activeBase = &pkgs[i]
					break
				}
			}
			reqTerm := strings.TrimSpace(req.Term)
			termSwitch := activeBase != nil && (activeBase.Term == "perpetual") != (reqTerm == "perpetual")
			var planReq PlanRequest
			if activeBase != nil && !termSwitch {
				planReq = PlanRequest{
					Action:               "renew",
					PackageID:            activeBase.ID,
					Seats:                &req.Seats,
					Edition:              req.Edition,
					AcknowledgeDowngrade: req.AcknowledgeDowngrade,
					ConfirmConversion:    true,
				}
				if reqTerm == "perpetual" {
					planReq.MaintenanceMonths = &req.MaintenanceMonths
				} else {
					planReq.AddMonths = &req.Months
				}
			} else {
				// No base, or a term-family change: one "new" plan replaces the old base in
				// the same set (ReplaceBase), so a refused issue leaves nothing voided.
				planReq = PlanRequest{
					Action:               "new",
					Seats:                &req.Seats,
					Edition:              req.Edition,
					Term:                 reqTerm,
					Months:               &req.Months,
					MaintenanceMonths:    &req.MaintenanceMonths,
					AcknowledgeDowngrade: req.AcknowledgeDowngrade,
					ConfirmConversion:    true,
					replaceBase:          true,
				}
			}
			planReq.ExpectedPlanHash = req.ExpectedPlanHash
			exec := LicenseChangeExecRequest{PlanRequest: planReq, offline: &offlineSignRequest{customerID: custID, request: req.Request, preview: req.Preview}}
			res, execErr := opts.Store.ExecuteLicenseChange(r.Context(), req.Request.InstanceID, exec, opts.Authority.SignLicenseV3, opts.Authority.SignLicenseV2Payload, actor.ID, actor.Email, now)
			if execErr != nil {
				writeOfflineSignError(w, execErr)
				return
			}
			if req.Preview {
				writeJSON(w, http.StatusOK, map[string]any{"known": gErr == nil, "format_version": license.SetFormatVersion, "plan": res.Plan})
				return
			}
			updatedInst, _ := opts.Store.GetInstallation(r.Context(), req.Request.InstanceID, now)
			var rawSet json.RawMessage
			if res.Set != nil {
				rawSet = json.RawMessage(res.Set.SignedFile)
			}
			writeJSON(w, http.StatusCreated, map[string]any{
				"installation": updatedInst,
				"set":          res.Set,
				"license":      rawSet,
			})
			return
		}
		// Validate before step-up so a 400 does not consume the operator's TOTP step.
		if err := ValidateV2LicenseParams(req.Seats, req.Edition, req.Term, req.Months, req.MaintenanceMonths); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if req.Preview {
			writeJSON(w, http.StatusOK, map[string]any{"known": gErr == nil, "format_version": 2})
			return
		}
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "license.offline_sign_denied", "installation", req.Request.InstanceID, now) {
			return
		}
		lf, raw, keyID, err := opts.Authority.SignLicenseV2(req.Request.InstanceID, req.Request.KeyFingerprint, req.Seats, req.Edition, req.Term, req.Months, req.MaintenanceMonths, now)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		inst, lic, err := opts.Store.UpsertOfflineInstallationAndLicense(r.Context(), custID, req.Request, IssuedLicense{
			InstallationID:   req.Request.InstanceID,
			KeyID:            keyID,
			FormatVersion:    2,
			Seats:            lf.License.Seats,
			Edition:          lf.License.Edition,
			Term:             lf.License.Term,
			IssuedAt:         lf.License.IssuedAt,
			ExpiresAt:        lf.License.ExpiresAt,
			MaintenanceUntil: lf.License.MaintenanceUntil,
			SignedFile:       raw,
			IssuedBy:         actor.ID,
		}, actor.ID, actor.Email, now)
		if err != nil {
			writeOfflineSignError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"installation":   inst,
			"issued_license": lic,
			"license":        json.RawMessage(raw),
		})
	})))

	// Authority info & registration codes (Item 258, Task 2). Nothing here changes runtime
	// MDM trust: the fingerprint is informational until the MDM admin confirms it manually.
	mux.HandleFunc("GET /v1/authority/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, opts.Authority.TrustInfo())
	})
	mux.Handle("GET /v1/registration-codes", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		list, err := opts.Store.ListRegistrationCodes(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list registration codes")
			return
		}
		// public_url saja (bukan setelan lain): peran non-Pemilik memerlukannya untuk menyusun
		// Kode Koneksi. Kosong bila belum diisi atau gagal dibaca; UI tidak menebaknya.
		pubSet, _ := readPublicSettings(r.Context(), opts.Store, opts.DataDir)
		writeJSON(w, http.StatusOK, map[string]any{"registration_codes": list, "public_url": pubSet.PublicURL})
	}))
	mux.Handle("POST /v1/registration-codes", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			CustomerID   string `json:"customer_id"`
			Label        string `json:"label"`
			ValidMinutes int    `json:"valid_minutes"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		custID := ids.Normalize(req.CustomerID)
		if !ids.IsUUID(custID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid customer_id is required")
			return
		}
		if len(req.Label) > 120 {
			writeError(w, http.StatusBadRequest, "invalid_request", "registration code label must be <= 120 chars")
			return
		}
		validMinutes := req.ValidMinutes
		if validMinutes == 0 {
			validMinutes = 30
		}
		if validMinutes < 5 || validMinutes > 1440 {
			writeError(w, http.StatusBadRequest, "invalid_request", "valid_minutes must be between 5 and 1440")
			return
		}
		rawCode, err := generateRegistrationCode()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to generate code")
			return
		}
		now := opts.now()
		rc, err := opts.Store.CreateRegistrationCode(r.Context(), RegistrationCodeCreate{
			CustomerID: custID,
			CodeHash:   sha256HexString(normalizeRegistrationCode(rawCode)),
			Label:      req.Label,
			ExpiresAt:  now.Add(time.Duration(validMinutes) * time.Minute),
			CreatedBy:  actor.ID,
			ActorLabel: actor.Email,
		}, now)
		if errors.Is(err, ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "customer not found")
			return
		}
		if errors.Is(err, ErrCustomerInactive) {
			writeError(w, http.StatusConflict, "customer_inactive", "customer is inactive")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to create registration code")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"code":              rawCode,
			"registration_code": rc,
		})
	})))
	mux.Handle("POST /v1/registration-codes/{id}/revoke", requireWriteOrigin(opts, requireRole(opts, RoleOperator, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		id := ids.Normalize(r.PathValue("id"))
		if !ids.IsUUID(id) {
			writeError(w, http.StatusBadRequest, "invalid_request", "invalid registration code id")
			return
		}
		rc, err := opts.Store.RevokeRegistrationCode(r.Context(), id, actor.ID, actor.Email, opts.now())
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "registration code not found")
		case errors.Is(err, ErrCodeUsed):
			writeError(w, http.StatusConflict, "code_used", "registration code already redeemed")
		case errors.Is(err, ErrAlreadyRevoked):
			writeError(w, http.StatusConflict, "already_revoked", "registration code already revoked")
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to revoke registration code")
		default:
			writeJSON(w, http.StatusOK, rc)
		}
	})))

	// Authority keys & Audit
	mux.Handle("GET /v1/authority-keys", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		keys := opts.Authority.PublicKeys()
		pubSet, _ := readPublicSettings(r.Context(), opts.Store, opts.DataDir)
		writeJSON(w, http.StatusOK, map[string]any{
			"keys":                  keys,
			"active_key_id":         opts.Authority.ActiveKeyID(),
			"authority_fingerprint": opts.Authority.AuthorityFingerprint(),
			"embedded_license_keys": opts.Authority.EmbeddedKeysSnippet(),
			"recovery_pack_stale":   pubSet.RecoveryPackStale,
		})
	}))
	mux.Handle("POST /v1/authority-keys/prepare", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			Password      string `json:"password"`
			TOTPCode      string `json:"totp_code"`
			MinMDMVersion string `json:"min_mdm_version"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "authority_key.prepare_denied", "authority_key", opts.Authority.ActiveKeyID(), now) {
			return
		}
		minVer := strings.TrimSpace(req.MinMDMVersion)
		if minVer != "" {
			if _, _, _, _, ok := release.ParseSemver(minVer); !ok {
				writeError(w, http.StatusBadRequest, "invalid_request", "min_mdm_version must be valid semver (e.g. 0.3.0)")
				return
			}
			minVer = strings.TrimPrefix(minVer, "v")
		}
		rec, err := opts.Authority.PrepareKey(r.Context(), minVer, now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to prepare staged authority key")
			return
		}
		markRecoveryPackStale(r.Context(), opts.Store, actor.Email, now)
		snippet := opts.Authority.EmbeddedKeysSnippet()
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "authority_key.prepare", TargetType: "authority_key", TargetID: rec.KeyID,
			Details: mustAuditJSON(map[string]any{
				"key_id":          rec.KeyID,
				"public_key":      rec.PublicKey,
				"state":           rec.State,
				"min_mdm_version": rec.MinMDMVersion,
			}),
		})
		info, _ := opts.Authority.GetKey(rec.KeyID)
		writeJSON(w, http.StatusCreated, map[string]any{
			"key":                   info,
			"key_id":                rec.KeyID,
			"public_key":            rec.PublicKey,
			"active":                rec.Active,
			"state":                 rec.State,
			"min_mdm_version":       rec.MinMDMVersion,
			"prepared_at":           rec.PreparedAt,
			"created_at":            rec.CreatedAt,
			"embedded_license_keys": snippet,
			"env_snippet":           "CENDORYX_EMBEDDED_LICENSE_KEYS=" + snippet,
			"recovery_pack_stale":   true,
		})
	})))
	mux.Handle("GET /v1/authority-keys/{id}/readiness", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		keyID := strings.TrimSpace(r.PathValue("id"))
		info, ok := opts.Authority.GetKey(keyID)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "authority key not found")
			return
		}
		readiness, err := evaluateAuthorityKeyReadiness(r.Context(), opts.Store, info, opts.readinessStaleWindow(), opts.now())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to evaluate authority key readiness")
			return
		}
		writeJSON(w, http.StatusOK, readiness)
	}))
	mux.Handle("POST /v1/authority-keys/{id}/activate", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		keyID := strings.TrimSpace(r.PathValue("id"))
		var req struct {
			Password    string `json:"password"`
			TOTPCode    string `json:"totp_code"`
			Force       bool   `json:"force"`
			ForceReason string `json:"force_reason"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "authority_key.activate_denied", "authority_key", keyID, now) {
			return
		}
		info, ok := opts.Authority.GetKey(keyID)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "authority key not found")
			return
		}
		if info.State == KeyStateRevoked {
			writeError(w, http.StatusConflict, "key_revoked", "revoked authority key cannot be activated")
			return
		}
		readiness, forceReason, ok := evaluateAndGateAuthorityActivation(w, r, opts, info, req.Force, req.ForceReason, now)
		if !ok {
			return
		}
		prevID, prevState, rec, err := opts.Authority.ActivateKey(r.Context(), keyID, now)
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "authority key not found")
			return
		case errors.Is(err, ErrKeyRevoked):
			writeError(w, http.StatusConflict, "key_revoked", "revoked authority key cannot be activated")
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to activate authority key")
			return
		}
		markRecoveryPackStale(r.Context(), opts.Store, actor.Email, now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "authority_key.activate", TargetType: "authority_key", TargetID: rec.KeyID,
			Details: mustAuditJSON(map[string]any{
				"key_id":                 rec.KeyID,
				"previous_active_key_id": prevID,
				"previous_state":         prevState,
				"forced":                 req.Force,
				"force_reason":           forceReason,
				"readiness_counts":       readiness.Counts,
			}),
		})
		updatedInfo, _ := opts.Authority.GetKey(rec.KeyID)
		writeJSON(w, http.StatusOK, map[string]any{
			"key":                   updatedInfo,
			"active_key_id":         opts.Authority.ActiveKeyID(),
			"embedded_license_keys": opts.Authority.EmbeddedKeysSnippet(),
			"readiness":             readiness,
			"recovery_pack_stale":   true,
		})
	})))
	mux.Handle("POST /v1/authority-keys/{id}/retire", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		keyID := strings.TrimSpace(r.PathValue("id"))
		var req struct {
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
			Reason   string `json:"reason"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "authority_key.retire_denied", "authority_key", keyID, now) {
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if len(reason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "reason must be <= 500 chars")
			return
		}
		prevState, rec, err := opts.Authority.RetireKey(r.Context(), keyID, now)
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "authority key not found")
			return
		case errors.Is(err, ErrActiveKeyCannotRetire):
			writeError(w, http.StatusConflict, "cannot_retire_active_key", err.Error())
			return
		case errors.Is(err, ErrKeyRevoked):
			writeError(w, http.StatusConflict, "key_revoked", "revoked authority key cannot be retired")
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to retire authority key")
			return
		}
		markRecoveryPackStale(r.Context(), opts.Store, actor.Email, now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "authority_key.retire", TargetType: "authority_key", TargetID: rec.KeyID,
			Details: mustAuditJSON(map[string]any{"key_id": rec.KeyID, "previous_state": prevState, "reason": reason}),
		})
		updatedInfo, _ := opts.Authority.GetKey(rec.KeyID)
		writeJSON(w, http.StatusOK, map[string]any{
			"key":                   updatedInfo,
			"embedded_license_keys": opts.Authority.EmbeddedKeysSnippet(),
			"recovery_pack_stale":   true,
		})
	})))
	mux.Handle("POST /v1/authority-keys/{id}/revoke", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		keyID := strings.TrimSpace(r.PathValue("id"))
		var req struct {
			Password string `json:"password"`
			TOTPCode string `json:"totp_code"`
			Reason   string `json:"reason"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "authority_key.revoke_denied", "authority_key", keyID, now) {
			return
		}
		reason := strings.TrimSpace(req.Reason)
		if len(reason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "reason must be <= 500 chars")
			return
		}
		prevState, rec, err := opts.Authority.RevokeKey(r.Context(), keyID, now)
		switch {
		case errors.Is(err, ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "authority key not found")
			return
		case errors.Is(err, ErrActiveKeyCannotRevoke):
			writeError(w, http.StatusConflict, "active_key_cannot_be_revoked", err.Error())
			return
		case errors.Is(err, ErrAlreadyRevoked):
			writeError(w, http.StatusConflict, "already_revoked", "authority key is already revoked")
			return
		case err != nil:
			writeError(w, http.StatusInternalServerError, "error", "failed to revoke authority key")
			return
		}
		markRecoveryPackStale(r.Context(), opts.Store, actor.Email, now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "authority_key.revoke", TargetType: "authority_key", TargetID: rec.KeyID,
			Details: mustAuditJSON(map[string]any{"key_id": rec.KeyID, "previous_state": prevState, "reason": reason}),
		})
		updatedInfo, _ := opts.Authority.GetKey(rec.KeyID)
		writeJSON(w, http.StatusOK, map[string]any{
			"key":                   updatedInfo,
			"embedded_license_keys": opts.Authority.EmbeddedKeysSnippet(),
			"recovery_pack_stale":   true,
		})
	})))
	mux.Handle("POST /v1/authority-keys/rotate", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			Password    string `json:"password"`
			TOTPCode    string `json:"totp_code"`
			Force       bool   `json:"force"`
			ForceReason string `json:"force_reason"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		nextKeyID := opts.Authority.NextKeyID()
		if !verifyOperatorStepUp(w, r, opts, actor, req.Password, req.TOTPCode, "authority_key.rotate_denied", "authority_key", nextKeyID, now) {
			return
		}
		targetInfo := AuthorityKeyInfo{KeyID: nextKeyID, State: KeyStateStaged}
		readiness, forceReason, ok := evaluateAndGateAuthorityActivation(w, r, opts, targetInfo, req.Force, req.ForceReason, now)
		if !ok {
			return
		}
		prevID := opts.Authority.ActiveKeyID()
		rec, err := opts.Authority.RotateKey(r.Context(), now)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to rotate authority key")
			return
		}
		markRecoveryPackStale(r.Context(), opts.Store, actor.Email, now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "authority_key.rotate", TargetType: "authority_key", TargetID: rec.KeyID,
			Details: mustAuditJSON(map[string]any{
				"key_id":                 rec.KeyID,
				"public_key":             rec.PublicKey,
				"previous_active_key_id": prevID,
				"forced":                 req.Force,
				"force_reason":           forceReason,
				"readiness_counts":       readiness.Counts,
			}),
		})
		updatedInfo, _ := opts.Authority.GetKey(rec.KeyID)
		writeJSON(w, http.StatusCreated, map[string]any{
			"key":                   updatedInfo,
			"key_id":                rec.KeyID,
			"public_key":            rec.PublicKey,
			"active":                rec.Active,
			"state":                 rec.State,
			"created_at":            rec.CreatedAt,
			"embedded_license_keys": opts.Authority.EmbeddedKeysSnippet(),
			"readiness":             readiness,
			"recovery_pack_stale":   true,
		})
	})))
	mux.Handle("GET /v1/audit", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		entries, err := opts.Store.ListAudit(r.Context(), 200)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to load audit log")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
	}))

	registerOverviewRoute(mux, opts)
	registerNotificationRoutes(mux, opts)

	// First-run Setup Wizard routes
	registerSetupRoutes(mux, opts)
	registerReleaseAnd2FARoutes(mux, opts)

	// Settings, Recovery Pack & Backups (owner only)
	mux.Handle("GET /v1/settings", requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		s, err := readPublicSettings(r.Context(), opts.Store, opts.DataDir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to read settings")
			return
		}
		describeBackupSchedule(&s, opts.now().Local())
		writeJSON(w, http.StatusOK, s)
	}))
	mux.Handle("PUT /v1/settings", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var patch SettingsPatch
		if err := decodeJSON(w, r, &patch); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		existingRows, err := opts.Store.GetAllServerSettings(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to read existing settings")
			return
		}
		wasBackupEnabled := false
		decodeBool(existingRows[SettingBackupEnabled], &wasBackupEnabled)
		hasSavedBackupPass := len(strings.TrimSpace(openSealedSetting(existingRows[SettingBackupPassphrase], opts.Box, SettingBackupPassphrase))) >= 12
		values, keys, err := validateAndPrepareSettingsPatch(patch, opts.Box, opts.BootstrapPath, wasBackupEnabled, hasSavedBackupPass)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		now := opts.now()
		if len(values) > 0 {
			if err := opts.Store.PutServerSettings(r.Context(), values, actor.Email, now); err != nil {
				writeError(w, http.StatusInternalServerError, "error", "failed to persist settings")
				return
			}
			if patch.TrustedProxies != nil {
				if nets, perr := ParseTrustedProxies(*patch.TrustedProxies); perr == nil {
					opts.trustedProxies.set(nets)
				}
			}
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
				Action: "settings.update", TargetType: "settings", TargetID: "server",
				Details: mustAuditJSON(map[string]any{"keys": keys}),
			})
		}
		s, err := readPublicSettings(r.Context(), opts.Store, opts.DataDir)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to reload settings")
			return
		}
		writeJSON(w, http.StatusOK, s)
	})))
	mux.Handle("POST /v1/recovery-pack", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		var req struct {
			Passphrase string `json:"passphrase"`
			Password   string `json:"password"`
			TOTPCode   string `json:"totp_code"`
		}
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		if actor.TOTPSecretSealed == "" {
			writeError(w, http.StatusForbidden, "totp_required", "2FA TOTP must be enabled before exporting recovery pack")
			return
		}
		now := opts.now()
		denyAudit := func(reason string) {
			_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
				OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
				Action: "authority_key.recovery_pack_denied", TargetType: "authority_key", TargetID: opts.Authority.ActiveKeyID(),
				Details: mustAuditJSON(map[string]any{"reason": reason}),
			})
		}
		if !operatorPasswordMatches(actor, req.Password) {
			denyAudit("invalid_password")
			writeError(w, http.StatusUnauthorized, "unauthenticated", "current password is required")
			return
		}
		if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, actor, req.TOTPCode, now); err != nil {
			if errors.Is(err, auth.ErrInvalidTOTP) {
				denyAudit("invalid_totp")
				writeError(w, http.StatusUnauthorized, "unauthenticated", "valid authenticator code is required")
				return
			}
			writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
			return
		}
		pubSet, _ := readPublicSettings(r.Context(), opts.Store, opts.DataDir)
		packBytes, err := opts.Authority.ExportRecoveryPack(req.Passphrase, pubSet.PublicURL, now)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
		staleFalse, _ := json.Marshal(false)
		tsJSON, _ := json.Marshal(now.UTC().Format(time.RFC3339))
		_ = opts.Store.PutServerSettings(r.Context(), map[string][]byte{
			SettingRecoveryPackStale:  staleFalse,
			SettingLastRecoveryPackAt: tsJSON,
		}, actor.Email, now)
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "authority_key.recovery_pack_downloaded", TargetType: "authority_key", TargetID: opts.Authority.ActiveKeyID(),
			Details: mustAuditJSON(map[string]any{"key_count": len(opts.Authority.PublicKeys())}),
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"filename":      "cendoryx-license-recovery-pack.json",
			"recovery_pack": json.RawMessage(packBytes),
		})
	})))
	mux.Handle("GET /v1/backups", requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, _ Operator) {
		runs, err := opts.Store.ListBackupRuns(r.Context(), 30)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to list backups")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
	}))
	mux.Handle("POST /v1/backups/run", requireWriteOrigin(opts, requireRole(opts, RoleOwner, func(w http.ResponseWriter, r *http.Request, actor Operator) {
		run, err := RunBackup(r.Context(), opts, "manual")
		if err != nil {
			if errors.Is(err, ErrBackupPassphraseRequired) {
				writeError(w, http.StatusBadRequest, "backup_passphrase_required", err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "backup_failed", err.Error())
			return
		}
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: opts.now(), ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: "backup.run", TargetType: "backup", TargetID: run.ID,
			Details: mustAuditJSON(map[string]any{"file_name": run.FileName, "size_bytes": run.SizeBytes}),
		})
		writeJSON(w, http.StatusCreated, run)
	})))

	// Installation-facing endpoints (signed with installation Ed25519 key; no operator session)
	mux.HandleFunc("POST /v1/installations/activate", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationActivate(w, r, opts)
	})
	mux.HandleFunc("POST /v1/installations/checkin", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationCheckIn(w, r, opts)
	})
	mux.HandleFunc("POST /v1/installations/register", func(w http.ResponseWriter, r *http.Request) {
		handleInstallationRegister(w, r, opts)
	})
	registerTaskRoutes(mux, opts)
	registerUpdateRoutes(mux, opts)

	// Embedded License Server UI
	mux.Handle("/", embeddedUIHandler())

	return withSetupGate(opts, mux)
}

// redactInstallationSignedFile strips the signed license payload from installation API
// responses: signed files are only exposed through operator-only license detail/file routes.
func redactInstallationSignedFile(inst Installation) Installation {
	if inst.LatestLicense != nil {
		cp := *inst.LatestLicense
		cp.SignedFile = nil
		inst.LatestLicense = &cp
	}
	return inst
}

func redactInstallationsSignedFile(list []Installation) []Installation {
	out := make([]Installation, len(list))
	for i, inst := range list {
		out[i] = redactInstallationSignedFile(inst)
	}
	return out
}

func handleLogin(w http.ResponseWriter, r *http.Request, opts Options) {
	now := opts.now()
	client := clientIP(r, opts)
	if opts.LoginLimiter != nil {
		if ok, retry := opts.LoginLimiter.Take(client); !ok {
			writeTooManyRequests(w, retry)
			return
		}
	}
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "JSON body with email, password, and totp_code is required")
		return
	}
	email := auth.NormalizeEmail(req.Email)
	key := auth.EmailKey(email)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	st, err := opts.Store.LoginThrottleState(ctx, key)
	if err != nil {
		if opts.LoginLimiter != nil {
			opts.LoginLimiter.Refund(client)
		}
		writeError(w, http.StatusInternalServerError, "error", "sign-in unavailable")
		return
	}
	if st.LockedAt(now) {
		writeTooManyRequests(w, st.LockedUntil.Sub(now))
		return
	}

	op, findErr := opts.Store.GetOperatorByEmail(ctx, email)
	stored := auth.DecoyHash
	if findErr == nil {
		stored = op.PasswordHash
	}
	passOK, verr := auth.VerifyPassword(stored, req.Password)
	if verr != nil && !errors.Is(verr, auth.ErrInvalidHash) {
		if opts.LoginLimiter != nil {
			opts.LoginLimiter.Refund(client)
		}
		writeError(w, http.StatusInternalServerError, "error", "password verification error")
		return
	}
	reject := func() {
		fstate, rerr := opts.Store.RecordLoginFailure(ctx, key, now, opts.loginPolicy().Window)
		if rerr == nil {
			if lockFor := opts.loginPolicy().Lockout(fstate.Failures); lockFor > 0 {
				_ = opts.Store.LockLogin(ctx, key, now.Add(lockFor))
			}
		}
		writeError(w, http.StatusUnauthorized, "unauthenticated", "invalid credentials or authenticator code")
	}

	if findErr != nil || !passOK || !op.Active {
		reject()
		return
	}
	if op.TOTPSecretSealed != "" {
		if strings.TrimSpace(req.TOTPCode) == "" {
			reject()
			return
		}
		if err := verifyAndConsumeOperatorTOTP(ctx, opts, op, req.TOTPCode, now); err != nil {
			if errors.Is(err, auth.ErrInvalidTOTP) {
				reject()
				return
			}
			slog.Error("failed to verify operator 2FA", "operator_id", op.ID, "error", err)
			writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
			return
		}
	}

	token, hash, err := auth.NewSessionToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "session creation failed")
		return
	}
	expires := now.Add(opts.sessionTTL())
	if err := opts.Store.CreateSession(ctx, op.ID, hash, expires, now); err != nil {
		writeError(w, http.StatusInternalServerError, "error", "session creation failed")
		return
	}
	_ = opts.Store.ClearLoginFailures(ctx, key)
	if opts.LoginLimiter != nil {
		opts.LoginLimiter.Clear(client)
	}
	_ = opts.Store.RecordAudit(ctx, AuditEntry{
		OccurredAt: now, ActorType: "operator", ActorID: op.ID, ActorLabel: op.Email,
		Action: "operator.login", TargetType: "operator", TargetID: op.ID,
		Details: mustAuditJSON(map[string]any{"client_ip": client}),
	})
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: isSecureCookie(r, opts), Expires: expires, MaxAge: int(opts.sessionTTL().Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"operator":                 op,
		"expires_at":               expires.UTC().Format(time.RFC3339),
		"totp_enrollment_required": op.Role != RoleViewer && !op.TOTPEnabled && !op.TotpDeferred,
	})
}

func handleLogout(w http.ResponseWriter, r *http.Request, opts Options) {
	if c, err := r.Cookie(SessionCookie); err == nil && c.Value != "" {
		_ = opts.Store.RevokeSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isSecureCookie(r, opts),
	})
	w.WriteHeader(http.StatusNoContent)
}

func handleInstallationActivate(w http.ResponseWriter, r *http.Request, opts Options) {
	var req ActivationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.InstanceID = ids.Normalize(req.InstanceID)
	req.KeyFingerprint = strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	now := opts.now()
	if _, err := VerifyActivationRequest(req, now); err != nil {
		if errors.Is(err, ErrInvalidSignature) {
			writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		} else {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}
	codeHash := sha256HexString(normalizeActivationCode(req.ActivationCode))
	ip := clientIP(r, opts)
	inst, lic, err := opts.Store.RedeemActivationCode(r.Context(), codeHash, req.ActivationPayload, ip, now, func(ac ActivationCode) (IssuedLicense, error) {
		maintMonths := 0
		if ac.Term == "perpetual" {
			maintMonths = ac.DurationMonths
		}
		lf, raw, keyID, err := opts.Authority.SignLicenseV2(req.InstanceID, req.KeyFingerprint, ac.Seats, ac.Edition, ac.Term, ac.DurationMonths, maintMonths, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID:   req.InstanceID,
			KeyID:            keyID,
			FormatVersion:    2,
			Seats:            lf.License.Seats,
			Edition:          lf.License.Edition,
			Term:             lf.License.Term,
			IssuedAt:         lf.License.IssuedAt,
			ExpiresAt:        lf.License.ExpiresAt,
			MaintenanceUntil: lf.License.MaintenanceUntil,
			SignedFile:       raw,
		}, nil
	})
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "unknown activation code")
	case errors.Is(err, ErrCodeUsed):
		writeError(w, http.StatusConflict, "code_used", "activation code has already been redeemed")
	case errors.Is(err, ErrCodeExpired):
		writeError(w, http.StatusGone, "code_expired", "activation code has expired")
	case errors.Is(err, ErrCodeRevoked):
		writeError(w, http.StatusGone, "code_revoked", "activation code has been revoked")
	case errors.Is(err, ErrCustomerInactive):
		writeError(w, http.StatusForbidden, "customer_inactive", "customer is inactive")
	case errors.Is(err, ErrCustomerMismatch):
		writeError(w, http.StatusConflict, "customer_mismatch", "installation belongs to a different customer")
	case errors.Is(err, ErrInstallationKeyMismatch):
		writeError(w, http.StatusConflict, "key_mismatch", "installation public key does not match registered identity")
	case err != nil:
		slog.Error("redeem activation code failed", "error", err)
		writeError(w, http.StatusInternalServerError, "error", "activation failed")
	default:
		writeJSON(w, http.StatusCreated, map[string]any{
			"installation":   inst,
			"issued_license": lic,
			"license":        lic.SignedFile,
		})
	}
}

// handleInstallationRegister redeems a one-time registration code for an installation whose
// Ed25519 key ownership is proven by the request signature. The response is signed by the
// authority so the MDM can confirm it reached the authority it already trusts; registering
// never changes the MDM's own trust anchors.
func handleInstallationRegister(w http.ResponseWriter, r *http.Request, opts Options) {
	if opts.RegistrationLimiter != nil {
		if ok, retry := opts.RegistrationLimiter.Take("reg:ip:" + clientIP(r, opts)); !ok {
			writeRateLimited(w, retry, "too many registration attempts; try again later")
			return
		}
	}
	var req RegistrationRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.InstanceID = ids.Normalize(req.InstanceID)
	req.KeyFingerprint = strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	now := opts.now()
	if _, err := VerifyRegistrationRequest(req, now); err != nil {
		if errors.Is(err, ErrInvalidSignature) {
			writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		} else {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}
	codeHash := sha256HexString(normalizeRegistrationCode(req.RegistrationCode))
	inst, err := opts.Store.RedeemRegistrationCode(r.Context(), codeHash, req.RegistrationPayload, clientIP(r, opts), now)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "unknown registration code")
	case errors.Is(err, ErrCodeUsed):
		writeError(w, http.StatusConflict, "code_used", "registration code has already been redeemed")
	case errors.Is(err, ErrCodeExpired):
		writeError(w, http.StatusGone, "code_expired", "registration code has expired")
	case errors.Is(err, ErrCodeRevoked):
		writeError(w, http.StatusGone, "code_revoked", "registration code has been revoked")
	case errors.Is(err, ErrCustomerInactive):
		writeError(w, http.StatusForbidden, "customer_inactive", "customer is inactive")
	case errors.Is(err, ErrCustomerMismatch):
		writeError(w, http.StatusConflict, "customer_mismatch", "installation belongs to a different customer")
	case errors.Is(err, ErrInstallationKeyMismatch):
		writeError(w, http.StatusConflict, "key_mismatch", "installation public key does not match registered identity")
	case err != nil:
		slog.Error("redeem registration code failed", "error", err)
		writeError(w, http.StatusInternalServerError, "error", "registration failed")
	default:
		resp := RegistrationResponse{
			Status:               "registered",
			AuthorityFingerprint: opts.Authority.AuthorityFingerprint(),
			Installation:         inst,
			RegisteredAt:         now,
		}
		if err := opts.Authority.SignRegistrationResponse(req, &resp); err != nil {
			writeError(w, http.StatusInternalServerError, "error", "could not sign registration response")
			return
		}
		writeJSON(w, http.StatusCreated, resp)
	}
}

func handleInstallationCheckIn(w http.ResponseWriter, r *http.Request, opts Options) {
	var req CheckInRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	req.InstanceID = ids.Normalize(req.InstanceID)
	req.KeyFingerprint = strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	if !ids.IsUUID(req.InstanceID) {
		writeError(w, http.StatusBadRequest, "invalid_request", "instance_id must be a canonical UUID")
		return
	}
	if req.DeviceCount < 0 || req.SeatsUsed < 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "device_count and seats_used must be >= 0")
		return
	}
	if len(req.ServerVersion) > 64 || len(req.AgentVersion) > 64 || len(req.LastUpdateVersion) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_request", "server_version, agent_version, and last_update_version must be <= 64 chars")
		return
	}
	switch strings.TrimSpace(req.LastUpdateStatus) {
	case "", "running", "succeeded", "rolled_back", "failed":
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "invalid last_update_status")
		return
	}
	if rawAt := strings.TrimSpace(req.LastUpdateAt); rawAt != "" {
		if _, err := time.Parse(time.RFC3339, rawAt); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "last_update_at must be RFC3339")
			return
		}
	}
	if rawAt := strings.TrimSpace(req.InstalledIssuedAt); rawAt != "" {
		if _, err := time.Parse(time.RFC3339Nano, rawAt); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "installed_issued_at must be RFC3339")
			return
		}
	}
	// Health is a closed allowlist: decodeJSON already refuses unknown fields anywhere in the
	// payload, and Validate rejects path-like backup names, raw hashes, and negative counters.
	if err := req.Health.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	now := opts.now()
	ip := clientIP(r, opts)
	inst, err := opts.Store.GetInstallation(r.Context(), req.InstanceID, now)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "unknown installation")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "installation lookup failed")
		return
	}

	if !strings.EqualFold(req.KeyFingerprint, inst.KeyFingerprint) {
		slog.Warn("check-in key fingerprint mismatch", "instance_id", inst.ID, "client_ip", ip)
		writeError(w, http.StatusUnauthorized, "invalid_signature", "installation public key fingerprint does not match registered identity")
		return
	}
	if err := VerifyCheckIn(req, inst.PublicKey, now); err != nil {
		slog.Warn("check-in signature verification failed", "instance_id", inst.ID, "client_ip", ip, "error", err)
		writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		return
	}

	caps, err := VerifyTrustCapsHeaders(
		r.Header.Get(HeaderTrustCaps),
		r.Header.Get(HeaderTrustCapsSig),
		inst.PublicKey,
		req.InstanceID,
		req.Nonce,
		req.Timestamp,
	)
	if err != nil {
		slog.Warn("check-in trust capability verification failed", "instance_id", inst.ID, "client_ip", ip, "error", err)
		if errors.Is(err, ErrInvalidSignature) {
			writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		} else {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}

	licCaps, err := VerifyLicenseCapsHeaders(
		r.Header.Get(HeaderLicenseCaps),
		r.Header.Get(HeaderLicenseCapsSig),
		inst.PublicKey,
		req.InstanceID,
		req.Nonce,
		req.Timestamp,
	)
	if err != nil {
		slog.Warn("check-in license capability verification failed", "instance_id", inst.ID, "client_ip", ip, "error", err)
		if errors.Is(err, ErrInvalidSignature) {
			writeError(w, http.StatusUnauthorized, "invalid_signature", err.Error())
		} else {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		}
		return
	}

	res, err := opts.Store.RecordCheckInWithCaps(r.Context(), req.CheckInPayload, ip, caps, licCaps, now, opts.Authority.SignLicenseV3, opts.Authority.SignLicenseV2Payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "check-in persistence failed")
		return
	}

	resp := CheckInResponse{
		Status:          "ok",
		CheckedInAt:     now,
		License:         res.License,
		LicenseSequence: res.LicenseSequence,
		LicenseSHA256:   res.LicenseSHA256,
		Revoked:         res.Revoked,
		RevokedAt:       res.RevokedAt,
		RevokedReason:   res.RevokedReason,
	}
	if err := opts.Authority.signCheckInResponse(req, &resp); err != nil {
		writeError(w, http.StatusInternalServerError, "error", "could not sign check-in response")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// mdmSupportsV3 reports whether an MDM version holds v3 license sets (0.3.0 and later).
func mdmSupportsV3(version string) bool {
	major, minor, _, _, ok := release.ParseSemver(version)
	return ok && (major > 0 || minor >= 3)
}

// writeOfflineSignError: on the offline path ErrNotFound can only mean the chosen customer.
func writeOfflineSignError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "customer not found")
		return
	}
	writePlanError(w, err, "failed to persist offline signed license")
}

func writePlanError(w http.ResponseWriter, err error, fallbackMsg string) {
	var pe *PlanError
	if errors.As(err, &pe) {
		body := map[string]any{
			"error":   pe.Code,
			"message": pe.Message,
		}
		if pe.Plan != nil {
			body["plan"] = pe.Plan
		}
		writeJSON(w, pe.HTTPCode, body)
		return
	}
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "installation not found")
	case errors.Is(err, ErrCustomerInactive):
		writeError(w, http.StatusConflict, "customer_inactive", "customer is inactive")
	case errors.Is(err, ErrRekeyRequired):
		writeError(w, http.StatusConflict, "rekey_required", "installation already belongs to a different key or customer; owner step-up rekey via POST /v1/installations/{id}/rekey is required")
	case errors.Is(err, ErrSequenceConflict):
		writeError(w, http.StatusConflict, "sequence_conflict", "sequence changed concurrently; reload and retry")
	case errors.Is(err, ErrInstallationKeyMismatch):
		writeError(w, http.StatusConflict, "key_mismatch", "installation public key changed during issuance; retry")
	case errors.Is(err, ErrTrialHasLicense), errors.Is(err, ErrTrialUsed):
		writeError(w, http.StatusConflict, "trial_not_allowed", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "error", fallbackMsg)
	}
}

func writeLicenseChangeResult(w http.ResponseWriter, status int, res LicenseChangeResult) {
	if res.Legacy && res.IssuedLicense != nil {
		rawLic, err := json.Marshal(res.IssuedLicense)
		if err == nil {
			merged := make(map[string]any)
			if json.Unmarshal(rawLic, &merged) == nil {
				merged["set"] = res.Set
				merged["packages"] = res.Packages
				merged["legacy"] = res.Legacy
				merged["sequence"] = res.Sequence
				merged["plan"] = res.Plan
				merged["issued_license"] = res.IssuedLicense
				writeJSON(w, status, merged)
				return
			}
		}
	}
	writeJSON(w, status, res)
}

func verifyOperatorStepUp(w http.ResponseWriter, r *http.Request, opts Options, actor Operator, password, totpCode, denyAction, targetType, targetID string, now time.Time) bool {
	if actor.TOTPSecretSealed == "" {
		writeError(w, http.StatusForbidden, "totp_required", "2FA TOTP must be enabled before performing this action")
		return false
	}
	denyAudit := func(reason string) {
		_ = opts.Store.RecordAudit(r.Context(), AuditEntry{
			OccurredAt: now, ActorType: "operator", ActorID: actor.ID, ActorLabel: actor.Email,
			Action: denyAction, TargetType: targetType, TargetID: targetID,
			Details: mustAuditJSON(map[string]any{"reason": reason}),
		})
	}
	if !operatorPasswordMatches(actor, password) {
		denyAudit("invalid_password")
		writeError(w, http.StatusUnauthorized, "unauthenticated", "current password is required")
		return false
	}
	if err := verifyAndConsumeOperatorTOTP(r.Context(), opts, actor, totpCode, now); err != nil {
		if errors.Is(err, auth.ErrInvalidTOTP) {
			denyAudit("invalid_totp")
			writeError(w, http.StatusUnauthorized, "unauthenticated", "valid authenticator code is required")
			return false
		}
		writeError(w, http.StatusInternalServerError, "error", "two-factor verification failed")
		return false
	}
	return true
}

func markRecoveryPackStale(ctx context.Context, st Store, actorEmail string, now time.Time) {
	staleJSON, _ := json.Marshal(true)
	_ = st.PutServerSettings(ctx, map[string][]byte{SettingRecoveryPackStale: staleJSON}, actorEmail, now)
}

// evaluateAndGateAuthorityActivation checks fleet readiness for activating or rotating to key
// and enforces the 409 fleet_not_ready gate unless force=true with a valid force_reason is given.
func evaluateAndGateAuthorityActivation(w http.ResponseWriter, r *http.Request, opts Options, key AuthorityKeyInfo, force bool, rawForceReason string, now time.Time) (AuthorityKeyReadiness, string, bool) {
	readiness, err := evaluateAuthorityKeyReadiness(r.Context(), opts.Store, key, opts.readinessStaleWindow(), now)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "error", "failed to evaluate authority key readiness")
		return AuthorityKeyReadiness{}, "", false
	}
	var forceReason string
	if (key.State == KeyStateStaged || key.State == KeyStateRetired) && !readiness.ReadyToActivate {
		if !force {
			writeJSON(w, http.StatusConflict, map[string]any{
				"status":    "fleet_not_ready",
				"message":   "installation fleet is not ready for authority key activation; distribute embedded keys or pass force=true with force_reason",
				"counts":    readiness.Counts,
				"blockers":  readiness.Blockers,
				"readiness": readiness,
			})
			return AuthorityKeyReadiness{}, "", false
		}
		forceReason = strings.TrimSpace(rawForceReason)
		if forceReason == "" || len(forceReason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "force_reason is required (1..500 chars) when force=true")
			return AuthorityKeyReadiness{}, "", false
		}
	} else if force {
		forceReason = strings.TrimSpace(rawForceReason)
		if forceReason == "" || len(forceReason) > 500 {
			writeError(w, http.StatusBadRequest, "invalid_request", "force_reason is required (1..500 chars) when force=true")
			return AuthorityKeyReadiness{}, "", false
		}
	}
	return readiness, forceReason, true
}

func evaluateAuthorityKeyReadiness(ctx context.Context, st Store, key AuthorityKeyInfo, staleWindow time.Duration, now time.Time) (AuthorityKeyReadiness, error) {
	if staleWindow <= 0 {
		staleWindow = ReadinessStaleWindow
	}
	installs, err := st.ListInstallations(ctx, now)
	if err != nil {
		return AuthorityKeyReadiness{}, err
	}
	out := AuthorityKeyReadiness{
		KeyID:            key.KeyID,
		State:            key.State,
		MinMDMVersion:    key.MinMDMVersion,
		StaleWindowHours: int(staleWindow.Hours()),
		EvaluatedAt:      now.UTC(),
		Blockers:         []ReadinessInstallation{},
	}
	for _, inst := range installs {
		if !inst.CustomerActive {
			continue
		}
		// A v3 server is licensed by its package set; it may have no license record at all.
		var authState string
		switch {
		case inst.LatestSetFormat >= license.SetFormatVersion && inst.Aggregate != nil:
			authState = inst.Aggregate.State
		case inst.LatestLicense != nil:
			authState = computeAuthoritativeLicenseState(inst.LatestLicense, now)
		}
		if authState != "valid" && authState != "grace" {
			continue
		}
		out.Counts.TotalEvaluated++
		bucket, reason := classifyInstallationReadiness(inst, key, staleWindow, now)
		switch bucket {
		case ReadinessBucketReady:
			out.Counts.Ready++
		case ReadinessBucketNotTrusted:
			out.Counts.NotTrusted++
		case ReadinessBucketNMinus1OrStale:
			out.Counts.NMinus1OrStale++
		case ReadinessBucketOfflineUnverified:
			out.Counts.OfflineUnverified++
		}
		if bucket != ReadinessBucketReady {
			out.Blockers = append(out.Blockers, ReadinessInstallation{
				ID:            inst.ID,
				CustomerID:    inst.CustomerID,
				CustomerName:  inst.CustomerName,
				Name:          inst.Name,
				ServerVersion: inst.ServerVersion,
				LicenseState:  authState,
				TrustSource:   inst.TrustSource,
				TrustedKeyIDs: append([]string(nil), inst.TrustedKeyIDs...),
				TrustedKeysAt: inst.TrustedKeysAt,
				LastCheckinAt: inst.LastCheckinAt,
				Bucket:        bucket,
				Reason:        reason,
			})
		}
	}
	out.ReadyToActivate = out.Counts.NotTrusted == 0 && out.Counts.NMinus1OrStale == 0 && out.Counts.OfflineUnverified == 0
	return out, nil
}

func classifyInstallationReadiness(inst Installation, key AuthorityKeyInfo, staleWindow time.Duration, now time.Time) (string, string) {
	if inst.LastCheckinAt == nil {
		return ReadinessBucketOfflineUnverified, "no online check-in recorded (offline/air-gapped)"
	}
	if inst.TrustedKeysAt == nil {
		return ReadinessBucketNMinus1OrStale, "N-1 MDM binary (no signed trust capabilities reported)"
	}
	if now.Sub(*inst.LastCheckinAt) > staleWindow || now.Sub(*inst.TrustedKeysAt) > staleWindow {
		return ReadinessBucketNMinus1OrStale, "trust capability report is older than readiness stale window"
	}
	if inst.TrustSource != "embedded" {
		return ReadinessBucketNotTrusted, fmt.Sprintf("trust_source is %q (embedded keys required)", inst.TrustSource)
	}
	if !slices.Contains(inst.TrustedKeyIDs, key.KeyID) {
		return ReadinessBucketNotTrusted, fmt.Sprintf("target authority key %s is not in trusted_key_ids", key.KeyID)
	}
	if key.MinMDMVersion != "" {
		cmp, ok := release.CompareSemver(inst.ServerVersion, key.MinMDMVersion)
		if !ok {
			return ReadinessBucketNotTrusted, fmt.Sprintf("server_version %q is not valid semver (requires >= %s)", inst.ServerVersion, key.MinMDMVersion)
		}
		if cmp < 0 {
			return ReadinessBucketNotTrusted, fmt.Sprintf("server_version %s is below min_mdm_version %s", inst.ServerVersion, key.MinMDMVersion)
		}
	}
	return ReadinessBucketReady, ""
}

func licenseMatchesInstallation(raw []byte, instID, keyFP string) bool {
	var f license.File
	if len(raw) == 0 || json.Unmarshal(raw, &f) != nil || f.License.FormatVersion != 2 {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(f.License.InstanceID), strings.TrimSpace(instID)) &&
		strings.EqualFold(strings.TrimSpace(f.License.InstanceKeyFingerprint), strings.TrimSpace(keyFP))
}

func requireRole(opts Options, minRole string, next func(http.ResponseWriter, *http.Request, Operator)) http.Handler {
	rank := func(role string) int {
		switch role {
		case RoleOwner:
			return 3
		case RoleOperator:
			return 2
		case RoleViewer:
			return 1
		default:
			return 0
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil || c.Value == "" {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "sign-in required")
			return
		}
		sess, err := opts.Store.LookupSession(r.Context(), auth.HashToken(c.Value), opts.now())
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "session invalid or expired")
			return
		}
		// Unenrolled non-viewer accounts are confined to self-enrollment/logout. The first-run
		// deferred owner (MDM #225) is further limited to self-service routes: read-only GETs
		// and its own 2FA setup/enable. Any non-GET route outside that set is refused here, so
		// sensitive admin mutations never rely solely on per-handler step-up checks.
		if sess.Operator.Role != RoleViewer && !sess.Operator.TOTPEnabled {
			if sess.Operator.TotpDeferred {
				if r.Method != http.MethodGet && !isAllowedUnenrolledRoute(r, sess.Operator.ID) {
					writeError(w, http.StatusForbidden, "totp_required", "2FA TOTP must be enabled before performing this action")
					return
				}
			} else if !isAllowedUnenrolledRoute(r, sess.Operator.ID) {
				writeError(w, http.StatusForbidden, "totp_enrollment_required", "2FA TOTP enrollment is required before accessing the console")
				return
			}
		}
		if rank(sess.Operator.Role) < rank(minRole) {
			writeError(w, http.StatusForbidden, "forbidden", "insufficient operator role")
			return
		}
		next(w, r, sess.Operator)
	})
}

func isAllowedUnenrolledRoute(r *http.Request, selfID string) bool {
	p := r.URL.Path
	if r.Method == http.MethodGet && p == "/v1/auth/me" {
		return true
	}
	if r.Method == http.MethodPost && p == "/v1/auth/logout" {
		return true
	}
	if r.Method == http.MethodPost {
		if strings.EqualFold(p, "/v1/operators/"+selfID+"/2fa/setup") ||
			strings.EqualFold(p, "/v1/operators/"+selfID+"/2fa/enable") {
			return true
		}
	}
	return false
}

func requireWriteOrigin(opts Options, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && !sameOrigin(origin, r.Host, r.TLS != nil) && !containsOrigin(opts.AllowedOrigins, origin) {
			writeError(w, http.StatusForbidden, "forbidden", "cross-origin state change is not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(origin, requestHost string, requestTLS bool) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if requestTLS && u.Scheme != "https" {
		return false
	}
	oh := strings.ToLower(u.Host)
	rh := strings.ToLower(requestHost)
	if oh == rh {
		return true
	}
	if u.Port() == "" {
		return oh == strings.TrimSuffix(rh, ":80") || oh == strings.TrimSuffix(rh, ":443")
	}
	return false
}

func containsOrigin(list []string, origin string) bool {
	norm := strings.TrimRight(origin, "/")
	for _, o := range list {
		if o == norm {
			return true
		}
	}
	return false
}

func canonicalHost(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.TrimSpace(host)
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

func inPrefixes(a netip.Addr, nets []netip.Prefix) bool {
	for _, p := range nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func isTrustedProxyPeer(r *http.Request, nets []netip.Prefix) bool {
	if r == nil || len(nets) == 0 {
		return false
	}
	peer := canonicalHost(r.RemoteAddr)
	addr, err := netip.ParseAddr(peer)
	return err == nil && inPrefixes(addr.Unmap(), nets)
}

func clientIP(r *http.Request, opts Options) string {
	if r == nil {
		return ""
	}
	peer := canonicalHost(r.RemoteAddr)
	nets := opts.effectiveTrustedProxies()
	if len(nets) > 0 {
		addr, err := netip.ParseAddr(peer)
		if err != nil || !inPrefixes(addr.Unmap(), nets) {
			return peer
		}
		var entries []string
		for _, h := range r.Header.Values("X-Forwarded-For") {
			entries = append(entries, strings.Split(h, ",")...)
		}
		for i := len(entries) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(entries[i]))
			if err != nil {
				return peer
			}
			a = a.Unmap()
			if !inPrefixes(a, nets) {
				return a.String()
			}
		}
		return peer
	}
	if r.TLS == nil && opts.TrustProxy && opts.TrustProxyHops > 0 {
		var entries []string
		for _, h := range r.Header.Values("X-Forwarded-For") {
			entries = append(entries, strings.Split(h, ",")...)
		}
		idx := len(entries) - opts.TrustProxyHops
		if idx >= 0 && idx < len(entries) {
			if ip := net.ParseIP(strings.TrimSpace(entries[idx])); ip != nil {
				return ip.String()
			}
		}
	}
	return peer
}

func isSecureCookie(r *http.Request, opts Options) bool {
	if opts.CookieSecure || (r != nil && r.TLS != nil) || strings.HasPrefix(strings.ToLower(opts.PublicURL), "https://") {
		return true
	}
	if r == nil || !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	nets := opts.effectiveTrustedProxies()
	if len(nets) > 0 {
		return isTrustedProxyPeer(r, nets)
	}
	return opts.TrustProxy
}

// StartRetentionCleanupScheduler runs hourly cleanup of expired operator sessions
// (>24h past expiry) and stale login throttle rows (>7d). It never deletes audit logs.
func StartRetentionCleanupScheduler(ctx context.Context, opts Options) {
	if opts.Store == nil {
		return
	}
	run := func() {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if _, _, err := opts.Store.CleanupRuntimeRetention(cctx, opts.now()); err != nil {
			slog.Warn("runtime retention cleanup failed", "error", err)
		}
	}
	run()
	t := time.NewTicker(1 * time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}

func verifyAndConsumeOperatorTOTP(ctx context.Context, opts Options, op Operator, code string, now time.Time) error {
	if op.TOTPSecretSealed == "" || strings.TrimSpace(code) == "" {
		return auth.ErrInvalidTOTP
	}
	if opts.Box == nil {
		return errors.New("master key box unavailable")
	}
	totpRaw, err := opts.Box.Open(op.TOTPSecretSealed, operatorTOTPLabel(op.Email))
	if err != nil {
		return fmt.Errorf("decrypt operator 2FA secret: %w", err)
	}
	step, err := auth.VerifyTOTPWithStep(string(totpRaw), code, now)
	if err != nil {
		return auth.ErrInvalidTOTP
	}
	accepted, err := opts.Store.ConsumeTOTPCode(ctx, op.ID, step)
	if err != nil {
		return fmt.Errorf("consume TOTP step: %w", err)
	}
	if !accepted {
		return auth.ErrInvalidTOTP
	}
	return nil
}

func operatorTOTPLabel(email string) string {
	return "operator_totp:" + auth.NormalizeEmail(email)
}

// operatorPasswordMatches rechecks the acting principal's own password, so an
// authentication-posture change cannot ride on a stolen session alone.
func operatorPasswordMatches(actor Operator, password string) bool {
	if strings.TrimSpace(password) == "" {
		return false
	}
	ok, err := auth.VerifyPassword(actor.PasswordHash, password)
	return err == nil && ok
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("malformed JSON body: %v", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, code int, status, reason string) {
	writeJSON(w, code, map[string]string{"status": status, "reason": reason})
}

func writeTooManyRequests(w http.ResponseWriter, retry time.Duration) {
	writeRateLimited(w, retry, "too many failed sign-in attempts; try again later")
}

func writeRateLimited(w http.ResponseWriter, retry time.Duration, reason string) {
	secs := int(math.Ceil(retry.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{
		"status":              "too_many_requests",
		"reason":              reason,
		"retry_after_seconds": secs,
	})
}

func mustAuditJSON(v map[string]any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// Unused compile guard ensuring ed25519 stays imported when needed by tests/helpers.
var _ = ed25519.PublicKeySize
