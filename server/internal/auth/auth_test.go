package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	if hash == "correct horse battery staple" {
		t.Fatal("password stored in clear")
	}
	ok, err := VerifyPassword(hash, "correct horse battery staple")
	if err != nil || !ok {
		t.Fatalf("verify ok=%v err=%v", ok, err)
	}
	bad, err := VerifyPassword(hash, "wrong password entirely")
	if err != nil || bad {
		t.Fatalf("wrong password accepted (ok=%v err=%v)", bad, err)
	}
}

func TestPasswordRejectsWeakAndMalformed(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("short password accepted")
	}
	for _, encoded := range []string{"", "plaintext", "$argon2id$v=19$m=1,t=1,p=1$onlyfive"} {
		if _, err := VerifyPassword(encoded, "correct horse battery staple"); err == nil {
			t.Fatalf("accepted malformed hash %q", encoded)
		}
	}
}

func TestDecoyHashParses(t *testing.T) {
	// If the decoy stops parsing, unknown emails would skip argon2 and answer faster.
	ok, err := VerifyPassword(DecoyHash, "any password at all")
	if err != nil {
		t.Fatalf("decoy hash does not parse: %v", err)
	}
	if ok {
		t.Fatal("decoy hash matched a password")
	}
}

func TestHashesAreSalted(t *testing.T) {
	a, _ := HashPassword("same password twice")
	b, _ := HashPassword("same password twice")
	if a == b {
		t.Fatal("two hashes of the same password are identical: salt missing")
	}
}

func TestTOTPVerifyWithSkew(t *testing.T) {
	secret, err := NewTOTPSecret()
	if err != nil {
		t.Fatalf("secret: %v", err)
	}
	now := time.Unix(1_790_000_000, 0)
	code, err := TOTPCode(secret, uint64(now.Unix()/30))
	if err != nil || len(code) != 6 {
		t.Fatalf("code=%q err=%v", code, err)
	}
	if err := VerifyTOTP(secret, code, now); err != nil {
		t.Fatalf("current code rejected: %v", err)
	}
	if err := VerifyTOTP(secret, code, now.Add(30*time.Second)); err != nil {
		t.Fatalf("one-step skew rejected: %v", err)
	}
	if err := VerifyTOTP(secret, code, now.Add(5*time.Minute)); err == nil {
		t.Fatal("stale code accepted")
	}
	if err := VerifyTOTP(secret, "000000", now); err == nil {
		t.Fatal("wrong code accepted")
	}
	if err := VerifyTOTP(secret, "12345", now); err == nil {
		t.Fatal("short code accepted")
	}
	if err := VerifyTOTP("not-base32!!", code, now); err == nil {
		t.Fatal("invalid secret accepted")
	}
}

func TestSessionTokensAreRandomAndHashed(t *testing.T) {
	a, ha, err := NewSessionToken()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	b, _, _ := NewSessionToken()
	if a == b {
		t.Fatal("session tokens repeat")
	}
	if len(ha) != 32 {
		t.Fatalf("hash length = %d", len(ha))
	}
	if string(ha) == a {
		t.Fatal("token stored unhashed")
	}
}

func TestRoleMatrix(t *testing.T) {
	cases := []struct {
		role string
		cap  Capability
		want bool
	}{
		{"owner", CapSettingsWrite, true},
		{"admin", CapSettingsWrite, false},
		{"admin", CapPoliciesWrite, true},
		{"operator_manager", CapPeopleManage, true},
		{"operator_manager", CapCustodyRead, true},
		{"operator_manager", CapPoliciesWrite, false},
		{"helpdesk", CapDevicesManage, true},
		{"helpdesk", CapRemoteControl, true},
		{"owner", CapRemoteControl, true},
		{"admin", CapRemoteControl, true},
		{"operator_manager", CapRemoteControl, false},
		{"viewer", CapRemoteControl, false},
		{"helpdesk", CapPeopleManage, false},
		{"viewer", CapDevicesRead, true},
		{"viewer", CapCustodyRead, false},
		{"helpdesk", CapCustodyRead, false},
		{"viewer", CapDevicesManage, false},
		{"unknown", CapDevicesRead, false},
	}
	for _, c := range cases {
		role, ok := ParseRole(c.role)
		if c.role == "unknown" {
			if ok {
				t.Fatal("unknown role parsed")
			}
			if role.Can(c.cap) {
				t.Fatal("unknown role granted a capability")
			}
			continue
		}
		if !ok || role.Can(c.cap) != c.want {
			t.Errorf("role %s cap %s = %v, want %v", c.role, c.cap, role.Can(c.cap), c.want)
		}
	}
}
