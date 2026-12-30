package httpapi

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/agentapk"
	"github.com/cendoryx/cendoryx/server/internal/attestation"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/mappack"
	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/remote"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

const (
	defaultPageSize = 25
	maxPageSize     = 100
	DemoModeHeader  = "X-Cendoryx-Mode"
	DemoModeValue   = "demo-unauthenticated"
	SessionCookie   = "cendoryx_session"
)

// LiveAuthSettings is the part of the instance settings sign-in reads per request.
type LiveAuthSettings interface {
	SessionTTL() time.Duration
	LoginPolicy() auth.LoginPolicy
}

// sessionTTL and loginPolicy prefer the live settings; an unusable live value falls back
// to the static option so a bad row can never disable throttling.
func (o Options) sessionTTL() time.Duration {
	if o.Live != nil {
		if d := o.Live.SessionTTL(); d > 0 {
			return d
		}
	}
	return o.SessionTTL
}

func (o Options) loginPolicy() auth.LoginPolicy {
	if o.Live != nil {
		if p := o.Live.LoginPolicy(); p.Valid() {
			return p
		}
	}
	return o.LoginPolicy
}

// Options wires the API. When Auth is set, product endpoints require a session and
// ignore every client-supplied tenant. Devices alone keeps the unauthenticated demo
// path for local development (see ADR 0018).
type Options struct {
	// AgentSlots caps the device requests that use the database at once, so the rest of the
	// pool stays free for the dashboard and admin commands; 0 = no cap.
	AgentSlots int
	agentSlots chan struct{}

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
	// Live, when set, supplies the session length and sign-in policy from the dashboard
	// settings (pilot plan Task 1) for every request, overriding SessionTTL/LoginPolicy.
	Live LiveAuthSettings
	// InstanceSettings is the live settings service; the settings API (Task 2) edits it.
	InstanceSettings *settings.Service
	// EnrollLimiter bounds enrollment attempts per token hash, EnrollCeiling all of them
	// together (Task 3). Never per address: a site enrolls through one NAT and every device
	// reaches the listener through the proxy's single address. Nil disables a layer.
	EnrollLimiter *ratelimit.Limiter
	EnrollCeiling *ratelimit.Limiter
	// PartnerLimiter bounds partner key verification per client address.
	PartnerLimiter *ratelimit.Limiter
	// Network supplies the live agent URL, pins, trusted proxies and dashboard scheme
	// (Task 3); unset values fall back to the static fields below.
	Network LiveNetwork
	// NetworkStatus describes listeners and certificates for the settings page.
	NetworkStatus func() NetworkStatus
	// ListenAddr and AgentListenAddr describe the server's bound listener addresses;
	// GET /v1/setup uses them to suggest an initial LAN agent_host during first-run setup.
	ListenAddr      string
	AgentListenAddr string
	// AgentAPK is the provisioning APK uploaded in the dashboard (Task 4); nil disables the
	// upload and the public download.
	AgentAPK *agentapk.Store
	// SecretBox seals per-token secrets (the Wi-Fi password). Nil: none can be stored.
	SecretBox *secretbox.Box
	// Setup is the first-run wizard gate (Task 5); nil means setup is not managed here.
	Setup *SetupGate
	// Org manages sites, groups and admins (Task 6). Mounted only with Auth.
	Org OrgStore
	// WebUI serves the embedded dashboard for every non-API path (Task 7); nil = none.
	WebUI http.Handler
	// MapPack serves the local basemap package (revisi pilot Task 4). Nil keeps every
	// /v1/maps/* route unmounted: the feature is off when no package directory is set.
	MapPack *mappack.Store
	// TrustProxy makes the client limiters read X-Forwarded-For (see TrustProxyHops).
	// Leave it off unless the API is only reachable through reverse proxies.
	TrustProxy bool
	// TrustProxyHops is how many proxies stand in front of the API (each appends to
	// X-Forwarded-For); the client is that many entries from the right. 0 means 1.
	TrustProxyHops int
	// ForceSecureCookie marks the session cookie Secure regardless of how the request
	// arrived (the dashboard is only ever served over HTTPS in production).
	ForceSecureCookie bool
	// AgentPublicURL is the device listener's public base URL written into enrollment
	// tokens; AgentSPKIPins are the pins the QR must carry. Both come from configuration.
	AgentPublicURL string
	AgentSPKIPins  []string
	// AgentAPKURL/AgentAPKSignatureChecksum are the QR's device-admin download extras;
	// AgentAPKSHA256 verifies static-URL APK downloads in ADB provisioning scripts.
	AgentAPKURL               string
	AgentAPKSignatureChecksum string
	AgentAPKSHA256            string
	// ClientIP overrides how the caller is identified; tests use it.
	ClientIP func(*http.Request) string
	// AllowedOrigins are the dashboard origins allowed to call the API with the session
	// cookie. Empty means same-origin only; the demo API keeps its loopback rule.
	AllowedOrigins []string
	// Taxonomy resolves tenant, site and group names. Mounted only with Auth, because
	// every route here takes its tenant from the session.
	Taxonomy store.TaxonomyReader
	// Alerts backs the read and acknowledge endpoints. Mounted only with Auth.
	// Alerts, Audit and Commands back the read and write endpoints mounted with Auth.
	Alerts store.AlertStore
	// Notifications backs the dashboard bell. Mounted only with Auth.
	Notifications store.NotificationStore
	Audit         store.AuditStore
	Commands      store.CommandStore
	// Policies and Enrollment back the policy publish and enrollment token endpoints
	// (ADR 0029). Mounted only with Auth.
	Policies   store.PolicyStore
	Enrollment store.EnrollmentStore
	// Settings is the per-tenant operational row (T13): the offline threshold and the
	// alert destinations. Mounted only with Auth; writes need settings.write.
	Settings store.SettingsStore
	// Partners backs the read-only partner surface (row 7): a bearer-key-authenticated
	// parent listing the tenants it provisions. Mounted whenever set.
	Partners store.PartnerStore
	// Agent backs the heartbeat and command-delivery endpoints the enrolled agent calls.
	Agent store.AgentStore
	// AgentPolicy backs the agent's read-only policy fetch; Expiry backs the command-status
	// summary and the background expiry sweeper (ADR 0036).
	AgentPolicy store.AgentPolicyStore
	Expiry      store.ExpiryStore
	// Apps is the APK catalog (Fase 2). Mounted when set; APKDir must point at the
	// directory holding the uploaded bytes (empty = the upload answers 501).
	Apps   store.AppReleaseStore
	APKDir string
	// DeviceIssuer signs mTLS client certificates when an enrollment arrives with a CSR
	// (ADR 0032 §3). Nil until a Device Issuing CA is configured.
	DeviceIssuer *pki.Issuer
	// Licensing (ADR 0008 / ADR 0059): License reads the activated license and
	// LicenseKeys (or legacy LicenseKey) holds the trusted authority public keys.
	// Without any configured key, dev mode allows everything and labels itself unlicensed.
	License                store.LicenseStore
	LicenseLifecycle       *licenseserver.Lifecycle
	LicenseKey             ed25519.PublicKey
	LicenseKeys            license.KeyRing
	LicenseTrustSource     string
	LicenseOverrideIgnored bool
	LicensePolicy          license.Policy
	// AgentPackage (T8): the application id whose stable catalog lane carries agent
	// updates. Empty disables the self-update flag even with a catalog mounted.
	AgentPackage string
	// RequireAgentCert makes every device endpoint (enrollment stays token-based) refuse a
	// bearer credential: mTLS is the identity and the bearer path is retired.
	RequireAgentCert bool
	// AttestationRoots verifies the supplied attestation chain (ADR 0032 §1). Nil records
	// nothing and accepts the enrollment without attestation.
	AttestationRoots *x509.CertPool
	// Signals fans PostgreSQL NOTIFY notes out to long-poll waiters (ADR 0031). Nil — in
	// tests or a degraded start — never holds: WaitForSignal answers from the cursor alone.
	Signals *store.SignalHub
	// AttestationStatus is Google's revocation status list (ADR 0032 §1), refreshed in the
	// background (ADR 0045). Nil disables the check; Mode "enforce" refuses a chain whose
	// serial appears on the list, "warn" logs.
	AttestationStatus     *attestation.StatusCache
	AttestationStatusMode string
	// ServerTLSNotAfter / DeviceCANotAfter feed the dashboard's certificate-health card.
	// Nil when the server runs without TLS files (dev http) or the file was unreadable.
	ServerTLSNotAfter *time.Time
	DeviceCANotAfter  *time.Time
	// Backups & Health (pilot plan Task 9).
	BackupRunner BackupRunner
	BackupStore  BackupStore
	HealthReader HealthReader
	DiskPath     string
	// Build version & installation identity (pilot plan Task 10).
	BuildInfo      *buildinfo.Info
	Identity       *identity.Holder
	EnsureIdentity func(ctx context.Context, actor string) (identity.Identity, error)
	// Instance updates (pilot plan Task 16): loopback cendoryx-updater channel + update run history store.
	UpdaterURL   string
	UpdaterToken string
	UpdateStore  UpdateStore
	// DataDir holds the uploaded update file (update-staging); ReleaseKeys verify it.
	DataDir     string
	ReleaseKeys license.KeyRing
	CentralURL  string
	// CentralTasks is the MDM side of the central console task queue (Item 258, Task 10).
	CentralTasks CentralTasks
	// TaskInstallationID is the installation CentralTasks lists; nil when it is not mounted.
	TaskInstallationID func() string
	Notify             notify.Sender
	// Remote view (pilot plan Task 22): session persistence + WebSocket relay hub.
	Remote    store.RemoteSessionStore
	RemoteHub *remote.Hub
	// RefusalQueue asynchronously persists known-token enrollment refusals after 403 responses.
	RefusalQueue *RefusalQueue
}

