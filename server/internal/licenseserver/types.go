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

	HeaderTrustCaps      = "X-Cendoryx-Trust-Caps"
	HeaderTrustCapsSig   = "X-Cendoryx-Trust-Caps-Sig"
	HeaderLicenseCaps    = "X-Cendoryx-License-Caps"
	HeaderLicenseCapsSig = "X-Cendoryx-License-Caps-Sig"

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
	ErrTrialHasLicense               = errors.New("trial is only for an installation without a license")
	ErrTrialUsed                     = errors.New("this installation already used its trial")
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
	// Remote task queue errors (Task 8).
	ErrTaskTerminal          = errors.New("task already reached a terminal state")
	ErrTaskInvalidTransition = errors.New("task status transition is not allowed")
	ErrTaskExpired           = errors.New("task has expired")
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
	// Only CompleteSetup honors it, and only together with an empty TOTPSecretSealed;
	// CreateOperator/UpdateOperator never write the deferral.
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
	SupportName       string    `json:"support_name"`
	SupportPhone      string    `json:"support_phone"`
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
	// The provider's help contact shown on the customer's MDM; omitted keeps it.
	SupportName  *string `json:"support_name,omitempty"`
	SupportPhone *string `json:"support_phone,omitempty"`
	Active       *bool   `json:"active,omitempty"`
}

// SupportContact is who a customer calls; part of the releases answer.
type SupportContact struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
}

type Installation struct {
	ID                     string               `json:"id"`
	CustomerID             string               `json:"customer_id"`
	CustomerName           string               `json:"customer_name,omitempty"`
	CustomerActive         bool                 `json:"customer_active"`
	Name                   string               `json:"name"`
	Platform               string               `json:"platform"`
	Region                 string               `json:"region"`
	PublicKey              string               `json:"public_key"`
	KeyFingerprint         string               `json:"key_fingerprint"`
	ServerVersion          string               `json:"server_version"`
	AgentVersion           string               `json:"agent_version"`
	DeviceCount            int                  `json:"device_count"`
	SeatsUsed              int                  `json:"seats_used"`
	LicenseState           string               `json:"license_state"`
	LastCheckinAt          *time.Time           `json:"last_checkin_at,omitempty"`
	LastIP                 string               `json:"last_ip,omitempty"`
	UpdateFailed           bool                 `json:"update_failed,omitempty"` // set in the operator's list
	DuplicateWarning       bool                 `json:"duplicate_warning"`
	DuplicateWarningReason string               `json:"duplicate_warning_reason,omitempty"`
	DuplicateWarningAt     *time.Time           `json:"duplicate_warning_at,omitempty"`
	LastRegistrationAt     *time.Time           `json:"last_registration_at,omitempty"`
	LastRegistrationStatus string               `json:"last_registration_status,omitempty"`
	PinnedVersion          string               `json:"pinned_version,omitempty"`
	LastUpdateStatus       string               `json:"last_update_status,omitempty"`
	LastUpdateVersion      string               `json:"last_update_version,omitempty"`
	LastUpdateAt           *time.Time           `json:"last_update_at,omitempty"`
	TrustedKeyIDs          []string             `json:"trusted_key_ids,omitempty"`
	TrustSource            string               `json:"trust_source,omitempty"`
	TrustedKeysAt          *time.Time           `json:"trusted_keys_at,omitempty"`
	LastHealth             *ReportedHealth      `json:"last_health,omitempty"`
	PreviousSnapshot       InstallationSnapshot `json:"previous_snapshot"`
	CurrentSnapshot        InstallationSnapshot `json:"current_snapshot"`
	ConnectionState        string               `json:"connection_state"`
	LatestLicense          *IssuedLicense       `json:"latest_license,omitempty"`
	// InstalledIssuedAt is the issued_at the MDM last reported as installed (nil: never reported).
	InstalledIssuedAt *time.Time `json:"installed_issued_at,omitempty"`
	// DeliveryState: belum_terbit | terbit_belum_diambil | terpasang | dicabut.
	DeliveryState string `json:"delivery_state"`
	// LastCheckInAt mirrors last_checkin_at under the name the delivery UI uses.
	LastCheckInAt *time.Time `json:"last_check_in_at,omitempty"`
	ExpiringSoon  bool       `json:"expiring_soon"`
	// ADR 0066 v3 set & compatibility bookkeeping.
	SupportsV3           bool                       `json:"supports_v3"`
	LastSequence         int64                      `json:"last_sequence"`
	TrialUsedAt          *time.Time                 `json:"trial_used_at,omitempty"`
	TrialUsed            bool                       `json:"trial_used"`
	MDMInstalledSequence *int64                     `json:"mdm_installed_sequence,omitempty"`
	MDMInstalledSHA256   string                     `json:"mdm_installed_sha256,omitempty"`
	LegacyMDMOnV3        bool                       `json:"legacy_mdm_on_v3"`
	MDMAhead             bool                       `json:"mdm_ahead"`
	SetConflict          bool                       `json:"set_conflict"`
	ConvertedV3At        *time.Time                 `json:"converted_v3_at,omitempty"`
	GraceForfeitedUntil  *time.Time                 `json:"grace_forfeited_until,omitempty"`
	LatestSetFormat      int                        `json:"latest_set_format,omitempty"`
	LatestSetSHA256      string                     `json:"-"`
	Aggregate            *InstallationAggregateView `json:"aggregate,omitempty"`
	CreatedAt            time.Time                  `json:"created_at"`
	UpdatedAt            time.Time                  `json:"updated_at"`
}

