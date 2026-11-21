package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// The bootstrap file (pilot plan Task 5) is what the installer writes once and nobody edits:
// the database URL, the listener addresses, the data dir and the master key. Everything
// else is set in the dashboard. Its lines are KEY=VALUE with the environment variable names
// (CENDORYX_DATABASE_URL=...), so dev and CI keep using the environment and a real process
// variable always wins over the file.

// bootstrapValues holds the file's values for getenv; Load runs once at startup.
var bootstrapValues map[string]string

// getenv reads a setting: a non-empty process environment value first, then the bootstrap
// file.
func getenv(key string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return bootstrapValues[key]
}

// DefaultBootstrapPath is where the installers put the file.
func DefaultBootstrapPath() string {
	if runtime.GOOS == "windows" {
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return filepath.Join(base, "Cendoryx", "cendoryx.conf")
	}
	return "/etc/cendoryx/cendoryx.conf"
}

// LoadBootstrap loads the configuration with the bootstrap file at path. An empty path
// means CENDORYX_CONFIG, then the default location; a missing default file is not an error
// (development runs from the environment), a missing explicit one is.
func LoadBootstrap(path string) (Config, string, error) {
	explicit := path != ""
	if path == "" {
		if v := os.Getenv("CENDORYX_CONFIG"); v != "" {
			path, explicit = v, true
		} else {
			path = DefaultBootstrapPath()
		}
	}
	values, err := ReadBootstrapFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist) && !explicit:
		bootstrapValues = nil
		path = ""
	case err != nil:
		return Config{}, "", err
	default:
		bootstrapValues = values
	}
	c, err := Load()
	return c, path, err
}

// ReadBootstrapFile parses KEY=VALUE lines. Only CENDORYX_* keys are accepted, so a typo
// fails loudly instead of being ignored. On Unix a file readable by other users is
// refused: it holds the master key and the database password.
func ReadBootstrapFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if runtime.GOOS != "windows" {
		if st, err := f.Stat(); err == nil && st.Mode().Perm()&0o007 != 0 {
			return nil, fmt.Errorf("bootstrap file %s is readable by other users (mode %o); it must be 0600 or 0640", path, st.Mode().Perm())
		}
	}
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	line := 0
	for sc.Scan() {
		line++
		raw := strings.TrimSpace(sc.Text())
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		k, v, ok := strings.Cut(raw, "=")
		k = strings.TrimSpace(k)
		if !ok || !strings.HasPrefix(k, "CENDORYX_") || strings.ContainsAny(k, " \t") {
			return nil, fmt.Errorf("bootstrap file %s line %d: want CENDORYX_NAME=value", path, line)
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		out[k] = v
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("bootstrap file %s: %w", path, err)
	}
	return out, nil
}
