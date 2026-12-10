package licenseserver

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

const (
	RoleOwner    = "owner"
	RoleOperator = "operator"
	RoleViewer   = "viewer"

	// CheckInSkew bounds signed check-in timestamp drift to limit replay attacks.
	CheckInSkew = 15 * time.Minute
	// OfflineRequestMaxAge bounds how long an exported offline request remains valid.
	OfflineRequestMaxAge = 30 * 24 * time.Hour
	// LicenseGraceWindow matches the 14-day post-expiry grace period enforced by MDM.
	LicenseGraceWindow = 14 * 24 * time.Hour
	// ExpiringSoonWindow flags licenses expiring within 30 days.
	ExpiringSoonWindow = 30 * 24 * time.Hour
	// RapidIPChangeWindow flags sudden IP changes for duplicate identity review.
	RapidIPChangeWindow = 5 * time.Minute
	// ReadinessStaleWindow bounds how recent an installation's trust-capability report must be.
	ReadinessStaleWindow = 72 * time.Hour

	KeyStateStaged  = "staged"
	KeyStateActive  = "active"
	KeyStateRetired = "retired"
	KeyStateRevoked = "revoked"

	HeaderTrustCaps    = "X-Cendoryx-Trust-Caps"
	HeaderTrustCapsSig = "X-Cendoryx-Trust-Caps-Sig"

	ReadinessBucketReady             = "ready"
	ReadinessBucketNotTrusted        = "not_trusted"
	ReadinessBucketNMinus1OrStale    = "n_minus_1_or_stale"
	ReadinessBucketOfflineUnverified = "offline_unverified"
)

var (
	ErrNotFound                      = errors.New("not found")
	ErrDuplicate                     = errors.New("already exists")
	ErrCodeUsed                      = errors.New("activation code already used")
	ErrCodeExpired                   = errors.New("activation code expired")
	ErrCodeRevoked                   = errors.New("activation code revoked")
	ErrAlreadyRevoked                = errors.New("already revoked")
	ErrInvalidSignature              = errors.New("invalid signature")
	ErrVersionCodeRegression         = errors.New("android version_code must strictly increase")
	ErrUpdaterUnconfigured           = errors.New("updater service is not configured")
	ErrCustomerInactive              = errors.New("customer is inactive")
	ErrCustomerMismatch              = errors.New("installation belongs to a different customer")
	ErrInstallationKeyMismatch       = errors.New("installation public key does not match registered identity")
	ErrRekeyRequired                 = errors.New("installation key or customer change requires explicit rekey")
	ErrRecoveryKeyMismatch           = errors.New("recovery pack public key does not match existing database key")
	ErrUnreadableSecretsRequireReset = errors.New("database contains secrets unreadable with current master key; pass --reset-unreadable-secrets to clear them")
	ErrKeyRevoked                    = errors.New("authority key has been permanently revoked")
	ErrActiveKeyCannotRevoke         = errors.New("cannot revoke active authority key before activating a replacement")
	ErrActiveKeyCannotRetire         = errors.New("cannot retire active authority key before activating a replacement")
	ErrFleetNotReady                 = errors.New("installation fleet is not ready for authority key activation")
)

func ValidRole(role string) bool {
	return role == RoleOwner || role == RoleOperator || role == RoleViewer
}

func ValidKeyState(state string) bool {
	return state == KeyStateStaged || state == KeyStateActive || state == KeyStateRetired || state == KeyStateRevoked
}

func normalizeKeyState(state string, active bool) string {
	s := strings.TrimSpace(state)
	if ValidKeyState(s) {
		return s
	}
	if active {
		return KeyStateActive
	}
	return KeyStateRetired
}

func normalizeAuthorityKeyRecord(r AuthorityKeyRecord) AuthorityKeyRecord {
	r.State = normalizeKeyState(r.State, r.Active)
	r.Active = r.State == KeyStateActive
	r.MinMDMVersion = strings.TrimSpace(r.MinMDMVersion)
	return r
}

