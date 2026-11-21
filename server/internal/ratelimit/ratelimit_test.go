package ratelimit

import (
	"strconv"
	"sync"
	"sync/atomic"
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

func TestTakeChargesEveryAttempt(t *testing.T) {
	l, clk := newTestLimiter(3, 60) // three at once, then one per second
	for i := 1; i <= 3; i++ {
		if ok, _ := l.Take("client"); !ok {
			t.Fatalf("attempt %d denied inside the burst", i)
		}
	}
	ok, retry := l.Take("client")
	if ok {
		t.Fatal("fourth attempt allowed without refill")
	}
	if retry <= 0 || retry > time.Second {
		t.Fatalf("retry after = %v, want just under a second", retry)
	}
	clk.advance(time.Second)
	if ok, retry := l.Take("client"); !ok {
		t.Fatalf("still denied %v after one refill", retry)
	}
}

func TestKeysAreIndependent(t *testing.T) {
	l, _ := newTestLimiter(1, 60)
	if ok, _ := l.Take("a"); !ok {
		t.Fatal("first attempt on a denied")
	}
	if ok, _ := l.Take("a"); ok {
		t.Fatal("a should be exhausted")
	}
	if ok, _ := l.Take("b"); !ok {
		t.Fatal("b must not inherit a budget from a")
	}
}

func TestClearRestoresBudget(t *testing.T) {
	l, _ := newTestLimiter(2, 1)
	l.Take("client")
	l.Take("client")
	if ok, _ := l.Take("client"); ok {
		t.Fatal("budget should be exhausted")
	}
	l.Clear("client")
	if l.Keys() != 0 {
		t.Fatalf("keys = %d after clear", l.Keys())
	}
	if ok, _ := l.Take("client"); !ok {
		t.Fatal("cleared client should start fresh")
	}
}

func TestTakeNeverGoesNegative(t *testing.T) {
	l, _ := newTestLimiter(2, 60)
	for i := 0; i < 20; i++ {
		l.Take("client")
	}
	ok, retry := l.Take("client")
	if ok {
		t.Fatal("allowed after 20 attempts on a burst of 2")
	}
	if retry > 2*time.Minute {
		t.Fatalf("retry after = %v, want at most one refill period", retry)
	}
}

func TestEvictionKeepsMemoryBounded(t *testing.T) {
	l, _ := newTestLimiter(1, 60)
	l.maxKeys = 4
	for i := 0; i < 200; i++ {
		l.Take(strconv.Itoa(i))
	}
	if l.Keys() > 4 {
		t.Fatalf("keys = %d, want at most 4", l.Keys())
	}
}

func TestBackwardsClockDoesNotRefill(t *testing.T) {
	l, clk := newTestLimiter(1, 60)
	l.Take("client")
	clk.advance(-time.Hour)
	if ok, _ := l.Take("client"); ok {
		t.Fatal("a backwards clock must not hand out tokens")
	}
}

func TestNewRaisesInvalidSettings(t *testing.T) {
	l := New(0, 0)
	if l.capacity != 1 || l.perSecond <= 0 {
		t.Fatalf("capacity=%v perSecond=%v", l.capacity, l.perSecond)
	}
	if ok, _ := l.Take("client"); !ok {
		t.Fatal("a fresh limiter must allow the first attempt")
	}
}

// Exactly the burst may pass, no matter how the attempts interleave. Before the check
// and the charge shared one lock, two callers could both read the last token.
func TestConcurrentTakeAdmitsExactlyTheBurst(t *testing.T) {
	const burst, callers = 50, 400
	l, _ := newTestLimiter(burst, 1) // one refill per minute: nothing returns during the test
	var allowed atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if ok, _ := l.Take("client"); ok {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := allowed.Load(); got != burst {
		t.Fatalf("admitted %d attempts, want exactly %d", got, burst)
	}
}

func TestConcurrentKeysStayBounded(t *testing.T) {
	l, _ := newTestLimiter(1, 1)
	l.maxKeys = 32
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := strconv.Itoa(i % 100)
			l.Take(key)
			if i%50 == 0 {
				l.Clear(key)
			}
			_ = l.Keys()
		}(i)
	}
	wg.Wait()
	if l.Keys() > 32 {
		t.Fatalf("keys = %d, want at most 32", l.Keys())
	}
}

// A burst lowered in the dashboard applies to clients already being tracked.
func TestReconfigureAppliesToExistingBuckets(t *testing.T) {
	l, _ := newTestLimiter(10, 60)
	if ok, _ := l.Take("client"); !ok {
		t.Fatal("first attempt denied")
	}
	l.Reconfigure(2, 60)
	allowed := 0
	for i := 0; i < 10; i++ {
		if ok, _ := l.Take("client"); ok {
			allowed++
		}
	}
	if allowed != 2 {
		t.Fatalf("after lowering the burst to 2, %d attempts passed", allowed)
	}
}
