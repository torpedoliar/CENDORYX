package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// EmbeddedAuthorityKeys holds the authority's trusted Ed25519 public keys injected at
// build time via -ldflags ("-X .../license.EmbeddedAuthorityKeys=k1:b64,k2:b64"). Multiple
// entries support seamless key rotation. In release builds with embedded keys,
// CENDORYX_LICENSE_PUBLIC_KEY is ignored; overrides apply only to non-release dev builds.
var EmbeddedAuthorityKeys = ""

// KeyRing maps authority key IDs to Ed25519 public keys.
type KeyRing map[string]ed25519.PublicKey

// Len returns the number of trusted public keys in the ring.
func (r KeyRing) Len() int { return len(r) }

// Lookup finds a public key by key_id.
func (r KeyRing) Lookup(keyID string) (ed25519.PublicKey, bool) {
	if len(r) == 0 {
		return nil, false
	}
	k, ok := r[keyID]
	return k, ok
}

// First returns one key when callers only need a boolean/single key view (nil if empty).
func (r KeyRing) First() ed25519.PublicKey {
	for _, k := range r {
		return k
	}
	return nil
}

// ParseKeyRing parses a comma- or whitespace-separated list of "<key_id>:<base64>" pairs,
// or a single raw base64 Ed25519 public key (mapped to key_id "default").
func ParseKeyRing(spec string) (KeyRing, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	tokens := strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(tokens) == 0 {
		return nil, nil
	}
	out := make(KeyRing, len(tokens))
	for _, tok := range tokens {
		id, b64, hasID := strings.Cut(tok, ":")
		if hasID {
			if !validKeyID(id) {
				return nil, fmt.Errorf("invalid license key_id %q", id)
			}
		} else {
			if len(tokens) > 1 {
				return nil, errors.New("multiple license public keys require key_id:<base64> entries")
			}
			id, b64 = "default", tok
		}
		if _, dup := out[id]; dup {
			return nil, fmt.Errorf("duplicate license key_id %q", id)
		}
		raw, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("license key %q must be base64 ed25519 (32 bytes)", id)
		}
		out[id] = ed25519.PublicKey(raw)
	}
	return out, nil
}

func validKeyID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// HasEmbeddedAuthorityKeys reports whether vendor authority keys were compiled into the binary.
func HasEmbeddedAuthorityKeys() bool {
	return strings.TrimSpace(EmbeddedAuthorityKeys) != ""
}

// KeyRingResolution describes the resolved trust anchor and non-secret diagnostic state.
type KeyRingResolution struct {
	Ring            KeyRing
	Source          string // "embedded", "override", or "none"
	OverrideIgnored bool
}

// EmbeddedKeyRing parses the authority public keys compiled into the binary.
func EmbeddedKeyRing() (KeyRing, error) {
	return ParseKeyRing(EmbeddedAuthorityKeys)
}

// ResolveKeyRingWithStatus resolves the trusted authority keyring and reports non-secret
// diagnostic state. When EmbeddedAuthorityKeys is non-empty, devOverride is ignored with
// a warning instead of widening trust or crashing startup.
func ResolveKeyRingWithStatus(devOverride string) (KeyRingResolution, error) {
	if HasEmbeddedAuthorityKeys() {
		ignored := strings.TrimSpace(devOverride) != ""
		if ignored {
			slog.Warn("ignoring CENDORYX_LICENSE_PUBLIC_KEY override because release binary embeds authority keys")
		}
		ring, err := EmbeddedKeyRing()
		if err != nil {
			return KeyRingResolution{}, err
		}
		return KeyRingResolution{
			Ring:            ring,
			Source:          "embedded",
			OverrideIgnored: ignored,
		}, nil
	}
	if strings.TrimSpace(devOverride) != "" {
		ring, err := ParseKeyRing(devOverride)
		if err != nil {
			return KeyRingResolution{}, err
		}
		return KeyRingResolution{
			Ring:   ring,
			Source: "override",
		}, nil
	}
	return KeyRingResolution{Source: "none"}, nil
}

// ResolveKeyRing returns the embedded keys when compiled into the binary (ignoring any
// devOverride), or parses devOverride in non-release dev/test builds.
func ResolveKeyRing(devOverride string) (KeyRing, error) {
	res, err := ResolveKeyRingWithStatus(devOverride)
	if err != nil {
		return nil, err
	}
	return res.Ring, nil
}
