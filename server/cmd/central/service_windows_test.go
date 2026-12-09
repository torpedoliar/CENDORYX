//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/testpg"
	"golang.org/x/sys/windows/svc"
)

func collectStatuses(ch <-chan svc.Status) []svc.State {
	var states []svc.State
	for s := range ch {
		states = append(states, s.State)
	}
	return states
}

func TestWindowsServiceStartupFailureReturnsNonZeroBeforeRunning(t *testing.T) {
	req := make(chan svc.ChangeRequest)
	status := make(chan svc.Status, 8)
	h := lsServiceHandler{
		serve: func(_ context.Context, _ string, _ chan<- struct{}) error {
			return errors.New("simulated startup failure")
		},
	}

	specific, errno := h.Execute(nil, req, status)
	close(status)
	if specific || errno != 1 {
		t.Fatalf("Execute = (%v, %d), want (false, 1)", specific, errno)
	}
	states := collectStatuses(status)
	for _, st := range states {
		if st == svc.Running {
			t.Fatalf("svc.Running must never be reported on startup failure; states=%v", states)
		}
	}
	if len(states) < 2 || states[0] != svc.StartPending || states[len(states)-1] != svc.StopPending {
		t.Fatalf("unexpected service states = %v", states)
	}
}

func TestWindowsServiceRuntimeFailureReturnsNonZero(t *testing.T) {
	req := make(chan svc.ChangeRequest)
	status := make(chan svc.Status, 8)
	h := lsServiceHandler{
		serve: func(_ context.Context, _ string, ready chan<- struct{}) error {
			close(ready)
			return errors.New("simulated runtime failure")
		},
	}

	specific, errno := h.Execute(nil, req, status)
	close(status)
	if specific || errno != 1 {
		t.Fatalf("Execute = (%v, %d), want (false, 1)", specific, errno)
	}
	states := collectStatuses(status)
	if len(states) < 3 || states[0] != svc.StartPending || states[1] != svc.Running || states[len(states)-1] != svc.StopPending {
		t.Fatalf("unexpected service states = %v", states)
	}
}

func TestWindowsServiceCleanStopReturnsZero(t *testing.T) {
	req := make(chan svc.ChangeRequest, 2)
	status := make(chan svc.Status, 8)
	h := lsServiceHandler{
		serve: func(ctx context.Context, _ string, ready chan<- struct{}) error {
			close(ready)
			<-ctx.Done()
			return nil
		},
	}

	type result struct {
		specific bool
		errno    uint32
	}
	done := make(chan result, 1)
	go func() {
		s, e := h.Execute(nil, req, status)
		close(status)
		done <- result{s, e}
	}()

	// Wait until Running is reported, then send Stop.
	var states []svc.State
	for s := range status {
		states = append(states, s.State)
		if s.State == svc.Running {
			req <- svc.ChangeRequest{Cmd: svc.Stop}
		}
	}
	res := <-done
	if res.specific || res.errno != 0 {
		t.Fatalf("Execute = (%v, %d), want (false, 0)", res.specific, res.errno)
	}
	if len(states) < 3 || states[0] != svc.StartPending || states[1] != svc.Running || states[len(states)-1] != svc.StopPending {
		t.Fatalf("unexpected service states = %v", states)
	}
}

func TestWindowsServiceStopWhileStartPendingReturnsZero(t *testing.T) {
	req := make(chan svc.ChangeRequest, 2)
	status := make(chan svc.Status, 8)
	h := lsServiceHandler{
		serve: func(ctx context.Context, _ string, _ chan<- struct{}) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}

	req <- svc.ChangeRequest{Cmd: svc.Stop}
	specific, errno := h.Execute(nil, req, status)
	close(status)
	if specific || errno != 0 {
		t.Fatalf("Execute = (%v, %d), want (false, 0)", specific, errno)
	}
	for _, st := range collectStatuses(status) {
		if st == svc.Running {
			t.Fatalf("svc.Running should not be sent when stopped during StartPending")
		}
	}
}

func TestServeContextWithReadyReportsBindErrorBeforeReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dbURL, _ := testpg.CentralDB(t, ctx, true)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	k, _ := secretbox.NewKey()
	confPath := filepath.Join(t.TempDir(), "central.conf")
	conf := "CENDORYX_CENTRAL_DATABASE_URL=" + dbURL + "\n" +
		"CENDORYX_CENTRAL_MASTER_KEY=" + base64.StdEncoding.EncodeToString(k) + "\n" +
		"CENDORYX_CENTRAL_LISTEN_ADDR=" + ln.Addr().String() + "\n"
	if err := os.WriteFile(confPath, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}

	ready := make(chan struct{})
	err = serveContextWithReady(ctx, confPath, ready)
	if err == nil {
		t.Fatal("expected listen error when port is already bound")
	}
	select {
	case <-ready:
		t.Fatal("ready channel must not be closed on listen failure")
	default:
	}
}
