// Package license parses and verifies the Ed25519-signed license files of ADR 0008. The
// central authority signs the canonical JSON encoding of the payload; a distribution
// server accepts a file only when the signature verifies against the public key embedded
// in its configuration. The package never trusts an unverified payload and never signs.
package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Edition and term vocabularies follow editions.md / ADR 0008.
var (
	Editions = map[string]bool{"essential": true, "professional": true, "enterprise": true}
	Terms    = map[string]bool{"monthly": true, "annual": true, "perpetual": true}

	ErrBadSignature        = errors.New("license signature does not verify")
	ErrMalformed           = errors.New("license file is malformed")
	ErrUnknownKeyID        = errors.New("license key_id is not trusted by this binary")
	ErrInstanceMismatch    = errors.New("license instance_id does not match this installation")
	ErrFingerprintMismatch = errors.New("license instance_key_fingerprint does not match this installation")
	ErrLegacyV1NotAccepted = errors.New("v1 licenses are no longer accepted for new activation; request a v2 license")
	ErrLegacyV1Cutoff      = errors.New("v1 license is past cutoff; request a v2 license")
)

// GracePeriod is how long a server keeps accepting admin writes after expiry before it
// drops to read-only mode (ADR 0008: grace period, then policy keeps enforcing on agents
// while the dashboard refuses mutations).
const GracePeriod = 14 * 24 * time.Hour

// Payload is the signed license content. Field order is fixed by the struct: the
// signature covers exactly the canonical JSON encoding of this shape. The v2 fields carry
// omitempty so v1 payloads (FormatVersion == 0) serialize identically for signature checks.
type Payload struct {
	FormatVersion          int        `json:"format_version,omitempty"`
	InstanceID             string     `json:"instance_id"`
	InstanceKeyFingerprint string     `json:"instance_key_fingerprint,omitempty"`
	KeyID                  string     `json:"key_id,omitempty"`
	Seats                  int        `json:"seats"`
	Edition                string     `json:"edition"`
	Term                   string     `json:"term"`
	IssuedAt               time.Time  `json:"issued_at"`
	ExpiresAt              *time.Time `json:"expires_at,omitempty"`
	MaintenanceUntil       *time.Time `json:"maintenance_until,omitempty"`
}

// File is the on-disk shape: the payload plus its base64 Ed25519 signature.
type File struct {
	License   Payload `json:"license"`
	Signature string  `json:"signature"`
}

// EffectiveFormatVersion returns the normalized format version (legacy v1 payloads may omit
// format_version and deserialize as 0, which normalizes to 1).
func (p Payload) EffectiveFormatVersion() int {
	if p.FormatVersion == 0 {
		return 1
	}
	return p.FormatVersion
}

// Policy controls Phase 1 -> Phase 2 license transition cutoffs. Both default to false for
// Phase 1 compatibility: already-stored v1 rows warn with legacy_v1=true, and unlicensed
// installs log/warn without blocking new onboarding until inventory & reissue complete.
type Policy struct {
	RejectStoredV1   bool
	StrictUnlicensed bool
}

// EffectiveTime returns the monotonic evaluation timestamp (M3) by taking the maximum of
// wallNow, the persisted high-water mark, the license's issued_at, and lastCheckIn.
//
// Residual risk (on-prem threat model): a host root user who simultaneously rolls back the
// OS clock and deletes or rewrites instance_settings['license.high_water_at'] in PostgreSQL
// can bypass local clock-rollback detection because customer-controlled hosts have no
// external trusted hardware clock.
func EffectiveTime(wallNow, highWaterMark, issuedAt time.Time, lastCheckIn *time.Time) time.Time {
	eff := wallNow.UTC()
	for _, candidate := range []time.Time{highWaterMark, issuedAt} {
		if !candidate.IsZero() && candidate.UTC().After(eff) {
			eff = candidate.UTC()
		}
	}
	if lastCheckIn != nil && !lastCheckIn.IsZero() && lastCheckIn.UTC().After(eff) {
		eff = lastCheckIn.UTC()
	}
	return eff
}

// ParseAndVerify verifies the signature over the canonical payload encoding using a single
// public key and validates the vocabulary and bounds.
func ParseAndVerify(data []byte, pub ed25519.PublicKey) (Payload, error) {
	if pub == nil {
		return Payload{}, errors.New("license public key is not configured")
	}
	return verifySignedFile(data, func(Payload) ([]ed25519.PublicKey, error) {
		return []ed25519.PublicKey{pub}, nil
	})
}

// VerifyWithKeyRing verifies a v1 or v2 license against a keyring of trusted authority keys.
func VerifyWithKeyRing(data []byte, ring KeyRing) (Payload, error) {
	if ring.Len() == 0 {
		return Payload{}, errors.New("license public key is not configured")
	}
	return verifySignedFile(data, func(lp Payload) ([]ed25519.PublicKey, error) {
		if lp.KeyID != "" {
			pub, ok := ring.Lookup(lp.KeyID)
			if !ok {
				return nil, fmt.Errorf("%w: %s", ErrUnknownKeyID, lp.KeyID)
			}
			return []ed25519.PublicKey{pub}, nil
		}
		if lp.FormatVersion >= 2 {
			return nil, fmt.Errorf("%w: missing key_id", ErrMalformed)
		}
		keys := make([]ed25519.PublicKey, 0, ring.Len())
		for _, k := range ring {
			keys = append(keys, k)
		}
		return keys, nil
	})
}

