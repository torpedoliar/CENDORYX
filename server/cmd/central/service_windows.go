//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"golang.org/x/sys/windows/svc"
)

const ServiceName = "CendoryxLicenseServer"

type serveReadyFunc func(ctx context.Context, configPath string, ready chan<- struct{}) error

func runAsService(configPath string) bool {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false
	}
	logDir := filepath.Join(filepath.Dir(licenseserver.DefaultBootstrapPath()), "logs")
	_ = os.MkdirAll(logDir, 0o750)
	logPath := filepath.Join(logDir, "license-server.log")
	if st, err := os.Stat(logPath); err == nil && st.Size() > 50<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	var out io.Writer = io.Discard
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		out = f
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	if err := svc.Run(ServiceName, lsServiceHandler{configPath: configPath, serve: serveContextWithReady}); err != nil {
		slog.Error("license server service failed", "error", err)
		os.Exit(1)
	}
	return true
}

type lsServiceHandler struct {
	configPath string
	serve      serveReadyFunc
}

func (h lsServiceHandler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending, WaitHint: 20000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serveFn := h.serve
	if serveFn == nil {
		serveFn = serveContextWithReady
	}
	readyCh := make(chan struct{})
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveFn(ctx, h.configPath, readyCh)
	}()

	stopAndWait := func(stoppingStatus svc.Status) uint32 {
		status <- stoppingStatus
		cancel()
		select {
		case err := <-errCh:
			if err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("license server exited with error during shutdown", "error", err)
				return 1
			}
			return 0
		case <-time.After(20 * time.Second):
			slog.Error("license server shutdown timed out")
			return 1
		}
	}

	started := false
	for !started {
		select {
		case <-readyCh:
			started = true
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
		case err := <-errCh:
			status <- svc.Status{State: svc.StopPending}
			if err != nil {
				slog.Error("license server failed during startup", "error", err)
				return false, 1
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				return false, stopAndWait(svc.Status{State: svc.StopPending, WaitHint: 20000})
			}
		}
	}

	for {
		select {
		case err := <-errCh:
			status <- svc.Status{State: svc.StopPending}
			if err != nil {
				slog.Error("license server exited with error", "error", err)
				return false, 1
			}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				return false, stopAndWait(svc.Status{State: svc.StopPending, WaitHint: 20000})
			}
		}
	}
}
