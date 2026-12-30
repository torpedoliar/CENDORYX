package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// adminEmailRE mirrors the admin_user_email_normalised check (migration 0004).
var adminEmailRE = regexp.MustCompile(`^[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}$`)

// SetupStore is the first-run state (pilot plan Task 5).
type SetupStore interface {
	SetupPending(ctx context.Context) (bool, error)
	CheckSetupCode(ctx context.Context, codeHash []byte) (bool, error)
	CompleteSetup(ctx context.Context, codeHash []byte, in store.SetupInput) (store.SetupResult, error)
}

// SetupGate answers "setup required" for everything but the wizard while the installation
// has no admin. Once setup completes it opens for good; while pending it rechecks the
// database (at most every two seconds) so another process completing setup opens this one.
type SetupGate struct {
	store      SetupStore
	pending    atomic.Bool
	mu         sync.Mutex
	checked    time.Time
	OnComplete func()
}

// NewSetupGate starts in the given state.
func NewSetupGate(s SetupStore, pending bool) *SetupGate {
	g := &SetupGate{store: s}
	g.pending.Store(pending)
	return g
}

// Pending reports whether setup still has to run.
func (g *SetupGate) Pending(ctx context.Context) bool {
	if g == nil || !g.pending.Load() {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Since(g.checked) < 2*time.Second {
		return g.pending.Load()
	}
	g.checked = time.Now()
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if p, err := g.store.SetupPending(c); err == nil && !p {
		g.pending.Store(false)
	}
	return g.pending.Load()
}

func (g *SetupGate) complete() {
	g.pending.Store(false)
	if g.OnComplete != nil {
		g.OnComplete()
	}
}

// NormalizeSetupCode makes the printed code forgiving to type: case, spaces and dashes do
// not matter.
func NormalizeSetupCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// SetupCodeHash is what the database stores for a code.
func SetupCodeHash(code string) []byte {
	sum := sha256.Sum256([]byte(NormalizeSetupCode(code)))
	return sum[:]
}

// withSetupGate refuses API and agent calls while setup is pending. Static assets, health
// probes and the wizard's own routes pass.
func withSetupGate(next http.Handler, opts Options) http.Handler {
	if opts.Setup == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		gated := (strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/agent/")) && p != "/v1/setup" && !strings.HasPrefix(p, "/v1/setup/") && p != "/v1/version"
		if gated && opts.Setup.Pending(r.Context()) {
			writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "setup_required",
				Reason: "this installation has not been set up yet; open the dashboard to run the setup wizard"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type setupStatusResponse struct {
	Required bool `json:"required"`
}

type setupVerifyResponse struct {
	Status             string `json:"status"`
	SuggestedAgentHost string `json:"suggested_agent_host"`
	AgentPort          int    `json:"agent_port"`
	DashboardPort      int    `json:"dashboard_port"`
}

var netInterfaces = net.Interfaces

// inContainer: a container only sees its own network, which no device can reach.
var inContainer = func() bool {
	_, err := os.Stat("/.dockerenv")
	return err == nil
}

func parsePortOrDefault(addr string, fallback int) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fallback
	}
	var portStr string
	if _, p, err := net.SplitHostPort(addr); err == nil {
		portStr = p
	} else if strings.HasPrefix(addr, ":") {
		portStr = addr[1:]
	} else {
		return fallback
	}
	n, err := strconv.Atoi(portStr)
	if err != nil || n < 1 || n > 65535 {
		return fallback
	}
	return n
}

func isVirtualInterfaceName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, pfx := range []string{"lo", "docker", "br-", "veth", "virbr", "vboxnet", "vmnet", "wsl", "hyper-v", "vethernet", "tailscale", "wg", "tun", "tap", "utun"} {
		if n == pfx || strings.HasPrefix(n, pfx) || strings.Contains(n, "vethernet") || strings.Contains(n, "wsl") {
			return true
		}
	}
	return false
}

func detectLANIPv4() string {
	ifaces, err := netInterfaces()
	if err != nil {
		return ""
	}
	var physical, virtual []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		isVirt := isVirtualInterfaceName(iface.Name)
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsUnspecified() || ip4.IsMulticast() {
				continue
			}
			addr, ok := netip.AddrFromSlice(ip4)
			if !ok || !addr.IsPrivate() {
				continue
			}
			if isVirt {
				virtual = append(virtual, addr.String())
			} else {
				physical = append(physical, addr.String())
			}
		}
	}
	if len(physical) > 0 {
		return physical[0]
	}
	if len(virtual) > 0 {
		return virtual[0]
	}
	return ""
}

func splitHostOptionalPort(v string) string {
	v = strings.TrimSpace(v)
	if h, _, err := net.SplitHostPort(v); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(v, "[]")
}

type setupCodeRequest struct {
	Code string `json:"code"`
}

