package auth

import (
	"bytes"
	"testing"
	"time"
)

func TestLockoutGrowsAndCaps(t *testing.T) {
	p := LoginPolicy{MaxAttempts: 5, Window: time.Hour, LockBase: time.Minute, LockCap: 15 * time.Minute}
	for _, tc := range []struct {
		failures int
		want     time.Duration
	}{
		{0, 0},
		{1, 0},
		{4, 0},
		{5, time.Minute},
		{6, 2 * time.Minute},
		{7, 4 * time.Minute},
		{8, 8 * time.Minute},
		{9, 15 * time.Minute},
		{10, 15 * time.Minute},
		{500, 15 * time.Minute}, // must not overflow into a negative duration
	} {
		if got := p.Lockout(tc.failures); got != tc.want {
			t.Errorf("Lockout(%d) = %v, want %v", tc.failures, got, tc.want)
		}
	}
}

func TestLockoutWithEqualBaseAndCap(t *testing.T) {
	p := LoginPolicy{MaxAttempts: 3, Window: time.Hour, LockBase: time.Minute, LockCap: time.Minute}
	if got := p.Lockout(3); got != time.Minute {
		t.Fatalf("Lockout(3) = %v", got)
	}
	if got := p.Lockout(9); got != time.Minute {
		t.Fatalf("Lockout(9) = %v, want the cap", got)
	}
}

func TestInvalidPolicyNeverLocks(t *testing.T) {
	bad := []LoginPolicy{
		{},
		{MaxAttempts: 5},
		{MaxAttempts: 5, Window: time.Hour, LockBase: 0},
		{MaxAttempts: 5, Window: time.Hour, LockBase: 10 * time.Minute, LockCap: time.Minute},
	}
	for i, p := range bad {
		if p.Valid() {
			t.Fatalf("policy %d reported valid: %+v", i, p)
		}
		if got := p.Lockout(1000); got != 0 {
			t.Fatalf("policy %d locked for %v", i, got)
		}
	}
}

func TestDefaultPolicyIsValid(t *testing.T) {
	if !DefaultLoginPolicy.Valid() {
		t.Fatalf("default policy is invalid: %+v", DefaultLoginPolicy)
	}
	if DefaultLoginPolicy.Window != FailureWindow {
		t.Fatalf("default window = %v", DefaultLoginPolicy.Window)
	}
}

func TestEmailKeyIsStableAndNormalised(t *testing.T) {
	a := EmailKey("  Owner@Example.COM ")
	b := EmailKey("owner@example.com")
	if !bytes.Equal(a, b) {
		t.Fatal("case and surrounding space must not change the key")
	}
	if len(a) != 32 {
		t.Fatalf("key length = %d, want 32", len(a))
	}
	if bytes.Equal(a, EmailKey("other@example.com")) {
		t.Fatal("different addresses must not share a key")
	}
}
