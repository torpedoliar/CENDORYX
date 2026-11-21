// Package ratelimit bounds repeated sign-in attempts from one client.
//
// Every attempt is charged and a successful sign-in clears the bucket, so a person who
// mistypes once keeps a clean budget, and an office behind one NAT address is not locked
// out by its own users' typos.
package ratelimit

import (
	"sync"
	"time"
)

// MaxKeys bounds how many buckets are kept. Together with the caller's duty to pass a
// short, validated key (an IP address, not a raw header) this bounds memory.
const MaxKeys = 4096

// Limiter is a token bucket per key. It is safe for concurrent use.
//
// State lives in this process only, so each replica keeps its own budget and a restart
// forgets it. That is acceptable for slowing brute force, not for an exact global quota
// (see ADR 0020).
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

// New returns a limiter that tolerates burst attempts at once and refills at
// perMinute. Values below 1 are raised to 1 so a misconfiguration cannot block every
// sign-in.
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

// Take charges one attempt and reports whether it may proceed, plus how long to wait
// when it may not. Checking and charging happen under the same lock: two requests can
// no longer both read the last token and pass.
func (l *Limiter) Take(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	seconds := (1 - b.tokens) / l.perSecond
	return false, time.Duration(seconds * float64(time.Second))
}

// Refund returns one charged attempt after a fault on our side. Only 5xx paths call it:
// a client error stays charged, and an outage must not drain every client's budget.
func (l *Limiter) Refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		return
	}
	if b.tokens++; b.tokens > l.capacity {
		b.tokens = l.capacity
	}
}

// Clear forgets key. A successful sign-in calls it so the next attempt starts clean.
func (l *Limiter) Clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}

// Reconfigure changes burst and refill rate in place (settings edited in the dashboard).
// Existing buckets keep their tokens, capped at the new burst.
func (l *Limiter) Reconfigure(burst int, perMinute float64) {
	if burst < 1 {
		burst = 1
	}
	if perMinute < 1 {
		perMinute = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.capacity = float64(burst)
	l.perSecond = perMinute / 60
	for _, b := range l.buckets {
		if b.tokens > l.capacity {
			b.tokens = l.capacity
		}
	}
}

// Keys reports how many clients are tracked; used by tests and diagnostics.
func (l *Limiter) Keys() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// refill returns the bucket for key, creating it full and refilling it since the last
// touch. Callers must hold the mutex.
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

// evictLocked frees one slot: first buckets that have refilled (they hold no memory of
// an attempt), then the least recently touched one. Callers must hold the mutex.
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
