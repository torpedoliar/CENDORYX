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

func TestHubSingleViewerBackpressureAndClose(t *testing.T) {
	var stops atomic.Int32
	hub := NewHub(func(ctx context.Context, tenantID, sessionID, reason string) {
		stops.Add(1)
	})
	defer hub.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000100"
	const sid = "11111111-1111-4111-8111-111111111111"

	if err := hub.Reserve(tenant, device, sid, 300); err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if err := hub.Reserve(tenant, device, "22222222-2222-4222-8222-222222222222", 300); !errors.Is(err, ErrDeviceBusy) {
		t.Fatalf("second Reserve = %v, want ErrDeviceBusy", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := hub.AttachViewer(tenant, device, sid, c, nil); err != nil {
			c.Close(ClosePolicy, err.Error())
		}
	})
	mux.HandleFunc("/agent", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			return
		}
		if err := hub.AttachAgent(tenant, device, sid, c); err != nil {
			c.Close(ClosePolicy, err.Error())
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	v1 := dialTestWS(t, srv.URL+"/viewer")
	defer v1.Close(CloseNormal, "done")
	// Give server goroutine a moment to register v1, then second viewer must be rejected.
	time.Sleep(30 * time.Millisecond)
	v2 := dialTestWS(t, srv.URL+"/viewer")
	if _, _, err := v2.ReadMessage(); err == nil {
		t.Fatal("second viewer was not closed")
	}
	_ = v2.Close(CloseNormal, "closed")

	agent := dialTestWS(t, srv.URL+"/agent")
	defer agent.Close(CloseNormal, "done")

	// Burst 30 delta frames without reading on v1 yet -> must not block agent and must drop old deltas cleanly.
	cfg, _ := EncodeFrame(Frame{Kind: FrameKindH264Config, Seq: 1, TsMs: 1, Payload: []byte{1, 2, 3}})
	if err := agent.WriteBinaryMasked(cfg); err != nil {
		t.Fatalf("agent send config: %v", err)
	}
	for i := uint32(2); i <= 31; i++ {
		delta, _ := EncodeFrame(Frame{Kind: FrameKindH264Delta, Seq: i, TsMs: uint64(i), Payload: []byte{byte(i)}})
		if err := agent.WriteBinaryMasked(delta); err != nil {
			t.Fatalf("agent send delta %d: %v", i, err)
		}
	}
	time.Sleep(50 * time.Millisecond)

	// Read frames arriving at v1: first must still be Config (preserved), total queued bounded.
	op, firstRaw, err := v1.ReadMessage()
	if err != nil || op != OpBinary {
		t.Fatalf("v1 read first: op=%d err=%v", op, err)
	}
	firstFrame, err := DecodeFrame(firstRaw)
	if err != nil || firstFrame.Kind != FrameKindH264Config {
		t.Fatalf("expected Config preserved first, got %+v err=%v", firstFrame, err)
	}

	// Stop closes session and triggers callback once.
	hub.Stop(sid, "admin_stop")
	deadline := time.Now().Add(2 * time.Second)
	for stops.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if stops.Load() != 1 {
		t.Fatalf("stop callbacks = %d, want 1", stops.Load())
	}
}

func TestHubIdleTimeoutClosesSession(t *testing.T) {
	var reasonGot atomic.Value
	hub := NewHub(func(ctx context.Context, tenantID, sessionID, reason string) {
		reasonGot.Store(reason)
	})
	defer hub.Close()

	// Use short test timer via ReserveWithDuration or direct idle sweep; here 80ms custom idle.
	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000100"
	const sid = "33333333-3333-4333-8333-333333333333"
	if err := hub.reserveDuration(tenant, device, sid, 80*time.Millisecond); err != nil {
		t.Fatalf("reserveDuration: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for reasonGot.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got, _ := reasonGot.Load().(string); got != "idle_timeout" {
		t.Fatalf("idle close reason = %q, want idle_timeout", got)
	}
}

func TestHubInputRelayAuthorizationAndSessionGuard(t *testing.T) {
	hub := NewHub(nil)
	defer hub.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const device = "00000000-0000-0000-0000-000000000100"
	const sid = "44444444-4444-4444-8444-444444444444"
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
	mux.HandleFunc("/agent", func(w http.ResponseWriter, r *http.Request) {
		c, err := AcceptWS(w, r)
		if err != nil {
			return
		}
		if err := hub.AttachAgent(tenant, device, sid, c); err != nil {
			_ = c.Close(ClosePolicy, err.Error())
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	v := dialTestWS(t, srv.URL+"/viewer")
	defer v.Close(CloseNormal, "done")
	time.Sleep(30 * time.Millisecond)

	// Input before agent attaches must be rejected via control frame and never crash or stall.
	tapRaw, err := EncodeInputFrame(1, 100, InputPayload{Op: "tap", X: floatPtr(0.5), Y: floatPtr(0.5)})
	if err != nil {
		t.Fatalf("EncodeInputFrame: %v", err)
	}
	if err := v.WriteBinaryMasked(tapRaw); err != nil {
		t.Fatalf("viewer send before agent: %v", err)
	}
	_, rejRaw, err := v.ReadMessage()
	if err != nil {
		t.Fatalf("viewer read input_rejected control: %v", err)
	}
	rejFrame, err := DecodeFrame(rejRaw)
	if err != nil || rejFrame.Kind != FrameKindControl {
		t.Fatalf("expected control rejection frame, got %+v err=%v", rejFrame, err)
	}

	// Attach agent -> viewer tap/action must now reach agent intact.
	agent := dialTestWS(t, srv.URL+"/agent")
	defer agent.Close(CloseNormal, "done")
	time.Sleep(30 * time.Millisecond)

	if err := v.WriteBinaryMasked(tapRaw); err != nil {
		t.Fatalf("viewer send tap: %v", err)
	}
	op, gotRaw, err := agent.ReadMessage()
	if err != nil || op != OpBinary {
		t.Fatalf("agent read input: op=%d err=%v", op, err)
	}
	gotFrame, err := DecodeFrame(gotRaw)
	if err != nil || gotFrame.Kind != FrameKindInput {
		t.Fatalf("agent decoded frame = %+v err=%v", gotFrame, err)
	}

	// Agent sending FrameKindInput must be closed as bad_frame.
	if err := agent.WriteBinaryMasked(tapRaw); err != nil {
		t.Fatalf("agent send illegal input: %v", err)
	}
	if _, _, err := v.ReadMessage(); err == nil {
		t.Fatal("expected session close after illegal agent input frame")
	}
}
