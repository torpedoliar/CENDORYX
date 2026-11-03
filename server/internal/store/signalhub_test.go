package store

import (
	"testing"
	"time"
)

// maxHoldsPerDevice bounds concurrent long-polls of one device; a third request must be
// answered immediately instead of parked (audit 2026-11-04: an authenticated device could
// otherwise pile up goroutines and memory). The test drives the hub's bookkeeping directly:
// a listen connection would wake waiters on every reconnect and make the assertion racy.
func TestSignalHubCapsConcurrentHoldsPerDevice(t *testing.T) {
	const tenant = "00000000-0000-0000-0000-000000000011"
	hub := &SignalHub{
		device:   map[string][]chan struct{}{},
		group:    map[string][]chan struct{}{},
		inflight: map[string]int{},
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
	}
	keys := []string{deviceKey(tenant, "dev-1")}

	held := make([][]chan struct{}, 0, maxHoldsPerDevice)
	for i := 0; i < maxHoldsPerDevice; i++ {
		chs := hub.register(keys)
		if chs == nil {
			t.Fatalf("hold %d must be accepted", i+1)
		}
		held = append(held, chs)
	}
	if chs := hub.register(keys); chs != nil {
		t.Fatal("a third concurrent hold must be refused (answered immediately)")
	}
	// Waking a device releases every registered hold of it.
	hub.Wake(tenant, "dev-1")
	for i, chs := range held {
		select {
		case <-chs[0]:
		case <-time.After(time.Second):
			t.Fatalf("hold %d was not woken", i+1)
		}
	}
	// Releasing the holders drains the count, so later polls work again.
	for _, chs := range held {
		hub.unregister(keys, chs)
	}
	if n := hub.inflight[deviceKey(tenant, "dev-1")]; n != 0 {
		t.Fatalf("inflight count must drain to zero, got %d", n)
	}
	if chs := hub.register(keys); chs == nil {
		t.Fatal("a drained device must be able to hold again")
	} else {
		hub.unregister(keys, chs)
	}
}

// A nil hub (feature off, or a test) never holds, and a closed hub answers immediately.
func TestSignalHubNilAndClosedNeverHold(t *testing.T) {
	var nilHub *SignalHub
	start := time.Now()
	nilHub.Wait(t.Context(), "t", "d", "", time.Minute)
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("a nil hub must not hold")
	}
	hub := NewSignalHub(t.Context(), "postgres://127.0.0.1:1/none")
	hub.Close()
	start = time.Now()
	hub.Wait(t.Context(), "t", "d", "", time.Minute)
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("a closed hub must not hold")
	}
}