// InstallationAggregateView summarizes the installation's effective entitlement at now.
type InstallationAggregateView struct {
	SeatsTotal       int        `json:"seats_total"`
	Edition          string     `json:"edition"`
	State            string     `json:"state"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	MaintenanceUntil *time.Time `json:"maintenance_until,omitempty"`
	DevicesUsed      int        `json:"devices_used"`
	OverCapacity     bool       `json:"over_capacity"`
	WritesBlocked    bool       `json:"writes_blocked"`
	// IssuedAt is the set's issue time; LapsedAt is when the last seat package of a set
	// with no seats left ran out (nil for a cancelled set). Both feed the notifications.
	IssuedAt time.Time  `json:"-"`
	LapsedAt *time.Time `json:"lapsed_at,omitempty"`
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

type RegistrationCode struct {
	ID string `json:"id"`
	// CodePrefix is a display label, never part of the secret: the public record ID is short
	// enough to identify the row, so no characters of the one-time code are ever exposed.
	CodePrefix           string     `json:"code_prefix"`
	CustomerID           string     `json:"customer_id"`
	CustomerName         string     `json:"customer_name,omitempty"`
	CodeHash             string     `json:"-"`
	Label                string     `json:"label"`
	ExpiresAt            time.Time  `json:"expires_at"`
	UsedAt               *time.Time `json:"used_at,omitempty"`
	UsedByInstallationID string     `json:"used_by_installation_id,omitempty"`
	RevokedAt            *time.Time `json:"revoked_at,omitempty"`
	CreatedBy            string     `json:"created_by,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
}

// registrationCodePrefix returns the fixed metadata label shown in listings and audit logs.
func registrationCodePrefix(id string) string {
	return "CDX-REG-" + id[:8]
}

type RegistrationCodeCreate struct {
	CustomerID string
	CodeHash   string
	Label      string
	ExpiresAt  time.Time
	CreatedBy  string
	ActorLabel string
}

// RegistrationPayload is the canonical signed body sent by an installation to redeem a
// one-time registration code. It carries identity proof, never private key material.
type RegistrationPayload struct {
	RegistrationCode string `json:"registration_code"`
	InstanceID       string `json:"instance_id"`
	PublicKey        string `json:"public_key"`
	KeyFingerprint   string `json:"key_fingerprint"`
	Name             string `json:"name,omitempty"`
	Platform         string `json:"platform,omitempty"`
	Region           string `json:"region,omitempty"`
	ServerVersion    string `json:"server_version,omitempty"`
	Timestamp        string `json:"timestamp"`
}

type RegistrationRequest struct {
	RegistrationPayload
	Signature string `json:"signature"`
}

// SignRegistrationRequest signs the canonical payload with the installation's Ed25519 key.
func SignRegistrationRequest(p RegistrationPayload, priv ed25519.PrivateKey) (RegistrationRequest, error) {
	p.RegistrationCode = normalizeRegistrationCode(p.RegistrationCode)
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return RegistrationRequest{}, err
	}
	sig := ed25519.Sign(priv, b)
	return RegistrationRequest{RegistrationPayload: p, Signature: base64.StdEncoding.EncodeToString(sig)}, nil
}

// VerifyRegistrationRequest proves key ownership before a code is redeemed and returns the
// verified public key. Error text stays actionable but never echoes the raw one-time code.
func VerifyRegistrationRequest(req RegistrationRequest, now time.Time) (ed25519.PublicKey, error) {
	if strings.TrimSpace(req.RegistrationCode) == "" {
		return nil, errors.New("registration_code is required")
	}
	if !ids.IsUUID(ids.Normalize(req.InstanceID)) {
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
	canonical, err := json.Marshal(req.RegistrationPayload)
	if err != nil {
		return nil, err
	}
	if err := verifyEd25519Sig(pub, canonical, req.Signature); err != nil {
		return nil, err
	}
	return pub, nil
}

// TaskAction* is the closed set of official remote actions. Nothing outside this list may be
// proposed: there is no shell, arbitrary command, or download-from-URL action by design.
const (
	TaskActionRefreshStatus   = "refresh_status"
	TaskActionSyncLicense     = "sync_license"
	TaskActionBackupLocal     = "backup_local"
	TaskActionUpgradeOfficial = "upgrade_official"
)

const (
	TaskStatusPendingDelivery        = "pending_delivery"
	TaskStatusDelivered              = "delivered"
	TaskStatusPendingCustomerApprove = "pending_customer_approval"
	TaskStatusApproved               = "approved"
	TaskStatusExecuting              = "executing"
	TaskStatusSucceeded              = "succeeded"
	TaskStatusFailed                 = "failed"
	TaskStatusRejected               = "rejected"
	TaskStatusExpired                = "expired"
	TaskStatusCancelled              = "cancelled"
	TaskStatusManualCheckRequired    = "manual_check_required"
	TaskStatusManualRecoveryRequired = "manual_recovery_required"
)

// TaskActionAllowed reports whether action is one of the four official actions.
func TaskActionAllowed(action string) bool {
	switch action {
	case TaskActionRefreshStatus, TaskActionSyncLicense, TaskActionBackupLocal, TaskActionUpgradeOfficial:
		return true
	}
	return false
}

// TaskActionMutates reports whether the action changes installation state (and therefore needs
// the customer admin's approval). refresh_status only reads.
func TaskActionMutates(action string) bool {
	return action == TaskActionSyncLicense || action == TaskActionBackupLocal || action == TaskActionUpgradeOfficial
}

// taskStatusTerminal reports whether a task can no longer change state.
func taskStatusTerminal(status string) bool {
	switch status {
	case TaskStatusSucceeded, TaskStatusFailed, TaskStatusRejected, TaskStatusExpired,
		TaskStatusCancelled, TaskStatusManualCheckRequired, TaskStatusManualRecoveryRequired:
		return true
	}
	return false
}

// TaskSyncLicenseParams is the closed parameter set for a sync_license task.
type TaskSyncLicenseParams struct {
	Seats   int    `json:"seats"`
	Edition string `json:"edition"`
	Term    string `json:"term"`
	Months  int    `json:"months"`
}

// RemoteTask is one operator proposal in the customer-scoped queue.
type RemoteTask struct {
	ID               string          `json:"id"`
	InstallationID   string          `json:"installation_id"`
	CustomerID       string          `json:"customer_id"`
	ActionType       string          `json:"action_type"`
	Params           json.RawMessage `json:"params"`
	RequiresApproval bool            `json:"requires_approval"`
	Status           string          `json:"status"`
	ProposedBy       string          `json:"proposed_by,omitempty"`
	ProposedByLabel  string          `json:"proposed_by_label,omitempty"`
	ProposedAt       time.Time       `json:"proposed_at"`
	ExpiresAt        time.Time       `json:"expires_at"`
	DeliveredAt      *time.Time      `json:"delivered_at,omitempty"`
	WindowStart      *time.Time      `json:"window_start,omitempty"`
	WindowEnd        *time.Time      `json:"window_end,omitempty"`
	DecidedByLabel   string          `json:"decided_by_label,omitempty"`
	DecidedAt        *time.Time      `json:"decided_at,omitempty"`
	StartedAt        *time.Time      `json:"started_at,omitempty"`
	FinishedAt       *time.Time      `json:"finished_at,omitempty"`
	ResultSummary    string          `json:"result_summary,omitempty"`
	ResultMeta       json.RawMessage `json:"result_meta,omitempty"`
	ErrorMessage     string          `json:"error_message,omitempty"`
	// LicenseID is server-internal bookkeeping: the license issued for this task, if any.
	// It is never accepted from an installation report and never serialized to clients.
	LicenseID string `json:"-"`
}

// TaskPollPayload is the canonical signed body an installation sends to poll its queue.
type TaskPollPayload struct {
	InstanceID     string `json:"instance_id"`
	KeyFingerprint string `json:"key_fingerprint"`
	Timestamp      string `json:"timestamp"`
	Nonce          string `json:"nonce,omitempty"`
}

type TaskPollRequest struct {
	TaskPollPayload
	Signature string `json:"signature"`
}

func SignTaskPoll(p TaskPollPayload, priv ed25519.PrivateKey) (TaskPollRequest, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return TaskPollRequest{}, err
	}
	return TaskPollRequest{TaskPollPayload: p, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))}, nil
}