type AuthorityKeyRecord struct {
	KeyID            string     `json:"key_id"`
	PublicKey        string     `json:"public_key"`
	PrivateKeySealed string     `json:"-"`
	Active           bool       `json:"active"`
	State            string     `json:"state"`
	MinMDMVersion    string     `json:"min_mdm_version,omitempty"`
	PreparedAt       *time.Time `json:"prepared_at,omitempty"`
	ActivatedAt      *time.Time `json:"activated_at,omitempty"`
	RetiredAt        *time.Time `json:"retired_at,omitempty"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type AuthorityKeyInfo struct {
	KeyID         string     `json:"key_id"`
	PublicKey     string     `json:"public_key"`
	Active        bool       `json:"active"`
	State         string     `json:"state"`
	MinMDMVersion string     `json:"min_mdm_version,omitempty"`
	PreparedAt    *time.Time `json:"prepared_at,omitempty"`
	ActivatedAt   *time.Time `json:"activated_at,omitempty"`
	RetiredAt     *time.Time `json:"retired_at,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type Operator struct {
	ID               string `json:"id"`
	Email            string `json:"email"`
	DisplayName      string `json:"display_name"`
	Role             string `json:"role"`
	PasswordHash     string `json:"-"`
	TOTPSecretSealed string `json:"-"`
	TOTPEnabled      bool   `json:"totp_enabled"`
	// TotpDeferred is the server-truth first-run skip state (MDM #225): true only for the
	// first owner created by a fresh-install setup that explicitly skipped TOTP enrollment.
	// It is never set by any other creation/upsert path, and cleared atomically whenever a
	// TOTP secret is written (enroll or reset), so it cannot outlive an enrolled factor.
	TotpDeferred bool      `json:"totp_deferred"`
	Active       bool      `json:"active"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type ReleaseToken struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	TokenPrefix string     `json:"token_prefix"`
	TokenHash   []byte     `json:"-"`
	CreatedBy   string     `json:"created_by,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type ReleaseRecord struct {
	ID                 string                 `json:"id"`
	Product            string                 `json:"product"`
	Version            string                 `json:"version"`
	Channel            string                 `json:"channel"`
	PublishedChannel   string                 `json:"published_channel,omitempty"`
	EffectiveChannel   string                 `json:"effective_channel"`
	MinFromVersion     string                 `json:"min_from_version,omitempty"`
	ReleaseNotes       string                 `json:"release_notes,omitempty"`
	ReleasedAt         time.Time              `json:"released_at"`
	SignerKeyID        string                 `json:"signer_key_id"`
	Verified           bool                   `json:"verified"`
	AndroidPackage     string                 `json:"android_package,omitempty"`
	AndroidVersionCode int64                  `json:"android_version_code,omitempty"`
	AndroidVersionName string                 `json:"android_version_name,omitempty"`
	AndroidSigChecksum string                 `json:"android_sig_checksum,omitempty"`
	Manifest           json.RawMessage        `json:"manifest"`
	Artifacts          []release.ArtifactSpec `json:"artifacts"`
	StorageRelDir      string                 `json:"storage_rel_dir"`
	UploadedBy         string                 `json:"uploaded_by,omitempty"`
	YankedAt           *time.Time             `json:"yanked_at,omitempty"`
	YankedReason       string                 `json:"yanked_reason,omitempty"`
	YankedBy           string                 `json:"yanked_by,omitempty"`
	CreatedAt          time.Time              `json:"created_at"`
}

func (r ReleaseRecord) effectiveChannel() string {
	if r.PublishedChannel != "" {
		return r.PublishedChannel
	}
	return r.Channel
}

type OperatorCreate struct {
	Email            string
	DisplayName      string
	Role             string
	PasswordHash     string
	TOTPSecretSealed string
	// SkipTOTPEnrollment records the explicit first-owner fresh-install skip (MDM #225).
	// Set only together with an empty TOTPSecretSealed by the setup handler; ignored
	// whenever a TOTP secret is provided, and never honored by normal operator creation.
	SkipTOTPEnrollment bool
}

type OperatorUpdate struct {
	DisplayName      *string
	Role             *string
	Active           *bool
	TOTPSecretSealed *string
}

type OperatorSession struct {
	TokenHash []byte
	Operator  Operator
	ExpiresAt time.Time
}

type ThrottleState struct {
	Failures    int
	LockedUntil *time.Time
}

func (s ThrottleState) LockedAt(now time.Time) bool {
	return s.LockedUntil != nil && now.Before(*s.LockedUntil)
}

