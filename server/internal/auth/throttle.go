package auth

import (
	"crypto/sha256"
	"strings"
	"time"
)

// FailureWindow is how long consecutive failures keep counting. A failure older
// than this starts a new streak, so an occasional typo months apart never locks an
// account.
const FailureWindow = time.Hour

// LoginPolicy turns repeated failures into a growing delay. It is deliberately
// simple and pure so the schedule can be tested without a database.
type LoginPolicy struct {
	MaxAttempts int           // consecutive failures that trigger the first lock
	Window      time.Duration // failures older than this do not count
	LockBase    time.Duration // first lock; doubles with every further failure
	LockCap     time.Duration // a lock never exceeds this
}

// DefaultLoginPolicy: five failures lock the address for a minute, then 2, 4, 8
// and at most 15 minutes. Values match ADR 0020.
var DefaultLoginPolicy = LoginPolicy{
	MaxAttempts: 5,
	Window:      FailureWindow,
	LockBase:    time.Minute,
	LockCap:     15 * time.Minute,
}

// Valid reports whether the policy can be used as written.
func (p LoginPolicy) Valid() bool {
	return p.MaxAttempts > 0 && p.Window > 0 && p.LockBase > 0 && p.LockCap >= p.LockBase
}

// Lockout returns how long to refuse sign-in after failures consecutive failures.
// Zero means "not locked yet". The delay doubles per failure past MaxAttempts so a
// scripted attack loses throughput quickly, while a person who mistyped keeps a
// short, predictable wait.
func (p LoginPolicy) Lockout(failures int) time.Duration {
	if !p.Valid() || failures < p.MaxAttempts {
		return 0
	}
	d := p.LockBase
	for i := p.MaxAttempts; i < failures; i++ {
		if d >= p.LockCap/2 {
			return p.LockCap
		}
		d *= 2
	}
	if d > p.LockCap {
		return p.LockCap
	}
	return d
}

// EmailKey is the throttle key for an address. Only this key is stored, so the
// throttle table cannot be read as a list of who tried to sign in, and an address
// that does not exist is throttled exactly like one that does.
func EmailKey(email string) []byte {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return sum[:]
}