// VerifyTaskPoll proves key ownership and freshness for a poll request.
func VerifyTaskPoll(req TaskPollRequest, pubB64 string, now time.Time) error {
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
	canonical, err := json.Marshal(req.TaskPollPayload)
	if err != nil {
		return err
	}
	return verifyEd25519Sig(ed25519.PublicKey(rawPub), canonical, req.Signature)
}

// TaskPollResponse is the authority-signed answer to a poll, bound to the exact request.
type TaskPollResponse struct {
	KeyID     string          `json:"key_id,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Tasks     []RemoteTask    `json:"tasks"`
	License   json.RawMessage `json:"license,omitempty"`
	PolledAt  time.Time       `json:"polled_at"`
}

func (r TaskPollResponse) signingBytes(req TaskPollRequest) ([]byte, error) {
	r.Signature = ""
	return json.Marshal(struct {
		Domain   string           `json:"domain"`
		Request  TaskPollRequest  `json:"request"`
		Response TaskPollResponse `json:"response"`
	}{"cendoryx/task-poll-response/v1", req, r})
}

func (r TaskPollResponse) Verify(req TaskPollRequest, ring license.KeyRing) error {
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

// TaskReportPayload is the canonical signed body an installation sends to report task status.
type TaskReportPayload struct {
	InstanceID     string          `json:"instance_id"`
	KeyFingerprint string          `json:"key_fingerprint"`
	TaskID         string          `json:"task_id"`
	Status         string          `json:"status"`
	Summary        string          `json:"summary,omitempty"`
	Meta           json.RawMessage `json:"meta,omitempty"`
	Error          string          `json:"error,omitempty"`
	Timestamp      string          `json:"timestamp"`
}

type TaskReportRequest struct {
	TaskReportPayload
	Signature string `json:"signature"`
}

func SignTaskReport(p TaskReportPayload, priv ed25519.PrivateKey) (TaskReportRequest, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.TaskID = ids.Normalize(p.TaskID)
	p.KeyFingerprint = strings.ToLower(strings.TrimSpace(p.KeyFingerprint))
	b, err := json.Marshal(p)
	if err != nil {
		return TaskReportRequest{}, err
	}
	return TaskReportRequest{TaskReportPayload: p, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(priv, b))}, nil
}

// VerifyTaskReport proves key ownership and freshness for a report request.
func VerifyTaskReport(req TaskReportRequest, pubB64 string, now time.Time) error {
	if !ids.IsUUID(ids.Normalize(req.InstanceID)) || !ids.IsUUID(ids.Normalize(req.TaskID)) {
		return errors.New("instance_id and task_id must be canonical UUIDs")
	}
	if err := checkTimestamp(req.Timestamp, now, CheckInSkew); err != nil {
		return err
	}
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return errors.New("stored installation public key is invalid")
	}
	canonical, err := json.Marshal(req.TaskReportPayload)
	if err != nil {
		return err
	}
	return verifyEd25519Sig(ed25519.PublicKey(rawPub), canonical, req.Signature)
}

// TaskReportResponse is the authority-signed acknowledgement, optionally carrying a freshly
// issued license so the MDM can verify it against the same ring before applying it.
type TaskReportResponse struct {
	KeyID      string          `json:"key_id,omitempty"`
	Signature  string          `json:"signature,omitempty"`
	Task       RemoteTask      `json:"task"`
	License    json.RawMessage `json:"license,omitempty"`
	ReportedAt time.Time       `json:"reported_at"`
}

func (r TaskReportResponse) signingBytes(req TaskReportRequest) ([]byte, error) {
	r.Signature = ""
	return json.Marshal(struct {
		Domain   string             `json:"domain"`
		Request  TaskReportRequest  `json:"request"`
		Response TaskReportResponse `json:"response"`
	}{"cendoryx/task-report-response/v1", req, r})
}

func (r TaskReportResponse) Verify(req TaskReportRequest, ring license.KeyRing) error {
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

// RegistrationResponse is the authority's signed acknowledgement of a registration. It binds
// the request, the persisted installation, and the public trust fingerprint so the MDM can
// prove it reached the authority it already trusts (domain cendoryx/registration-response/v1).
type RegistrationResponse struct {
	Status               string       `json:"status"`
	KeyID                string       `json:"key_id,omitempty"`
	AuthorityFingerprint string       `json:"authority_fingerprint"`
	Installation         Installation `json:"installation"`
	RegisteredAt         time.Time    `json:"registered_at"`
	Signature            string       `json:"signature,omitempty"`
}

func (r RegistrationResponse) signingBytes(req RegistrationRequest) ([]byte, error) {
	r.Signature = ""
	return json.Marshal(struct {
		Domain   string               `json:"domain"`
		Request  RegistrationRequest  `json:"request"`
		Response RegistrationResponse `json:"response"`
	}{"cendoryx/registration-response/v1", req, r})
}

// Verify authenticates the response and binds it to the exact registration request.
func (r RegistrationResponse) Verify(req RegistrationRequest, ring license.KeyRing) error {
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
	SignedFile       json.RawMessage `json:"signed_file,omitempty"`
	RevokedAt        *time.Time      `json:"revoked_at,omitempty"`
	RevokedReason    string          `json:"revoked_reason,omitempty"`
	RevokedBy        string          `json:"revoked_by,omitempty"`
	IssuedBy         string          `json:"issued_by,omitempty"`
	// Kind is a marker stored beside (never inside) the signed payload: "" regular, "trial".
	Kind      string    `json:"kind,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

const LicenseKindTrial = "trial"

// LicenseView is the history/detail shape of one issued license. Status: aktif | digantikan |
// kedaluwarsa | dicabut. The signed file is only attached by the detail endpoint.
type LicenseView struct {
	IssuedLicense
	Status string `json:"status"`
}

// licenseStatus: revoked wins; a non-latest license is superseded; the latest one is active
// until its term (plus the grace window the MDM honours) has passed.
func licenseStatus(l IssuedLicense, isLatest bool, now time.Time) string {
	switch {
	case l.RevokedAt != nil:
		return "dicabut"
	case !isLatest:
		return "digantikan"
	case computeAuthoritativeLicenseState(&l, now) == "expired":
		return "kedaluwarsa"
	default:
		return "aktif"
	}
}

func licenseViews(list []IssuedLicense, now time.Time, withFile bool) []LicenseView {
	out := make([]LicenseView, 0, len(list))
	for i, l := range list { // list is newest first
		if !withFile {
			l.SignedFile = nil
		}
		out = append(out, LicenseView{IssuedLicense: l, Status: licenseStatus(l, i == 0, now)})
	}
	return out
}

// GlobalLicenseFilter filters and paginates GET /v1/licenses.
type GlobalLicenseFilter struct {
	Status        string
	DeliveryState string
	CustomerID    string
	Expiring      string
	Query         string
	Limit         int
	Offset        int
}

// GlobalLicenseView is one row returned by GET /v1/licenses (never includes signed_file).
type GlobalLicenseView struct {
	LicenseView
	CustomerID       string     `json:"customer_id"`
	CustomerName     string     `json:"customer_name"`
	InstallationName string     `json:"installation_name"`
	DeliveryState    string     `json:"delivery_state"`
	ActionKind       string     `json:"action_kind"`
	IssuedByLabel    string     `json:"issued_by_label,omitempty"`
	LastCheckInAt    *time.Time `json:"last_check_in_at,omitempty"`
}

// GlobalLicenseSummary summarizes all issued licenses across customers.
type GlobalLicenseSummary struct {
	Total       int `json:"total"`
	Aktif       int `json:"aktif"`
	Terpasang   int `json:"terpasang"`
	Pending     int `json:"terbit_belum_diambil"`
	Dicabut     int `json:"dicabut"`
	Digantikan  int `json:"digantikan"`
	Kedaluwarsa int `json:"kedaluwarsa"`
}

// GlobalLicensesPage is the paginated response of GET /v1/licenses.
type GlobalLicensesPage struct {
	Licenses []GlobalLicenseView  `json:"licenses"`
	Total    int                  `json:"total"`
	Limit    int                  `json:"limit"`
	Offset   int                  `json:"offset"`
	Summary  GlobalLicenseSummary `json:"summary"`
}

func licenseCode(id string) string {
	clean := strings.ReplaceAll(strings.TrimSpace(id), "-", "")
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "LIC-" + strings.ToUpper(clean)
}

func deriveActionKind(cur IssuedLicense, prevSeats *int, prevEdition string) string {
	if cur.Kind == LicenseKindTrial {
		return LicenseKindTrial
	}
	if prevSeats == nil {
		return "baru"
	}
	if prevEdition != "" && cur.Edition != prevEdition {
		return "ubah_edisi"
	}
	if cur.Seats > *prevSeats {
		return "tambah_seat"
	}
	return "perpanjang"
}

// packageActionKind names what a v3 package row in the global license list added.
func packageActionKind(kind string) string {
	switch kind {
	case license.PackageKindSeats:
		return "tambah_seat"
	case license.PackageKindEdition:
		return "tambah_edisi"
	case license.PackageKindTrial:
		return LicenseKindTrial
	default:
		return "baru"
	}
}

func licenseDeliveryState(l IssuedLicense, status string, installedIssuedAt *time.Time) string {
	switch status {
	case "dicabut":
		return "dicabut"
	case "kedaluwarsa":
		return "kedaluwarsa"
	case "digantikan":
		return "digantikan"
	}
	if installedIssuedAt != nil && !l.IssuedAt.After(*installedIssuedAt) {
		return "terpasang"
	}
	return "terbit_belum_diambil"
}

func matchesGlobalLicenseFilter(v GlobalLicenseView, f GlobalLicenseFilter, now time.Time) bool {
	if f.CustomerID != "" && !strings.EqualFold(v.CustomerID, f.CustomerID) {
		return false
	}
	if f.Status != "" {
		switch f.Status {
		case "terpasang", "terbit_belum_diambil":
			if v.DeliveryState != f.Status {
				return false
			}
		default:
			if v.Status != f.Status {
				return false
			}
		}
	}
	if f.DeliveryState != "" && v.DeliveryState != f.DeliveryState {
		return false
	}
	switch f.Expiring {
	case "30d":
		if v.RevokedAt != nil || v.Status != "aktif" || v.Term == "perpetual" || v.ExpiresAt == nil {
			return false
		}
		if v.ExpiresAt.Before(now) || v.ExpiresAt.After(now.Add(ExpiringSoonWindow)) {
			return false
		}
	case "expired":
		if v.Status != "kedaluwarsa" {
			return false
		}
	case "perpetual":
		if v.Term != "perpetual" {
			return false
		}
	}
	if f.Query != "" {
		q := strings.ToLower(strings.TrimSpace(f.Query))
		haystack := strings.ToLower(strings.Join([]string{
			licenseCode(v.ID),
			v.ID,
			v.CustomerName,
			v.InstallationName,
			v.InstallationID,
			v.Edition,
			v.RevokedReason,
		}, " "))
		if !strings.Contains(haystack, q) {
			return false
		}
	}
	return true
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
	InstanceID        string          `json:"instance_id"`
	KeyFingerprint    string          `json:"key_fingerprint"`
	ServerVersion     string          `json:"server_version,omitempty"`
	AgentVersion      string          `json:"agent_version,omitempty"`
	DeviceCount       int             `json:"device_count"`
	SeatsUsed         int             `json:"seats_used"`
	LicenseState      string          `json:"license_state,omitempty"`
	LastUpdateStatus  string          `json:"last_update_status,omitempty"`
	LastUpdateVersion string          `json:"last_update_version,omitempty"`
	LastUpdateAt      string          `json:"last_update_at,omitempty"`
	Health            *ReportedHealth `json:"health,omitempty"`
	// InstalledIssuedAt is the issued_at (RFC3339) of the license the MDM currently has
	// installed. Optional: legacy MDMs omit it. It is covered by the request signature.
	InstalledIssuedAt string `json:"installed_issued_at,omitempty"`
	Timestamp         string `json:"timestamp"`
	Nonce             string `json:"nonce,omitempty"`
}

// ReportedHealth is the closed, metadata-only health allowlist an installation may report.
// It deliberately has no device, user, credential, backup-content, raw-error, or backup-file
// name fields: a backup file name can itself be sensitive, so the console only learns the
// backup status, size, checksum, and time.
type ReportedHealth struct {
	DatabaseOK         bool   `json:"database_ok"`
	DiskFreeBytes      int64  `json:"disk_free_bytes"`
	CertificatesOK     bool   `json:"certificates_ok"`
	UpdaterReachable   bool   `json:"updater_reachable"`
	LastBackupStatus   string `json:"last_backup_status,omitempty"`
	LastBackupSizeByte int64  `json:"last_backup_size_bytes"`
	LastBackupSHA256   string `json:"last_backup_sha256,omitempty"`
	LastBackupAt       string `json:"last_backup_at,omitempty"`
}

// InstallationSnapshot is the comparable subset of installation state used to show "what
// changed since the last check-in" without storing any payload beyond the allowlist.
type InstallationSnapshot struct {
	ServerVersion       string   `json:"server_version,omitempty"`
	AgentVersion        string   `json:"agent_version,omitempty"`
	DeviceCount         int      `json:"device_count"`
	SeatsUsed           int      `json:"seats_used"`
	LicenseState        string   `json:"license_state,omitempty"`
	LastUpdateStatus    string   `json:"last_update_status,omitempty"`
	LastUpdateVersion   string   `json:"last_update_version,omitempty"`
	DatabaseOK          bool     `json:"database_ok"`
	DiskFreeBytes       int64    `json:"disk_free_bytes"`
	CertificatesOK      bool     `json:"certificates_ok"`
	UpdaterReachable    bool     `json:"updater_reachable"`
	LastBackupStatus    string   `json:"last_backup_status,omitempty"`
	LastBackupSizeBytes int64    `json:"last_backup_size_bytes"`
	LastBackupSHA256    string   `json:"last_backup_sha256,omitempty"`
	LastBackupAt        string   `json:"last_backup_at,omitempty"`
	TrustedKeyIDs       []string `json:"trusted_key_ids,omitempty"`
	TrustSource         string   `json:"trust_source,omitempty"`
}

// InstallationActivity is one append-only row of the customer-scoped activity trail.
type InstallationActivity struct {
	ID             int64           `json:"id"`
	InstallationID string          `json:"installation_id"`
	CustomerID     string          `json:"customer_id"`
	OccurredAt     time.Time       `json:"occurred_at"`
	Kind           string          `json:"kind"`
	Summary        string          `json:"summary"`
	OldState       json.RawMessage `json:"old_state"`
	NewState       json.RawMessage `json:"new_state"`
	TaskID         string          `json:"task_id,omitempty"`
}

func (h *ReportedHealth) Validate() error {
	if h == nil {
		return nil
	}
	if h.DiskFreeBytes < 0 {
		return errors.New("health.disk_free_bytes must be >= 0")
	}
	if h.LastBackupSizeByte < 0 {
		return errors.New("health.last_backup_size_bytes must be >= 0")
	}
	switch strings.TrimSpace(h.LastBackupStatus) {
	case "", "running", "succeeded", "failed":
	default:
		return errors.New("health.last_backup_status must be empty, running, succeeded, or failed")
	}
	if sha := strings.TrimSpace(h.LastBackupSHA256); sha != "" {
		if len(sha) != 64 || !isLowerHex(strings.ToLower(sha)) {
			return errors.New("health.last_backup_sha256 must be empty or 64 hex chars")
		}
	}
	if at := strings.TrimSpace(h.LastBackupAt); at != "" {
		if _, err := time.Parse(time.RFC3339, at); err != nil {
			return errors.New("health.last_backup_at must be RFC3339")
		}
	}
	if h.LastBackupStatus == "" && (h.LastBackupSizeByte != 0 || strings.TrimSpace(h.LastBackupSHA256) != "" || strings.TrimSpace(h.LastBackupAt) != "") {
		return errors.New("health.last_backup_* fields require last_backup_status")
	}
	return nil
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
	KeyID           string          `json:"key_id,omitempty"`
	Signature       string          `json:"signature,omitempty"`
	Status          string          `json:"status"`
	License         json.RawMessage `json:"license,omitempty"`
	LicenseSequence *int64          `json:"license_sequence,omitempty"`
	LicenseSHA256   string          `json:"license_sha256,omitempty"`
	Revoked         bool            `json:"revoked"`
	RevokedAt       *time.Time      `json:"revoked_at,omitempty"`
	RevokedReason   string          `json:"revoked_reason,omitempty"`
	LatestRelease   *ReleaseNotice  `json:"latest_release,omitempty"`
	CheckedInAt     time.Time       `json:"checked_in_at"`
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

// computeAuthoritativeSetState evaluates a v3 license set without grace (ADR 0066 §3.5/§5).
func computeAuthoritativeSetState(set license.Set, now time.Time) string {
	if license.AggregateSet(set, now).State == license.StateValid {
		return "valid"
	}
	return "expired"
}

// revokedLicenseActive reports whether the installation's latest license is revoked
// and no later artifact superseded the revocation. It is derived from the stored
// artifacts, not from license_installation.license_state, which a check-in can
// recompute: releases up to 0.4.0 answered a revoke on a v3 server with a "revoke" set
// (kept here for stored data), while a rekey (which also revokes the old license) issues
// its own set, and a new issue supersedes the "revoke" set with a later one.
func revokedLicenseActive(latestLic *IssuedLicense, latestSet *LicenseSetRecord) bool {
	if latestLic == nil || latestLic.RevokedAt == nil {
		return false
	}
	if latestSet == nil || latestSet.FormatVersion < license.SetFormatVersion {
		return true
	}
	return latestSet.Reason == "revoke"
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

// deliveryState says whether the newest issued license reached the MDM. Delivery is pull-only:
// the MDM fetches it on check-in and reports the issued_at it installed.
func deliveryState(inst Installation) string {
	l := inst.LatestLicense
	switch {
	case l == nil:
		return "belum_terbit"
	case l.RevokedAt != nil:
		return "dicabut"
	case inst.InstalledIssuedAt != nil && !l.IssuedAt.After(*inst.InstalledIssuedAt):
		return "terpasang"
	default:
		return "terbit_belum_diambil"
	}
}

func parseInstalledIssuedAt(raw string) *time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

func enrichInstallation(inst Installation, now time.Time) Installation {
	inst.TrialUsed = inst.TrialUsedAt != nil
	inst.LastCheckInAt = inst.LastCheckinAt
	inst.ExpiringSoon = false
	if inst.LatestSetFormat >= license.SetFormatVersion {
		inst.MDMAhead = inst.MDMInstalledSequence != nil && *inst.MDMInstalledSequence > inst.LastSequence
		inst.SetConflict = inst.MDMInstalledSequence != nil &&
			*inst.MDMInstalledSequence == inst.LastSequence &&
			inst.MDMInstalledSHA256 != "" &&
			inst.LatestSetSHA256 != "" &&
			!strings.EqualFold(inst.MDMInstalledSHA256, inst.LatestSetSHA256)
		if inst.MDMInstalledSequence != nil && *inst.MDMInstalledSequence >= inst.LastSequence {
			inst.DeliveryState = "terpasang"
		} else {
			inst.DeliveryState = "terbit_belum_diambil"
		}
		if inst.Aggregate != nil {
			inst.LicenseState = inst.Aggregate.State
			if inst.Aggregate.State == "valid" && inst.Aggregate.ExpiresAt != nil && !inst.Aggregate.ExpiresAt.After(now.Add(ExpiringSoonWindow)) {
				inst.ExpiringSoon = true
			}
		}
	} else {
		inst.DeliveryState = deliveryState(inst)
		if inst.LatestLicense != nil && inst.LatestLicense.RevokedAt == nil && inst.LatestLicense.ExpiresAt != nil {
			if !inst.LatestLicense.ExpiresAt.After(now.Add(ExpiringSoonWindow)) {
				inst.ExpiringSoon = true
			}
		}
		if inst.Aggregate == nil && inst.LatestLicense != nil {
			inst.Aggregate = ComputeInstallationAggregate(inst, nil, now)
		}
	}
	// Disconnection is not death: a silent installation is labeled "disconnected" so an
	// operator never reads it as a dead server.
	switch {
	case inst.LastCheckinAt == nil:
		inst.ConnectionState = "never_connected"
	case now.Sub(*inst.LastCheckinAt) > 26*time.Hour:
		inst.ConnectionState = "disconnected"
	default:
		inst.ConnectionState = "connected"
	}
	return inst
}

// snapshotIsZero reports whether no snapshot has been stored yet (all allowlisted fields
// at their zero values).
func snapshotIsZero(s InstallationSnapshot) bool {
	zero, _ := json.Marshal(InstallationSnapshot{})
	raw, _ := json.Marshal(s)
	return bytes.Equal(raw, zero)
}

// snapshotsEqual compares the allowlisted fields, treating nil and empty key lists alike.
func snapshotsEqual(a, b InstallationSnapshot) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ab, bb)
}

// nullableJSON passes nil through as SQL NULL so COALESCE keeps the stored column, and a
// value as its jsonb literal otherwise.
func nullableJSON(raw []byte) *string {
	if len(raw) == 0 {
		return nil
	}
	s := string(raw)
	return &s
}

// jsonOrEmptyObject returns a valid jsonb literal, defaulting absent state to "{}".
func jsonOrEmptyObject(raw []byte) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

// checkInSnapshot builds the new state for a check-in that carries a health report.
func checkInSnapshot(payload CheckInPayload, caps *VerifiedTrustCaps) InstallationSnapshot {
	snap := InstallationSnapshot{
		ServerVersion:     strings.TrimSpace(payload.ServerVersion),
		AgentVersion:      strings.TrimSpace(payload.AgentVersion),
		DeviceCount:       payload.DeviceCount,
		SeatsUsed:         payload.SeatsUsed,
		LastUpdateStatus:  strings.TrimSpace(payload.LastUpdateStatus),
		LastUpdateVersion: strings.TrimSpace(payload.LastUpdateVersion),
	}
	if payload.Health != nil {
		snap.DatabaseOK = payload.Health.DatabaseOK
		snap.DiskFreeBytes = payload.Health.DiskFreeBytes
		snap.CertificatesOK = payload.Health.CertificatesOK
		snap.UpdaterReachable = payload.Health.UpdaterReachable
		snap.LastBackupStatus = strings.TrimSpace(payload.Health.LastBackupStatus)
		snap.LastBackupSizeBytes = payload.Health.LastBackupSizeByte
		snap.LastBackupSHA256 = strings.TrimSpace(payload.Health.LastBackupSHA256)
		snap.LastBackupAt = strings.TrimSpace(payload.Health.LastBackupAt)
	}
	if caps != nil {
		snap.TrustedKeyIDs = append([]string(nil), caps.TrustedKeyIDs...)
		snap.TrustSource = caps.TrustSource
	}
	return snap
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

// normalizeRegistrationCode canonicalizes a one-time registration code before hashing.
func normalizeRegistrationCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// generateRegistrationCode returns a one-time code in the CDX-REG-XXXXX-XXXXX shape using
// the same unambiguous alphabet as activation codes (10 bytes -> ~49 bits of entropy).
func generateRegistrationCode() (string, error) {
	var buf [10]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	chars := make([]byte, len(buf))
	for i, b := range buf {
		chars[i] = codeAlphabet[int(b)%len(codeAlphabet)]
	}
	return fmt.Sprintf("CDX-REG-%s-%s", string(chars[0:5]), string(chars[5:10])), nil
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
	Support          *SupportContact       `json:"support,omitempty"`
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
	return verifyInstallationSignature(req.InstanceID, req.KeyFingerprint, req.Timestamp, req.InstallationReleasesPayload, req.Signature, pubB64, storedFingerprint, now)
}

// verifyInstallationSignature checks a payload an installation signed with its registered key.
func verifyInstallationSignature(instanceID, fingerprint, timestamp string, payload any, signature, pubB64, storedFingerprint string, now time.Time) error {
	normID := ids.Normalize(instanceID)
	if !ids.IsUUID(normID) {
		return errors.New("instance_id must be a canonical UUID")
	}
	if !strings.EqualFold(strings.TrimSpace(fingerprint), strings.TrimSpace(storedFingerprint)) {
		return fmt.Errorf("%w: key fingerprint mismatch", ErrInvalidSignature)
	}
	if err := checkTimestamp(timestamp, now, CheckInSkew); err != nil {
		return err
	}
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return errors.New("stored installation public key is invalid")
	}
	canonical, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return verifyEd25519Sig(ed25519.PublicKey(rawPub), canonical, signature)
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

// LicenseCapsPayload carries signed MDM license format capabilities in X-Cendoryx-License-Caps (ADR 0066 §3.6).
type LicenseCapsPayload struct {
	InstanceID        string `json:"instance_id"`
	Nonce             string `json:"nonce,omitempty"`
	Timestamp         string `json:"timestamp"`
	LicenseFormats    []int  `json:"license_formats"`
	InstalledSequence int64  `json:"installed_sequence"`
	InstalledSHA256   string `json:"installed_sha256,omitempty"`
}

// LicenseCapsSpec configures license capability headers for check-in requests.
type LicenseCapsSpec struct {
	Formats           []int
	InstalledSequence int64
	InstalledSHA256   string
}

// VerifiedLicenseCaps holds validated license format capabilities reported by an MDM check-in.
type VerifiedLicenseCaps struct {
	LicenseFormats    []int
	SupportsV3        bool
	InstalledSequence int64
	InstalledSHA256   string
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

func signCapsJSON(v any, priv ed25519.PrivateKey) (string, string, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return "", "", errors.New("installation signing key unavailable")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return "", "", err
	}
	sig := ed25519.Sign(priv, raw)
	return base64.RawURLEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(sig), nil
}

func decodeAndVerifyCapsHeader(rawCapsHdr, sigHdr, pubB64, kind string, dst any) (bool, error) {
	rawCapsHdr = strings.TrimSpace(rawCapsHdr)
	sigHdr = strings.TrimSpace(sigHdr)
	if rawCapsHdr == "" && sigHdr == "" {
		return false, nil
	}
	if rawCapsHdr == "" || sigHdr == "" {
		return false, fmt.Errorf("%w: incomplete %s capability headers", ErrInvalidSignature, kind)
	}
	if len(rawCapsHdr) > 16384 {
		return false, fmt.Errorf("%s capability header exceeds maximum size", kind)
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(rawCapsHdr, "="))
	if err != nil {
		return false, fmt.Errorf("%w: malformed %s capability encoding", ErrInvalidSignature, kind)
	}
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return false, errors.New("stored installation public key is invalid")
	}
	if err := verifyEd25519Sig(ed25519.PublicKey(rawPub), rawJSON, sigHdr); err != nil {
		return false, err
	}
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return false, fmt.Errorf("invalid %s capability payload: %w", kind, err)
	}
	return true, nil
}

