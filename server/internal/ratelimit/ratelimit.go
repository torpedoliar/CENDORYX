// Package ratelimit bounds repeated failed sign-ins from one client.
//
// The limiter counts failures only: a correct sign-in after a typo is never
// penalised, and an office behind one NAT address is not locked out by its own
// users typing their passwords wrong.
package ratelimit

import (
	"sync"
	"time"
)

// MaxKeys bounds memory when keys come from attacker-controlled data, for example
// when a trusted proxy forwards X-Forwarded-For. Reaching it evicts idle buckets.
const MaxKeys = 4096

// Limiter is a token bucket per key. It is safe for concurrent use.
//
// State lives in this process only, so each replica keeps its own budget and a
// restart forgets it. That is acceptable for brute-force slowing, not for an
// exact global quota (see ADR 0020).
type Limiter struct {
	mu        sync.Mutex
	buckets   map[string]*bucket
	capacity  float64
	perSecond float64
	maxKeys   int
	now       func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// New returns a limiter that tolerates burst failures at once and refills at
// perMinute. Values below 1 are raised to 1 so a misconfiguration cannot block
// every sign-in.
func New(burst int, perMinute float64) *Limiter {
	if burst < 1 {
		burst = 1
	}
	if perMinute < 1 {
		perMinute = 1
	}
	return &Limiter{
		buckets:   make(map[string]*bucket),
		capacity:  float64(burst),
		perSecond: perMinute / 60,
		maxKeys:   MaxKeys,
		now:       time.Now,
	}
}

// Allowed reports whether key may make another attempt and, when it may not, how
// long until it can. It does not spend budget: only a rejection costs a token.
func (l *Limiter) Allowed(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	if b.tokens >= 1 {
		return true, 0
	}
	seconds := (1 - b.tokens) / l.perSecond
	return false, time.Duration(seconds * float64(time.Second))
}

// Spend charges one rejection against key.
func (l *Limiter) Spend(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	if b.tokens--; b.tokens < 0 {
		b.tokens = 0
	}
}

// Clear forgets key, so a successful sign-in leaves no trace.
func (l *Limiter) Clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

// Keys reports how many clients are tracked; used by tests and diagnostics.
func (l *Limiter) Keys() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// refill returns the bucket for key, creating it full and refilling it since the
// last touch. Callers must hold the mutex.
func (l *Limiter) refill(key string) *bucket {
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxKeys {
			l.evictLocked()
		}
		b = &bucket{tokens: l.capacity, last: now}
		l.buckets[key] = b
		return b
	}
	// A clock that steps backwards must not refill on the way back.
	if elapsed := now.Sub(b.last); elapsed > 0 {
		if b.tokens += elapsed.Seconds() * l.perSecond; b.tokens > l.capacity {
			b.tokens = l.capacity
		}
		b.last = now
	}
	return b
}

// evictLocked frees one slot: first buckets that have refilled (they hold no
// memory of a failure), then the least recently touched one. Callers must hold the
// mutex.
func (l *Limiter) evictLocked() {
	for k, b := range l.buckets {
		if b.tokens >= l.capacity {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxKeys {
		return
	}
	var oldestKey string
	var oldest time.Time
	for k, b := range l.buckets {
		if oldestKey == "" || b.last.Before(oldest) {
			oldestKey, oldest = k, b.last
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}
