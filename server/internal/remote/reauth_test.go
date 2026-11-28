package remote

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A hijacked viewer connection escapes HTTP middleware forever, so the relay itself must
// recheck the principal. When the session behind the viewer stops validating, the stream
// must end instead of outliving the revocation (ADR 0032 §4).
func TestViewerClosesWhenAuthorizationStopsHolding(t *testing.T) {
	old := reauthInterval.Load()
	reauthInterval.Store(int64(50 * time.Millisecond))
	defer reauthInterval.Store(old)

	stopReason := make(chan string, 1)
	hub := NewHub(func(_ context.Context, _, _, reason string) { stopReason <- reason })
	defer hub.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000100"
	const sid = "55555555-5555-4555-8555-555555555555"
	if err := hub.Reserve(tenant, device, sid, 300); err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	var valid atomic.Bool
	valid.Store(true)
	authorize := func(ctx context.Context) error {
		if !valid.Load() {
			return errors.New("session revoked")
		}
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			return
		}
		if err := hub.AttachViewer(tenant, device, sid, c, authorize); err != nil {
			_ = c.Close(ClosePolicy, err.Error())
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	v := dialTestWS(t, srv.URL+"/viewer")
	defer v.Close(CloseNormal, "done")

	// Still authorized: the session is not closed and no revocation reason is reported.
	time.Sleep(200 * time.Millisecond)
	select {
	case reason := <-stopReason:
		t.Fatalf("authorized viewer was closed early: %q", reason)
	default:
	}

	// Revoked: the relay must close it on its own, without waiting for the client.
	valid.Store(false)
	select {
	case reason := <-stopReason:
		if reason != "session_revoked" {
			t.Fatalf("close reason = %q, want session_revoked", reason)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the viewer stayed open after authorization failed")
	}
}

// A store that stops answering is NOT a revoked session: the stream must survive, or a DB
// blip kicks every remote-view operator out mid-session (design review finding 4).
func TestViewerSurvivesAnAuthorizationTimeout(t *testing.T) {
	old := reauthInterval.Load()
	reauthInterval.Store(int64(50 * time.Millisecond))
	defer reauthInterval.Store(old)

	stopReason := make(chan string, 1)
	hub := NewHub(func(_ context.Context, _, _, reason string) { stopReason <- reason })
	defer hub.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000101"
	const sid = "66666666-6666-4666-8666-666666666666"
	if err := hub.Reserve(tenant, device, sid, 300); err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	blocked := func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			return
		}
		if err := hub.AttachViewer(tenant, device, sid, c, blocked); err != nil {
			_ = c.Close(ClosePolicy, err.Error())
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	v := dialTestWS(t, srv.URL+"/viewer")
	defer v.Close(CloseNormal, "done")

	select {
	case reason := <-stopReason:
		t.Fatalf("a slow store closed the stream as %q; a timeout is not a revocation", reason)
	case <-time.After(400 * time.Millisecond):
		// Several ticks passed while the store never answered; the stream is still up.
	}
}

// Without an authorize hook the relay behaves as before: the agent-only path and the
// existing tests keep working.
func TestViewerWithoutAuthorizationHookStaysOpen(t *testing.T) {
	closed := make(chan string, 1)
	hub := NewHub(func(_ context.Context, _, _, reason string) { closed <- reason })
	defer hub.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000102"
	const sid = "77777777-7777-4777-8777-777777777777"
	if err := hub.Reserve(tenant, device, sid, 300); err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			return
		}
		if err := hub.AttachViewer(tenant, device, sid, c, nil); err != nil {
			_ = c.Close(ClosePolicy, err.Error())
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	v := dialTestWS(t, srv.URL+"/viewer")
	defer v.Close(CloseNormal, "done")
	time.Sleep(200 * time.Millisecond)
	select {
	case reason := <-closed:
		t.Fatalf("viewer without a hook was closed: %q", reason)
	default:
	}
}

// The revalidation goroutine belongs to its viewer: after the socket closes, no further
// authorization checks may run for that session.
func TestAuthorizationWatchStopsWithItsViewer(t *testing.T) {
	old := reauthInterval.Load()
	reauthInterval.Store(int64(20 * time.Millisecond))
	defer reauthInterval.Store(old)

	hub := NewHub(nil)
	defer hub.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000103"
	const sid = "88888888-8888-4888-8888-888888888888"
	if err := hub.Reserve(tenant, device, sid, 300); err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	var calls atomic.Int64
	authorize := func(ctx context.Context) error {
		calls.Add(1)
		return nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			return
		}
		if err := hub.AttachViewer(tenant, device, sid, c, authorize); err != nil {
			_ = c.Close(ClosePolicy, err.Error())
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	v := dialTestWS(t, srv.URL+"/viewer")
	time.Sleep(100 * time.Millisecond)
	if calls.Load() == 0 {
		t.Fatal("the watch never ran while the viewer was attached")
	}
	_ = v.Close(CloseNormal, "client leaves")
	time.Sleep(150 * time.Millisecond) // let the handler observe the close
	after := calls.Load()
	time.Sleep(200 * time.Millisecond) // several more ticks would have fired
	if calls.Load() != after {
		t.Fatalf("checks kept running after the viewer left: %d -> %d", after, calls.Load())
	}
}
