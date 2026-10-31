package store

import (
	"testing"
	"time"
)

// The lock boundary decides between 429 and a normal sign-in, so it is pinned here
// rather than only through the HTTP tests.
func TestLockedAtBoundary(t *testing.T) {
	now := time.Unix(1_790_000_000, 0)
	if (LoginThrottle{}).LockedAt(now) {
		t.Fatal("a record without a lock must not read as locked")
	}
	until := now
	if (LoginThrottle{LockedUntil: &until}).LockedAt(now) {
		t.Fatal("a lock that ends exactly now is over")
	}
	later := now.Add(time.Second)
	if !(LoginThrottle{LockedUntil: &later}).LockedAt(now) {
		t.Fatal("a lock one second ahead must still block")
	}
	past := now.Add(-time.Second)
	if (LoginThrottle{LockedUntil: &past}).LockedAt(now) {
		t.Fatal("an expired lock must not block")
	}
}
