//go:build windows

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/updater"
	"golang.org/x/sys/windows/svc"
)

func runAsService(cfgPath string) bool {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false
	}
	baseDir := filepath.Dir(updater.DefaultConfigPath())
	if cfgPath != "" {
		baseDir = filepath.Dir(cfgPath)
	}
	logDir := filepath.Join(baseDir, "logs")
	_ = os.MkdirAll(logDir, 0o750)
	var out io.Writer = io.Discard
	if f, err := os.OpenFile(filepath.Join(logDir, "updater.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		out = f
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	if err := svc.Run("CendoryxUpdater", svcHandler{cfgPath: cfgPath}); err != nil {
		slog.Error("updater service failed", "error", err)
		os.Exit(1)
	}
	return true
}

type svcHandler struct{ cfgPath string }

func (h svcHandler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		if err := runContext(ctx, h.cfgPath); err != nil {
			slog.Error("updater exited", "error", err)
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
				status <- svc.Status{State: svc.StopPending, WaitHint: 15000}
				cancel()
				select {
				case <-done:
				case <-time.After(15 * time.Second):
				}
				return false, 0
			}
		}
	}
}
