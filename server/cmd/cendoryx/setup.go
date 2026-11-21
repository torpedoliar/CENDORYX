package main

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/httpapi"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// SetupCodeFile is where the code is written next to the data, for the installer to print.
const SetupCodeFile = "setup-code.txt"

// startSetup opens the setup gate. When the installation has no admin it prints a fresh
// one-time code (the previous one, from an earlier start, stops working) to the log and to
// <data dir>/setup-code.txt; the database keeps only its hash.
func startSetup(ctx context.Context, db *store.PG, cfg config.Config) (*httpapi.SetupGate, error) {
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pending, err := db.SetupPending(c)
	if err != nil {
		return nil, err
	}
	gate := httpapi.NewSetupGate(db, pending)
	if !pending {
		return gate, nil
	}
	code, err := newSetupCode()
	if err != nil {
		return nil, err
	}
	if err := db.BeginSetupCode(c, httpapi.SetupCodeHash(code), time.Now().UTC()); err != nil {
		return nil, err
	}
	codePath := ""
	if cfg.DataDir != "" {
		codePath = filepath.Join(cfg.DataDir, SetupCodeFile)
		if err := os.MkdirAll(cfg.DataDir, 0o700); err == nil {
			if err := os.WriteFile(codePath, []byte(code+"\n"), 0o600); err != nil {
				slog.Warn("cannot write the setup code file", "path", codePath, "error", err)
				codePath = ""
			}
		}
	}
	gate.OnComplete = func() {
		if codePath != "" {
			_ = os.Remove(codePath)
		}
	}
	slog.Warn("SETUP REQUIRED: open the dashboard and enter this one-time setup code", "code", code, "file", codePath)
	return gate, nil
}

// newSetupCode is 100 random bits as four groups of five base32 characters.
func newSetupCode() (string, error) {
	b := make([]byte, 13)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	s := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)[:20]
	return strings.Join([]string{s[0:5], s[5:10], s[10:15], s[15:20]}, "-"), nil
}
