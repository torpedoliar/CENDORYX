package store

import (
	"fmt"
	"testing"
	"time"
)

// A note for a whole group must not wake every handset in the same instant, while a note
// for one device (a command, lock or wipe) stays immediate even behind a queued group wake.
func TestSignalHubSpreadsGroupWakes(t *testing.T) {
	const tenant, n = "00000000-0000-0000-0000-000000000011", 100
	hub := &SignalHub{
		device:   map[string][]chan struct{}{},
		group:    map[string][]chan struct{}{},
		inflight: map[string]int{},
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
	}
	held := make([]chan struct{}, n)
	for i := range held {
		held[i] = hub.register([]string{deviceKey(tenant, fmt.Sprint(i)), groupKey(tenant, "g")})[0]
	}
	wait := func(i int, within time.Duration) {
		t.Helper()
		select {
		case <-held[i]:
		case <-time.After(within):
			t.Fatalf("waiter %d was not woken within %s", i, within)
		}
	}
	// The last of n waiters is due (n-1) spread steps after the first.
	span := (n - 1) * time.Second / spreadWakesPerSecond

	start := time.Now()
	hub.wake(groupKey(tenant, "g"))
	hub.wake(groupKey(tenant, "g")) // a repeated note keeps the queue as it is
	wait(0, 100*time.Millisecond)
	select {
	case <-held[n-1]:
		t.Fatal("the whole group was woken at once")
	default:
	}
	hub.Wake(tenant, fmt.Sprint(n-2))
	wait(n-2, 100*time.Millisecond)
	wait(n-1, span+time.Second)
	if took := time.Since(start); took < span || took > span+span/2 {
		t.Fatalf("the last waiter woke after %s, want about %s", took, span)
	}
}
