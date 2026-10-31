// Package ids validates opaque identifiers at the trust boundary.
package ids

import "strings"

// IsUUID reports whether s is a canonical RFC 4122 UUID string (8-4-4-4-12 hex).
// It validates shape only: a well-formed value is still not proof of ownership.
func IsUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// Normalize trims surrounding space and lowercases a UUID for stable comparison.
func Normalize(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
