package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// Config contains process-level settings. No tenant identity is ever inferred from a
// request header; the demo read API uses a tenant fixed by server configuration.
type Config struct {
	ListenAddr      string
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	ShutdownTimeout time.Duration
	DemoReadAPI     bool // opt-in, loopback-only, unauthenticated read API
	DemoTenantID    string
	AuthEnabled     bool // password + TOTP sessions
	SessionTTL      time.Duration
	DatabaseURL     string

	// Sign-in throttling (ADR 0020).
	LoginMaxAttempts int
	LoginLockBase    time.Duration
	LoginLockCap     time.Duration
	LoginIPBurst     int
	LoginIPPerMinute float64
	TrustProxy       bool // read X-Forwarded-For for the per-client limit
	TrustProxyHops   int  // how many proxies append to X-Forwarded-For in front of the API
	TrustedProxies   string
	// CookieSecure forces the session cookie's Secure flag (production behind HTTPS).
	CookieSecure bool
	// AgentPublicURL/AgentSPKIPins are written into enrollment tokens so the QR names the
	// device listener and carries the pins a release agent requires (ADR 0042).
	AgentPublicURL string
	AgentSPKIPins  []string
	// AgentAPKURL/AgentAPKSignatureChecksum let the dashboard QR provision a factory-reset
	// handset (download + verify the agent). Empty: the QR only enrolls an installed agent.
	AgentAPKURL               string
	AgentAPKSignatureChecksum string
	AgentAPKSHA256            string
	AgentAPKCAFile            string

	// AllowedOrigins lists the dashboard origins that may call the API with the session
	// cookie. Empty means "same origin only".
	AllowedOrigins []string

	// TLSCert/TLSCKey serve TLS straight from the process (ADR 0032 §4: the agent path is
	// terminated in the Go binary, not by an off-box proxy, so pinning works end to end).
	// Empty keeps plain HTTP for local development and same-host reverse proxies.
	TLSCertFile string
	TLSKeyFile  string
	// AgentListenAddr, when set, opens a second listener that serves TLS (and mTLS) for
	// devices, while ListenAddr stays plain HTTP for the same-host dashboard proxy. Empty
	// keeps one listener, which serves TLS when TLSCertFile is set.
	AgentListenAddr string
	// DeviceClientCAFile is the PEM CA (or bundle) that signed the devices' client
	// certificates. When set together with TLS, the listener asks for a client cert and
	// the agent path authenticates mTLS by certificate fingerprint (ADR 0043).
	DeviceClientCAFile string
	// DeviceCACertFile/DeviceCAKeyFile are the Device Issuing CA used to sign client
	// certificates. Empty until the enrollment CSR endpoint exists; they are paired the
	// same way TLSCert/TLSKey are.
	DeviceCACertFile string
	DeviceCAKeyFile  string
	// AgentRequireMTLS retires the bearer path for device endpoints: only a client
	// certificate authenticates (enrollment stays token-based). Requires the client CA.
	AgentRequireMTLS bool
	// AttestationRootsFile is a PEM bundle of the attestation roots (the Google roots in
	// production). When set, an enrollment that carries an attestation chain is verified.
	AttestationRootsFile string
	// AttestationStatusFile/URL load Google's attestation status list; Mode is warn|enforce.
	AttestationStatusFile string
	AttestationStatusURL  string
	AttestationStatusMode string
	// AttestationStatusRefreshMinutes is how often the URL is re-fetched (0 disables).
	AttestationStatusRefreshMinutes int

	// APKDir is where uploaded APK bytes live (Fase 2 app catalog). Empty disables the
	// upload (501) while the catalog still lists any existing releases.
	APKDir string

	// Alert delivery (ADR 0010): Email and Telegram, each enabled only when fully
	// configured. Destinations are captured per notification at enqueue time.
	AlertEmailTo        string
	AlertTelegramChatID string
	SMTPAddr            string
	SMTPFrom            string
	SMTPUser            string
	SMTPPass            string
	TelegramBotToken    string

	// Licensing (ADR 0008, roadmap Fase 3): base64 Ed25519 public key of the central
	// license authority. Empty = licensing off (dev mode); set = enforcement is live.
	LicensePublicKey        string
	LicenseRejectV1         bool // Phase 2 cutoff: reject stored v1 licenses
	LicenseStrictUnlicensed bool // Phase 2 cutoff: block new enrollments & paid gates when unlicensed

	// AgentPackage (T8): the application id whose stable catalog lane carries agent
	// updates. Defaults to the product agent; a deployment that never uploads agent
	// releases simply never triggers the flag.
	AgentPackage string

	// CustodyRetentionDays (T14, ADR 0010): how long closed custody session history is
	// kept. Default 5 years. Audit events are intentionally not swept here: they are
	// append-only (ADR 0025) and their 7-year window is a purge decision for the owner.
	CustodyRetentionDays int

	// MasterKey seals secrets stored in instance_settings (pilot plan Task 1). The installer
	// writes it into the bootstrap file; CENDORYX_MASTER_KEY is the dev/CI path. Nil: secrets
	// cannot be stored in the dashboard and environment secrets keep applying.
	MasterKey []byte

	// DataDir holds installation files (managed CAs; later APKs and backups). ManagedPKI is
	// on when DataDir is set and no certificate files are: the CAs and the listener leaf are
	// created and renewed by the server (pilot plan Task 3).
	DataDir    string
	ManagedPKI bool
	// MapDir holds the local Indonesia basemap package (revisi pilot Task 3). It is
	// deliberately OUTSIDE DataDir so DB+PKI backups never grow by gigabytes of tiles,
	// and outside the MSI: CENDORYX_MAP_DIR wins, else <parent(DataDir)>/maps.
	MapDir string
	// MapPublicKey is the trusted signing keyring for map packages:
	// "<key_id>:<base64>" pairs or a single base64 key. Deliberately a different variable
	// from the license authority key: map packages are signed by the release pipeline and
	// verified with release keys, never with license trust.
	MapPublicKey string
	// AgentAPKDir holds the provisioning agent APK uploaded in the dashboard (Task 4):
	// <data dir>/agent, or <APK dir>/_agent in development. Empty disables the upload.
	AgentAPKDir string

	// Central phone-home (T11): the distribution server registers with the authority and
	// phones telemetry in. Empty URL disables it entirely (default, dev-safe).
	CentralURL             string
	CentralRegistrationKey string
	// Updater channel (pilot plan Task 16): local loopback updater daemon/service + bearer token.
	UpdaterURL   string
	UpdaterToken string

	// Backup (Task 9): optional privileged DB URL for pg_dump (defaults to DatabaseURL)
	// and explicit pg_dump binary path (auto-discovered otherwise).
	BackupDatabaseURL string
	PgDumpPath        string
}

