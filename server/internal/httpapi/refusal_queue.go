package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// DefaultRefusalQueueCapacity bounds how many distinct (token, reason, serial_hint)
// refusals may sit in memory waiting for the background DB worker.
const DefaultRefusalQueueCapacity = 256

const refusalWriteTimeout = 2 * time.Second

type tokenHashRefusalRecorder interface {
	RecordTokenRefusalByHash(ctx context.Context, tokenHash []byte, category, reasonCode, serialNumber, deviceKey string, attempts int, now time.Time) error
}

type tokenRefusalRecorder interface {
	RecordTokenRefusalByRawToken(ctx context.Context, rawToken, category, reasonCode, serialNumber, deviceKey string, now time.Time) error
}

type refusalQueueKey struct {
	tokenHash  [sha256.Size]byte
	reasonCode string
	serialHint string
}

type queuedRefusal struct {
	tokenHash    [sha256.Size]byte
	rawFallback  string
	category     string
	reasonCode   string
	serialNumber string
	deviceKey    string
	attempts     int
	now          time.Time
}

// RefusalQueue asynchronously persists known-token enrollment refusals on a single
// bounded background worker so HTTP 403 responses never wait on database writes.
// Repeated refusals for the same (token, reason_code, serial_hint) coalesce in memory.
type RefusalQueue struct {
	hashRec  tokenHashRefusalRecorder
	rawRec   tokenRefusalRecorder
	capacity int

	mu      sync.Mutex
	pending map[refusalQueueKey]*queuedRefusal
	order   []refusalQueueKey
	running bool
	closed  bool
	done    chan struct{}

	baseCtx context.Context
	cancel  context.CancelFunc

	dropped   atomic.Uint64
	coalesced atomic.Uint64
}

// NewRefusalQueue constructs a bounded async refusal recorder around an EnrollmentStore.
// Returns nil when enrollment does not implement a refusal recorder.
func NewRefusalQueue(enrollment store.EnrollmentStore, capacity int) *RefusalQueue {
	if enrollment == nil {
		return nil
	}
	hashRec, hasHash := enrollment.(tokenHashRefusalRecorder)
	rawRec, hasRaw := enrollment.(tokenRefusalRecorder)
	if !hasHash && !hasRaw {
		return nil
	}
	if capacity <= 0 {
		capacity = DefaultRefusalQueueCapacity
	}
	baseCtx, cancel := context.WithCancel(context.Background())
	return &RefusalQueue{
		hashRec:  hashRec,
		rawRec:   rawRec,
		capacity: capacity,
		pending:  make(map[refusalQueueKey]*queuedRefusal),
		baseCtx:  baseCtx,
		cancel:   cancel,
	}
}

// Enqueue adds or coalesces a refusal without blocking on database I/O.
func (q *RefusalQueue) Enqueue(rawToken, category, reasonCode, serialNumber, deviceKey string, now time.Time) bool {
	if q == nil || rawToken == "" {
		return false
	}
	sum := store.HashEnrollmentToken(rawToken)
	var hash32 [sha256.Size]byte
	copy(hash32[:], sum)
	hint := store.SanitizeSerialHint(serialNumber, deviceKey)
	key := refusalQueueKey{
		tokenHash:  hash32,
		reasonCode: reasonCode,
		serialHint: hint,
	}

	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	if existing, ok := q.pending[key]; ok {
		existing.attempts++
		if now.After(existing.now) {
			existing.now = now
		}
		q.coalesced.Add(1)
		return true
	}
	if len(q.order) >= q.capacity {
		q.dropped.Add(1)
		slog.Debug("enrollment refusal queue full; dropping event", "reason", reasonCode)
		return false
	}
	item := &queuedRefusal{
		tokenHash:    hash32,
		category:     category,
		reasonCode:   reasonCode,
		serialNumber: serialNumber,
		deviceKey:    deviceKey,
		attempts:     1,
		now:          now,
	}
	// Never retain raw tokens in memory when the recorder accepts SHA-256 hashes.
	if q.hashRec == nil {
		item.rawFallback = rawToken
	}
	q.pending[key] = item
	q.order = append(q.order, key)
	if !q.running {
		q.running = true
		q.done = make(chan struct{})
		go q.drain()
	}
	return true
}

func (q *RefusalQueue) drain() {
	for {
		if q.baseCtx.Err() != nil {
			q.mu.Lock()
			clear(q.pending)
			q.order = nil
			q.running = false
			close(q.done)
			q.mu.Unlock()
			return
		}
		q.mu.Lock()
		if len(q.order) == 0 {
			q.running = false
			close(q.done)
			q.mu.Unlock()
			return
		}
		key := q.order[0]
		q.order[0] = refusalQueueKey{}
		q.order = q.order[1:]
		if len(q.order) == 0 {
			q.order = nil
		}
		item := *q.pending[key]
		delete(q.pending, key)
		q.mu.Unlock()

		writeCtx, cancel := context.WithTimeout(q.baseCtx, refusalWriteTimeout)
		var err error
		if q.hashRec != nil {
			err = q.hashRec.RecordTokenRefusalByHash(writeCtx, item.tokenHash[:], item.category, item.reasonCode, item.serialNumber, item.deviceKey, item.attempts, item.now)
		} else if q.rawRec != nil && item.rawFallback != "" {
			err = q.rawRec.RecordTokenRefusalByRawToken(writeCtx, item.rawFallback, item.category, item.reasonCode, item.serialNumber, item.deviceKey, item.now)
		}
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("record enrollment token refusal failed", "reason", item.reasonCode, "error", err)
		}
	}
}

// Flush waits for currently queued items to drain without closing the queue.
func (q *RefusalQueue) Flush(ctx context.Context) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	running := q.running
	done := q.done
	q.mu.Unlock()
	if !running {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close rejects new items and drains queued refusals until empty or ctx expires.
func (q *RefusalQueue) Close(ctx context.Context) error {
	if q == nil {
		return nil
	}
	q.mu.Lock()
	q.closed = true
	running := q.running
	done := q.done
	q.mu.Unlock()
	if !running {
		q.cancel()
		return nil
	}
	select {
	case <-done:
		q.cancel()
		return nil
	case <-ctx.Done():
		q.cancel()
		<-done
		return ctx.Err()
	}
}
