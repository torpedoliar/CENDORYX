package licenseserver

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

type Config struct {
	DatabaseURL       string
	BackupDatabaseURL string
	ListenAddr        string
	DataDir           string
	PgDumpPath        string
	MasterKey         []byte
	ReleasePublicKeys string
	AllowedOrigins    []string
	TrustProxy        bool
	TrustProxyHops    int
	TrustedProxies    []netip.Prefix
	CookieSecure      bool
	PublicURL         string
	SessionTTL        time.Duration
	ShutdownTimeout   time.Duration
	UpdaterURL        string
	UpdaterToken      string
}

// DefaultBootstrapPath is where installers place the License Server bootstrap config.
func DefaultBootstrapPath() string {
	if runtime.GOOS == "windows" {
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "Cendoryx", "license-server.conf")
	}
	return "/etc/cendoryx/license-server.conf"
}

// LoadConfig loads configuration from a bootstrap file (-config or CENDORYX_CENTRAL_CONFIG or
// default location if present) overlaid with process environment variables.
func LoadConfig(path string) (Config, string, error) {
	explicit := path != ""
	if path == "" {
		if v := strings.TrimSpace(os.Getenv("CENDORYX_CENTRAL_CONFIG")); v != "" {
			path, explicit = v, true
		} else {
			path = DefaultBootstrapPath()
		}
	}
	var fileVals map[string]string
	if path != "" {
		vals, err := config.ReadBootstrapFile(path)
		switch {
		case errors.Is(err, os.ErrNotExist) && !explicit:
			path = ""
		case err != nil:
			return Config{}, "", err
		default:
			fileVals = vals
		}
	}

	get := func(key string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fileVals[key]
	}

	cfg := Config{
		ListenAddr:      "127.0.0.1:18800",
		SessionTTL:      8 * time.Hour,
		ShutdownTimeout: 10 * time.Second,
	}
	if v := strings.TrimSpace(get("CENDORYX_CENTRAL_LISTEN_ADDR")); v != "" {
		cfg.ListenAddr = v
	}
	host, portStr, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil || strings.TrimSpace(host) == "" || strings.TrimSpace(portStr) == "" {
		return Config{}, path, fmt.Errorf("invalid CENDORYX_CENTRAL_LISTEN_ADDR %q", cfg.ListenAddr)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, path, errors.New("listen port must be 1..65535")
	}

	cfg.DatabaseURL = strings.TrimSpace(get("CENDORYX_CENTRAL_DATABASE_URL"))
	if cfg.DatabaseURL == "" {
		return Config{}, path, errors.New("CENDORYX_CENTRAL_DATABASE_URL is required")
	}
	cfg.BackupDatabaseURL = strings.TrimSpace(get("CENDORYX_CENTRAL_BACKUP_DATABASE_URL"))
	if cfg.BackupDatabaseURL == "" {
		cfg.BackupDatabaseURL = cfg.DatabaseURL
	}
	cfg.DataDir = strings.TrimSpace(get("CENDORYX_CENTRAL_DATA_DIR"))
	cfg.PgDumpPath = strings.TrimSpace(get("CENDORYX_CENTRAL_PG_DUMP"))

	rawMK := strings.TrimSpace(get("CENDORYX_CENTRAL_MASTER_KEY"))
	if rawMK == "" {
		return Config{}, path, errors.New("CENDORYX_CENTRAL_MASTER_KEY is required")
	}
	mk, err := secretbox.ParseKey(rawMK)
	if err != nil {
		return Config{}, path, fmt.Errorf("invalid CENDORYX_CENTRAL_MASTER_KEY: %w", err)
	}
	cfg.MasterKey = mk

	if v := strings.TrimSpace(get("CENDORYX_CENTRAL_SESSION_HOURS")); v != "" {
		h, err := strconv.Atoi(v)
		if err != nil || h < 1 || h > 72 {
			return Config{}, path, errors.New("CENDORYX_CENTRAL_SESSION_HOURS must be 1..72")
		}
		cfg.SessionTTL = time.Duration(h) * time.Hour
	}

	if v := strings.TrimSpace(get("CENDORYX_CENTRAL_TRUST_PROXY")); v != "" && v != "0" {
		hops, err := strconv.Atoi(v)
		if err != nil || hops < 1 || hops > 5 {
			return Config{}, path, errors.New("CENDORYX_CENTRAL_TRUST_PROXY must be 0..5")
		}
		cfg.TrustProxy = true
		cfg.TrustProxyHops = hops
	}
	if v := strings.TrimSpace(get("CENDORYX_CENTRAL_TRUSTED_PROXIES")); v != "" {
		nets, err := ParseTrustedProxies(v)
		if err != nil {
			return Config{}, path, fmt.Errorf("CENDORYX_CENTRAL_TRUSTED_PROXIES: %w", err)
		}
		cfg.TrustedProxies = nets
	}

	cookieSecureRaw := strings.TrimSpace(get("CENDORYX_CENTRAL_COOKIE_SECURE"))
	cfg.CookieSecure = cookieSecureRaw == "1" || strings.EqualFold(cookieSecureRaw, "true")
	cfg.PublicURL = strings.TrimRight(strings.TrimSpace(get("CENDORYX_CENTRAL_PUBLIC_URL")), "/")
	cfg.ReleasePublicKeys = strings.TrimSpace(get("CENDORYX_RELEASE_PUBLIC_KEYS"))
	cfg.UpdaterURL = strings.TrimRight(strings.TrimSpace(get("CENDORYX_CENTRAL_UPDATER_URL")), "/")
	cfg.UpdaterToken = strings.TrimSpace(get("CENDORYX_CENTRAL_UPDATER_TOKEN"))
	if cfg.UpdaterURL != "" {
		u, err := url.Parse(cfg.UpdaterURL)
		ip := net.ParseIP(u.Hostname())
		if err != nil || u.Scheme != "http" || u.Port() == "" || !(strings.EqualFold(u.Hostname(), "localhost") || (ip != nil && ip.IsLoopback())) {
			return Config{}, path, errors.New("CENDORYX_CENTRAL_UPDATER_URL must be an http://127.0.0.1:<port> loopback URL")
		}
		if cfg.UpdaterToken == "" {
			return Config{}, path, errors.New("CENDORYX_CENTRAL_UPDATER_URL requires CENDORYX_CENTRAL_UPDATER_TOKEN")
		}
	}

	if rawOrigins := strings.TrimSpace(get("CENDORYX_CENTRAL_ALLOWED_ORIGINS")); rawOrigins != "" {
		for _, item := range strings.Split(rawOrigins, ",") {
			item = strings.TrimSpace(item)
			if item == "" {
				continue
			}
			u, err := url.Parse(item)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return Config{}, path, fmt.Errorf("invalid origin %q in CENDORYX_CENTRAL_ALLOWED_ORIGINS", item)
			}
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, strings.TrimRight(item, "/"))
		}
	}

	return cfg, path, nil
}
