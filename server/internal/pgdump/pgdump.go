// Package pgdump builds a pg_dump command that never exposes the database password
// on the command line or in the process environment.
package pgdump

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
)

// Prepare validates dbURL and returns a pg_dump command and a cleanup function.
//
// The password, when present, is written to a 0600 temporary PGPASSFILE that the
// command reads; the DSN passed to pg_dump therefore never carries it, and
// PGPASSWORD/PGPASSFILE inherited from the parent process are dropped so they
// cannot leak into a different role's connection.
func Prepare(ctx context.Context, bin, dbURL, outFile string) (*exec.Cmd, func(), error) {
	cleanup := func() {}

	if strings.ContainsAny(dbURL, "\r\n\x00") {
		return nil, cleanup, errors.New("database DSN contains invalid control characters")
	}
	trimmed := strings.TrimSpace(dbURL)
	if trimmed == "" {
		return nil, cleanup, errors.New("database DSN is required for pg_dump")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, cleanup, errors.New("invalid database DSN format for pg_dump")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "postgres" && scheme != "postgresql" {
		return nil, cleanup, errors.New("unsupported database DSN scheme for pg_dump")
	}
	q := u.Query()
	for k := range q {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "password", "passfile":
			return nil, cleanup, fmt.Errorf("database DSN query parameter %q is not permitted for pg_dump", strings.ToLower(strings.TrimSpace(k)))
		}
	}

	safeURL := u.String()
	var extraEnv []string

	if u.User != nil {
		if pass, hasPass := u.User.Password(); hasPass {
			for k := range q {
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "host", "hostaddr", "dbname", "user", "port", "service":
					return nil, cleanup, fmt.Errorf("database DSN query parameter %q is not permitted with credentials for pg_dump", strings.ToLower(strings.TrimSpace(k)))
				}
			}
			host := u.Hostname()
			if host == "" || host == "*" || strings.ContainsAny(host, ",/\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials requires an explicit host")
			}
			port := u.Port()
			if port == "" {
				port = "*"
			}
			if strings.ContainsAny(port, ",/\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials has invalid port")
			}
			dbname := strings.TrimPrefix(u.Path, "/")
			if dbname == "" || dbname == "*" || strings.ContainsAny(dbname, "/\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials requires an explicit database name")
			}
			username := u.User.Username()
			if username == "" || username == "*" || strings.ContainsAny(username, "\r\n\x00") {
				return nil, cleanup, errors.New("database DSN with credentials requires an explicit username")
			}
			line := fmt.Sprintf("%s:%s:%s:%s:%s\n",
				escapePgPass(host), escapePgPass(port), escapePgPass(dbname),
				escapePgPass(username), escapePgPass(pass),
			)
			f, err := os.CreateTemp("", "cdx-pgpass-*")
			if err != nil {
				return nil, cleanup, fmt.Errorf("create pgpass file: %w", err)
			}
			pgpassPath := f.Name()
			cleanup = func() { _ = os.Remove(pgpassPath) }
			if err := os.Chmod(pgpassPath, 0o600); err != nil {
				_ = f.Close()
				cleanup()
				return nil, func() {}, fmt.Errorf("chmod pgpass file: %w", err)
			}
			if _, err := f.WriteString(line); err != nil {
				_ = f.Close()
				cleanup()
				return nil, func() {}, fmt.Errorf("write pgpass file: %w", err)
			}
			if err := f.Close(); err != nil {
				cleanup()
				return nil, func() {}, fmt.Errorf("close pgpass file: %w", err)
			}
			u.User = url.User(username)
			safeURL = u.String()
			extraEnv = append(extraEnv, "PGPASSFILE="+pgpassPath)
		}
	}

	cmd := exec.CommandContext(ctx, bin, "-Fc", "-d", safeURL, "-f", outFile)
	env := make([]string, 0, len(os.Environ())+len(extraEnv))
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PGPASSFILE=") || strings.HasPrefix(kv, "PGPASSWORD=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, extraEnv...)
	return cmd, cleanup, nil
}

func escapePgPass(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	return strings.ReplaceAll(v, `:`, `\:`)
}
