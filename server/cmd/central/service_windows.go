//go:build windows

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"golang.org/x/sys/windows/svc"
)

const ServiceName = "CendoryxLicenseServer"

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
	if err := svc.Run(ServiceName, lsServiceHandler{configPath: configPath}); err != nil {
		slog.Error("license server service failed", "error", err)
		os.Exit(1)
	}
	return true
}

type lsServiceHandler struct {
	configPath string
}

func (h lsServiceHandler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		if err := serveContext(ctx, h.configPath); err != nil {
			slog.Error("license server exited with error", "error", err)
		}
		close(done)
	}()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case <-done:
			status <- svc.Status{State: svc.StopPending}
			return false, 0
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 20000}
				cancel()
				select {
				case <-done:
				case <-time.After(20 * time.Second):
				}
				return false, 0
			}
		}
	}
}
