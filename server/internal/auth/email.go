package auth

import (
	"crypto/sha256"
	"strings"
)

// NormalizeEmail is the single rule for an admin address: surrounding space is
// dropped and letters are lowercased. Login uses this one value for both the
// account lookup and the throttle key, so an account can never own two keys.
//
// Only simple lowercasing happens here. Stored addresses are constrained to ASCII
// (migration 0004), where this rule and the database agree exactly; without that
// constraint a locale-aware database could fold differently and split one account
// into two throttle keys (ADR 0021).
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// EmailKey is the throttle key for an address.
//
// Only the digest is stored, so the table itself holds no addresses. That is weaker
// than it sounds: an address is low entropy, so a reader who can also guess
// candidates could confirm one of them (ADR 0020 lists this as a known limit). What
// the digest does guarantee is that an address which does not exist is throttled
// exactly like one that does, which is what keeps 429 from becoming an enumeration
// oracle.
func EmailKey(email string) []byte {
	sum := sha256.Sum256([]byte(NormalizeEmail(email)))
	return sum[:]
}
