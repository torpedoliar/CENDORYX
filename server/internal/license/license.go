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
	"time"
)

// Edition and term vocabularies follow editions.md / ADR 0008.
var (
	Editions = map[string]bool{"essential": true, "professional": true, "enterprise": true}
	Terms    = map[string]bool{"monthly": true, "annual": true, "perpetual": true}

	ErrBadSignature = errors.New("license signature does not verify")
	ErrMalformed    = errors.New("license file is malformed")
)

// GracePeriod is how long a server keeps accepting admin writes after expiry before it
// drops to read-only mode (ADR 0008: grace period, then policy keeps enforcing on agents
// while the dashboard refuses mutations).
const GracePeriod = 14 * 24 * time.Hour

// Payload is the signed license content. Field order is fixed by the struct: the
// signature covers exactly the canonical JSON encoding of this shape.
type Payload struct {
	InstanceID       string     `json:"instance_id"`
	Seats            int        `json:"seats"`
	Edition          string     `json:"edition"`
	Term             string     `json:"term"`
	IssuedAt         time.Time  `json:"issued_at"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	MaintenanceUntil *time.Time `json:"maintenance_until,omitempty"`
}

// File is the on-disk shape: the payload plus its base64 Ed25519 signature.
type File struct {
	License   Payload `json:"license"`
	Signature string  `json:"signature"`
}

// ParseAndVerify verifies the signature over the canonical payload encoding and validates
// the vocabulary and bounds. It returns the payload only when everything holds.
func ParseAndVerify(data []byte, pub ed25519.PublicKey) (Payload, error) {
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return Payload{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if pub == nil {
		return Payload{}, errors.New("license public key is not configured")
	}
	sig, err := base64.StdEncoding.DecodeString(f.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Payload{}, fmt.Errorf("%w: signature is not base64 ed25519", ErrBadSignature)
	}
	canonical, err := json.Marshal(f.License)
	if err != nil {
		return Payload{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if !ed25519.Verify(pub, canonical, sig) {
		return Payload{}, ErrBadSignature
	}
	if err := f.License.validate(); err != nil {
		return Payload{}, err
	}
	return f.License, nil
}

func (p Payload) validate() error {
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
	case "shift_mode", "app_catalog", "file_push":
		return edition == "professional" || edition == "enterprise"
	case "remote_view", "geofence":
		return edition == "enterprise"
	}
	return true // unlisted features are in every edition
}
