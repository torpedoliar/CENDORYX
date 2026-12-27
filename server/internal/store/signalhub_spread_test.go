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

// A finished long-poll leaves nothing behind: a leftover waiter or timer would take a slot
// and delay every handset behind it.
func TestSignalHubDropsFinishedWaitersFromTheSpread(t *testing.T) {
	const tenant, n = "00000000-0000-0000-0000-000000000011", 100
	gk := groupKey(tenant, "g")
	newHub := func() *SignalHub {
		return &SignalHub{
			device:   map[string][]chan struct{}{},
			group:    map[string][]chan struct{}{},
			inflight: map[string]int{},
			done:     make(chan struct{}),
			ready:    make(chan struct{}),
		}
	}
	keys := func(i int) []string { return []string{deviceKey(tenant, fmt.Sprint(i)), gk} }
	fill := func(h *SignalHub) [][]chan struct{} {
		held := make([][]chan struct{}, n)
		for i := range held {
			held[i] = h.register(keys(i))
		}
		return held
	}
	// A waiter that registers now and is published to must not queue behind the departed.
	wokenAtOnce := func(t *testing.T, h *SignalHub) {
		t.Helper()
		chs := h.register(keys(n))
		h.wake(gk)
		select {
		case <-chs[0]:
		case <-time.After(100 * time.Millisecond):
			t.Fatal("a later publish waits behind waiters that are gone")
		}
	}

	t.Run("unregister", func(t *testing.T) {
		h := newHub()
		held := fill(h)
		h.wake(gk)
		h.unregister(keys(50), held[50])
		if _, slot := h.queued[held[50][0]]; slot || len(h.group[gk]) != n-1 {
			t.Fatalf("after one unregister: group waiters = %d, want %d and no slot for it", len(h.group[gk]), n-1)
		}
		for i, chs := range held {
			if i != 50 {
				h.unregister(keys(i), chs)
			}
		}
		if len(h.group[gk]) != 0 || len(h.queued) != 0 {
			t.Fatalf("left behind: group waiters = %d, queued = %d", len(h.group[gk]), len(h.queued))
		}
		wokenAtOnce(t, h)
	})

	t.Run("wake all", func(t *testing.T) {
		h := newHub()
		held := fill(h)
		h.wake(gk)
		h.wakeAll()
		for i, chs := range held {
			<-chs[0]
			h.unregister(keys(i), chs)
		}
		if len(h.queued) != 0 {
			t.Fatalf("queued after wakeAll = %d", len(h.queued))
		}
		wokenAtOnce(t, h)
	})

	t.Run("re-registered during the spread", func(t *testing.T) {
		h := newHub()
		held := fill(h)
		h.wake(gk)
		h.unregister(keys(50), held[50])
		again := h.register(keys(50))
		h.wake(gk) // the next change while the first spread is still running
		select {
		case <-again[0]:
		case <-time.After(2 * n * time.Second / spreadWakesPerSecond):
			t.Fatal("the re-registered waiter missed the publish")
		}
	})
}

// After the listen connection comes back every held phone has to re-check. Waking them all
// at once is the same storm a fleet-wide publish would be; shutting down must not wait.
func TestSignalHubSpreadsTheWakeAfterAReconnect(t *testing.T) {
	const tenant, n = "00000000-0000-0000-0000-000000000011", 100
	hub := &SignalHub{
		device:   map[string][]chan struct{}{},
		group:    map[string][]chan struct{}{},
		inflight: map[string]int{},
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
	}
	hold := func() []chan struct{} {
		held := make([]chan struct{}, n)
		for i := range held {
			held[i] = hub.register([]string{deviceKey(tenant, fmt.Sprint(i)), groupKey(tenant, "g")})[0]
		}
		return held
	}
	woken := func(held []chan struct{}) (count int) {
		for _, ch := range held {
			count += len(ch)
		}
		return count
	}

	held := hold()
	hub.wakeAll()
	time.Sleep(100 * time.Millisecond)
	if got := woken(held); got == 0 || got > n/2 {
		t.Fatalf("%d of %d woken after 100 ms, want them spread", got, n)
	}
	time.Sleep(n * time.Second / spreadWakesPerSecond)
	if got := woken(held); got != n {
		t.Fatalf("only %d of %d were ever woken", got, n)
	}

	hub.inflight = map[string]int{}
	clear(hub.device)
	clear(hub.group)
	held = hold()
	hub.Close()
	if got := woken(held); got != n {
		t.Fatalf("shutdown woke %d of %d at once", got, n)
	}
}