type setupCompleteRequest struct {
	Code         string `json:"code"`
	Organization string `json:"organization"`
	SiteName     string `json:"site_name"`
	TimeZone     string `json:"time_zone"`
	GroupName    string `json:"group_name"`
	DeviceMode   string `json:"device_mode"`
	AdminName    string `json:"admin_name"`
	AdminEmail   string `json:"admin_email"`
	Password     string `json:"password"`
	TOTPSecret   string `json:"totp_secret"`
	TOTPCode     string `json:"totp_code"`
	DashboardURL string `json:"dashboard_url"`
	AgentHost    string `json:"agent_host"`
	SMTPAddr     string `json:"smtp_addr"`
	SMTPFrom     string `json:"smtp_from"`
}

type setupCompleteResponse struct {
	Status     string `json:"status"`
	AdminEmail string `json:"admin_email"`
	TenantID   string `json:"tenant_id"`
	GroupID    string `json:"group_id"`
}

func registerSetupRoutes(mux *http.ServeMux, opts Options) {
	if opts.Setup == nil {
		return
	}
	g := opts.Setup
	mux.HandleFunc("GET /v1/setup", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, setupStatusResponse{Required: g.Pending(r.Context())})
	})
	mux.Handle("POST /v1/setup/verify", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in setupCodeRequest
		if !setupOpen(w, r, opts) || !decodeSetup(w, r, &in) || !setupCodeOK(w, r, opts, in.Code) {
			return
		}
		agentPort := parsePortOrDefault(opts.AgentListenAddr, 8443)
		dashPort := parsePortOrDefault(opts.ListenAddr, 8080)
		suggested := ""
		if ip := detectLANIPv4(); ip != "" && !inContainer() {
			suggested = net.JoinHostPort(ip, strconv.Itoa(agentPort))
		}
		writeJSON(w, http.StatusOK, setupVerifyResponse{
			Status:             "valid",
			SuggestedAgentHost: suggested,
			AgentPort:          agentPort,
			DashboardPort:      dashPort,
		})
	}), opts))
	mux.Handle("POST /v1/setup/totp", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Code  string `json:"code"`
			Email string `json:"email"`
		}
		if !setupOpen(w, r, opts) || !decodeSetup(w, r, &in) || !setupCodeOK(w, r, opts, in.Code) {
			return
		}
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			writeStoreError(w, "generate totp secret", err)
			return
		}
		label := "Cendoryx:" + auth.NormalizeEmail(in.Email)
		uri := "otpauth://totp/" + url.PathEscape(label) + "?secret=" + secret + "&issuer=" + url.QueryEscape("Cendoryx") + "&algorithm=SHA1&digits=6&period=30"
		writeJSON(w, http.StatusOK, beginTwoFactorResponse{Secret: secret, OtpauthURI: uri})
	}), opts))
	// The admin step proves the authenticator before the wizard moves on; complete checks it
	// again. Nothing here logs or echoes the secret.
	mux.Handle("POST /v1/setup/totp/verify", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Code       string `json:"code"`
			TOTPSecret string `json:"totp_secret"`
			TOTPCode   string `json:"totp_code"`
		}
		if !setupOpen(w, r, opts) || !decodeSetup(w, r, &in) || !setupCodeOK(w, r, opts, in.Code) || !setupTOTPOK(w, opts, in.TOTPSecret, in.TOTPCode) {
			return
		}
		writeJSON(w, http.StatusOK, statusResponse{Status: "valid"})
	}), opts))
	mux.Handle("POST /v1/setup/complete", requireWriteOrigin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleCompleteSetup(w, r, opts)
	}), opts))
}

func setupOpen(w http.ResponseWriter, r *http.Request, opts Options) bool {
	if !opts.Setup.Pending(r.Context()) {
		writeJSON(w, http.StatusGone, statusResponse{Status: "setup_complete", Reason: "this installation is already set up; sign in instead"})
		return false
	}
	return true
}

func decodeSetup(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "body must be a known setup object"})
		return false
	}
	return true
}

// setupTOTPOK answers totp_invalid so the wizard can ask for a new code and nothing else.
func setupTOTPOK(w http.ResponseWriter, opts Options, secret, code string) bool {
	if auth.VerifyTOTP(secret, code, opts.Now()) != nil {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "totp_invalid", Reason: "the authenticator code does not match; scan the QR again and enter the current code"})
		return false
	}
	return true
}

// setupCodeOK charges the per-client sign-in limiter for every attempt: the code is 100
// bits, so this only stops noise, and a correct code refunds the charge.
func setupCodeOK(w http.ResponseWriter, r *http.Request, opts Options, code string) bool {
	key := "setup:" + clientKey(r, opts)
	if opts.LoginLimiter != nil {
		if ok, retry := opts.LoginLimiter.Take(key); !ok {
			writeTooManyRequests(w, retry)
			return false
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ok, err := opts.Setup.store.CheckSetupCode(ctx, SetupCodeHash(code))
	if err != nil {
		writeStoreError(w, "check setup code", err)
		return false
	}
	if !ok {
		writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "the setup code is not valid; use the code from the server log or setup-code.txt"})
		return false
	}
	if opts.LoginLimiter != nil {
		opts.LoginLimiter.Refund(key)
	}
	return true
}

