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

func TestNormalizeEmail(t *testing.T) {
	for in, want := range map[string]string{
		"  Owner@Example.COM ": "owner@example.com",
		"owner@example.com":    "owner@example.com",
		"":                     "",
	} {
		if got := NormalizeEmail(in); got != want {
			t.Fatalf("NormalizeEmail(%q) = %q, want %q", in, got, want)
		}
		if again := NormalizeEmail(want); again != want {
			t.Fatalf("NormalizeEmail is not idempotent: %q -> %q", want, again)
		}
	}
}

func TestEmailKeyIgnoresCaseAndPadding(t *testing.T) {
	if !bytes.Equal(EmailKey("  OWNER@Example.com  "), EmailKey("owner@example.com")) {
		t.Fatal("case and padding must not split one account into two keys")
	}
	if bytes.Equal(EmailKey("owner@example.com"), EmailKey("owner2@example.com")) {
		t.Fatal("different addresses must not share a key")
	}
}