type Customer struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	ContactName       string    `json:"contact_name"`
	ContactEmail      string    `json:"contact_email"`
	Notes             string    `json:"notes"`
	Active            bool      `json:"active"`
	InstallationCount int       `json:"installation_count"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type CustomerInput struct {
	Name         string `json:"name"`
	ContactName  string `json:"contact_name"`
	ContactEmail string `json:"contact_email"`
	Notes        string `json:"notes"`
	Active       *bool  `json:"active,omitempty"`
}

type Installation struct {
	ID                     string         `json:"id"`
	CustomerID             string         `json:"customer_id"`
	CustomerName           string         `json:"customer_name,omitempty"`
	CustomerActive         bool           `json:"customer_active"`
	Name                   string         `json:"name"`
	Platform               string         `json:"platform"`
	Region                 string         `json:"region"`
	PublicKey              string         `json:"public_key"`
	KeyFingerprint         string         `json:"key_fingerprint"`
	ServerVersion          string         `json:"server_version"`
	AgentVersion           string         `json:"agent_version"`
	DeviceCount            int            `json:"device_count"`
	SeatsUsed              int            `json:"seats_used"`
	LicenseState           string         `json:"license_state"`
	LastCheckinAt          *time.Time     `json:"last_checkin_at,omitempty"`
	LastIP                 string         `json:"last_ip,omitempty"`
	DuplicateWarning       bool           `json:"duplicate_warning"`
	DuplicateWarningReason string         `json:"duplicate_warning_reason,omitempty"`
	DuplicateWarningAt     *time.Time     `json:"duplicate_warning_at,omitempty"`
	PinnedVersion          string         `json:"pinned_version,omitempty"`
	LastUpdateStatus       string         `json:"last_update_status,omitempty"`
	LastUpdateVersion      string         `json:"last_update_version,omitempty"`
	LastUpdateAt           *time.Time     `json:"last_update_at,omitempty"`
	TrustedKeyIDs          []string       `json:"trusted_key_ids,omitempty"`
	TrustSource            string         `json:"trust_source,omitempty"`
	TrustedKeysAt          *time.Time     `json:"trusted_keys_at,omitempty"`
	LatestLicense          *IssuedLicense `json:"latest_license,omitempty"`
	ExpiringSoon           bool           `json:"expiring_soon"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
}