// VerifyManagedFile verifies the signed envelope before it can supply entitlement.
func VerifyManagedFile(raw []byte, ring KeyRing, instanceID, fingerprint string) (File, error) {
	lp, err := VerifyForInstallation(raw, ring, instanceID, fingerprint)
	if err != nil {
		return File{}, err
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return File{}, err
	}
	f.License = lp
	return f, nil
}

// VerifyForInstallation verifies the license against ring and, for v2 licenses, binds it
// to this installation's instance_id and Ed25519 public key SHA-256 fingerprint.
// Legacy v1 licenses remain accepted during the transition (ADR 0059).
func VerifyForInstallation(data []byte, ring KeyRing, expectedInstanceID, expectedFingerprint string) (Payload, error) {
	lp, err := VerifyWithKeyRing(data, ring)
	if err != nil {
		return Payload{}, err
	}
	if lp.FormatVersion == 2 {
		if expectedInstanceID == "" || !strings.EqualFold(strings.TrimSpace(lp.InstanceID), strings.TrimSpace(expectedInstanceID)) {
			return Payload{}, fmt.Errorf("%w (license=%s, installation=%s)", ErrInstanceMismatch, lp.InstanceID, expectedInstanceID)
		}
		if expectedFingerprint == "" || !strings.EqualFold(strings.TrimSpace(lp.InstanceKeyFingerprint), strings.TrimSpace(expectedFingerprint)) {
			return Payload{}, fmt.Errorf("%w", ErrFingerprintMismatch)
		}
	}
	return lp, nil
}

func verifySignedFile(data []byte, keysFor func(Payload) ([]ed25519.PublicKey, error)) (Payload, error) {
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return Payload{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	sig, err := base64.StdEncoding.DecodeString(f.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Payload{}, fmt.Errorf("%w: signature is not base64 ed25519", ErrBadSignature)
	}
	candidates, err := keysFor(f.License)
	if err != nil {
		return Payload{}, err
	}
	canonical, err := json.Marshal(f.License)
	if err != nil {
		return Payload{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	verified := false
	for _, pub := range candidates {
		if ed25519.Verify(pub, canonical, sig) {
			verified = true
			break
		}
	}
	if !verified {
		return Payload{}, ErrBadSignature
	}
	if err := f.License.validate(); err != nil {
		return Payload{}, err
	}
	return f.License, nil
}

func (p Payload) validate() error {
	if p.FormatVersion != 0 && p.FormatVersion != 1 && p.FormatVersion != 2 {
		return fmt.Errorf("%w: unsupported format_version %d", ErrMalformed, p.FormatVersion)
	}
	if p.FormatVersion == 2 {
		if !validKeyID(p.KeyID) {
			return fmt.Errorf("%w: v2 requires valid key_id", ErrMalformed)
		}
		if !isHex64(p.InstanceKeyFingerprint) {
			return fmt.Errorf("%w: v2 requires 64-hex instance_key_fingerprint", ErrMalformed)
		}
	} else if p.InstanceKeyFingerprint != "" {
		return fmt.Errorf("%w: instance_key_fingerprint requires format_version 2", ErrMalformed)
	}
	if len(p.InstanceID) != 36 {
		return fmt.Errorf("%w: instance_id must be a UUID", ErrMalformed)
	}
	if p.Seats < 1 || p.Seats > 1_000_000 {
		return fmt.Errorf("%w: seats must be 1..1000000", ErrMalformed)
	}
	if !Editions[p.Edition] {
		return fmt.Errorf("%w: unknown edition %q", ErrMalformed, p.Edition)
	}
	if !Terms[p.Term] {
		return fmt.Errorf("%w: unknown term %q", ErrMalformed, p.Term)
	}
	if p.Term == "perpetual" {
		if p.ExpiresAt != nil || p.MaintenanceUntil == nil {
			return fmt.Errorf("%w: perpetual needs maintenance_until and no expiry", ErrMalformed)
		}
	} else if p.ExpiresAt == nil {
		return fmt.Errorf("%w: %s needs expires_at", ErrMalformed, p.Term)
	}
	return nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !ok {
			return false
		}
	}
	return true
}

// State is what the server derives for enforcement: valid, in grace, or expired. A
// perpetual license never expires; its maintenance window gates updates elsewhere.
type State int

const (
	StateNone State = iota // licensing not configured: dev mode, everything allowed, UI says so
	StateValid
	StateGrace
	StateExpired
)

// Evaluate classifies the payload against now. A nil payload with a configured key means
// "no license activated yet", which is Expired-equivalent for enforcement.
func (p *Payload) Evaluate(now time.Time, keyConfigured bool) State {
	if !keyConfigured {
		return StateNone
	}
	if p == nil {
		return StateExpired
	}
	if p.Term == "perpetual" || p.ExpiresAt == nil {
		return StateValid
	}
	if !now.After(p.ExpiresAt.UTC()) {
		return StateValid
	}
	if now.Before(p.ExpiresAt.UTC().Add(GracePeriod)) {
		return StateGrace
	}
	return StateExpired
}

// HasFeature reports the editions.md matrix for the gates the server enforces. Edition
// gating is advisory until a license is actually configured (dev mode allows everything).
func HasFeature(edition string, feature string) bool {
	switch feature {
	case "shift_mode", "app_catalog", "file_push",
		"kiosk_multi", "web_filter", "oem_config", "location", "export", "windows_agent":
		return edition == "professional" || edition == "enterprise"
	case "remote_view", "geofence":
		return edition == "enterprise"
	}
	return true // unlisted features are in every edition
}