func Load() (Config, error) {
	c := Config{
		ListenAddr: "127.0.0.1:8080", ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, ShutdownTimeout: 10 * time.Second,
		LoginMaxAttempts: 5, LoginLockBase: time.Minute, LoginLockCap: 15 * time.Minute,
		LoginIPBurst: 10, LoginIPPerMinute: 20,
	}
	if v := getenv("CENDORYX_LISTEN_ADDR"); v != "" {
		c.ListenAddr = v
	}
	if v := getenv("CENDORYX_SHUTDOWN_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 120 {
			return Config{}, errors.New("CENDORYX_SHUTDOWN_SECONDS must be an integer from 1 to 120")
		}
		c.ShutdownTimeout = time.Duration(n) * time.Second
	}
	host, port, err := net.SplitHostPort(c.ListenAddr)
	if err != nil {
		return Config{}, fmt.Errorf("invalid CENDORYX_LISTEN_ADDR: %w", err)
	}
	if strings.TrimSpace(port) == "" || strings.TrimSpace(host) == "" {
		return Config{}, errors.New("listen address must contain host and port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return Config{}, errors.New("listen port must be 1..65535")
	}

	c.AuthEnabled = getenv("CENDORYX_AUTH_ENABLED") == "1"
	c.SessionTTL = 8 * time.Hour
	if v := getenv("CENDORYX_SESSION_HOURS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 72 {
			return Config{}, errors.New("CENDORYX_SESSION_HOURS must be an integer from 1 to 72")
		}
		c.SessionTTL = time.Duration(n) * time.Hour
	}
	c.DatabaseURL = strings.TrimSpace(getenv("CENDORYX_DATABASE_URL"))
	c.BackupDatabaseURL = strings.TrimSpace(getenv("CENDORYX_BACKUP_DATABASE_URL"))
	if c.BackupDatabaseURL == "" {
		c.BackupDatabaseURL = c.DatabaseURL
	}
	// In the Docker production stack the backup DSN carries no password; the password is
	// supplied separately so it never sits in the compose file's URL string.
	if pw := strings.TrimSpace(getenv("CENDORYX_BACKUP_DB_PASSWORD")); pw != "" {
		// A password for the backup role must never be injected into the runtime role's DSN,
		// so the backup URL has to be set explicitly in that mode.
		if strings.TrimSpace(getenv("CENDORYX_BACKUP_DATABASE_URL")) == "" {
			return Config{}, errors.New("CENDORYX_BACKUP_DB_PASSWORD is set but CENDORYX_BACKUP_DATABASE_URL is empty")
		}
		injected, err := withURLPassword(c.BackupDatabaseURL, pw)
		if err != nil {
			return Config{}, fmt.Errorf("CENDORYX_BACKUP_DB_PASSWORD is set but the backup database URL is unusable: %w", err)
		}
		c.BackupDatabaseURL = injected
	}
	c.PgDumpPath = strings.TrimSpace(getenv("CENDORYX_PG_DUMP"))
	c.DemoReadAPI = getenv("CENDORYX_DEMO_READ_API") == "1"
	// CENDORYX_TRUST_PROXY is the number of reverse proxies in front of the API: 1 = only the
	// bundled nginx, 2 = a host TLS proxy plus the bundled nginx. 0/empty = trust none.
	if v := strings.TrimSpace(getenv("CENDORYX_TRUST_PROXY")); v != "" && v != "0" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 5 {
			return Config{}, errors.New("CENDORYX_TRUST_PROXY must be the number of proxies in front of the API (0-5)")
		}
		c.TrustProxy, c.TrustProxyHops = true, n
	}
	if v := strings.TrimSpace(getenv("CENDORYX_TRUSTED_PROXIES")); v != "" {
		if err := validateTrustedProxies(v); err != nil {
			return Config{}, err
		}
		c.TrustedProxies = v
	}
	origins, err := parseOrigins(getenv("CENDORYX_ALLOWED_ORIGINS"))
	if err != nil {
		return Config{}, err
	}
	c.AllowedOrigins = origins

	// Both files or neither: a half-configured listener must refuse to start instead of
	// silently serving cleartext.
	c.TLSCertFile = strings.TrimSpace(getenv("CENDORYX_TLS_CERT"))
	c.TLSKeyFile = strings.TrimSpace(getenv("CENDORYX_TLS_KEY"))
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return Config{}, errors.New("CENDORYX_TLS_CERT and CENDORYX_TLS_KEY must be set together")
	}
	c.CookieSecure = getenv("CENDORYX_COOKIE_SECURE") == "1"
	// The data dir (pilot plan Task 3) holds the managed CAs; without certificate files it
	// turns the managed PKI on. The bootstrap file sets it from Task 5 on.
	c.DataDir = strings.TrimSpace(getenv("CENDORYX_DATA_DIR"))
	managed := c.DataDir != "" && c.TLSCertFile == ""
	if c.DataDir != "" {
		c.AgentAPKDir = filepath.Join(c.DataDir, "agent")
	}
	c.MapDir = strings.TrimSpace(getenv("CENDORYX_MAP_DIR"))
	if c.MapDir == "" && c.DataDir != "" {
		c.MapDir = filepath.Join(filepath.Dir(c.DataDir), "maps")
	}
	c.MapPublicKey = strings.TrimSpace(getenv("CENDORYX_MAP_PUBLIC_KEY"))
	if v := strings.TrimRight(strings.TrimSpace(getenv("CENDORYX_AGENT_PUBLIC_URL")), "/"); v != "" {
		u, err := url.Parse(v)
		if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return Config{}, errors.New("CENDORYX_AGENT_PUBLIC_URL must be https://host[:port] (the device listener), without a path")
		}
		c.AgentPublicURL = u.Scheme + "://" + u.Host
	}
	for _, p := range strings.Split(getenv("CENDORYX_AGENT_SPKI_PINS"), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(p)
		if err != nil || len(raw) != 32 {
			return Config{}, errors.New("CENDORYX_AGENT_SPKI_PINS must be comma-separated base64 SHA-256 SPKI pins")
		}
		c.AgentSPKIPins = append(c.AgentSPKIPins, p)
	}
	if len(c.AgentSPKIPins) > 3 {
		return Config{}, errors.New("CENDORYX_AGENT_SPKI_PINS holds at most 3 pins")
	}
	if c.AgentPublicURL != "" && len(c.AgentSPKIPins) == 0 {
		return Config{}, errors.New("CENDORYX_AGENT_PUBLIC_URL requires CENDORYX_AGENT_SPKI_PINS: release agents refuse https without pins")
	}
	// QR provisioning of a factory-reset handset needs the agent APK's download location and
	// its signing-certificate checksum (the Android PROVISIONING_DEVICE_ADMIN_* extras). Both
	// or neither: one without the other produces a QR the setup wizard rejects.
	c.AgentAPKURL = strings.TrimSpace(getenv("CENDORYX_AGENT_APK_URL"))
	c.AgentAPKSignatureChecksum = strings.TrimSpace(getenv("CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM"))
	if (c.AgentAPKURL == "") != (c.AgentAPKSignatureChecksum == "") {
		return Config{}, errors.New("CENDORYX_AGENT_APK_URL and CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM must be set together")
	}
	if c.AgentAPKURL != "" {
		u, err := url.Parse(c.AgentAPKURL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return Config{}, errors.New("CENDORYX_AGENT_APK_URL must be an https URL the setup wizard can download")
		}
		sum, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(c.AgentAPKSignatureChecksum, "="))
		if err != nil || len(sum) != 32 {
			return Config{}, errors.New("CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM must be the URL-safe base64 SHA-256 of the APK signing certificate")
		}
	}
	c.AgentAPKSHA256 = strings.ToLower(strings.TrimSpace(getenv("CENDORYX_AGENT_APK_SHA256")))
	if c.AgentAPKSHA256 != "" && !isHex64(c.AgentAPKSHA256) {
		return Config{}, errors.New("CENDORYX_AGENT_APK_SHA256 must be a 64-character hex SHA-256 digest")
	}
	c.AgentAPKCAFile = strings.TrimSpace(getenv("CENDORYX_AGENT_APK_CA_CERT"))
	c.AgentListenAddr = strings.TrimSpace(getenv("CENDORYX_AGENT_LISTEN_ADDR"))
	if c.AgentListenAddr == "" && managed {
		c.AgentListenAddr = ":8443"
	}
	if c.AgentListenAddr != "" {
		if c.TLSCertFile == "" && !managed {
			return Config{}, errors.New("CENDORYX_AGENT_LISTEN_ADDR requires CENDORYX_TLS_CERT and CENDORYX_TLS_KEY: the agent listener never serves cleartext")
		}
		if _, _, err := net.SplitHostPort(c.AgentListenAddr); err != nil {
			return Config{}, fmt.Errorf("invalid CENDORYX_AGENT_LISTEN_ADDR: %w", err)
		}
		if c.AgentListenAddr == c.ListenAddr {
			return Config{}, errors.New("CENDORYX_AGENT_LISTEN_ADDR must differ from CENDORYX_LISTEN_ADDR")
		}
	}
	c.DeviceClientCAFile = strings.TrimSpace(getenv("CENDORYX_DEVICE_CLIENT_CA"))
	// A client CA only means something once TLS is on; a client CA alone is a misconfig.
	if c.DeviceClientCAFile != "" && c.TLSCertFile == "" {
		return Config{}, errors.New("CENDORYX_DEVICE_CLIENT_CA requires CENDORYX_TLS_CERT and CENDORYX_TLS_KEY")
	}
	c.DeviceCACertFile = strings.TrimSpace(getenv("CENDORYX_DEVICE_CA_CERT"))
	c.DeviceCAKeyFile = strings.TrimSpace(getenv("CENDORYX_DEVICE_CA_KEY"))
	if (c.DeviceCACertFile == "") != (c.DeviceCAKeyFile == "") {
		return Config{}, errors.New("CENDORYX_DEVICE_CA_CERT and CENDORYX_DEVICE_CA_KEY must be set together")
	}
	c.AttestationRootsFile = strings.TrimSpace(getenv("CENDORYX_ATTESTATION_ROOTS"))
	// Google's attestation status list (revoked/suspended keys): a local snapshot and/or a
	// URL fetched at startup; mode decides whether a hit only logs (warn) or refuses
	// (enforce). Unknown serials are always fine — the list only names bad keys.
	c.AttestationStatusFile = strings.TrimSpace(getenv("CENDORYX_ATTESTATION_STATUS_FILE"))
	c.AttestationStatusURL = strings.TrimSpace(getenv("CENDORYX_ATTESTATION_STATUS_URL"))
	c.AttestationStatusMode = strings.TrimSpace(getenv("CENDORYX_ATTESTATION_STATUS_MODE"))
	c.AttestationStatusRefreshMinutes = 60
	c.AgentRequireMTLS = getenv("CENDORYX_AGENT_REQUIRE_MTLS") == "1"
	if managed {
		// The managed Device Issuing CA always exists, so mTLS is the default; "0" keeps
		// the bearer path for an agent that cannot send a CSR yet.
		c.AgentRequireMTLS = getenv("CENDORYX_AGENT_REQUIRE_MTLS") != "0"
		if c.DeviceCACertFile != "" {
			return Config{}, errors.New("CENDORYX_DEVICE_CA_CERT applies with CENDORYX_TLS_CERT; the managed PKI in CENDORYX_DATA_DIR creates its own CAs")
		}
	} else if c.DeviceClientCAFile != "" {
		// A configured device client CA is a certificate-verification deployment, so the
		// same fail-closed default applies: the bearer path is retired unless the operator
		// explicitly opts out with CENDORYX_AGENT_REQUIRE_MTLS=0.
		c.AgentRequireMTLS = getenv("CENDORYX_AGENT_REQUIRE_MTLS") != "0"
	}
	if c.AgentRequireMTLS && c.DeviceClientCAFile == "" && !managed {
		return Config{}, errors.New("CENDORYX_AGENT_REQUIRE_MTLS requires CENDORYX_DEVICE_CLIENT_CA: mTLS must be verifiable")
	}
	switch c.AttestationStatusMode {
	case "", "warn", "enforce":
	default:
		return Config{}, errors.New("CENDORYX_ATTESTATION_STATUS_MODE must be warn or enforce")
	}
	if c.AttestationStatusMode == "enforce" && c.AttestationStatusFile == "" && c.AttestationStatusURL == "" {
		return Config{}, errors.New("CENDORYX_ATTESTATION_STATUS_MODE=enforce requires a status file or URL")
	}
	if c.AttestationStatusMode == "enforce" && c.AttestationRootsFile == "" {
		return Config{}, errors.New("CENDORYX_ATTESTATION_STATUS_MODE=enforce requires CENDORYX_ATTESTATION_ROOTS")
	}
	refresh, err := envInt("CENDORYX_ATTESTATION_STATUS_REFRESH_MINUTES", c.AttestationStatusRefreshMinutes, 0, 10080)
	if err != nil {
		return Config{}, err
	}
	c.AttestationStatusRefreshMinutes = refresh

	// Alert delivery (ADR 0010). Off by default: a deployment that has not configured a
	// channel must not pretend to notify anyone.
	c.APKDir = strings.TrimSpace(getenv("CENDORYX_APK_DIR"))
	switch {
	case c.APKDir == "" && c.DataDir != "":
		c.APKDir = filepath.Join(c.DataDir, "apk")
	case c.AgentAPKDir == "" && c.APKDir != "":
		// Dev without a data dir: the provisioning APK sits next to the catalog.
		c.AgentAPKDir = filepath.Join(c.APKDir, "_agent")
	}
	c.AlertEmailTo = strings.TrimSpace(getenv("CENDORYX_ALERT_EMAIL_TO"))
	c.SMTPAddr = strings.TrimSpace(getenv("CENDORYX_SMTP_ADDR"))
	c.SMTPFrom = strings.TrimSpace(getenv("CENDORYX_SMTP_FROM"))
	c.SMTPUser = strings.TrimSpace(getenv("CENDORYX_SMTP_USER"))
	c.SMTPPass = getenv("CENDORYX_SMTP_PASS")
	c.AlertTelegramChatID = strings.TrimSpace(getenv("CENDORYX_ALERT_TELEGRAM_CHAT_ID"))
	c.TelegramBotToken = strings.TrimSpace(getenv("CENDORYX_TELEGRAM_BOT_TOKEN"))
	if c.AlertEmailTo != "" && (c.SMTPAddr == "" || c.SMTPFrom == "") {
		return Config{}, errors.New("CENDORYX_ALERT_EMAIL_TO requires CENDORYX_SMTP_ADDR and CENDORYX_SMTP_FROM")
	}
	if c.AlertTelegramChatID != "" && c.TelegramBotToken == "" {
		return Config{}, errors.New("CENDORYX_ALERT_TELEGRAM_CHAT_ID requires CENDORYX_TELEGRAM_BOT_TOKEN")
	}
	c.AgentPackage = strings.TrimSpace(getenv("CENDORYX_AGENT_PACKAGE"))
	if c.AgentPackage == "" {
		c.AgentPackage = "id.cendoryx.agent"
	}
	c.CentralURL = strings.TrimSpace(getenv("CENDORYX_CENTRAL_URL"))
	c.CentralRegistrationKey = strings.TrimSpace(getenv("CENDORYX_CENTRAL_REGISTRATION_KEY"))
	if (c.CentralURL == "") != (c.CentralRegistrationKey == "") {
		return Config{}, errors.New("CENDORYX_CENTRAL_URL and CENDORYX_CENTRAL_REGISTRATION_KEY must be set together")
	}
	c.UpdaterURL = strings.TrimRight(strings.TrimSpace(getenv("CENDORYX_UPDATER_URL")), "/")
	c.UpdaterToken = strings.TrimSpace(getenv("CENDORYX_UPDATER_TOKEN"))
	if c.UpdaterURL != "" {
		u, err := url.Parse(c.UpdaterURL)
		if err != nil || u.Scheme != "http" || (!isLoopback(u.Hostname()) && u.Hostname() != "updater") || u.Port() == "" || u.RawQuery != "" {
			return Config{}, errors.New("CENDORYX_UPDATER_URL must be an http:// loopback or http://updater:<port> URL")
		}
		if c.UpdaterToken == "" {
			return Config{}, errors.New("CENDORYX_UPDATER_URL requires CENDORYX_UPDATER_TOKEN")
		}
	}
	c.CustodyRetentionDays = 1825 // 5 years, ADR 0010
	if v := strings.TrimSpace(getenv("CENDORYX_RETENTION_CUSTODY_DAYS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 30 {
			return Config{}, errors.New("CENDORYX_RETENTION_CUSTODY_DAYS must be an integer >= 30")
		}
		c.CustodyRetentionDays = n
	}
	if v := strings.TrimSpace(getenv("CENDORYX_MASTER_KEY")); v != "" {
		key, err := secretbox.ParseKey(v)
		if err != nil {
			return Config{}, errors.New("CENDORYX_MASTER_KEY must be base64 of 32 bytes")
		}
		c.MasterKey = key
	}
	if managed {
		if c.MasterKey == nil {
			return Config{}, errors.New("CENDORYX_DATA_DIR without certificate files needs CENDORYX_MASTER_KEY: the managed CA keys are sealed with it")
		}
		c.ManagedPKI = true
	}
	c.LicensePublicKey = strings.TrimSpace(getenv("CENDORYX_LICENSE_PUBLIC_KEY"))
	if c.LicensePublicKey != "" && !license.HasEmbeddedAuthorityKeys() {
		if _, err := license.ParseKeyRing(c.LicensePublicKey); err != nil {
			return Config{}, fmt.Errorf("CENDORYX_LICENSE_PUBLIC_KEY: %w", err)
		}
	}
	c.LicenseRejectV1 = getenv("CENDORYX_LICENSE_REJECT_V1") == "1"
	c.LicenseStrictUnlicensed = getenv("CENDORYX_LICENSE_STRICT_UNLICENSED") == "1"

	maxAttempts, err := envInt("CENDORYX_LOGIN_MAX_ATTEMPTS", c.LoginMaxAttempts, 1, 20)
	if err != nil {
		return Config{}, err
	}
	lockBase, err := envInt("CENDORYX_LOGIN_LOCK_SECONDS", int(c.LoginLockBase.Seconds()), 1, 3600)
	if err != nil {
		return Config{}, err
	}
	lockCap, err := envInt("CENDORYX_LOGIN_LOCK_MAX_SECONDS", int(c.LoginLockCap.Seconds()), 1, 86400)
	if err != nil {
		return Config{}, err
	}
	burst, err := envInt("CENDORYX_LOGIN_IP_BURST", c.LoginIPBurst, 1, 10000)
	if err != nil {
		return Config{}, err
	}
	perMinute, err := envInt("CENDORYX_LOGIN_IP_PER_MINUTE", int(c.LoginIPPerMinute), 1, 100000)
	if err != nil {
		return Config{}, err
	}
	c.LoginMaxAttempts = maxAttempts
	c.LoginLockBase, c.LoginLockCap = time.Duration(lockBase)*time.Second, time.Duration(lockCap)*time.Second
	c.LoginIPBurst, c.LoginIPPerMinute = burst, float64(perMinute)
	if c.LoginLockCap < c.LoginLockBase {
		return Config{}, errors.New("CENDORYX_LOGIN_LOCK_MAX_SECONDS must be at least CENDORYX_LOGIN_LOCK_SECONDS")
	}

	if !c.AuthEnabled && !c.DemoReadAPI {
		return c, nil
	}
	// The demo read API never allows credentials, so an origin allowlist would be silently
	// ignored there. Refuse the combination instead of pretending it works.
	if c.DemoReadAPI && !c.AuthEnabled && len(c.AllowedOrigins) > 0 {
		return Config{}, errors.New("CENDORYX_ALLOWED_ORIGINS applies to the authenticated API only; drop it or enable CENDORYX_AUTH_ENABLED")
	}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("CENDORYX_DATABASE_URL is required when the read API is enabled")
	}
	if c.AuthEnabled {
		// Authenticated mode may bind any interface; TLS is terminated by the deployment.
		return c, nil
	}
	if !isLoopback(host) {
		return Config{}, errors.New("CENDORYX_DEMO_READ_API only runs with a loopback listen address; authentication is not implemented")
	}
	c.DemoTenantID = strings.TrimSpace(getenv("CENDORYX_DEMO_TENANT_ID"))
	if !ids.IsUUID(c.DemoTenantID) {
		return Config{}, errors.New("CENDORYX_DEMO_TENANT_ID must be a tenant UUID when the demo read API is enabled")
	}
	return c, nil
}

