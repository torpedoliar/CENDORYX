package updater

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

type Config struct {
	Product        string
	ListenAddr     string
	AuthToken      string
	DataDir        string
	BinDir         string
	MigrationsDir  string
	AppRoleSQL     string
	DatabaseURL    string
	PgBinDir       string
	TargetService  string
	ReadyURL       string
	VersionURL     string
	APKDir         string
	Mode           string // "native" or "docker"
	ComposeFile    string
	EnvFile        string
	DockerService  string
	ImageAllowlist []string
	ReleaseKeys    string
	MinDiskBytes   uint64 // kept free on every volume on top of what an update needs
	HealthTimeout  time.Duration
	ConfigPath     string // the file this config was loaded from
	StateDir       string // durable upgrade state (Windows); see state.go
}

func DefaultConfigPath() string {
	if runtime.GOOS == "windows" {
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "Cendoryx", "updater.conf")
	}
	return "/etc/cendoryx/updater.conf"
}

func LoadConfig(path string) (Config, string, error) {
	explicit := path != ""
	if path == "" {
		if v := strings.TrimSpace(os.Getenv("CENDORYX_UPDATER_CONFIG")); v != "" {
			path, explicit = v, true
		} else {
			path = DefaultConfigPath()
		}
	}
	var fileVals map[string]string
	if path != "" {
		vals, err := config.ReadBootstrapFile(path)
		if err != nil && !(errors.Is(err, os.ErrNotExist) && !explicit) {
			// A power cut during an update can leave the file full of zeros. The updater keeps
			// the last valid copy next to its state; restore it before giving up.
			cfgPath, state := path, strings.TrimSpace(os.Getenv("CENDORYX_UPDATER_STATE_DIR"))
			if state == "" && runtime.GOOS == "windows" {
				base := os.Getenv("ProgramData")
				if base == "" {
					base = `C:\ProgramData`
				}
				state = filepath.Join(base, "Cendoryx", "updater-state")
			}
			if state != "" && restoreConfigCopy(cfgPath, filepath.Join(state, validConfigName)) == nil {
				vals, err = config.ReadBootstrapFile(path)
			}
		}
		switch {
		case errors.Is(err, os.ErrNotExist) && !explicit:
			path = ""
		case err != nil:
			return Config{}, "", err
		default:
			fileVals = vals
			// Keep a copy where the updater can find it after a power cut zeroes this file.
			if dir := filepath.Dir(path); dir != "" {
				state := strings.TrimSpace(os.Getenv("CENDORYX_UPDATER_STATE_DIR"))
				if state == "" && runtime.GOOS == "windows" {
					base := os.Getenv("ProgramData")
					if base == "" {
						base = `C:\ProgramData`
					}
					state = filepath.Join(base, "Cendoryx", "updater-state")
				}
				if state != "" {
					if raw, rerr := os.ReadFile(path); rerr == nil {
						_ = writeFileDurable(filepath.Join(state, validConfigName), raw, 0o600)
					}
				}
			}
		}
	}

	get := func(key string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fileVals[key]
	}

	cfg := Config{
		Product:       strings.TrimSpace(get("CENDORYX_UPDATER_PRODUCT")),
		ListenAddr:    strings.TrimSpace(get("CENDORYX_UPDATER_LISTEN_ADDR")),
		AuthToken:     strings.TrimSpace(get("CENDORYX_UPDATER_TOKEN")),
		DataDir:       strings.TrimSpace(get("CENDORYX_UPDATER_DATA_DIR")),
		BinDir:        strings.TrimSpace(get("CENDORYX_UPDATER_BIN_DIR")),
		MigrationsDir: strings.TrimSpace(get("CENDORYX_UPDATER_MIGRATIONS_DIR")),
		AppRoleSQL:    strings.TrimSpace(get("CENDORYX_UPDATER_APP_ROLE_SQL")),
		DatabaseURL:   strings.TrimSpace(get("CENDORYX_UPDATER_DATABASE_URL")),
		PgBinDir:      strings.TrimSpace(get("CENDORYX_UPDATER_PG_BIN_DIR")),
		TargetService: strings.TrimSpace(get("CENDORYX_UPDATER_TARGET_SERVICE")),
		ReadyURL:      strings.TrimSpace(get("CENDORYX_UPDATER_READY_URL")),
		VersionURL:    strings.TrimSpace(get("CENDORYX_UPDATER_VERSION_URL")),
		APKDir:        strings.TrimSpace(get("CENDORYX_UPDATER_APK_DIR")),
		Mode:          strings.TrimSpace(get("CENDORYX_UPDATER_MODE")),
		ComposeFile:   strings.TrimSpace(get("CENDORYX_UPDATER_DOCKER_COMPOSE_FILE")),
		EnvFile:       strings.TrimSpace(get("CENDORYX_UPDATER_ENV_FILE")),
		DockerService: strings.TrimSpace(get("CENDORYX_UPDATER_DOCKER_SERVICE")),
		ReleaseKeys:   strings.TrimSpace(get("CENDORYX_RELEASE_PUBLIC_KEYS")),
		MinDiskBytes:  1 << 30,
		HealthTimeout: 45 * time.Second,
		ConfigPath:    path,
		StateDir:      strings.TrimSpace(get("CENDORYX_UPDATER_STATE_DIR")),
	}
	if raw := strings.TrimSpace(get("CENDORYX_UPDATER_IMAGE_ALLOWLIST")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				cfg.ImageAllowlist = append(cfg.ImageAllowlist, p)
			}
		}
	}
	if cfg.Product == "" {
		cfg.Product = release.ProductCendoryx
	}
	if !release.ValidProduct(cfg.Product) {
		return Config{}, path, fmt.Errorf("invalid CENDORYX_UPDATER_PRODUCT %q", cfg.Product)
	}
	if cfg.Mode == "" {
		cfg.Mode = "native"
	}
	if cfg.Mode != "native" && cfg.Mode != "docker" {
		return Config{}, path, fmt.Errorf("CENDORYX_UPDATER_MODE must be native or docker (got %q)", cfg.Mode)
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:18910"
	}
	host, portStr, err := net.SplitHostPort(cfg.ListenAddr)
	if err != nil {
		return Config{}, path, fmt.Errorf("invalid CENDORYX_UPDATER_LISTEN_ADDR %q", cfg.ListenAddr)
	}
	if cfg.Mode != "docker" && !isLoopbackHost(host) {
		return Config{}, path, fmt.Errorf("CENDORYX_UPDATER_LISTEN_ADDR must bind loopback only in native mode (got %q)", host)
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return Config{}, path, errors.New("CENDORYX_UPDATER_LISTEN_ADDR port must be 1..65535")
	}
	if len(cfg.AuthToken) < 16 {
		return Config{}, path, errors.New("CENDORYX_UPDATER_TOKEN must be at least 16 characters")
	}
	if cfg.DataDir == "" || cfg.ReadyURL == "" || cfg.VersionURL == "" {
		return Config{}, path, errors.New("CENDORYX_UPDATER_DATA_DIR, READY_URL, and VERSION_URL are required")
	}
	if cfg.Mode == "native" && (cfg.BinDir == "" || cfg.MigrationsDir == "" || cfg.DatabaseURL == "") {
		return Config{}, path, errors.New("native updater requires BIN_DIR, MIGRATIONS_DIR, and DATABASE_URL")
	}
	if cfg.Mode == "docker" && (cfg.ComposeFile == "" || cfg.EnvFile == "" || len(cfg.ImageAllowlist) == 0) {
		return Config{}, path, errors.New("docker updater requires DOCKER_COMPOSE_FILE, ENV_FILE, and IMAGE_ALLOWLIST")
	}
	return cfg, path, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}