func handleCompleteSetup(w http.ResponseWriter, r *http.Request, opts Options) {
	var in setupCompleteRequest
	if !setupOpen(w, r, opts) || !decodeSetup(w, r, &in) {
		return
	}
	bad := func(reason string) {
		writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: reason})
	}
	in.Organization, in.SiteName, in.GroupName, in.AdminName = strings.TrimSpace(in.Organization), strings.TrimSpace(in.SiteName),
		strings.TrimSpace(in.GroupName), strings.TrimSpace(in.AdminName)
	for _, f := range []struct{ name, v string }{{"organization", in.Organization}, {"site name", in.SiteName}, {"group name", in.GroupName}, {"admin name", in.AdminName}} {
		if f.v == "" || len(f.v) > 200 {
			bad(f.name + " must be 1-200 characters")
			return
		}
	}
	if _, err := time.LoadLocation(in.TimeZone); err != nil || in.TimeZone == "" || in.TimeZone == "Local" {
		bad("time zone must be an IANA name such as Asia/Jakarta")
		return
	}
	if in.DeviceMode == "" {
		in.DeviceMode = "dedicated"
	}
	if !slices.Contains(store.DeviceModes, in.DeviceMode) {
		bad("device mode must be one of " + strings.Join(store.DeviceModes, ", "))
		return
	}
	email := auth.NormalizeEmail(in.AdminEmail)
	if !adminEmailRE.MatchString(email) {
		bad("admin email must be a valid address")
		return
	}
	in.TOTPSecret = strings.TrimSpace(in.TOTPSecret)
	if in.TOTPSecret != "" && !setupTOTPOK(w, opts, in.TOTPSecret, in.TOTPCode) {
		return
	}
	patch := settings.Patch{}
	setIf := func(dst **string, v string) {
		if v = strings.TrimSpace(v); v != "" {
			*dst = &v
		}
	}
	setIf(&patch.DashboardURL, strings.TrimRight(in.DashboardURL, "/"))
	setIf(&patch.AgentHost, in.AgentHost)
	if patch.AgentHost != nil && isLocalOrUnspecifiedHost(splitHostOptionalPort(*patch.AgentHost)) {
		bad("agent host cannot be localhost, loopback, or an unspecified address")
		return
	}
	setIf(&patch.SMTPAddr, in.SMTPAddr)
	setIf(&patch.SMTPFrom, in.SMTPFrom)
	if opts.InstanceSettings != nil {
		if err := opts.InstanceSettings.Check(patch); err != nil {
			var ve *settings.ValidationError
			if errors.As(err, &ve) {
				bad(ve.Reason)
				return
			}
			writeStoreError(w, "check setup settings", err)
			return
		}
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		bad(err.Error())
		return
	}
	// The code is checked (and rate limited) before anything is created; the database
	// function checks it again inside its own transaction.
	if !setupCodeOK(w, r, opts, in.Code) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, err := opts.Setup.store.CompleteSetup(ctx, SetupCodeHash(in.Code), store.SetupInput{
		Organization: in.Organization, SiteName: in.SiteName, TimeZone: in.TimeZone, GroupName: in.GroupName,
		DeviceMode: in.DeviceMode, AdminEmail: email, AdminName: in.AdminName, PasswordHash: hash, TOTPSecret: in.TOTPSecret,
	})
	switch {
	case errors.Is(err, store.ErrSetupComplete):
		writeJSON(w, http.StatusGone, statusResponse{Status: "setup_complete", Reason: "this installation is already set up; sign in instead"})
		return
	case errors.Is(err, store.ErrSetupCode):
		writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: "the setup code is not valid"})
		return
	case err != nil:
		writeStoreError(w, "complete setup", err)
		return
	}
	opts.Setup.complete()
	slog.Info("setup complete", "admin", email, "tenant", res.TenantID, "two_factor", in.TOTPSecret != "")
	if opts.EnsureIdentity != nil {
		if id, err := opts.EnsureIdentity(ctx, "setup-wizard:"+email); err != nil {
			slog.Error("installation identity was not initialized after setup", "error", err)
		} else {
			slog.Info("installation identity ready", "instance_id", id.ID, "key_fingerprint", id.Fingerprint)
		}
	}
	if opts.InstanceSettings != nil && (patch != settings.Patch{}) {
		actor := store.AuditActor{Kind: "setup", Identifier: "setup-wizard:" + email, ID: res.AdminID}
		if _, err := opts.InstanceSettings.Apply(ctx, patch, "setup:"+email, store.SettingsAudit{TenantID: res.TenantID, Actor: actor}); err != nil {
			// The organization exists and the admin can sign in; the settings are retried
			// from the Settings page.
			slog.Error("setup settings were not saved", "error", err)
		}
	}
	writeJSON(w, http.StatusCreated, setupCompleteResponse{Status: "complete", AdminEmail: email, TenantID: res.TenantID, GroupID: res.GroupID})
}
