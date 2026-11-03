package store

import (
	"context"
	"sync"
	"testing"
	"time"
)

// maxHoldsPerDevice bounds concurrent long-polls of one device; a third request must be
// answered immediately instead of parked (audit 2026-11-04: an authenticated device could
// otherwise pile up goroutines and memory).
func TestSignalHubCapsConcurrentHoldsPerDevice(t *testing.T) {
	hub := NewSignalHub(context.Background(), "postgres://127.0.0.1:1/none")
	defer hub.Close()
	const tenant = "00000000-0000-0000-0000-000000000011"

	var wg sync.WaitGroup
	started := make(chan struct{}, maxHoldsPerDevice)
	for i := 0; i < maxHoldsPerDevice; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			started <- struct{}{}
			hub.Wait(context.Background(), tenant, "dev-1", "", time.Minute)
		}()
	}
	<-started
	<-started
	// Let both registers land before the third attempt.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		hub.mu.Lock()
		n := hub.inflight[deviceKey(tenant, "dev-1")]
		hub.mu.Unlock()
		if n == maxHoldsPerDevice {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	begin := time.Now()
	hub.Wait(context.Background(), tenant, "dev-1", "", time.Minute)
	if elapsed := time.Since(begin); elapsed > 200*time.Millisecond {
		t.Fatalf("the third hold must be answered immediately, took %v", elapsed)
	}

	// Waking releases the holders; the count returns to zero so later polls work again.
	hub.Wake(tenant, "dev-1")
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("woken holds did not return")
	}
	hub.mu.Lock()
	left := hub.inflight[deviceKey(tenant, "dev-1")]
	hub.mu.Unlock()
	if left != 0 {
		t.Fatalf("inflight count must drain to zero, got %d", left)
	}
	// A fresh hold after the drain is accepted again (not permanently capped): the register
	// puts the counter back to 1. The hub's reconnect wake-all may end the hold early, so
	// only the registration is asserted.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	go hub.Wait(ctx, tenant, "dev-1", "", time.Minute)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		hub.mu.Lock()
		n := hub.inflight[deviceKey(tenant, "dev-1")]
		hub.mu.Unlock()
		if n == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("a drained device must be able to hold again")
}