// checkAttestationStatus returns true when the chain may proceed. A hit in enforce mode
// refuses; in warn mode (the default) it only logs, because a stale snapshot must not lock
// a whole fleet out of enrollment.
func checkAttestationStatus(opts Options, chain []*x509.Certificate, what string) bool {
	if opts.AttestationStatus == nil {
		return true
	}
	err := opts.AttestationStatus.Check(chain)
	if err == nil {
		return true
	}
	if opts.AttestationStatusMode == "enforce" {
		slog.Warn("attestation chain refused by the status list", "where", what, "error", err)
		return false
	}
	if errors.Is(err, attestation.ErrStatusUnavailable) {
		slog.Warn("attestation status list unavailable; continuing in warn mode", "where", what)
	} else {
		slog.Warn("attestation chain appears revoked; continuing in warn mode", "where", what, "error", err)
	}
	return true
}

type statusResponse struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	// RetryAfterSeconds is set when a failure just started or extended a lock, so
	// a person knows to wait instead of trying a sixth password.
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
}

type deviceDTO struct {
	ID               string   `json:"id"`
	TenantID         string   `json:"tenant_id"`
	SiteID           string   `json:"site_id"`
	GroupID          string   `json:"group_id"`
	Name             string   `json:"name"`
	Platform         string   `json:"platform"`
	ConnectionState  string   `json:"connection_state"`
	ComplianceState  string   `json:"compliance_state"`
	AttentionReasons []string `json:"attention_reasons"`
	LastSeenAt       *string  `json:"last_seen_at,omitempty"`
	SerialNumber     *string  `json:"serial_number,omitempty"`
	BatteryPercent   *int     `json:"battery_percent,omitempty"`
	AgentVersion     *string  `json:"agent_version,omitempty"`
	AgentVersionCode *int64   `json:"agent_version_code,omitempty"`
	// Hardware facts (roadmap Fase 1): what the handset reported at enrollment and the
	// newest heartbeat. Omitted while unknown, never invented.
	Manufacturer      *string `json:"manufacturer,omitempty"`
	Model             *string `json:"model,omitempty"`
	OsVersion         *string `json:"os_version,omitempty"`
	SdkInt            *int    `json:"sdk_int,omitempty"`
	SecurityPatch     *string `json:"security_patch,omitempty"`
	BatteryCycleCount *int    `json:"battery_cycle_count,omitempty"`
	// Identity and network inventory (Task 19). IMEI and MEID are hardware identifiers and
	// are only emitted to roles holding devices.manage.
	IMEI              *string `json:"imei,omitempty"`
	MEID              *string `json:"meid,omitempty"`
	WifiMAC           *string `json:"wifi_mac,omitempty"`
	WifiSSID          *string `json:"wifi_ssid,omitempty"`
	IPAddress         *string `json:"ip_address,omitempty"`
	Carrier           *string `json:"carrier,omitempty"`
	SignalDBM         *int    `json:"signal_dbm,omitempty"`
	PolicyVersionSeen *uint64 `json:"policy_version_seen,omitempty"`
	// AppliedPolicyVersion, PolicyApplyState and PolicyRuleStatus expose the
	// enforcement report (ADR 0041). PolicyRuleStatus is passed through as raw JSON
	// because the server itself shaped and validated it at heartbeat time.
	AppliedPolicyVersion *uint64         `json:"applied_policy_version,omitempty"`
	PolicyApplyState     *string         `json:"policy_apply_state,omitempty"`
	PolicyRuleStatus     json.RawMessage `json:"policy_rule_status,omitempty"`
	// Live device credential facts (ADR 0032/0043): the dashboard shows the identity a
	// device actually holds, including the VERIFIED attestation summary — never a claim.
	CredentialKind        *string         `json:"credential_kind,omitempty"`
	CredentialNotAfter    *string         `json:"credential_not_after,omitempty"`
	CredentialKeyLevel    *string         `json:"credential_key_level,omitempty"`
	CredentialAttestation json.RawMessage `json:"credential_attestation,omitempty"`
	// CurrentShift is the operator holding the device (ADR 0009 custody) and carries
	// personal data, so it is only emitted to roles holding custody.read (ADR 0046/0047);
	// other roles learn only HolderPresent, never who the operator is.
	CurrentShift *shiftDTO `json:"current_shift,omitempty"`
	// HolderPresent is always present in the JSON: true when an open shift exists,
	// independent of whether the caller may see the operator behind it.
	HolderPresent    bool `json:"holder_present"`
	ControlAvailable bool `json:"control_available"`
	// RetiredAt marks a device taken out of the fleet (migration 0038).
	RetiredAt *string `json:"retired_at,omitempty"`
	// ReleaseState and ReleaseDeadline follow a two-stage release (ADR 0067).
	ReleaseState    string  `json:"release_state,omitempty"`
	ReleaseDeadline *string `json:"release_deadline,omitempty"`
	// KioskPausedUntil is the expiry of an active admin-PIN pause (migration 0060).
	KioskPausedUntil *string `json:"kiosk_paused_until,omitempty"`
	// RetireOnWipe is true while awaiting wipe ack before auto-retirement (migration 0060).
	RetireOnWipe bool `json:"retire_on_wipe,omitempty"`
}

