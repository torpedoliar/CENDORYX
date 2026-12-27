package store

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// SignalHub fans PostgreSQL NOTIFY notes out to in-process long-poll waiters (ADR 0031).
// It is deliberately dumb: a lost, duplicated or missed note is harmless because the
// doorbell carries no authority — the agent re-checks the cursor and a hold timeout always
// fires. One dedicated connection listens; waiters are per tenant+device and per tenant+group
// (a policy publish wakes a whole group with one note).
type SignalHub struct {
	mu        sync.Mutex
	device    map[string][]chan struct{}
	group     map[string][]chan struct{}
	inflight  map[string]int // held requests per device key
	closed    bool
	done      chan struct{}
	ready     chan struct{} // closed once the first LISTEN is live
	listenURL string
	nextSlot  time.Time                     // when the next paced group wake is due
	queued    map[chan struct{}]*time.Timer // waiters that already have a slot
}

// maxHoldsPerDevice bounds concurrent long-polls of ONE device. A device needs exactly one
// hold; more than a couple in flight is either a bug or an attempt to exhaust the server's
// goroutines/memory, so extra requests are answered immediately instead of held.
const maxHoldsPerDevice = 2

// spreadWakesPerSecond paces group wakes across the whole hub, so thousands of handsets do
// not sync in the same instant and starve the dashboard: 5,000 waiters take 25 s.
const spreadWakesPerSecond = 200

// signalNote is the NOTIFY payload both notify helpers send.
type signalNote struct {
	Tenant string `json:"tenant"`
	Device string `json:"device"`
	Group  string `json:"group"`
	Reason string `json:"reason"`
}

// NewSignalHub starts the listen loop. A hub that cannot reach the database still works —
// Wait simply falls through to its hold timeout, which is exactly the degraded-but-correct
// behaviour the doorbell promises. The loop reconnects with backoff and wakes everyone on
// every reconnect (paced): notifications missed while disconnected are covered by the cursor.
func NewSignalHub(ctx context.Context, databaseURL string) *SignalHub {
	hub := &SignalHub{
		device:    map[string][]chan struct{}{},
		group:     map[string][]chan struct{}{},
		inflight:  map[string]int{},
		done:      make(chan struct{}),
		ready:     make(chan struct{}),
		listenURL: databaseURL,
	}
	go hub.loop(ctx)
	return hub
}

// Ready closes its channel once the first LISTEN is live (tests use it to avoid racing
// the initial wake-all). It never fires when the database is unreachable.
func (h *SignalHub) Ready() <-chan struct{} {
	if h == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return h.ready
}

// deviceKey/groupKey are the two fan-out dimensions.
func deviceKey(tenantID, deviceID string) string { return "d:" + tenantID + "|" + deviceID }
func groupKey(tenantID, groupID string) string   { return "g:" + tenantID + "|" + groupID }

func (h *SignalHub) register(keys []string) []chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	// The count is per DEVICE (keys[0] is always the device key), not per group.
	if h.inflight[keys[0]] >= maxHoldsPerDevice {
		return nil
	}
	h.inflight[keys[0]]++
	ch := make(chan struct{}, 1)
	for _, k := range keys {
		m := h.device
		if len(k) > 0 && k[0] == 'g' {
			m = h.group
		}
		m[k] = append(m[k], ch)
	}
	return []chan struct{}{ch}
}

func (h *SignalHub) unregister(keys []string, chs []chan struct{}) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(keys) > 0 {
		if h.inflight[keys[0]] > 1 {
			h.inflight[keys[0]]--
		} else {
			delete(h.inflight, keys[0])
		}
	}
	// Every key holds the same one channel.
	ch := chs[0]
	for _, k := range keys {
		m := h.device
		if len(k) > 0 && k[0] == 'g' {
			m = h.group
		}
		if i := slices.Index(m[k], ch); i >= 0 {
			m[k] = slices.Delete(m[k], i, i+1)
		}
	}
	if t := h.queued[ch]; t != nil {
		t.Stop()
		delete(h.queued, ch)
	}
	if len(h.queued) == 0 {
		h.nextSlot = time.Time{} // nobody is waiting, so the next publish starts at once
	}
}

