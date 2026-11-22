//go:build windows

package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/config"
	"golang.org/x/sys/windows/svc"
)

// ServiceName is what the MSI registers (pilot plan Task 8).
const ServiceName = "Cendoryx"

// runAsService runs the server under the Windows service manager. A service has no console,
// so the log goes to %ProgramData%\Cendoryx\logs\cendoryx.log (truncated past 50 MiB on
// start). Stop and Shutdown cancel the context; run then shuts the listeners down cleanly.
func runAsService() bool {
	is, err := svc.IsWindowsService()
	if err != nil || !is {
		return false
	}
	logDir := filepath.Join(filepath.Dir(config.DefaultBootstrapPath()), "logs")
	_ = os.MkdirAll(logDir, 0o750)
	logPath := filepath.Join(logDir, "cendoryx.log")
	if st, err := os.Stat(logPath); err == nil && st.Size() > 50<<20 {
		_ = os.Rename(logPath, logPath+".1")
	}
	var out io.Writer = io.Discard
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		out = f
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	if err := svc.Run(ServiceName, handler{}); err != nil {
		slog.Error("service failed", "error", err)
		os.Exit(1)
	}
	return true
}

type handler struct{}

func (handler) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { run(ctx); close(done) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case <-done:
			// run returned on its own (a fatal startup error exits the process instead).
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
