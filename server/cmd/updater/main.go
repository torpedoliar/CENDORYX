// Command updater runs the Cendoryx Updater service (cendoryx-updater / CendoryxUpdater),
// shared by Cendoryx MDM and Cendoryx License Server (pilot plan Task 16).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/updater"
)

var configPath = flag.String("config", "", "updater configuration file (default: CENDORYX_UPDATER_CONFIG or platform path)")

func main() {
	flag.Parse()
	if runAsService(*configPath) {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := runContext(ctx, *configPath); err != nil {
		log.Fatal(err)
	}
}

func runContext(ctx context.Context, cfgPath string) error {
	cfg, loaded, err := updater.LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	kr, err := release.ResolveKeyRing(cfg.ReleaseKeys)
	if err != nil {
		return fmt.Errorf("resolve release public keys: %w", err)
	}
	eng := updater.NewEngine(cfg, kr, nil)
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           updater.NewHTTPHandler(eng, cfg.AuthToken),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = srv.Shutdown(shCtx)
	}()

	slog.Info("Cendoryx Updater listening",
		"version", buildinfo.Current().Version,
		"product", cfg.Product,
		"mode", cfg.Mode,
		"address", cfg.ListenAddr,
		"config", loaded,
	)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