type shiftDTO struct {
	EmployeeID string `json:"employee_id"`
	Name       string `json:"name,omitempty"`
	StartedAt  string `json:"started_at"`
}

// NewAgent narrows the handler for the device listener. The split-listener deployment gives
// devices their own TLS port on every interface, so that port must not become a second door
// to the management API: only the agent namespace, the provisioning APK and the liveness
// probe pass. /readyz stays on the dashboard path because its answer says whether the
// database is wired, which is the management plane's business (ADR 0032 §4).
func NewAgent(dashboard http.Handler) http.Handler {
	allow := func(p string) bool {
		return strings.HasPrefix(p, "/v1/agent/") || p == AgentAPKPath || p == "/healthz"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Judge the CLEANED path: ServeMux cleans and redirects ".." before it routes, so a
		// raw prefix test would let /v1/agent/../v1/devices through to the dashboard mux.
		clean := path.Clean("/" + r.URL.Path)
		if !allow(clean) {
			http.NotFound(w, r)
			return
		}
		if clean != r.URL.Path {
			r = r.Clone(r.Context())
			r.URL.Path = clean
			r.URL.RawPath = ""
		}
		dashboard.ServeHTTP(w, r)
	})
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
	if opts.AgentSlots > 0 {
		opts.agentSlots = make(chan struct{}, opts.AgentSlots)
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = 8 * time.Hour
	}
	if !opts.LoginPolicy.Valid() {
		opts.LoginPolicy = auth.DefaultLoginPolicy
	}
	if opts.Remote != nil && opts.RemoteHub == nil {
		rs := opts.Remote
		nowFn := opts.Now
		opts.RemoteHub = remote.NewHub(func(ctx context.Context, tenantID, sessionID, reason string) {
			_, _ = rs.FinishRemoteSession(ctx, tenantID, sessionID, reason, store.AuditActor{Kind: "system", Identifier: "system:remote-relay"}, nowFn())
		})
	}
	if opts.RefusalQueue == nil && opts.Enrollment != nil {
		opts.RefusalQueue = NewRefusalQueue(opts.Enrollment, DefaultRefusalQueueCapacity)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
	})
	mux.HandleFunc("GET /v1/version", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, effectiveBuildInfo(opts))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		// Ready means the database answers now. A load balancer or monitor must see a lost
		// database as not ready, instead of a 200 that only proves the wiring.
		if pinger, ok := opts.Devices.(store.Pinger); ok {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			err := pinger.Ping(ctx)
			cancel()
			if err != nil {
				slog.Error("readiness: database ping failed", "error", err)
				writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "not_ready", Reason: "database is not answering"})
				return
			}
		}
		switch {
		case opts.Auth != nil && opts.Devices != nil:
			writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Reason: "authenticated API; writes are audited, and health only proves the stores are wired"})
		case opts.Devices != nil:
			writeJSON(w, http.StatusOK, statusResponse{Status: "ready", Reason: "demo read API only; authentication is not implemented"})
		default:
			writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "not_ready", Reason: "database, authentication and agent gateway are not configured"})
		}
	})

	// Each domain registers its own routes from its own file, so parallel work streams add
	// one entry below instead of editing a shared block (docs/workplan-parallel.md).
	for _, register := range []func(*http.ServeMux, Options){
		registerAuthRoutes,
		registerAlertRoutes,
		registerNotificationRoutes,
		registerAuditRoutes,
		registerLicenseRoutes,
		registerFileRoutes,
		registerTaxonomyRoutes,
		registerDeviceRoutes,
		registerCustodyRoutes,
		registerUsageReportRoutes,
		registerPilotReportRoutes,
		registerOperatorsRoutes,
		registerAppRoutes,
		registerOverviewRoutes,
		registerAgentRoutes,
		registerCommandRoutes,
		registerPolicyRoutes,
		registerKioskProfileRoutes,
		registerManagedConfigRoutes,
		registerEnrollmentRoutes,
		registerSettingsRoutes,
		registerInstanceSettingsRoutes,
		registerBackupHealthRoutes,
		registerCentralTaskRoutes,
		registerUpdatesRoutes,
		registerNetworkRoutes,
		registerAgentAPKRoutes,
		registerSetupRoutes,
		registerOrgRoutes,
		registerPartnerRoutes,
		registerRemoteRoutes,
		registerMapRoutes,
	} {
		register(mux, opts)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// The embedded dashboard (Task 7) owns every path the API does not; API and agent
		// prefixes stay 404 so a typo never answers with the app's HTML.
		if opts.WebUI != nil && !strings.HasPrefix(r.URL.Path, "/v1/") && !strings.HasPrefix(r.URL.Path, "/agent/") {
			opts.WebUI.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	})
	return withRequestID(withCORS(withSetupGate(mux, opts), opts))
}

