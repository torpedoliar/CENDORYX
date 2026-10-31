package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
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
	DatabaseURL     string
}

func Load() (Config, error) {
	c := Config{ListenAddr: "127.0.0.1:8080", ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, ShutdownTimeout: 10 * time.Second}
	if v := os.Getenv("CENDORYX_LISTEN_ADDR"); v != "" {
		c.ListenAddr = v
	}
	if v := os.Getenv("CENDORYX_SHUTDOWN_SECONDS"); v != "" {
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

	c.DemoReadAPI = os.Getenv("CENDORYX_DEMO_READ_API") == "1"
	if !c.DemoReadAPI {
		return c, nil
	}
	if !isLoopback(host) {
		return Config{}, errors.New("CENDORYX_DEMO_READ_API only runs with a loopback listen address; authentication is not implemented")
	}
	c.DemoTenantID = strings.TrimSpace(os.Getenv("CENDORYX_DEMO_TENANT_ID"))
	if !ids.IsUUID(c.DemoTenantID) {
		return Config{}, errors.New("CENDORYX_DEMO_TENANT_ID must be a tenant UUID when the demo read API is enabled")
	}
	c.DatabaseURL = strings.TrimSpace(os.Getenv("CENDORYX_DATABASE_URL"))
	if c.DatabaseURL == "" {
		return Config{}, errors.New("CENDORYX_DATABASE_URL is required when the demo read API is enabled")
	}
	return c, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
