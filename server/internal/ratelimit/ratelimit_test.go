package ratelimit

import (
	"strconv"
	"testing"
	"time"
)

// clock lets the tests move time instead of sleeping.
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestLimiter(burst int, perMinute float64) (*Limiter, *clock) {
	c := &clock{t: time.Unix(1_790_000_000, 0)}
	l := New(burst, perMinute)
	l.now = c.now
	return l, c
}

func TestAllowedConsumesNothingUntilSpent(t *testing.T) {
	l, clk := newTestLimiter(3, 60)
	for i := 0; i < 50; i++ {
		if ok, retry := l.Allowed("client"); !ok {
			t.Fatalf("attempt %d denied after %v without any failure", i, retry)
		}
		clk.advance(10 * time.Millisecond)
	}
	if l.Keys() != 1 {
		t.Fatalf("keys = %d, want 1", l.Keys())
	}
}

func TestBurstThenRefill(t *testing.T) {
	l, clk := newTestLimiter(3, 60) // three at once, then one per second
	for i := 1; i <= 3; i++ {
		if ok, _ := l.Allowed("client"); !ok {
			t.Fatalf("attempt %d denied inside the burst", i)
		}
		l.Spend("client")
	}
	ok, retry := l.Allowed("client")
	if ok {
		t.Fatal("fourth attempt allowed without refill")
	}
	if retry <= 0 || retry > time.Second {
		t.Fatalf("retry after = %v, want just under a second", retry)
	}
	clk.advance(time.Second)
	if ok, retry := l.Allowed("client"); !ok {
		t.Fatalf("still denied %v after one refill", retry)
	}
}

func TestKeysAreIndependent(t *testing.T) {
	l, _ := newTestLimiter(1, 60)
	l.Spend("a")
	if ok, _ := l.Allowed("a"); ok {
		t.Fatal("a should be exhausted")
	}
	if ok, _ := l.Allowed("b"); !ok {
		t.Fatal("b must not inherit a budget from a")
	}
}

func TestClearRestoresBudget(t *testing.T) {
	l, _ := newTestLimiter(2, 1)
	l.Spend("client")
	l.Spend("client")
	if ok, _ := l.Allowed("client"); ok {
		t.Fatal("budget should be exhausted")
	}
	l.Clear("client")
	if l.Keys() != 0 {
		t.Fatalf("keys = %d after clear", l.Keys())
	}
	if ok, _ := l.Allowed("client"); !ok {
		t.Fatal("cleared client should start fresh")
	}
}

func TestSpendNeverGoesNegative(t *testing.T) {
	l, _ := newTestLimiter(2, 60)
	for i := 0; i < 20; i++ {
		l.Spend("client")
	}
	ok, retry := l.Allowed("client")
	if ok {
		t.Fatal("allowed after 20 failures")
	}
	if retry > 2*time.Minute {
		t.Fatalf("retry after = %v, want at most one refill period", retry)
	}
}

func TestEvictionKeepsMemoryBounded(t *testing.T) {
	l, _ := newTestLimiter(1, 60)
	l.maxKeys = 4
	for i := 0; i < 200; i++ {
		l.Spend(strconv.Itoa(i))
	}
	if l.Keys() > 4 {
		t.Fatalf("keys = %d, want at most 4", l.Keys())
	}
}

func TestBackwardsClockDoesNotRefill(t *testing.T) {
	l, clk := newTestLimiter(1, 60)
	l.Spend("client")
	clk.advance(-time.Hour)
	if ok, _ := l.Allowed("client"); ok {
		t.Fatal("a backwards clock must not hand out tokens")
	}
}

func TestNewRaisesInvalidSettings(t *testing.T) {
	l := New(0, 0)
	if l.capacity != 1 || l.perSecond <= 0 {
		t.Fatalf("capacity=%v perSecond=%v", l.capacity, l.perSecond)
	}
	if ok, _ := l.Allowed("client"); !ok {
		t.Fatal("a fresh limiter must allow the first attempt")
	}
}