// SignTrustCapsHeaders encodes and signs canonical trust capabilities for HTTP header transport.
func SignTrustCapsHeaders(p TrustCapsPayload, priv ed25519.PrivateKey) (string, string, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.Nonce = strings.TrimSpace(p.Nonce)
	p.Timestamp = strings.TrimSpace(p.Timestamp)
	normIDs, err := normalizeTrustKeyIDs(p.TrustedKeyIDs)
	if err != nil {
		return "", "", err
	}
	p.TrustedKeyIDs = normIDs
	return signCapsJSON(p, priv)
}

// VerifyTrustCapsHeaders parses and verifies X-Cendoryx-Trust-Caps and X-Cendoryx-Trust-Caps-Sig.
// When both headers are absent (MDM N-1), it returns (nil, nil).
func VerifyTrustCapsHeaders(rawCapsHdr, sigHdr, pubB64, expectedInstanceID, expectedNonce, expectedTimestamp string) (*VerifiedTrustCaps, error) {
	var caps TrustCapsPayload
	present, err := decodeAndVerifyCapsHeader(rawCapsHdr, sigHdr, pubB64, "trust", &caps)
	if err != nil || !present {
		return nil, err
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

// SignLicenseCapsHeaders encodes and signs canonical license format capabilities for HTTP header transport.
func SignLicenseCapsHeaders(p LicenseCapsPayload, priv ed25519.PrivateKey) (string, string, error) {
	p.InstanceID = ids.Normalize(p.InstanceID)
	p.Nonce = strings.TrimSpace(p.Nonce)
	p.Timestamp = strings.TrimSpace(p.Timestamp)
	p.InstalledSHA256 = strings.ToLower(strings.TrimSpace(p.InstalledSHA256))
	if len(p.LicenseFormats) == 0 {
		p.LicenseFormats = []int{license.SetFormatVersion}
	}
	return signCapsJSON(p, priv)
}

// VerifyLicenseCapsHeaders parses and verifies X-Cendoryx-License-Caps and X-Cendoryx-License-Caps-Sig.
// When both headers are absent (legacy MDM < 0.3.0), it returns (nil, nil).
func VerifyLicenseCapsHeaders(rawCapsHdr, sigHdr, pubB64, expectedInstanceID, expectedNonce, expectedTimestamp string) (*VerifiedLicenseCaps, error) {
	var caps LicenseCapsPayload
	present, err := decodeAndVerifyCapsHeader(rawCapsHdr, sigHdr, pubB64, "license", &caps)
	if err != nil || !present {
		return nil, err
	}
	if ids.Normalize(caps.InstanceID) != ids.Normalize(expectedInstanceID) ||
		strings.TrimSpace(caps.Nonce) != strings.TrimSpace(expectedNonce) ||
		strings.TrimSpace(caps.Timestamp) != strings.TrimSpace(expectedTimestamp) {
		return nil, fmt.Errorf("%w: license capability header binding mismatch", ErrInvalidSignature)
	}
	if caps.InstalledSequence < 0 {
		return nil, errors.New("installed_sequence must be >= 0")
	}
	sha := strings.ToLower(strings.TrimSpace(caps.InstalledSHA256))
	if sha != "" && (len(sha) != 64 || !isHex64String(sha)) {
		return nil, errors.New("installed_sha256 must be empty or 64 hex chars")
	}
	if len(caps.LicenseFormats) == 0 || len(caps.LicenseFormats) > 16 {
		return nil, errors.New("license_formats must have 1..16 entries")
	}
	seenFmt := make(map[int]bool, len(caps.LicenseFormats))
	formats := make([]int, 0, len(caps.LicenseFormats))
	supportsV3 := false
	for _, f := range caps.LicenseFormats {
		if f < 1 || f > 100 {
			return nil, errors.New("license_formats contains invalid version")
		}
		if !seenFmt[f] {
			seenFmt[f] = true
			formats = append(formats, f)
		}
		if f == license.SetFormatVersion {
			supportsV3 = true
		}
	}
	sort.Ints(formats)
	return &VerifiedLicenseCaps{
		LicenseFormats:    formats,
		SupportsV3:        supportsV3,
		InstalledSequence: caps.InstalledSequence,
		InstalledSHA256:   sha,
	}, nil
}

func isHex64String(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// trialVerdict: a trial needs an installation that never held any license (which also means it
// never had a trial). The two errors only differ in the message the operator sees.
func trialVerdict(anyLicense, anyTrial bool) error {
	switch {
	case anyTrial:
		return ErrTrialUsed
	case anyLicense:
		return ErrTrialHasLicense
	}
	return nil
}

// LicenseEvent is one line of a license's change history, derived from the license row itself.
type LicenseEvent struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // issued | revoked
	Note string    `json:"note,omitempty"`
}

func licenseHistory(v LicenseView) []LicenseEvent {
	ev := []LicenseEvent{{At: v.CreatedAt, Kind: "issued"}}
	if v.RevokedAt != nil {
		ev = append(ev, LicenseEvent{At: *v.RevokedAt, Kind: "revoked", Note: v.RevokedReason})
	}
	return ev
}