// requireCap wraps a session handler with one capability check that fails closed.
func requireCap(opts Options, cap auth.Capability, reason string, next func(http.ResponseWriter, *http.Request, store.Session)) http.Handler {
	return requireSession(opts, func(w http.ResponseWriter, r *http.Request, s store.Session) {
		if !auth.Role(s.Role).Can(cap) {
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: reason})
			return
		}
		next(w, r, s)
	})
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
		// License read-only mode (ADR 0008, roadmap Fase 3): with a configured license key and
		// an expired lease (grace consumed), the dashboard may read but not mutate. Agents are
		// untouched — policy keeps enforcing on the device — and /v1/auth/* stays available so
		// the admin can always sign out.
		r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess))
		if reason, blocked := opts.licenseWriteBlockReason(r); blocked {
			writeJSON(w, http.StatusForbidden, statusResponse{Status: "forbidden", Reason: reason})
			return
		}
		next(w, r, sess)
	})
}

func (o Options) hasLicenseEnforcement() bool {
	return o.License != nil && (o.LicenseKeys.Len() > 0 || o.LicenseKey != nil)
}

// licenseWriteBlocked reports whether this admin request is a mutation that the installation's
// expired, revoked, or invalid license forbids. No store or no trusted keys means dev mode.
func (o Options) licenseWriteBlocked(r *http.Request) bool {
	_, blocked := o.licenseWriteBlockReason(r)
	return blocked
}

