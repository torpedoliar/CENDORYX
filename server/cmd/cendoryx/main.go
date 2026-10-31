package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/httpapi"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(2)
	}

	opts := httpapi.Options{SessionTTL: cfg.SessionTTL}
	if cfg.AuthEnabled || cfg.DemoReadAPI {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		reader, err := store.Open(ctx, cfg.DatabaseURL)
		cancel()
		if err != nil {
			slog.Error("cannot open database", "error", err)
			os.Exit(1)
		}
		defer reader.Close()
		opts.Devices = reader
		opts.TenantID = cfg.DemoTenantID
		if cfg.AuthEnabled {
			opts.Auth = reader
			slog.Info("authenticated read API enabled; write operations are not implemented", "session_hours", cfg.SessionTTL.Hours())
		} else {
			slog.Warn("DEMO READ API ENABLED: unauthenticated, loopback-only, single tenant", "tenant", cfg.DemoTenantID)
		}
	}

	server := &http.Server{
		Addr: cfg.ListenAddr, Handler: httpapi.New(opts), ReadHeaderTimeout: cfg.ReadTimeout,
		ReadTimeout: cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errs := make(chan error, 1)
	go func() { errs <- server.ListenAndServe() }()
	slog.Info("Cendoryx listening", "address", cfg.ListenAddr, "demo_read_api", cfg.DemoReadAPI)
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server stopped", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutCtx); err != nil {
			slog.Error("shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}