type ActivationCode struct {
	ID                   string     `json:"id"`
	CustomerID           string     `json:"customer_id"`
	CustomerName         string     `json:"customer_name,omitempty"`
	CodeHash             string     `json:"-"`
	CodePrefix           string     `json:"code_prefix"`
	Label                string     `json:"label"`
	Seats                int        `json:"seats"`
	Edition              string     `json:"edition"`
	Term                 string     `json:"term"`
	DurationMonths       int        `json:"duration_months"`
	ExpiresAt            time.Time  `json:"expires_at"`
	UsedAt               *time.Time `json:"used_at,omitempty"`
	UsedByInstallationID string     `json:"used_by_installation_id,omitempty"`
	RevokedAt            *time.Time `json:"revoked_at,omitempty"`
	CreatedBy            string     `json:"created_by,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
}

type ActivationCodeCreate struct {
	CustomerID     string
	CodeHash       string
	CodePrefix     string
	Label          string
	Seats          int
	Edition        string
	Term           string
	DurationMonths int
	ExpiresAt      time.Time
	CreatedBy      string
	ActorLabel     string
}

type IssuedLicense struct {
	ID               string          `json:"id"`
	InstallationID   string          `json:"installation_id"`
	KeyID            string          `json:"key_id"`
	FormatVersion    int             `json:"format_version"`
	Seats            int             `json:"seats"`
	Edition          string          `json:"edition"`
	Term             string          `json:"term"`
	IssuedAt         time.Time       `json:"issued_at"`
	ExpiresAt        *time.Time      `json:"expires_at,omitempty"`
	MaintenanceUntil *time.Time      `json:"maintenance_until,omitempty"`
	SignedFile       json.RawMessage `json:"signed_file"`
	RevokedAt        *time.Time      `json:"revoked_at,omitempty"`
	RevokedReason    string          `json:"revoked_reason,omitempty"`
	RevokedBy        string          `json:"revoked_by,omitempty"`
	IssuedBy         string          `json:"issued_by,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

type AuditEntry struct {
	ID         int64           `json:"id"`
	OccurredAt time.Time       `json:"occurred_at"`
	ActorType  string          `json:"actor_type"`
	ActorID    string          `json:"actor_id"`
	ActorLabel string          `json:"actor_label"`
	Action     string          `json:"action"`
	TargetType string          `json:"target_type"`
	TargetID   string          `json:"target_id"`
	Details    json.RawMessage `json:"details"`
}

// ActivationPayload is the canonical signed body sent by an installation to redeem an activation code.
type ActivationPayload struct {
	ActivationCode string `json:"activation_code"`
	InstanceID     string `json:"instance_id"`
	PublicKey      string `json:"public_key"`
	KeyFingerprint string `json:"key_fingerprint"`
	Name           string `json:"name,omitempty"`
	Platform       string `json:"platform,omitempty"`
	Region         string `json:"region,omitempty"`
	ServerVersion  string `json:"server_version,omitempty"`
	Timestamp      string `json:"timestamp"`
}

type ActivationRequest struct {
	ActivationPayload
	Signature string `json:"signature"`
}

// CheckInPayload is the canonical signed body sent periodically by an activated installation.
type CheckInPayload struct {
	InstanceID        string `json:"instance_id"`
	KeyFingerprint    string `json:"key_fingerprint"`
	ServerVersion     string `json:"server_version,omitempty"`
	AgentVersion      string `json:"agent_version,omitempty"`
	DeviceCount       int    `json:"device_count"`
	SeatsUsed         int    `json:"seats_used"`
	LicenseState      string `json:"license_state,omitempty"`
	LastUpdateStatus  string `json:"last_update_status,omitempty"`
	LastUpdateVersion string `json:"last_update_version,omitempty"`
	LastUpdateAt      string `json:"last_update_at,omitempty"`
	Timestamp         string `json:"timestamp"`
	Nonce             string `json:"nonce,omitempty"`
}

type CheckInRequest struct {
	CheckInPayload
	Signature string `json:"signature"`
}

type ReleaseNotice struct {
	Version    string     `json:"version"`
	Channel    string     `json:"channel"`
	ReleasedAt *time.Time `json:"released_at,omitempty"`
	Notes      string     `json:"notes,omitempty"`
}

type CheckInResponse struct {
	KeyID         string          `json:"key_id,omitempty"`
	Signature     string          `json:"signature,omitempty"`
	Status        string          `json:"status"`
	License       json.RawMessage `json:"license,omitempty"`
	Revoked       bool            `json:"revoked"`
	RevokedAt     *time.Time      `json:"revoked_at,omitempty"`
	RevokedReason string          `json:"revoked_reason,omitempty"`
	LatestRelease *ReleaseNotice  `json:"latest_release,omitempty"`
	CheckedInAt   time.Time       `json:"checked_in_at"`
}

func (r CheckInResponse) signingBytes(req CheckInRequest) ([]byte, error) {
	r.Signature = ""
	return json.Marshal(struct {
		Domain   string          `json:"domain"`
		Request  CheckInRequest  `json:"request"`
		Response CheckInResponse `json:"response"`
	}{"cendoryx/check-in-response/v1", req, r})
}

// Verify authenticates the entire response and binds it to the current request.
func (r CheckInResponse) Verify(req CheckInRequest, ring license.KeyRing) error {
	pub, ok := ring.Lookup(r.KeyID)
	if !ok {
		return license.ErrUnknownKeyID
	}
	b, err := r.signingBytes(req)
	if err != nil {
		return err
	}
	return verifyEd25519Sig(pub, b, r.Signature)
}

// OfflineRequestPayload is the signed request file exported from an air-gapped installation.
type OfflineRequestPayload struct {
	InstanceID     string `json:"instance_id"`
	PublicKey      string `json:"public_key"`
	KeyFingerprint string `json:"key_fingerprint"`
	Name           string `json:"name,omitempty"`
	Platform       string `json:"platform,omitempty"`
	Region         string `json:"region,omitempty"`
	ServerVersion  string `json:"server_version,omitempty"`
	Timestamp      string `json:"timestamp"`
}

type OfflineLicenseRequest struct {
	OfflineRequestPayload
	Signature string `json:"signature"`
}

func SignActivationRequest(p ActivationPayload, priv ed25519.PrivateKey) (ActivationRequest, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return ActivationRequest{}, err
	}
	sig := ed25519.Sign(priv, b)
	return ActivationRequest{ActivationPayload: p, Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

func VerifyActivationRequest(req ActivationRequest, now time.Time) (ed25519.PublicKey, error) {
	if strings.TrimSpace(req.ActivationCode) == "" {
		return nil, errors.New("activation_code is required")
	}
	normID := ids.Normalize(req.InstanceID)
	if !ids.IsUUID(normID) {
		return nil, errors.New("instance_id must be a canonical UUID")
	}
	if err := validateInstallationMetadata(req.Name, req.Platform, req.Region, req.ServerVersion); err != nil {
		return nil, err
	}
	pub, err := parseEd25519PublicAndFingerprint(req.PublicKey, req.KeyFingerprint)
	if err != nil {
		return nil, err
	}
	if err := checkTimestamp(req.Timestamp, now, CheckInSkew); err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(req.ActivationPayload)
	if err != nil {
		return nil, err
	}
	if err := verifyEd25519Sig(pub, canonical, req.Signature); err != nil {
		return nil, err
	}
	return pub, nil
}

func SignCheckIn(p CheckInPayload, priv ed25519.PrivateKey) (CheckInRequest, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return CheckInRequest{}, err
	}
	sig := ed25519.Sign(priv, b)
	return CheckInRequest{CheckInPayload: p, Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

func VerifyCheckIn(req CheckInRequest, pubB64 string, now time.Time) error {
	if !ids.IsUUID(ids.Normalize(req.InstanceID)) {
		return errors.New("instance_id must be a canonical UUID")
	}
	if err := checkTimestamp(req.Timestamp, now, CheckInSkew); err != nil {
		return err
	}
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return errors.New("stored installation public key is invalid")
	}
	canonical, err := json.Marshal(req.CheckInPayload)
	if err != nil {
		return err
	}
	return verifyEd25519Sig(ed25519.PublicKey(rawPub), canonical, req.Signature)
}

func SignOfflineRequest(p OfflineRequestPayload, priv ed25519.PrivateKey) (OfflineLicenseRequest, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return OfflineLicenseRequest{}, err
	}
	sig := ed25519.Sign(priv, b)
	return OfflineLicenseRequest{OfflineRequestPayload: p, Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

func VerifyOfflineRequest(req OfflineLicenseRequest, now time.Time) (ed25519.PublicKey, error) {
	if !ids.IsUUID(ids.Normalize(req.InstanceID)) {
		return nil, errors.New("instance_id must be a canonical UUID")
	}
	if err := validateInstallationMetadata(req.Name, req.Platform, req.Region, req.ServerVersion); err != nil {
		return nil, err
	}
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(req.Timestamp))
	if err != nil || ts.After(now.Add(CheckInSkew)) || now.Sub(ts) > OfflineRequestMaxAge {
		return nil, errors.New("offline request timestamp is expired or invalid")
	}
	pub, err := parseEd25519PublicAndFingerprint(req.PublicKey, req.KeyFingerprint)
	if err != nil {
		return nil, err
	}
	canonical, err := json.Marshal(req.OfflineRequestPayload)
	if err != nil {
		return nil, err
	}
	if err := verifyEd25519Sig(pub, canonical, req.Signature); err != nil {
		return nil, err
	}
	return pub, nil
}

func validateInstallationMetadata(name, platform, region, serverVersion string) error {
	if len(name) > 200 {
		return errors.New("name must be <= 200 chars")
	}
	if len(platform) > 64 {
		return errors.New("platform must be <= 64 chars")
	}
	if len(region) > 64 {
		return errors.New("region must be <= 64 chars")
	}
	if len(serverVersion) > 64 {
		return errors.New("server_version must be <= 64 chars")
	}
	return nil
}

func computeAuthoritativeLicenseState(latest *IssuedLicense, now time.Time) string {
	if latest == nil {
		return "unlicensed"
	}
	if latest.RevokedAt != nil {
		return "revoked"
	}
	if latest.Term != "perpetual" && latest.ExpiresAt != nil {
		if now.After(latest.ExpiresAt.Add(LicenseGraceWindow)) {
			return "expired"
		}
		if now.After(*latest.ExpiresAt) {
			return "grace"
		}
	}
	return "valid"
}

func parseEd25519PublicAndFingerprint(pubB64, fp string) (ed25519.PublicKey, error) {
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return nil, errors.New("public_key must be base64 ed25519 (32 bytes)")
	}
	sum := sha256.Sum256(rawPub)
	wantFP := hex.EncodeToString(sum[:])
	if !strings.EqualFold(strings.TrimSpace(fp), wantFP) {
		return nil, errors.New("key_fingerprint does not match public_key")
	}
	return ed25519.PublicKey(rawPub), nil
}

func verifyEd25519Sig(pub ed25519.PublicKey, msg []byte, sigB64 string) error {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrInvalidSignature
	}
	if !ed25519.Verify(pub, msg, sig) {
		return ErrInvalidSignature
	}
	return nil
}