// wake wakes every waiter of one key: a device's at once, a group's paced.
func (h *SignalHub) wake(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(key) > 0 && key[0] == 'g' {
		h.spreadLocked(h.group[key])
		return
	}
	for _, ch := range h.device[key] {
		ring(ch)
	}
}

// spreadLocked gives each waiter the next free slot. A waiter that already has one keeps
// it, so repeated publishes do not lengthen the queue.
func (h *SignalHub) spreadLocked(chs []chan struct{}) {
	now := time.Now()
	if h.nextSlot.Before(now) {
		h.nextSlot = now
	}
	if h.queued == nil {
		h.queued = map[chan struct{}]*time.Timer{}
	}
	for _, ch := range chs {
		if h.queued[ch] != nil {
			continue
		}
		h.queued[ch] = time.AfterFunc(h.nextSlot.Sub(now), func() {
			h.mu.Lock()
			delete(h.queued, ch)
			h.mu.Unlock()
			ring(ch)
		})
		h.nextSlot = h.nextSlot.Add(time.Second / spreadWakesPerSecond)
	}
}

// ring never blocks: a waiter's channel holds one wake.
func ring(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// Wake rings the doorbell for one device from inside this process (tests, and any future
// in-process writer that bypasses SQL NOTIFY). Nil-safe.
func (h *SignalHub) Wake(tenantID, deviceID string) {
	if h == nil {
		return
	}
	h.wake(deviceKey(tenantID, deviceID))
}

// wakeAll fires when the listen connection drops or comes back, so no waiter sits on a note
// that may have been missed. It is paced like a group wake: every waiter re-checks the
// database, and all of them at once is the storm the pacing exists to prevent.
func (h *SignalHub) wakeAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, chs := range h.device { // every waiter registers under its device key
		h.spreadLocked(chs)
	}
}

// Wait blocks until the device (or its group) is woken, the hold elapses, or the request
// context ends — whichever comes first. A nil hub (not configured, or a test fake) never
// holds: the caller recomputes and answers immediately.
func (h *SignalHub) Wait(ctx context.Context, tenantID, deviceID, groupID string, hold time.Duration) {
	if h == nil || hold <= 0 {
		return
	}
	keys := []string{deviceKey(tenantID, deviceID)}
	if groupID != "" {
		keys = append(keys, groupKey(tenantID, groupID))
	}
	chs := h.register(keys)
	if chs == nil {
		return // closed hub: answer immediately
	}
	defer h.unregister(keys, chs)
	timer := time.NewTimer(hold)
	defer timer.Stop()
	select {
	case <-chs[0]:
	case <-timer.C:
	case <-ctx.Done():
	}
}

func (h *SignalHub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	close(h.done)
	// Shutting down cannot wait for the pacing: everyone is answered now.
	for _, t := range h.queued {
		t.Stop()
	}
	clear(h.queued)
	for _, chs := range h.device {
		for _, ch := range chs {
			ring(ch)
		}
	}
	h.mu.Unlock()
}

// loop keeps one LISTEN connection alive for the process lifetime.
func (h *SignalHub) loop(ctx context.Context) {
	backoff := time.Second
	for {
		select {
		case <-h.done:
			return
		case <-ctx.Done():
			return
		default:
		}
		if err := h.listenOnce(ctx); err != nil {
			h.wakeAll()
			select {
			case <-time.After(backoff):
			case <-h.done:
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

func (h *SignalHub) listenOnce(ctx context.Context) error {
	cfg, err := pgxpool.ParseConfig(h.listenURL)
	if err != nil {
		return err
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["application_name"] = "cendoryx-listen"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+NotifyChannel); err != nil {
		return err
	}
	h.wakeAll() // fresh connection: anything missed before is covered by a re-check
	h.mu.Lock()
	select {
	case <-h.ready:
	default:
		close(h.ready)
	}
	h.mu.Unlock()
	for {
		select {
		case <-h.done:
			return nil
		case <-ctx.Done():
			return nil
		default:
		}
		note, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err // includes the case where the context or the connection ended
		}
		var payload signalNote
		if json.Unmarshal([]byte(note.Payload), &payload) != nil {
			continue // an unreadable note is still just a lost doorbell
		}
		if payload.Device != "" {
			h.wake(deviceKey(payload.Tenant, payload.Device))
		}
		if payload.Group != "" {
			h.wake(groupKey(payload.Tenant, payload.Group))
		}
	}
}
