package license

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

// ADR 0066: stacked license packages travel as one signed v3 set. There is no grace
// for v3 capacity/edition/write rights: a term package counts while t <= expires_at.
const (
	SetFormatVersion = 3
	SetMaxPackages   = 64
	// SetClockSkew bounds how far in the future a set's issued_at may be relative to
	// the evaluated EffectiveTime before it is rejected as a future set.
	SetClockSkew = 5 * time.Minute

	PackageKindBase    = "base"
	PackageKindSeats   = "seats"
	PackageKindEdition = "edition"
	PackageKindTrial   = "trial"

	SetStateValid   = "valid"
	SetStateExpired = "expired"

	PackageStatusActive  = "active"
	PackageStatusExpired = "expired"

	// LegacyPackageNamespaceUUID is the UUID v5 namespace for deterministic package IDs
	// derived from legacy v2 payloads. Plain package IDs stay random; this namespace is
	// used only by the v2 -> v3 conversion/backfill so SQL and Go agree.
	LegacyPackageNamespaceUUID = "6f9f2c1a-4e6b-4d3a-9c2e-1a7b8c9d0e1f"
)

var legacyPackageNamespace = [16]byte{
	0x6f, 0x9f, 0x2c, 0x1a, 0x4e, 0x6b, 0x4d, 0x3a,
	0x9c, 0x2e, 0x1a, 0x7b, 0x8c, 0x9d, 0x0e, 0x1f,
}

var (
	ErrFutureSet    = errors.New("license set issued_at is in the future")
	ErrDowngradeV2  = errors.New("a v3 license set is installed; a v2 license cannot replace it")
	ErrStaleSet     = errors.New("stale license set rejected (sequence older than installed)")
	ErrSetConflict  = errors.New("license set rejected (same sequence with different hash)")
	ErrSetMalformed = ErrMalformed
)

// Package is one entry of a v3 license set. Field order is the canonical JSON order;
// expires_at/maintenance_until carry no omitempty so null is part of the signature.
type Package struct {
	PackageID        string     `json:"package_id"`
	Kind             string     `json:"kind"`
	Seats            int        `json:"seats"`
	Edition          string     `json:"edition"`
	Term             string     `json:"term"`
	IssuedAt         time.Time  `json:"issued_at"`
	ExpiresAt        *time.Time `json:"expires_at"`
	MaintenanceUntil *time.Time `json:"maintenance_until"`
}

// Set is the signed content of a v3 license file (ADR 0066 §3.1).
type Set struct {
	FormatVersion          int       `json:"format_version"`
	SetID                  string    `json:"set_id"`
	InstanceKeyFingerprint string    `json:"instance_key_fingerprint"`
	KeyID                  string    `json:"key_id"`
	Sequence               int64     `json:"sequence"`
	IssuedAt               time.Time `json:"issued_at"`
	Packages               []Package `json:"packages"`
}

// SetFile is the on-disk shape: the set plus its base64 Ed25519 signature.
type SetFile struct {
	Set       Set    `json:"set"`
	Signature string `json:"signature"`
}

// CanonicalJSON returns exactly the bytes covered by the Ed25519 signature.
func (s Set) CanonicalJSON() ([]byte, error) {
	return json.Marshal(s)
}