func checkTimestamp(raw string, now time.Time, skew time.Duration) error {
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("%w: invalid timestamp", ErrInvalidSignature)
	}
	diff := now.Sub(ts)
	if diff < 0 {
		diff = -diff
	}
	if diff > skew {
		return fmt.Errorf("%w: timestamp outside allowed skew", ErrInvalidSignature)
	}
	return nil
}

func enrichInstallation(inst Installation, now time.Time) Installation {
	inst.ExpiringSoon = false
	if inst.LatestLicense != nil && inst.LatestLicense.RevokedAt == nil && inst.LatestLicense.ExpiresAt != nil {
		if !inst.LatestLicense.ExpiresAt.After(now.Add(ExpiringSoonWindow)) {
			inst.ExpiringSoon = true
		}
	}
	return inst
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newUUIDString() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

func generateActivationCode() (string, error) {
	var buf [15]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	chars := make([]byte, 15)
	for i, b := range buf {
		chars[i] = codeAlphabet[int(b)%len(codeAlphabet)]
	}
	return fmt.Sprintf("CDX-%s-%s-%s", string(chars[0:5]), string(chars[5:10]), string(chars[10:15])), nil
}

func normalizeActivationCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// UpdateRun records a self-update or rollback attempt in license_update_run (Task 16).
type UpdateRun struct {
	ID             string     `json:"id"`
	Product        string     `json:"product"`
	FromVersion    string     `json:"from_version"`
	ToVersion      string     `json:"to_version"`
	Trigger        string     `json:"trigger"`
	Status         string     `json:"status"`
	BackupPath     string     `json:"backup_path,omitempty"`
	RollbackReason string     `json:"rollback_reason,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	TriggeredBy    string     `json:"triggered_by,omitempty"`
	UpdaterRunID   string     `json:"updater_run_id,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

// InstallationReleasesPayload is signed by an MDM installation when querying or downloading releases.
type InstallationReleasesPayload struct {
	InstanceID     string `json:"instance_id"`
	KeyFingerprint string `json:"key_fingerprint"`
	Product        string `json:"product"`
	CurrentVersion string `json:"current_version,omitempty"`
	Timestamp      string `json:"timestamp"`
}

type SignedInstallationReleasesRequest struct {
	InstallationReleasesPayload
	Signature string `json:"signature"`
}

// AvailableReleaseDTO describes one catalog release along with entitlement eligibility for an installation.
type AvailableReleaseDTO struct {
	ID                 string                 `json:"id"`
	Product            string                 `json:"product"`
	Version            string                 `json:"version"`
	Channel            string                 `json:"channel"`
	MinFromVersion     string                 `json:"min_from_version,omitempty"`
	ReleaseNotes       string                 `json:"release_notes,omitempty"`
	ReleasedAt         time.Time              `json:"released_at"`
	SignerKeyID        string                 `json:"signer_key_id"`
	Yanked             bool                   `json:"yanked,omitempty"`
	Eligible           bool                   `json:"eligible"`
	IneligibleReason   string                 `json:"ineligible_reason,omitempty"`
	AndroidPackage     string                 `json:"android_package,omitempty"`
	AndroidVersionCode int64                  `json:"android_version_code,omitempty"`
	AndroidVersionName string                 `json:"android_version_name,omitempty"`
	Artifacts          []release.ArtifactSpec `json:"artifacts,omitempty"`
}

type InstallationReleasesResponse struct {
	CurrentVersion   string                `json:"current_version"`
	MaintenanceUntil *time.Time            `json:"maintenance_until,omitempty"`
	Term             string                `json:"term,omitempty"`
	Edition          string                `json:"edition,omitempty"`
	Releases         []AvailableReleaseDTO `json:"releases"`
}

func SignInstallationReleasesRequest(p InstallationReleasesPayload, priv ed25519.PrivateKey) (SignedInstallationReleasesRequest, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return SignedInstallationReleasesRequest{}, err
	}
	sig := ed25519.Sign(priv, b)
	return SignedInstallationReleasesRequest{InstallationReleasesPayload: p, Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

func VerifyInstallationReleasesRequest(req SignedInstallationReleasesRequest, pubB64, storedFingerprint string, now time.Time) error {
	normID := ids.Normalize(req.InstanceID)
	if !ids.IsUUID(normID) {
		return errors.New("instance_id must be a canonical UUID")
	}
	if !strings.EqualFold(strings.TrimSpace(req.KeyFingerprint), strings.TrimSpace(storedFingerprint)) {
		return fmt.Errorf("%w: key fingerprint mismatch", ErrInvalidSignature)
	}
	if err := checkTimestamp(req.Timestamp, now, CheckInSkew); err != nil {
		return err
	}
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return errors.New("stored installation public key is invalid")
	}
	canonical, err := json.Marshal(req.InstallationReleasesPayload)
	if err != nil {
		return err
	}
	return verifyEd25519Sig(ed25519.PublicKey(rawPub), canonical, req.Signature)
}

// TrustCapsPayload carries signed MDM authority-key trust capabilities in X-Cendoryx-Trust-Caps.
type TrustCapsPayload struct {
	InstanceID      string   `json:"instance_id"`
	Nonce           string   `json:"nonce,omitempty"`
	Timestamp       string   `json:"timestamp"`
	TrustedKeyIDs   []string `json:"trusted_key_ids"`
	TrustSource     string   `json:"trust_source"`
	OverrideIgnored bool     `json:"override_ignored"`
}

// TrustCapsSpec supplies the MDM's resolved keyring and trust anchor metadata.
type TrustCapsSpec struct {
	Ring            license.KeyRing
	Source          string
	OverrideIgnored bool
}

// VerifiedTrustCaps holds validated, deduplicated trust capability fields persisted by Central.
type VerifiedTrustCaps struct {
	TrustedKeyIDs   []string
	TrustSource     string
	OverrideIgnored bool
}

// ReadinessInstallation describes one active licensed installation evaluated for key activation readiness.
type ReadinessInstallation struct {
	ID            string     `json:"id"`
	CustomerID    string     `json:"customer_id"`
	CustomerName  string     `json:"customer_name,omitempty"`
	Name          string     `json:"name"`
	ServerVersion string     `json:"server_version,omitempty"`
	LicenseState  string     `json:"license_state"`
	TrustSource   string     `json:"trust_source,omitempty"`
	TrustedKeyIDs []string   `json:"trusted_key_ids,omitempty"`
	TrustedKeysAt *time.Time `json:"trusted_keys_at,omitempty"`
	LastCheckinAt *time.Time `json:"last_checkin_at,omitempty"`
	Bucket        string     `json:"bucket"`
	Reason        string     `json:"reason,omitempty"`
}

// ReadinessCounts summarizes installation buckets for two-stage authority key activation.
type ReadinessCounts struct {
	Ready             int `json:"ready"`
	NotTrusted        int `json:"not_trusted"`
	NMinus1OrStale    int `json:"n_minus_1_or_stale"`
	OfflineUnverified int `json:"offline_unverified"`
	TotalEvaluated    int `json:"total_evaluated"`
}

// AuthorityKeyReadiness is returned by GET /v1/authority-keys/{id}/readiness and 409 activation gates.
type AuthorityKeyReadiness struct {
	KeyID            string                  `json:"key_id"`
	State            string                  `json:"state"`
	MinMDMVersion    string                  `json:"min_mdm_version,omitempty"`
	StaleWindowHours int                     `json:"stale_window_hours"`
	EvaluatedAt      time.Time               `json:"evaluated_at"`
	ReadyToActivate  bool                    `json:"ready_to_activate"`
	Counts           ReadinessCounts         `json:"counts"`
	Blockers         []ReadinessInstallation `json:"blockers"`
}

func validTrustKeyID(id string) bool {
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

func normalizeTrustKeyIDs(raw []string) ([]string, error) {
	if len(raw) > 32 {
		return nil, errors.New("trusted_key_ids exceeds 32 entries")
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		id := strings.TrimSpace(item)
		if !validTrustKeyID(id) {
			return nil, fmt.Errorf("invalid trusted key_id %q", item)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// BuildTrustCapsPayload constructs a canonical TrustCapsPayload from a KeyRing and source metadata.
func BuildTrustCapsPayload(instanceID, nonce, timestamp string, spec TrustCapsSpec) TrustCapsPayload {
	idsList := make([]string, 0, len(spec.Ring))
	for k := range spec.Ring {
		idsList = append(idsList, k)
	}
	sort.Strings(idsList)
	src := strings.TrimSpace(spec.Source)
	if src == "" {
		switch {
		case license.HasEmbeddedAuthorityKeys():
			src = "embedded"
		case spec.Ring.Len() > 0:
			src = "override"
		default:
			src = "none"
		}
	}
	return TrustCapsPayload{
		InstanceID:      ids.Normalize(instanceID),
		Nonce:           strings.TrimSpace(nonce),
		Timestamp:       strings.TrimSpace(timestamp),
		TrustedKeyIDs:   idsList,
		TrustSource:     src,
		OverrideIgnored: spec.OverrideIgnored,
	}
}

// SignTrustCapsHeaders encodes and signs canonical trust capabilities for HTTP header transport.
func SignTrustCapsHeaders(p TrustCapsPayload, priv ed25519.PrivateKey) (string, string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", "", errors.New("installation signing key unavailable")
	}
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.Nonce = strings.TrimSpace(p.Nonce)
	p.Timestamp = strings.TrimSpace(p.Timestamp)
	normIDs, err := normalizeTrustKeyIDs(p.TrustedKeyIDs)
	if err != nil {
		return "", "", err
	}
	p.TrustedKeyIDs = normIDs
	raw, err := json.Marshal(p)
	if err != nil {
		return "", "", err
	}
	sig := ed25519.Sign(priv, raw)
	return base64.RawURLEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(sig), nil
}

// VerifyTrustCapsHeaders parses and verifies X-Cendoryx-Trust-Caps and X-Cendoryx-Trust-Caps-Sig.
// When both headers are absent (MDM N-1), it returns (nil, nil).
func VerifyTrustCapsHeaders(rawCapsHdr, sigHdr, pubB64, expectedInstanceID, expectedNonce, expectedTimestamp string) (*VerifiedTrustCaps, error) {
	rawCapsHdr = strings.TrimSpace(rawCapsHdr)
	sigHdr = strings.TrimSpace(sigHdr)
	if rawCapsHdr == "" && sigHdr == "" {
		return nil, nil
	}
	if rawCapsHdr == "" || sigHdr == "" {
		return nil, fmt.Errorf("%w: incomplete trust capability headers", ErrInvalidSignature)
	}
	if len(rawCapsHdr) > 16384 {
		return nil, errors.New("trust capability header exceeds maximum size")
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(rawCapsHdr, "="))
	if err != nil {
		return nil, fmt.Errorf("%w: malformed trust capability encoding", ErrInvalidSignature)
	}
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return nil, errors.New("stored installation public key is invalid")
	}
	if err := verifyEd25519Sig(ed25519.PublicKey(rawPub), rawJSON, sigHdr); err != nil {
		return nil, err
	}
	var caps TrustCapsPayload
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&caps); err != nil {
		return nil, fmt.Errorf("invalid trust capability payload: %w", err)
	}
	if ids.Normalize(caps.InstanceID) != ids.Normalize(expectedInstanceID) ||
		strings.TrimSpace(caps.Nonce) != strings.TrimSpace(expectedNonce) ||
		strings.TrimSpace(caps.Timestamp) != strings.TrimSpace(expectedTimestamp) {
		return nil, fmt.Errorf("%w: trust capability header binding mismatch", ErrInvalidSignature)
	}
	switch caps.TrustSource {
	case "embedded", "override", "none":
	default:
		return nil, errors.New("trust_source must be embedded, override, or none")
	}
	normIDs, err := normalizeTrustKeyIDs(caps.TrustedKeyIDs)
	if err != nil {
		return nil, err
	}
	return &VerifiedTrustCaps{
		TrustedKeyIDs:   normIDs,
		TrustSource:     caps.TrustSource,
		OverrideIgnored: caps.OverrideIgnored,
	}, nil
}
