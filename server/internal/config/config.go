package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config contains process-level settings. No tenant identity is inferred from headers or environment.
type Config struct {
	ListenAddr      string
	ReadTimeout     time.Duration
	WriteTimeout    time.Duration
	ShutdownTimeout time.Duration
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
	return c, nil
}