// SetHash returns the lowercase hex SHA-256 of the canonical set JSON. It is the
// idempotence/conflict fingerprint used when a set is delivered more than once.
func SetHash(s Set) string {
	b, err := s.CanonicalJSON()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// EditionRank orders the edition vocabulary; unknown editions rank 0.
func EditionRank(edition string) int {
	switch edition {
	case "essential":
		return 1
	case "professional":
		return 2
	case "enterprise":
		return 3
	}
	return 0
}

// VerifySet strictly decodes a v3 signed set, checks the signature against ring using
// the key named by key_id, and validates every value rule of ADR 0066 §3.1.
func VerifySet(raw []byte, ring KeyRing) (Set, error) {
	if ring.Len() == 0 {
		return Set{}, errors.New("license public key is not configured")
	}
	f, err := decodeSetFile(raw)
	if err != nil {
		return Set{}, err
	}
	sig, err := base64.StdEncoding.DecodeString(f.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return Set{}, fmt.Errorf("%w: signature is not base64 ed25519", ErrBadSignature)
	}
	if !validKeyID(f.Set.KeyID) {
		return Set{}, fmt.Errorf("%w: v3 requires a valid key_id", ErrMalformed)
	}
	pub, ok := ring.Lookup(f.Set.KeyID)
	if !ok {
		return Set{}, fmt.Errorf("%w: %s", ErrUnknownKeyID, f.Set.KeyID)
	}
	canonical, err := json.Marshal(f.Set)
	if err != nil {
		return Set{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if !ed25519.Verify(pub, canonical, sig) {
		return Set{}, ErrBadSignature
	}
	if err := f.Set.Validate(); err != nil {
		return Set{}, err
	}
	return f.Set, nil
}

// VerifySetForInstallation additionally binds the v3 set to this installation's
// instance_id and Ed25519 key fingerprint and rejects sets issued in the future
// relative to effectiveNow (zero skips the clock check).
func VerifySetForInstallation(raw []byte, ring KeyRing, expectedInstanceID, expectedFingerprint string, effectiveNow time.Time) (Set, error) {
	s, err := VerifySet(raw, ring)
	if err != nil {
		return Set{}, err
	}
	if expectedInstanceID == "" || !strings.EqualFold(strings.TrimSpace(s.SetID), strings.TrimSpace(expectedInstanceID)) {
		return Set{}, fmt.Errorf("%w (set=%s, installation=%s)", ErrInstanceMismatch, s.SetID, expectedInstanceID)
	}
	if expectedFingerprint == "" || !strings.EqualFold(strings.TrimSpace(s.InstanceKeyFingerprint), strings.TrimSpace(expectedFingerprint)) {
		return Set{}, fmt.Errorf("%w", ErrFingerprintMismatch)
	}
	if !effectiveNow.IsZero() && s.IssuedAt.After(effectiveNow.UTC().Add(SetClockSkew)) {
		return Set{}, fmt.Errorf("%w (issued_at=%s, now=%s)", ErrFutureSet, s.IssuedAt.UTC().Format(time.RFC3339Nano), effectiveNow.UTC().Format(time.RFC3339Nano))
	}
	return s, nil
}

// VerifyAnySet is like VerifySet but accepts either a v2 File or a v3 SetFile and
// reports which format was verified. It exists so callers can route a delivered raw
// license file without peeking at unverified JSON.
func VerifyAnySet(raw []byte, ring KeyRing, expectedInstanceID, expectedFingerprint string, effectiveNow time.Time) (formatVersion int, v2 Payload, v3 Set, err error) {
	if b, ferr := decodeSetFile(raw); ferr == nil && b.Set.FormatVersion == SetFormatVersion {
		s, verr := VerifySetForInstallation(raw, ring, expectedInstanceID, expectedFingerprint, effectiveNow)
		if verr != nil {
			return 3, Payload{}, Set{}, verr
		}
		return 3, Payload{}, s, nil
	}
	p, verr := VerifyForInstallation(raw, ring, expectedInstanceID, expectedFingerprint)
	if verr != nil {
		return 0, Payload{}, Set{}, verr
	}
	return p.EffectiveFormatVersion(), p, Set{}, nil
}

func decodeSetFile(raw []byte) (SetFile, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var f SetFile
	if err := dec.Decode(&f); err != nil {
		return SetFile{}, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	var extra struct{}
	if err := dec.Decode(&extra); err != io.EOF {
		return SetFile{}, fmt.Errorf("%w: trailing data after license set", ErrMalformed)
	}
	if f.Set.Packages == nil {
		return SetFile{}, fmt.Errorf("%w: packages must be an array", ErrMalformed)
	}
	return f, nil
}

// Validate enforces ADR 0066 §3.1 value rules. It does not check signatures or identity.
func (s Set) Validate() error {
	if s.FormatVersion != SetFormatVersion {
		return fmt.Errorf("%w: unsupported format_version %d", ErrMalformed, s.FormatVersion)
	}
	if !ids.IsUUID(s.SetID) || s.SetID != ids.Normalize(s.SetID) {
		return fmt.Errorf("%w: set_id must be a canonical lowercase UUID", ErrMalformed)
	}
	if !isHex64(s.InstanceKeyFingerprint) {
		return fmt.Errorf("%w: v3 requires 64-hex instance_key_fingerprint", ErrMalformed)
	}
	if !validKeyID(s.KeyID) {
		return fmt.Errorf("%w: v3 requires valid key_id", ErrMalformed)
	}
	if s.Sequence < 1 {
		return fmt.Errorf("%w: sequence must be >= 1", ErrMalformed)
	}
	if s.IssuedAt.IsZero() {
		return fmt.Errorf("%w: issued_at is required", ErrMalformed)
	}
	if s.Packages == nil {
		return fmt.Errorf("%w: packages must be an array", ErrMalformed)
	}
	if len(s.Packages) > SetMaxPackages {
		return fmt.Errorf("%w: packages exceeds %d entries", ErrMalformed, SetMaxPackages)
	}
	seen := make(map[string]bool, len(s.Packages))
	var bases, editions, trials []Package
	for i, pkg := range s.Packages {
		if err := pkg.Validate(s.IssuedAt); err != nil {
			return fmt.Errorf("%w: package %d: %v", ErrMalformed, i, err)
		}
		if seen[strings.ToLower(pkg.PackageID)] {
			return fmt.Errorf("%w: duplicate package_id %s", ErrMalformed, pkg.PackageID)
		}
		seen[strings.ToLower(pkg.PackageID)] = true
		switch pkg.Kind {
		case PackageKindBase:
			bases = append(bases, pkg)
		case PackageKindEdition:
			editions = append(editions, pkg)
		case PackageKindTrial:
			trials = append(trials, pkg)
		}
	}
	if len(bases) > 1 || len(editions) > 1 || len(trials) > 1 {
		return fmt.Errorf("%w: at most one base, one edition, and one trial package", ErrMalformed)
	}
	if len(trials) == 1 && len(s.Packages) != 1 {
		return fmt.Errorf("%w: trial must be the only package in the set", ErrMalformed)
	}
	// ADR 0066 §3.1/§3.5: seats/edition are only ISSUED with a base package, but a
	// later void/expiry of the base does not invalidate a signed set that still holds
	// orphan seats/edition packages. Validation therefore only constrains the edition
	// marker relative to a base that is present in the same set.
	if len(editions) == 1 && len(bases) == 1 {
		if EditionRank(editions[0].Edition) <= EditionRank(bases[0].Edition) {
			return fmt.Errorf("%w: edition package must be higher than the base edition", ErrMalformed)
		}
	}
	return nil
}

// Validate checks one package's value rules against the set issued_at.
func (p Package) Validate(setIssuedAt time.Time) error {
	if !ids.IsUUID(p.PackageID) || p.PackageID != ids.Normalize(p.PackageID) {
		return fmt.Errorf("package_id must be a canonical lowercase UUID")
	}
	switch p.Kind {
	case PackageKindBase, PackageKindSeats, PackageKindEdition, PackageKindTrial:
	default:
		return fmt.Errorf("unknown kind %q", p.Kind)
	}
	if p.Seats < 1 || p.Seats > 1_000_000 {
		return fmt.Errorf("seats must be 1..1000000")
	}
	if !Editions[p.Edition] {
		return fmt.Errorf("unknown edition %q", p.Edition)
	}
	if !Terms[p.Term] {
		return fmt.Errorf("unknown term %q", p.Term)
	}
	if p.IssuedAt.IsZero() {
		return fmt.Errorf("issued_at is required")
	}
	if !setIssuedAt.IsZero() && p.IssuedAt.After(setIssuedAt) {
		return fmt.Errorf("package issued_at is after set issued_at")
	}
	if p.Term == "perpetual" {
		if p.ExpiresAt != nil || p.MaintenanceUntil == nil {
			return fmt.Errorf("perpetual requires maintenance_until and no expires_at")
		}
		if !p.MaintenanceUntil.After(p.IssuedAt) {
			return fmt.Errorf("maintenance_until must be after issued_at")
		}
	} else {
		if p.ExpiresAt == nil || p.MaintenanceUntil != nil {
			return fmt.Errorf("%s requires expires_at and no maintenance_until", p.Term)
		}
		if !p.ExpiresAt.After(p.IssuedAt) {
			return fmt.Errorf("expires_at must be after issued_at")
		}
	}
	switch p.Kind {
	case PackageKindEdition:
		if p.Seats != 1 {
			return fmt.Errorf("edition package is a seat-1 marker")
		}
	case PackageKindTrial:
		if p.Term != "monthly" {
			return fmt.Errorf("trial requires term monthly")
		}
		if p.Edition != "essential" {
			return fmt.Errorf("trial edition must be essential")
		}
		want := p.IssuedAt.UTC().AddDate(0, 1, 0)
		if p.ExpiresAt == nil || !p.ExpiresAt.UTC().Equal(want) {
			return fmt.Errorf("trial expires_at must equal issued_at + 1 calendar month")
		}
	}
	return nil
}

// InstalledState is the anti-replay fingerprint of the license artifact currently on
// an MDM (or recorded by the License Server). Sequence 0 means a legacy v2 artifact
// projected as a synthetic set (or nothing installed yet).
type InstalledState struct {
	FormatVersion   int
	Sequence        int64
	CanonicalSHA256 string
}

// SetVerdict is the outcome of comparing an incoming, already verified v3 set with the
// installed state (ADR 0066 §3.4).
type SetVerdict string

const (
	SetVerdictAccept     SetVerdict = "accept"
	SetVerdictIdempotent SetVerdict = "idempotent"
	SetVerdictStale      SetVerdict = "stale_set"
	SetVerdictConflict   SetVerdict = "set_conflict"
)

func (v SetVerdict) String() string { return string(v) }

// CheckSetOrder decides what to do with a verified v3 set:
//   - sequence > installed            -> accept (install as the new set)
//   - sequence == installed, same hash -> idempotent (re-delivery is a no-op)
//   - sequence == installed, diff hash -> set_conflict (reject; do not install)
//   - sequence < installed             -> stale_set (reject replay; keep installed)
func CheckSetOrder(installed InstalledState, incoming Set) SetVerdict {
	switch {
	case incoming.Sequence > installed.Sequence:
		return SetVerdictAccept
	case incoming.Sequence == installed.Sequence:
		if installed.Sequence == 0 || installed.CanonicalSHA256 == "" {
			return SetVerdictConflict
		}
		if strings.EqualFold(installed.CanonicalSHA256, SetHash(incoming)) {
			return SetVerdictIdempotent
		}
		return SetVerdictConflict
	default:
		return SetVerdictStale
	}
}

// CheckLegacyV2Replacement rejects a v2 artifact once a v3 set is installed. While a
// legacy v2 artifact (format_version < 3, synthetic sequence 0) is installed, v2
// replacement keeps using CheckReplacementFloor.
func CheckLegacyV2Replacement(installed InstalledState) error {
	if installed.FormatVersion >= SetFormatVersion {
		return ErrDowngradeV2
	}
	return nil
}

// LegacyPackageIDForV2 derives the deterministic package_id for the base package
// projected from a legacy v2 payload: UUID v5 over
// "<lowercase instance_id>:<issued_at UTC, truncated to microseconds, RFC3339Nano>".
// PostgreSQL timestamptz stores microseconds and pgx truncates sub-microsecond digits,
// and the SQL backfills compute the same name via license_legacy_issued_text(text); the
// truncation here keeps Go and SQL in agreement for nanosecond-precision v2 issued_at.
func LegacyPackageIDForV2(instanceID string, issuedAt time.Time) string {
	return uuidV5(legacyPackageNamespace, LegacyPackageIDName(instanceID, issuedAt))
}

// LegacyPackageIDName is the UUID v5 name input for LegacyPackageIDForV2.
func LegacyPackageIDName(instanceID string, issuedAt time.Time) string {
	return ids.Normalize(instanceID) + ":" + issuedAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
}

func uuidV5(ns [16]byte, name string) string {
	h := sha1.New()
	h.Write(ns[:])
	h.Write([]byte(name))
	sum := h.Sum(nil)
	var u [16]byte
	copy(u[:], sum[:16])
	u[6] = (u[6] & 0x0f) | 0x50
	u[8] = (u[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}

// LegacyV2Package projects a v2 payload as the single base package used for the
// synthetic sequence-0 projection (idempotent, so Go and SQL backfill agree).
func LegacyV2Package(p Payload) Package {
	return Package{
		PackageID:        LegacyPackageIDForV2(p.InstanceID, p.IssuedAt),
		Kind:             PackageKindBase,
		Seats:            p.Seats,
		Edition:          p.Edition,
		Term:             p.Term,
		IssuedAt:         p.IssuedAt.UTC(),
		ExpiresAt:        utcPtr(p.ExpiresAt),
		MaintenanceUntil: utcPtr(p.MaintenanceUntil),
	}
}

// SetFromLegacyPayload builds the v3 set used for direct v2 -> v3 conversion
// (ADR 0066 §3.7) at the given sequence and issuance time. The caller signs the set.
// The base package keeps the v2 expires_at, so a v2 license already past expires_at
// (even inside its 14-day grace) yields Aggregate.State == "expired".
func SetFromLegacyPayload(p Payload, sequence int64, issuedAt time.Time, keyID string) Set {
	if keyID == "" {
		keyID = p.KeyID
	}
	if issuedAt.IsZero() {
		issuedAt = time.Now().UTC()
	}
	return Set{
		FormatVersion:          SetFormatVersion,
		SetID:                  ids.Normalize(p.InstanceID),
		InstanceKeyFingerprint: strings.ToLower(strings.TrimSpace(p.InstanceKeyFingerprint)),
		KeyID:                  keyID,
		Sequence:               sequence,
		IssuedAt:               issuedAt.UTC(),
		Packages:               []Package{LegacyV2Package(p)},
	}
}

// LegacyV2CanonicalSHA256 is the sha256 fingerprint of the canonical v2 payload.
func LegacyV2CanonicalSHA256(p Payload) string {
	b, err := json.Marshal(p)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// LegacyGraceForfeitedUntil reports the grace end that is lost when a v2 payload is
// converted to v3 at time now: non-nil only while the v2 license is strictly past
// expires_at but still inside GracePeriod (StateGrace). At now == expires_at the v2
// license is still valid and the v3 package still counts, so nothing is forfeited.
func LegacyGraceForfeitedUntil(p Payload, now time.Time) *time.Time {
	if p.Term == "perpetual" || p.ExpiresAt == nil {
		return nil
	}
	exp := p.ExpiresAt.UTC()
	until := exp.Add(GracePeriod)
	n := now.UTC()
	if !n.After(exp) || !n.Before(until) {
		return nil
	}
	return &until
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