// parseOrigins accepts a comma-separated list of absolute http(s) origins. Anything else
// is refused: a wildcard, a path or a bare host here would silently widen who may call
// the API with a session cookie.
func parseOrigins(raw string) ([]string, error) {
	out := make([]string, 0, 2)
	seen := make(map[string]bool, 2)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		u, err := url.Parse(part)
		if err != nil {
			return nil, fmt.Errorf("CENDORYX_ALLOWED_ORIGINS: %q is not a URL", part)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("CENDORYX_ALLOWED_ORIGINS: %q must start with http:// or https://", part)
		}
		if u.Host == "" || strings.Contains(u.Host, "*") {
			return nil, fmt.Errorf("CENDORYX_ALLOWED_ORIGINS: %q must name a host, wildcards are not allowed", part)
		}
		if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return nil, fmt.Errorf("CENDORYX_ALLOWED_ORIGINS: %q must be an origin (scheme://host[:port])", part)
		}
		// The browser never sends a default port, so drop it here too.
		host := u.Host
		if u.Scheme == "http" && strings.HasSuffix(host, ":80") {
			host = strings.TrimSuffix(host, ":80")
		}
		if u.Scheme == "https" && strings.HasSuffix(host, ":443") {
			host = strings.TrimSuffix(host, ":443")
		}
		origin := u.Scheme + "://" + host
		if !seen[origin] {
			seen[origin] = true
			out = append(out, origin)
		}
	}
	return out, nil
}

// envInt reads a bounded integer, keeping def when the variable is unset.
func envInt(name string, def, min, max int) (int, error) {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, min, max)
	}
	return n, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return false
		}
	}
	return true
}

func validateTrustedProxies(raw string) error {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' })
	if len(parts) > 32 {
		return errors.New("CENDORYX_TRUSTED_PROXIES holds at most 32 entries")
	}
	for _, tok := range parts {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if _, err := netip.ParsePrefix(tok); err == nil {
			continue
		}
		if _, err := netip.ParseAddr(tok); err == nil {
			continue
		}
		return fmt.Errorf("CENDORYX_TRUSTED_PROXIES: %q is not an IP address or CIDR", tok)
	}
	return nil
}

// withURLPassword returns raw with its password replaced, keeping every other part of the
// DSN intact. It returns an error when raw is not a postgres URL.
func withURLPassword(raw, password string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return "", errors.New("not a postgres URL")
	}
	if u.User == nil || u.User.Username() == "" {
		return "", errors.New("postgres URL has no username")
	}
	u.User = url.UserPassword(u.User.Username(), password)
	return u.String(), nil
}