func (o Options) licenseWriteBlockReason(r *http.Request) (string, bool) {
	if !o.hasLicenseEnforcement() {
		return "", false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return "", false
	}
	if strings.HasPrefix(r.URL.Path, "/v1/auth/") || (r.Method == http.MethodPost && (r.URL.Path == "/v1/instance/license" || r.URL.Path == "/v1/instance/license/check-now" || r.URL.Path == "/v1/license/notice-ack" || r.URL.Path == "/v1/maps/reverify")) {
		return "", false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	eff := resolveEffectiveLicense(ctx, o, o.authTenantID(r))
	if eff.Status == store.LicenseStatusValid && eff.OverCapacity && r.Method == http.MethodDelete && isDeviceRetirePath(r.URL.Path) {
		return "", false
	}
	return o.writeBlockedReason(eff)
}

func isDeviceRetirePath(p string) bool {
	return strings.HasPrefix(p, "/v1/devices/") && strings.Count(p, "/") == 3 && len(p) > len("/v1/devices/")
}

// writeBlockedReason is the license-status half of the write gate, shared with GET
// /v1/license so the dashboard sees exactly the rule the middleware enforces.
func (o Options) writeBlockedReason(eff store.EffectiveLicense) (string, bool) {
	if !o.hasLicenseEnforcement() {
		return "", false
	}
	switch eff.Status {
	case store.LicenseStatusRevoked:
		return "license revoked — the dashboard is in read-only mode", true
	case store.LicenseStatusInvalid:
		return "license record invalid — import or reactivate", true
	case store.LicenseStatusExpired:
		return "license expired — the dashboard is in read-only mode", true
	case store.LicenseStatusValid:
		if eff.OverCapacity {
			return "device count exceeds licensed seats — dashboard is in read-only mode until devices are retired or capacity is increased", true
		}
		return "", false
	default:
		// none, grace, unlicensed, and unavailable never lock out dashboard recovery (ADR 0050).
		return "", false
	}
}

// authTenantID returns the session tenant stashed by the auth middleware; the license
// gate runs after requireSession resolved it.
func (o Options) authTenantID(r *http.Request) string {
	if s := r.Context().Value(sessionKey{}); s != nil {
		if sess, ok := s.(store.Session); ok {
			return sess.TenantID
		}
	}
	return ""
}

// sessionKey carries the authenticated session through the request context.
type sessionKey struct{}

// secureCookie marks the cookie Secure when the connection is TLS, or when a reverse
// proxy terminated TLS. The proxy must set X-Forwarded-Proto and strip client-supplied
// values; otherwise a direct HTTP caller could weaken the flag.
// secureCookie decides the session cookie's Secure flag. ForceSecureCookie (production
// behind a TLS proxy) wins: a proxy chain that rewrites X-Forwarded-Proto to "http" must not
// silently downgrade the cookie.
func secureCookie(r *http.Request, opts Options) bool {
	if opts.Network != nil && opts.Network.DashboardHTTPS() {
		return true
	}
	return opts.ForceSecureCookie || opts.forwardedScheme(r)
}

// deviceView names what the caller may see beyond devices.read. The zero value — the demo
// path, which has no session to prove any capability — hides both (ADR 0047: fail closed).
type deviceView struct {
	shift       bool // custody.read: who holds the device (ADR 0046)
	identifiers bool // devices.manage: IMEI/MEID, and searching by them (Task 19)
}

func viewFor(role string) deviceView {
	r := auth.Role(role)
	return deviceView{shift: r.Can(auth.CapCustodyRead), identifiers: r.Can(auth.CapDevicesManage)}
}

// handleListDevices serves a tenant scope decided by the caller (session or config).
func handleListDevices(w http.ResponseWriter, r *http.Request, opts Options, tenantID string, demo bool, view deviceView) {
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
	filter.Releasing = q.Get("releasing") == "true"
	// q searches serial number, model and device id; bounded so a pasted blob cannot
	// become an expensive pattern.
	if search := strings.TrimSpace(q.Get("q")); search != "" {
		if len(search) > 64 {
			writeJSON(w, http.StatusBadRequest, statusResponse{Status: "invalid_request", Reason: "q must be at most 64 characters"})
			return
		}
		filter.Query = search
		filter.MatchIdentifiers = view.identifiers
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
	publishedFor := policyForDevices(ctx, opts.AgentPolicy, tenantID)
	for _, d := range page.Devices {
		out.Devices = append(out.Devices, toDeviceDTO(d, publishedFor(d), view, opts.Now()))
	}
	writeJSON(w, http.StatusOK, out)
}

func hasAgentCapability(caps []string, target string) bool {
	for _, c := range caps {
		if c == target {
			return true
		}
	}
	return false
}

// policyForDevices resolves each distinct group's published policy once per request, so a
// device list corrects a one-app kiosk report with one policy read per group rather than per
// device. A lookup failure leaves that group uncorrected (the stored report is shown) instead
// of failing the read.
func policyForDevices(ctx context.Context, agent store.AgentPolicyStore, tenantID string) func(store.Device) store.PublishedPolicy {
	cache := make(map[string]store.PublishedPolicy)
	return func(d store.Device) store.PublishedPolicy {
		if p, ok := cache[d.GroupID]; ok {
			return p
		}
		p, _ := publishedPolicyFor(ctx, agent, tenantID, d.GroupID)
		cache[d.GroupID] = p
		return p
	}
}

// publishedPolicyFor reads one group's current published policy. A missing policy, an
// unreadable one, or a nil store yields the zero value (Version 0 = none), which the read
// path treats as "no correction".
func publishedPolicyFor(ctx context.Context, agent store.AgentPolicyStore, tenantID, groupID string) (store.PublishedPolicy, error) {
	if agent == nil || groupID == "" {
		return store.PublishedPolicy{}, nil
	}
	p, err := agent.PublishedPolicyForGroup(ctx, tenantID, groupID)
	if err != nil {
		return store.PublishedPolicy{}, err
	}
	return p, nil
}

// toDeviceDTO shapes the device read model. includeShift gates the operator identity:
// only callers whose role holds custody.read may see who is holding the device; every
// caller always learns whether the device is held at all (ADR 0047). published is the
// device's group policy; a one-app kiosk that this device's agent cannot hold is reported
// as failed/kiosk_not_locked instead of applied.
func toDeviceDTO(d store.Device, published store.PublishedPolicy, view deviceView, now time.Time) deviceDTO {
	dto := deviceDTO{
		ID: d.ID, TenantID: d.TenantID, SiteID: d.SiteID, GroupID: d.GroupID, Name: d.Name,
		Platform: d.Platform, ConnectionState: d.ConnectionState, ComplianceState: d.ComplianceState,
		AttentionReasons: d.AttentionReasons, SerialNumber: d.SerialNumber, BatteryPercent: d.BatteryPercent,
		AgentVersion: d.AgentVersion, AgentVersionCode: d.AgentVersionCode, PolicyVersionSeen: d.PolicyVersionSeen,
		Manufacturer: d.Manufacturer, Model: d.Model, OsVersion: d.OsVersion, SdkInt: d.SdkInt,
		SecurityPatch: d.SecurityPatch, BatteryCycleCount: d.BatteryCycleCount,
		AppliedPolicyVersion: d.AppliedPolicyVersion,
		WifiMAC:              d.WifiMAC, WifiSSID: d.WifiSSID, IPAddress: d.IPAddress, Carrier: d.Carrier, SignalDBM: d.SignalDBM,
	}
	state, detail := store.EffectivePolicyApply(d, published, hasAgentCapability(d.AgentCapabilities, store.KioskCapabilitySingleV1))
	dto.PolicyApplyState = state
	if view.identifiers {
		dto.IMEI, dto.MEID = d.IMEI, d.MEID
	}
	if len(detail) > 0 {
		// The detail jsonb was built by this server's own heartbeat validation, so it is
		// already an object of {"rules":[...]}: emit it as-is, minus a wrapping detail.
		var d struct {
			Rules json.RawMessage `json:"rules"`
		}
		if err := json.Unmarshal(detail, &d); err == nil && len(d.Rules) > 0 {
			dto.PolicyRuleStatus = d.Rules
		}
	}
	if dto.AttentionReasons == nil {
		dto.AttentionReasons = []string{}
	}
	if d.LastSeenAt != nil {
		s := d.LastSeenAt.UTC().Format(time.RFC3339)
		dto.LastSeenAt = &s
	}
	if d.CredentialKind != nil {
		dto.CredentialKind = d.CredentialKind
	}
	if d.CredentialNotAfter != nil {
		s := d.CredentialNotAfter.UTC().Format(time.RFC3339)
		dto.CredentialNotAfter = &s
	}
	if d.CredentialKeyLevel != nil {
		dto.CredentialKeyLevel = d.CredentialKeyLevel
	}
	if len(d.CredentialAttestation) > 0 {
		dto.CredentialAttestation = json.RawMessage(d.CredentialAttestation)
	}
	dto.HolderPresent = d.CurrentShift != nil || d.HolderPresent
	dto.ControlAvailable = d.ControlAvailable
	if d.RetiredAt != nil {
		s := d.RetiredAt.UTC().Format(time.RFC3339)
		dto.RetiredAt = &s
	}
	dto.ReleaseState = d.ReleaseState
	if d.ReleaseDeadline != nil {
		s := d.ReleaseDeadline.UTC().Format(time.RFC3339)
		dto.ReleaseDeadline = &s
	}
	// The agent keeps reporting its pause after the kiosk left the policy; once the device
	// applied a policy without one there is nothing to resume.
	kioskGone := d.AppliedPolicyVersion != nil && *d.AppliedPolicyVersion == uint64(published.Version) && !policyrules.HasKiosk(published.Rules)
	if d.KioskPausedUntil != nil && d.KioskPausedUntil.After(now) && !kioskGone {
		s := d.KioskPausedUntil.UTC().Format(time.RFC3339)
		dto.KioskPausedUntil = &s
	}
	dto.RetireOnWipe = d.RetireOnWipe
	if d.CurrentShift != nil && view.shift {
		dto.CurrentShift = &shiftDTO{
			EmployeeID: d.CurrentShift.OperatorEmployeeID,
			Name:       d.CurrentShift.OperatorName,
			StartedAt:  d.CurrentShift.StartedAt.UTC().Format(time.RFC3339),
		}
	}
	return dto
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
		h.Set("Access-Control-Expose-Headers", "X-Request-Id, Accept-Ranges, Content-Range, Content-Length, ETag")
		if credentials {
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type, Idempotency-Key, Authorization, Range, If-Range")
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

// withRequestID attaches an opaque per-request correlation ID (X-Request-Id) to every
// response so support tickets can reference server logs without leaking client data.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := sanitizeRequestID(r.Header.Get("X-Request-Id"))
		if id == "" {
			id = newRequestID()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r)
	})
}

func newRequestID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "req_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "req_" + hex.EncodeToString(b[:])
}

func sanitizeRequestID(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return ""
		}
	}
	return s
}
