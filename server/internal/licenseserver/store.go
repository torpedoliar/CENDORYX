package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
)

// RecoveryResetReport lists secret-free identifiers cleared during atomic master-key recovery.
type RecoveryResetReport struct {
	ResetOperators  []string
	ClearedSettings []string
}

// ErrLastOwner is returned when an update would deactivate or demote the last active owner.
var ErrLastOwner = errors.New("cannot deactivate or demote the last active owner")

// Store defines the persistence contract of the License Server.
type Store interface {
	ListAuthorityKeys(ctx context.Context) ([]AuthorityKeyRecord, error)
	CreateAuthorityKey(ctx context.Context, rec AuthorityKeyRecord) error
	RotateAuthorityKey(ctx context.Context, rec AuthorityKeyRecord) error
	ActivateAuthorityKey(ctx context.Context, keyID string, now time.Time) (prevActiveID string, prevState string, rec AuthorityKeyRecord, err error)
	RetireAuthorityKey(ctx context.Context, keyID string, now time.Time) (prevState string, rec AuthorityKeyRecord, err error)
	RevokeAuthorityKey(ctx context.Context, keyID string, now time.Time) (prevState string, rec AuthorityKeyRecord, err error)
	ReplaceAuthorityKeys(ctx context.Context, recs []AuthorityKeyRecord) error
	RecoverAuthorityAndSecrets(ctx context.Context, recs []AuthorityKeyRecord, box *secretbox.Box, resetUnreadableSecrets bool, now time.Time) (RecoveryResetReport, error)

	CountOperators(ctx context.Context) (int, error)
	GetSetupState(ctx context.Context) (SetupState, error)
	SetSetupCodeHash(ctx context.Context, hash []byte, now time.Time) error
	MarkRecoveryPackDownloaded(ctx context.Context, now time.Time) error
	CompleteSetup(ctx context.Context, in OperatorCreate, initialSettings map[string][]byte, now time.Time) (Operator, error)

	GetAllServerSettings(ctx context.Context) (map[string][]byte, error)
	PutServerSettings(ctx context.Context, values map[string][]byte, updatedBy string, now time.Time) error

	InsertBackupRun(ctx context.Context, run BackupRun) (BackupRun, error)
	FinishBackupRun(ctx context.Context, id, status, fileName string, sizeBytes int64, sha256, errMsg string, finishedAt time.Time) error
	ListBackupRuns(ctx context.Context, limit int) ([]BackupRun, error)

	// Notification bell: remote tasks that ended badly, and each operator's read marks.
	ListAttentionTasks(ctx context.Context, now time.Time) ([]AttentionTask, error)
	InsertUpdateReport(ctx context.Context, r StoredUpdateReport) error
	ListUpdateReports(ctx context.Context) ([]StoredUpdateReport, error)
	ListNotificationReads(ctx context.Context, operatorID string) (map[string]time.Time, error)
	MarkNotificationsRead(ctx context.Context, operatorID string, marks map[string]time.Time) error

	GetOperatorByEmail(ctx context.Context, email string) (Operator, error)
	GetOperator(ctx context.Context, id string) (Operator, error)
	ListOperators(ctx context.Context) ([]Operator, error)
	CreateOperator(ctx context.Context, in OperatorCreate, now time.Time) (Operator, error)
	UpdateOperator(ctx context.Context, id string, in OperatorUpdate, now time.Time) (Operator, error)
	// ConsumeTOTPCode atomically advances totp_last_step if step > current totp_last_step.
	// Returns true when accepted, false on replay within the same/earlier 30s step.
	ConsumeTOTPCode(ctx context.Context, operatorID string, step int64) (bool, error)

	CreateSession(ctx context.Context, operatorID string, tokenHash []byte, expiresAt, now time.Time) error
	LookupSession(ctx context.Context, tokenHash []byte, now time.Time) (OperatorSession, error)
	RevokeSession(ctx context.Context, tokenHash []byte) error
	RevokeOperatorSessions(ctx context.Context, operatorID string) error

	LoginThrottleState(ctx context.Context, keyHash []byte) (ThrottleState, error)
	RecordLoginFailure(ctx context.Context, keyHash []byte, now time.Time, window time.Duration) (ThrottleState, error)
	LockLogin(ctx context.Context, keyHash []byte, until time.Time) error
	ClearLoginFailures(ctx context.Context, keyHash []byte) error

	ListCustomers(ctx context.Context) ([]Customer, error)
	GetCustomer(ctx context.Context, id string) (Customer, error)
	CreateCustomer(ctx context.Context, in CustomerInput, actorID, actorLabel string, now time.Time) (Customer, error)
	UpdateCustomer(ctx context.Context, id string, in CustomerInput, actorID, actorLabel string, now time.Time) (Customer, error)

	ListInstallations(ctx context.Context, now time.Time) ([]Installation, error)
	GetInstallation(ctx context.Context, id string, now time.Time) (Installation, error)
	UpsertOfflineInstallationAndLicense(ctx context.Context, customerID string, req OfflineLicenseRequest, lic IssuedLicense, actorID, actorLabel string, now time.Time) (Installation, IssuedLicense, error)
	RekeyInstallation(ctx context.Context, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel string, now time.Time) (Installation, error)
	RekeyInstallationWithSet(ctx context.Context, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel string, now time.Time, signerV3 SetSigner) (Installation, *LicenseSetRecord, error)
	IssueLicense(ctx context.Context, lic IssuedLicense, expectedKeyFingerprint, actorID, actorLabel string, now time.Time) (IssuedLicense, error)
	// ListInstallationLicenses returns every license of an installation, newest first (the
	// same order that defines "latest"). GetLicense returns one license incl. its signed file.
	ListInstallationLicenses(ctx context.Context, instID string) ([]IssuedLicense, error)
	ListLicenses(ctx context.Context, filter GlobalLicenseFilter, now time.Time) (GlobalLicensesPage, error)
	GetLicense(ctx context.Context, id string) (IssuedLicense, error)
	RevokeLicense(ctx context.Context, licenseID, reason string, actorID, actorLabel string, now time.Time) (IssuedLicense, error)
	ClearDuplicateWarning(ctx context.Context, instID, actorID, actorLabel string, now time.Time) error

	// ADR 0066 v3 license sets & stacked packages.
	ListLicenseSets(ctx context.Context, instID string) ([]LicenseSetRecord, error)
	LatestLicenseSet(ctx context.Context, instID string) (*LicenseSetRecord, error)
	ListLicensePackages(ctx context.Context, instID string) ([]LicensePackageRecord, error)
	GetLicenseSetInstallationState(ctx context.Context, instID string) (LicenseSetInstallationState, error)
	PlanLicenseChange(ctx context.Context, instID string, req PlanRequest, now time.Time) (LicensePlan, error)
	ExecuteLicenseChange(ctx context.Context, instID string, req LicenseChangeExecRequest, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error)
	VoidInstallationPackage(ctx context.Context, instID, packageID, reason string, req VoidPackageExecRequest, signerV3 SetSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error)

	ListActivationCodes(ctx context.Context) ([]ActivationCode, error)
	CreateActivationCode(ctx context.Context, in ActivationCodeCreate, now time.Time) (ActivationCode, error)
	RevokeActivationCode(ctx context.Context, id, actorID, actorLabel string, now time.Time) (ActivationCode, error)
	RedeemActivationCode(ctx context.Context, codeHash string, payload ActivationPayload, clientIP string, now time.Time, issueFn func(code ActivationCode) (IssuedLicense, error)) (Installation, IssuedLicense, error)

	// Registration codes bind a one-time code to a customer and record the installation
	// identity that redeemed it. Redemption is atomic: at most one claim per code.
	ListRegistrationCodes(ctx context.Context) ([]RegistrationCode, error)
	CreateRegistrationCode(ctx context.Context, in RegistrationCodeCreate, now time.Time) (RegistrationCode, error)
	RevokeRegistrationCode(ctx context.Context, id, actorID, actorLabel string, now time.Time) (RegistrationCode, error)
	RedeemRegistrationCode(ctx context.Context, codeHash string, payload RegistrationPayload, clientIP string, now time.Time) (Installation, error)

	RecordCheckIn(ctx context.Context, payload CheckInPayload, clientIP string, now time.Time) (Installation, error)
	RecordCheckInWithTrustCaps(ctx context.Context, payload CheckInPayload, clientIP string, caps *VerifiedTrustCaps, now time.Time) (Installation, error)
	RecordCheckInWithCaps(ctx context.Context, payload CheckInPayload, clientIP string, trustCaps *VerifiedTrustCaps, licCaps *VerifiedLicenseCaps, now time.Time, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner) (CheckInStoreResult, error)
	UpdateInstallationTrustCaps(ctx context.Context, instID string, caps VerifiedTrustCaps, now time.Time) error
	FlagDuplicateIdentity(ctx context.Context, instID, reason, clientIP string, now time.Time) error

	// Customer-scoped inventory reads for the central console drill-down. Activity reads take
	// the customer id so the binding is enforced in SQL, not only by the caller.
	ListCustomerInstallations(ctx context.Context, customerID string, now time.Time) ([]Installation, error)
	ListInstallationActivity(ctx context.Context, instID, customerID string, limit int) ([]InstallationActivity, error)

	CreateRemoteTask(ctx context.Context, task RemoteTask, auditDetails map[string]any, now time.Time) (RemoteTask, error)
	ListRemoteTasks(ctx context.Context, instID string, now time.Time) ([]RemoteTask, error)
	CancelRemoteTask(ctx context.Context, instID, taskID, actorID, actorLabel string, now time.Time) (RemoteTask, error)
	PollRemoteTasks(ctx context.Context, instID string, now time.Time) ([]RemoteTask, error)
	ReportRemoteTask(ctx context.Context, report TaskReportRequest, now time.Time, issue TaskLicenseIssuer) (RemoteTask, *IssuedLicense, error)

	RecordAudit(ctx context.Context, entry AuditEntry) error
	ListAudit(ctx context.Context, limit int) ([]AuditEntry, error)

	CreateReleaseToken(ctx context.Context, label, prefix string, tokenHash []byte, createdBy string, now time.Time) (ReleaseToken, error)
	ListReleaseTokens(ctx context.Context) ([]ReleaseToken, error)
	RevokeReleaseToken(ctx context.Context, id, actorID, actorLabel string, now time.Time) (ReleaseToken, error)
	AuthenticateReleaseToken(ctx context.Context, tokenHash []byte, now time.Time) (ReleaseToken, error)

	MaxCendoryxAndroidVersionCode(ctx context.Context) (int64, error)
	HasRelease(ctx context.Context, product, version string) (bool, error)
	WithReleaseLock(ctx context.Context, product, version string, fn func(context.Context) error) error
	CreateRelease(ctx context.Context, rec ReleaseRecord, actorType, actorID, actorLabel string, now time.Time) (ReleaseRecord, error)
	ListReleases(ctx context.Context, product string) ([]ReleaseRecord, error)
	GetRelease(ctx context.Context, id string) (ReleaseRecord, error)
	PromoteRelease(ctx context.Context, id, channel, actor string) (ReleaseRecord, error)
	YankRelease(ctx context.Context, id, reason, actor string, now time.Time) (ReleaseRecord, error)
	UnyankRelease(ctx context.Context, id, actor string) (ReleaseRecord, error)
	SetInstallationPin(ctx context.Context, id, version, actor string) (Installation, error)

	CleanupRuntimeRetention(ctx context.Context, now time.Time) (sessionsDeleted, throttlesDeleted int64, err error)

	InsertUpdateRun(ctx context.Context, run UpdateRun) (UpdateRun, error)
	SetUpdaterRunID(ctx context.Context, id, updaterRunID, toVersion string) error
	FinishUpdateRun(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error
	ListUpdateRuns(ctx context.Context, limit int) ([]UpdateRun, error)
}

type PGStore struct {
	pool *pgxpool.Pool
}

func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func scanAuthorityKey(sc pgScanner) (AuthorityKeyRecord, error) {
	var r AuthorityKeyRecord
	if err := sc.Scan(
		&r.KeyID, &r.PublicKey, &r.PrivateKeySealed, &r.Active, &r.State,
		&r.MinMDMVersion, &r.PreparedAt, &r.ActivatedAt, &r.RetiredAt, &r.RevokedAt, &r.CreatedAt,
	); err != nil {
		return AuthorityKeyRecord{}, err
	}
	return normalizeAuthorityKeyRecord(r), nil
}

func (s *PGStore) ListAuthorityKeys(ctx context.Context) ([]AuthorityKeyRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT key_id, public_key, private_key_sealed, active, state, min_mdm_version,
			prepared_at, activated_at, retired_at, revoked_at, created_at
		FROM license_authority_key ORDER BY created_at, key_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuthorityKeyRecord{}
	for rows.Next() {
		r, err := scanAuthorityKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PGStore) CreateAuthorityKey(ctx context.Context, rec AuthorityKeyRecord) error {
	rec = normalizeAuthorityKeyRecord(rec)
	_, err := s.pool.Exec(ctx, `INSERT INTO license_authority_key
		(key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		rec.KeyID, rec.PublicKey, rec.PrivateKeySealed, rec.Active, rec.State, rec.MinMDMVersion,
		rec.PreparedAt, rec.ActivatedAt, rec.RetiredAt, rec.RevokedAt, rec.CreatedAt)
	return mapPGErr(err)
}

func (s *PGStore) RotateAuthorityKey(ctx context.Context, rec AuthorityKeyRecord) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rec.State = KeyStateActive
	rec.Active = true
	if rec.ActivatedAt == nil {
		t := rec.CreatedAt
		rec.ActivatedAt = &t
	}
	if _, err := tx.Exec(ctx, `UPDATE license_authority_key
		SET active = false,
			state = CASE WHEN state = 'active' THEN 'retired' ELSE state END,
			retired_at = CASE WHEN state = 'active' THEN COALESCE(retired_at, $1) ELSE retired_at END
		WHERE active = true OR state = 'active'`, rec.CreatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO license_authority_key
		(key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at)
		VALUES ($1, $2, $3, true, 'active', $4, $5, $6, $7, $8, $9)`,
		rec.KeyID, rec.PublicKey, rec.PrivateKeySealed, rec.MinMDMVersion, rec.PreparedAt, rec.ActivatedAt, rec.RetiredAt, rec.RevokedAt, rec.CreatedAt); err != nil {
		return mapPGErr(err)
	}
	return tx.Commit(ctx)
}

func (s *PGStore) ActivateAuthorityKey(ctx context.Context, keyID string, now time.Time) (string, string, AuthorityKeyRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", "", AuthorityKeyRecord{}, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT key_id, public_key, private_key_sealed, active, state, min_mdm_version,
			prepared_at, activated_at, retired_at, revoked_at, created_at
		FROM license_authority_key ORDER BY key_id FOR UPDATE`)
	if err != nil {
		return "", "", AuthorityKeyRecord{}, err
	}
	var target *AuthorityKeyRecord
	var prevActiveID string
	for rows.Next() {
		r, err := scanAuthorityKey(rows)
		if err != nil {
			rows.Close()
			return "", "", AuthorityKeyRecord{}, err
		}
		if r.KeyID == keyID {
			cp := r
			target = &cp
		}
		if r.State == KeyStateActive || r.Active {
			prevActiveID = r.KeyID
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", "", AuthorityKeyRecord{}, err
	}
	rows.Close()
	if target == nil {
		return "", "", AuthorityKeyRecord{}, ErrNotFound
	}
	if target.State == KeyStateRevoked {
		return "", "", AuthorityKeyRecord{}, ErrKeyRevoked
	}
	prevState := target.State
	if target.State == KeyStateActive && target.Active {
		if err := tx.Commit(ctx); err != nil {
			return "", "", AuthorityKeyRecord{}, err
		}
		return prevActiveID, prevState, *target, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE license_authority_key
		SET active = false, state = 'retired', retired_at = $1
		WHERE (active = true OR state = 'active') AND key_id <> $2`, now, keyID); err != nil {
		return "", "", AuthorityKeyRecord{}, err
	}
	updated, err := scanAuthorityKey(tx.QueryRow(ctx, `UPDATE license_authority_key
		SET active = true, state = 'active', activated_at = $2
		WHERE key_id = $1
		RETURNING key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at`,
		keyID, now))
	if err != nil {
		return "", "", AuthorityKeyRecord{}, mapPGErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", AuthorityKeyRecord{}, err
	}
	return prevActiveID, prevState, updated, nil
}

func (s *PGStore) RetireAuthorityKey(ctx context.Context, keyID string, now time.Time) (string, AuthorityKeyRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", AuthorityKeyRecord{}, err
	}
	defer tx.Rollback(ctx)
	cur, err := scanAuthorityKey(tx.QueryRow(ctx, `SELECT key_id, public_key, private_key_sealed, active, state, min_mdm_version,
			prepared_at, activated_at, retired_at, revoked_at, created_at
		FROM license_authority_key WHERE key_id = $1 FOR UPDATE`, keyID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", AuthorityKeyRecord{}, ErrNotFound
	}
	if err != nil {
		return "", AuthorityKeyRecord{}, mapPGErr(err)
	}
	if cur.State == KeyStateActive || cur.Active {
		return "", AuthorityKeyRecord{}, ErrActiveKeyCannotRetire
	}
	if cur.State == KeyStateRevoked {
		return "", AuthorityKeyRecord{}, ErrKeyRevoked
	}
	prevState := cur.State
	if cur.State == KeyStateRetired {
		if err := tx.Commit(ctx); err != nil {
			return "", AuthorityKeyRecord{}, err
		}
		return prevState, cur, nil
	}
	updated, err := scanAuthorityKey(tx.QueryRow(ctx, `UPDATE license_authority_key
		SET active = false, state = 'retired', retired_at = $2
		WHERE key_id = $1
		RETURNING key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at`,
		keyID, now))
	if err != nil {
		return "", AuthorityKeyRecord{}, mapPGErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", AuthorityKeyRecord{}, err
	}
	return prevState, updated, nil
}

func (s *PGStore) RevokeAuthorityKey(ctx context.Context, keyID string, now time.Time) (string, AuthorityKeyRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", AuthorityKeyRecord{}, err
	}
	defer tx.Rollback(ctx)
	cur, err := scanAuthorityKey(tx.QueryRow(ctx, `SELECT key_id, public_key, private_key_sealed, active, state, min_mdm_version,
			prepared_at, activated_at, retired_at, revoked_at, created_at
		FROM license_authority_key WHERE key_id = $1 FOR UPDATE`, keyID))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", AuthorityKeyRecord{}, ErrNotFound
	}
	if err != nil {
		return "", AuthorityKeyRecord{}, mapPGErr(err)
	}
	if cur.State == KeyStateActive || cur.Active {
		return "", AuthorityKeyRecord{}, ErrActiveKeyCannotRevoke
	}
	if cur.State == KeyStateRevoked {
		return "", AuthorityKeyRecord{}, ErrAlreadyRevoked
	}
	prevState := cur.State
	updated, err := scanAuthorityKey(tx.QueryRow(ctx, `UPDATE license_authority_key
		SET active = false, state = 'revoked', revoked_at = $2
		WHERE key_id = $1
		RETURNING key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at`,
		keyID, now))
	if err != nil {
		return "", AuthorityKeyRecord{}, mapPGErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", AuthorityKeyRecord{}, err
	}
	return prevState, updated, nil
}

func (s *PGStore) GetOperatorByEmail(ctx context.Context, email string) (Operator, error) {
	norm := auth.NormalizeEmail(email)
	var op Operator
	err := s.pool.QueryRow(ctx, `SELECT id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at
		FROM license_operator WHERE email = $1`, norm).
		Scan(&op.ID, &op.Email, &op.DisplayName, &op.Role, &op.PasswordHash, &op.TOTPSecretSealed, &op.TotpDeferred, &op.Active, &op.CreatedAt, &op.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Operator{}, ErrNotFound
	}
	op.TOTPEnabled = op.TOTPSecretSealed != ""
	return op, err
}

func (s *PGStore) GetOperator(ctx context.Context, id string) (Operator, error) {
	var op Operator
	err := s.pool.QueryRow(ctx, `SELECT id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at
		FROM license_operator WHERE id = $1::uuid`, id).
		Scan(&op.ID, &op.Email, &op.DisplayName, &op.Role, &op.PasswordHash, &op.TOTPSecretSealed, &op.TotpDeferred, &op.Active, &op.CreatedAt, &op.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Operator{}, ErrNotFound
	}
	op.TOTPEnabled = op.TOTPSecretSealed != ""
	return op, mapPGErr(err)
}

func (s *PGStore) ListOperators(ctx context.Context) ([]Operator, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at
		FROM license_operator ORDER BY created_at, email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Operator{}
	for rows.Next() {
		var op Operator
		if err := rows.Scan(&op.ID, &op.Email, &op.DisplayName, &op.Role, &op.PasswordHash, &op.TOTPSecretSealed, &op.TotpDeferred, &op.Active, &op.CreatedAt, &op.UpdatedAt); err != nil {
			return nil, err
		}
		op.TOTPEnabled = op.TOTPSecretSealed != ""
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *PGStore) CreateOperator(ctx context.Context, in OperatorCreate, now time.Time) (Operator, error) {
	id := newUUIDString()
	email := auth.NormalizeEmail(in.Email)
	var op Operator
	// The first-run deferral is written only by CompleteSetup (same tx as the first owner
	// insert); normal creation can never set or revive it.
	err := s.pool.QueryRow(ctx, `INSERT INTO license_operator (id, email, display_name, role, password_hash, totp_secret_sealed, active, created_at, updated_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, true, $7, $7)
		RETURNING id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at`,
		id, email, strings.TrimSpace(in.DisplayName), in.Role, in.PasswordHash, in.TOTPSecretSealed, now).
		Scan(&op.ID, &op.Email, &op.DisplayName, &op.Role, &op.PasswordHash, &op.TOTPSecretSealed, &op.TotpDeferred, &op.Active, &op.CreatedAt, &op.UpdatedAt)
	op.TOTPEnabled = op.TOTPSecretSealed != ""
	return op, mapPGErr(err)
}

const pgAdvisoryLockOperatorMutation int64 = 15016

func (s *PGStore) UpdateOperator(ctx context.Context, id string, in OperatorUpdate, now time.Time) (Operator, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Operator{}, err
	}
	defer tx.Rollback(ctx)

	// Serialize role/active mutations before acquiring operator row locks to
	// prevent concurrent owner demotion/deactivation deadlocks and races.
	if in.Role != nil || in.Active != nil {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, pgAdvisoryLockOperatorMutation); err != nil {
			return Operator{}, err
		}
	}

	var cur Operator
	err = tx.QueryRow(ctx, `SELECT id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at
		FROM license_operator WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&cur.ID, &cur.Email, &cur.DisplayName, &cur.Role, &cur.PasswordHash, &cur.TOTPSecretSealed, &cur.TotpDeferred, &cur.Active, &cur.CreatedAt, &cur.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Operator{}, ErrNotFound
	}
	if err != nil {
		return Operator{}, mapPGErr(err)
	}

	newDisplayName := cur.DisplayName
	if in.DisplayName != nil {
		newDisplayName = strings.TrimSpace(*in.DisplayName)
	}
	newRole := cur.Role
	if in.Role != nil {
		newRole = *in.Role
	}
	newActive := cur.Active
	if in.Active != nil {
		newActive = *in.Active
	}
	newTOTPSealed := cur.TOTPSecretSealed
	totpChanged := in.TOTPSecretSealed != nil
	if totpChanged {
		newTOTPSealed = *in.TOTPSecretSealed
	}

	if cur.Role == RoleOwner && cur.Active && (newRole != RoleOwner || !newActive) {
		rows, err := tx.Query(ctx, `SELECT id FROM license_operator WHERE role = 'owner' AND active = true ORDER BY id FOR UPDATE`)
		if err != nil {
			return Operator{}, err
		}
		activeOwners := 0
		for rows.Next() {
			activeOwners++
		}
		rerr := rows.Err()
		rows.Close()
		if rerr != nil {
			return Operator{}, rerr
		}
		if activeOwners <= 1 {
			return Operator{}, ErrLastOwner
		}
	}

	var op Operator
	err = tx.QueryRow(ctx, `UPDATE license_operator
		SET display_name = $2, role = $3, active = $4, totp_secret_sealed = $5,
			totp_last_step = CASE WHEN $7 THEN NULL ELSE totp_last_step END,
			totp_deferred = totp_deferred AND NOT ($7 AND $5::text <> ''),
			updated_at = $6
		WHERE id = $1::uuid
		RETURNING id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at`,
		id, newDisplayName, newRole, newActive, newTOTPSealed, now, totpChanged).
		Scan(&op.ID, &op.Email, &op.DisplayName, &op.Role, &op.PasswordHash, &op.TOTPSecretSealed, &op.TotpDeferred, &op.Active, &op.CreatedAt, &op.UpdatedAt)
	if err != nil {
		return Operator{}, mapPGErr(err)
	}
	op.TOTPEnabled = op.TOTPSecretSealed != ""

	if !op.Active || op.Role != cur.Role || totpChanged {
		if _, err := tx.Exec(ctx, `DELETE FROM license_operator_session WHERE operator_id = $1::uuid`, op.ID); err != nil {
			return Operator{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Operator{}, err
	}
	return op, nil
}

func (s *PGStore) ConsumeTOTPCode(ctx context.Context, operatorID string, step int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE license_operator
		SET totp_last_step = $2
		WHERE id = $1::uuid AND (totp_last_step IS NULL OR totp_last_step < $2)`,
		operatorID, step)
	if err != nil {
		return false, mapPGErr(err)
	}
	return tag.RowsAffected() == 1, nil
}

func (s *PGStore) CreateSession(ctx context.Context, operatorID string, tokenHash []byte, expiresAt, now time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO license_operator_session (token_hash, operator_id, expires_at, created_at) VALUES ($1, $2::uuid, $3, $4)`,
		tokenHash, operatorID, expiresAt, now)
	return err
}

func (s *PGStore) LookupSession(ctx context.Context, tokenHash []byte, now time.Time) (OperatorSession, error) {
	var out OperatorSession
	out.TokenHash = tokenHash
	err := s.pool.QueryRow(ctx, `SELECT s.expires_at, o.id::text, o.email, o.display_name, o.role, o.password_hash, o.totp_secret_sealed, o.totp_deferred, o.active, o.created_at, o.updated_at
		FROM license_operator_session s
		JOIN license_operator o ON o.id = s.operator_id
		WHERE s.token_hash = $1 AND s.expires_at > $2 AND o.active = true`, tokenHash, now).
		Scan(&out.ExpiresAt, &out.Operator.ID, &out.Operator.Email, &out.Operator.DisplayName, &out.Operator.Role,
			&out.Operator.PasswordHash, &out.Operator.TOTPSecretSealed, &out.Operator.TotpDeferred, &out.Operator.Active, &out.Operator.CreatedAt, &out.Operator.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OperatorSession{}, ErrNotFound
	}
	out.Operator.TOTPEnabled = out.Operator.TOTPSecretSealed != ""
	return out, err
}

func (s *PGStore) RevokeSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM license_operator_session WHERE token_hash = $1`, tokenHash)
	return err
}

func (s *PGStore) RevokeOperatorSessions(ctx context.Context, operatorID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM license_operator_session WHERE operator_id = $1::uuid`, operatorID)
	return err
}

func (s *PGStore) LoginThrottleState(ctx context.Context, keyHash []byte) (ThrottleState, error) {
	var st ThrottleState
	err := s.pool.QueryRow(ctx, `SELECT failures, locked_until FROM license_login_throttle WHERE key_hash = $1`, keyHash).
		Scan(&st.Failures, &st.LockedUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return ThrottleState{}, nil
	}
	return st, err
}

func (s *PGStore) RecordLoginFailure(ctx context.Context, keyHash []byte, now time.Time, window time.Duration) (ThrottleState, error) {
	var st ThrottleState
	cutoff := now.Add(-window)
	err := s.pool.QueryRow(ctx, `INSERT INTO license_login_throttle (key_hash, failures, last_failure_at)
		VALUES ($1, 1, $2)
		ON CONFLICT (key_hash) DO UPDATE SET
			failures = CASE WHEN license_login_throttle.last_failure_at IS NULL OR license_login_throttle.last_failure_at < $3 THEN 1 ELSE license_login_throttle.failures + 1 END,
			last_failure_at = $2
		RETURNING failures, locked_until`, keyHash, now, cutoff).Scan(&st.Failures, &st.LockedUntil)
	return st, err
}

func (s *PGStore) LockLogin(ctx context.Context, keyHash []byte, until time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE license_login_throttle SET locked_until = $2 WHERE key_hash = $1`, keyHash, until)
	return err
}

func (s *PGStore) ClearLoginFailures(ctx context.Context, keyHash []byte) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM license_login_throttle WHERE key_hash = $1`, keyHash)
	return err
}

func (s *PGStore) ListCustomers(ctx context.Context) ([]Customer, error) {
	rows, err := s.pool.Query(ctx, `SELECT c.id::text, c.name, c.contact_name, c.contact_email, c.notes, c.support_name, c.support_phone, c.active,
			COALESCE((SELECT count(*) FROM license_installation i WHERE i.customer_id = c.id), 0)::int,
			c.created_at, c.updated_at
		FROM license_customer c ORDER BY c.created_at DESC, c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Customer{}
	for rows.Next() {
		var c Customer
		if err := rows.Scan(&c.ID, &c.Name, &c.ContactName, &c.ContactEmail, &c.Notes, &c.SupportName, &c.SupportPhone, &c.Active, &c.InstallationCount, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PGStore) GetCustomer(ctx context.Context, id string) (Customer, error) {
	var c Customer
	err := s.pool.QueryRow(ctx, `SELECT c.id::text, c.name, c.contact_name, c.contact_email, c.notes, c.support_name, c.support_phone, c.active,
			COALESCE((SELECT count(*) FROM license_installation i WHERE i.customer_id = c.id), 0)::int,
			c.created_at, c.updated_at
		FROM license_customer c WHERE c.id = $1::uuid`, id).
		Scan(&c.ID, &c.Name, &c.ContactName, &c.ContactEmail, &c.Notes, &c.SupportName, &c.SupportPhone, &c.Active, &c.InstallationCount, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Customer{}, ErrNotFound
	}
	return c, mapPGErr(err)
}

func (s *PGStore) CreateCustomer(ctx context.Context, in CustomerInput, actorID, actorLabel string, now time.Time) (Customer, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Customer{}, err
	}
	defer tx.Rollback(ctx)
	id := newUUIDString()
	var c Customer
	err = tx.QueryRow(ctx, `INSERT INTO license_customer (id, name, contact_name, contact_email, notes, support_name, support_phone, active, created_at, updated_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, true, $8, $8)
		RETURNING id::text, name, contact_name, contact_email, notes, support_name, support_phone, active, 0, created_at, updated_at`,
		id, strings.TrimSpace(in.Name), strings.TrimSpace(in.ContactName), strings.TrimSpace(in.ContactEmail), strings.TrimSpace(in.Notes),
		trimmedOr(in.SupportName, ""), trimmedOr(in.SupportPhone, ""), now).
		Scan(&c.ID, &c.Name, &c.ContactName, &c.ContactEmail, &c.Notes, &c.SupportName, &c.SupportPhone, &c.Active, &c.InstallationCount, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Customer{}, mapPGErr(err)
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "customer.create", "customer", c.ID, map[string]any{"name": c.Name}); err != nil {
		return Customer{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Customer{}, err
	}
	return c, nil
}

func (s *PGStore) UpdateCustomer(ctx context.Context, id string, in CustomerInput, actorID, actorLabel string, now time.Time) (Customer, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Customer{}, err
	}
	defer tx.Rollback(ctx)
	cur, err := s.GetCustomer(ctx, id)
	if err != nil {
		return Customer{}, err
	}
	name := cur.Name
	if strings.TrimSpace(in.Name) != "" {
		name = strings.TrimSpace(in.Name)
	}
	active := cur.Active
	if in.Active != nil {
		active = *in.Active
	}
	var c Customer
	err = tx.QueryRow(ctx, `UPDATE license_customer
		SET name = $2, contact_name = $3, contact_email = $4, notes = $5, active = $6, updated_at = $7,
			support_name = $8, support_phone = $9
		WHERE id = $1::uuid
		RETURNING id::text, name, contact_name, contact_email, notes, support_name, support_phone, active, created_at, updated_at`,
		id, name, strings.TrimSpace(in.ContactName), strings.TrimSpace(in.ContactEmail), strings.TrimSpace(in.Notes), active, now,
		trimmedOr(in.SupportName, cur.SupportName), trimmedOr(in.SupportPhone, cur.SupportPhone)).
		Scan(&c.ID, &c.Name, &c.ContactName, &c.ContactEmail, &c.Notes, &c.SupportName, &c.SupportPhone, &c.Active, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return Customer{}, mapPGErr(err)
	}
	c.InstallationCount = cur.InstallationCount
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "customer.update", "customer", c.ID, map[string]any{"name": c.Name, "active": c.Active}); err != nil {
		return Customer{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Customer{}, err
	}
	return c, nil
}

// trimmedOr is the trimmed value, or keep when the request left it out.
func trimmedOr(v *string, keep string) string {
	if v == nil {
		return keep
	}
	return strings.TrimSpace(*v)
}

const installationSelectCols = `i.id::text, i.customer_id::text, c.name, c.active, i.name, i.platform, i.region,
			i.public_key, i.key_fingerprint, i.server_version, i.agent_version, i.device_count, i.seats_used,
			i.license_state, i.last_checkin_at, i.last_ip, i.duplicate_warning, i.duplicate_warning_reason,
			i.duplicate_warning_at, i.pinned_version, i.last_update_status, i.last_update_version, i.last_update_at,
			i.trusted_key_ids, i.trust_source, i.trusted_keys_at,
			i.last_registration_at, i.last_registration_status, i.installed_issued_at,
			i.supports_v3, i.last_sequence, i.trial_used_at, i.mdm_installed_sequence, i.mdm_installed_sha256,
			i.legacy_mdm_on_v3, i.converted_v3_at, i.grace_forfeited_until,
			i.last_health_json, i.previous_snapshot, i.current_snapshot,
			i.created_at, i.updated_at,
			l.id::text, l.key_id, l.format_version, l.seats, l.edition, l.term, l.issued_at, l.expires_at,
			l.maintenance_until, l.signed_file, l.revoked_at, l.revoked_reason, COALESCE(l.revoked_by::text, ''), COALESCE(l.issued_by::text, ''), l.kind, l.created_at,
			ls.id::text, ls.sequence, ls.format_version, ls.sha256, ls.signed_file`

const installationSelectJoins = `FROM license_installation i
		JOIN license_customer c ON c.id = i.customer_id
		LEFT JOIN LATERAL (
			SELECT * FROM license_issued li WHERE li.installation_id = i.id ORDER BY li.issued_at DESC, li.created_at DESC, (li.revoked_at IS NULL) DESC, li.id DESC LIMIT 1
		) l ON true
		LEFT JOIN LATERAL (
			SELECT s.id, s.sequence, s.format_version, s.sha256, s.signed_file FROM license_license_set s WHERE s.installation_id = i.id ORDER BY s.sequence DESC LIMIT 1
		) ls ON true`

func (s *PGStore) ListInstallations(ctx context.Context, now time.Time) ([]Installation, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+installationSelectCols+` `+installationSelectJoins+` ORDER BY i.created_at DESC, i.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Installation{}
	for rows.Next() {
		inst, err := scanInstallationWithLatest(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, enrichInstallation(inst, now))
	}
	return out, rows.Err()
}

func (s *PGStore) GetInstallation(ctx context.Context, id string, now time.Time) (Installation, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+installationSelectCols+` `+installationSelectJoins+` WHERE i.id = $1::uuid`, id)
	inst, err := scanInstallationWithLatest(row, now)
	if errors.Is(err, pgx.ErrNoRows) {
		return Installation{}, ErrNotFound
	}
	if err != nil {
		return Installation{}, mapPGErr(err)
	}
	return enrichInstallation(inst, now), nil
}

type pgScanner interface {
	Scan(dest ...any) error
}

func scanInstallationWithLatest(sc pgScanner, now time.Time) (Installation, error) {
	var inst Installation
	var licID, keyID, edition, term, revReason, revBy, issBy, kind *string
	var fmtVer, seats *int
	var issuedAt, expiresAt, maintUntil, revAt, licCreated *time.Time
	var trustedKeyIDsRaw, signedFile, healthRaw, previousRaw, currentRaw []byte
	var setID, setSHA *string
	var setSeq *int64
	var setFmt *int
	var setSigned []byte
	err := sc.Scan(
		&inst.ID, &inst.CustomerID, &inst.CustomerName, &inst.CustomerActive, &inst.Name, &inst.Platform, &inst.Region,
		&inst.PublicKey, &inst.KeyFingerprint, &inst.ServerVersion, &inst.AgentVersion, &inst.DeviceCount, &inst.SeatsUsed,
		&inst.LicenseState, &inst.LastCheckinAt, &inst.LastIP, &inst.DuplicateWarning, &inst.DuplicateWarningReason,
		&inst.DuplicateWarningAt, &inst.PinnedVersion, &inst.LastUpdateStatus, &inst.LastUpdateVersion, &inst.LastUpdateAt,
		&trustedKeyIDsRaw, &inst.TrustSource, &inst.TrustedKeysAt,
		&inst.LastRegistrationAt, &inst.LastRegistrationStatus, &inst.InstalledIssuedAt,
		&inst.SupportsV3, &inst.LastSequence, &inst.TrialUsedAt, &inst.MDMInstalledSequence, &inst.MDMInstalledSHA256,
		&inst.LegacyMDMOnV3, &inst.ConvertedV3At, &inst.GraceForfeitedUntil,
		&healthRaw, &previousRaw, &currentRaw,
		&inst.CreatedAt, &inst.UpdatedAt,
		&licID, &keyID, &fmtVer, &seats, &edition, &term, &issuedAt, &expiresAt,
		&maintUntil, &signedFile, &revAt, &revReason, &revBy, &issBy, &kind, &licCreated,
		&setID, &setSeq, &setFmt, &setSHA, &setSigned,
	)
	if err != nil {
		return Installation{}, err
	}
	if len(trustedKeyIDsRaw) > 0 {
		_ = json.Unmarshal(trustedKeyIDsRaw, &inst.TrustedKeyIDs)
	}
	if len(healthRaw) > 0 && string(healthRaw) != "{}" {
		var health ReportedHealth
		if json.Unmarshal(healthRaw, &health) == nil {
			inst.LastHealth = &health
		}
	}
	if len(previousRaw) > 0 {
		_ = json.Unmarshal(previousRaw, &inst.PreviousSnapshot)
	}
	if len(currentRaw) > 0 {
		_ = json.Unmarshal(currentRaw, &inst.CurrentSnapshot)
	}
	if licID != nil {
		lic := &IssuedLicense{
			ID:               *licID,
			InstallationID:   inst.ID,
			KeyID:            strVal(keyID),
			FormatVersion:    intVal(fmtVer),
			Seats:            intVal(seats),
			Edition:          strVal(edition),
			Term:             strVal(term),
			ExpiresAt:        expiresAt,
			MaintenanceUntil: maintUntil,
			SignedFile:       json.RawMessage(signedFile),
			RevokedAt:        revAt,
			RevokedReason:    strVal(revReason),
			RevokedBy:        strVal(revBy),
			IssuedBy:         strVal(issBy),
			Kind:             strVal(kind),
		}
		if issuedAt != nil {
			lic.IssuedAt = *issuedAt
		}
		if licCreated != nil {
			lic.CreatedAt = *licCreated
		}
		inst.LatestLicense = lic
	}
	if setFmt != nil {
		inst.LatestSetFormat = *setFmt
		inst.LatestSetSHA256 = strVal(setSHA)
		if *setFmt >= license.SetFormatVersion && len(setSigned) > 0 {
			setRec := &LicenseSetRecord{
				ID:             strVal(setID),
				InstallationID: inst.ID,
				FormatVersion:  *setFmt,
				SHA256:         strVal(setSHA),
				SignedFile:     json.RawMessage(setSigned),
			}
			if setSeq != nil {
				setRec.Sequence = *setSeq
			}
			inst.Aggregate = ComputeInstallationAggregate(inst, setRec, now)
		}
	}
	return inst, nil
}

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func intVal(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// upsertOfflineInstallationTx creates or refreshes the installation named by a verified offline
// request; a different key or customer is refused (rekey is a separate, owner-only action).
func upsertOfflineInstallationTx(ctx context.Context, tx pgx.Tx, customerID string, req OfflineLicenseRequest, state string, now time.Time) error {
	var custActive bool
	if err := tx.QueryRow(ctx, `SELECT active FROM license_customer WHERE id = $1::uuid`, customerID).Scan(&custActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return mapPGErr(err)
	}
	if !custActive {
		return ErrCustomerInactive
	}

	newFP := strings.ToLower(strings.TrimSpace(req.KeyFingerprint))
	var oldCustID, oldFP string
	err := tx.QueryRow(ctx, `SELECT customer_id::text, key_fingerprint FROM license_installation WHERE id = $1::uuid FOR UPDATE`, req.InstanceID).Scan(&oldCustID, &oldFP)
	if err == nil {
		if oldCustID != customerID || !strings.EqualFold(oldFP, newFP) {
			return ErrRekeyRequired
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return mapPGErr(err)
	}

	tag, err := tx.Exec(ctx, `INSERT INTO license_installation (id, customer_id, name, platform, region, public_key, key_fingerprint, server_version, license_state, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $10)
		ON CONFLICT (id) DO UPDATE SET
			name = COALESCE(NULLIF(EXCLUDED.name, ''), license_installation.name),
			platform = COALESCE(NULLIF(EXCLUDED.platform, ''), license_installation.platform),
			region = COALESCE(NULLIF(EXCLUDED.region, ''), license_installation.region),
			server_version = COALESCE(NULLIF(EXCLUDED.server_version, ''), license_installation.server_version),
			license_state = EXCLUDED.license_state,
			updated_at = EXCLUDED.updated_at
		WHERE license_installation.customer_id = EXCLUDED.customer_id AND lower(license_installation.key_fingerprint) = lower(EXCLUDED.key_fingerprint)`,
		req.InstanceID, customerID, strings.TrimSpace(req.Name), strings.TrimSpace(req.Platform), strings.TrimSpace(req.Region),
		strings.TrimSpace(req.PublicKey), newFP, strings.TrimSpace(req.ServerVersion), state, now)
	if err != nil {
		return mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrRekeyRequired
	}
	return nil
}

func (s *PGStore) UpsertOfflineInstallationAndLicense(ctx context.Context, customerID string, req OfflineLicenseRequest, lic IssuedLicense, actorID, actorLabel string, now time.Time) (Installation, IssuedLicense, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	defer tx.Rollback(ctx)

	if err := upsertOfflineInstallationTx(ctx, tx, customerID, req, computeAuthoritativeLicenseState(&lic, now), now); err != nil {
		return Installation{}, IssuedLicense{}, err
	}

	lic.ID = newUUIDString()
	lic.InstallationID = req.InstanceID
	lic.CreatedAt = now
	if _, err := tx.Exec(ctx, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, issued_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, NULLIF($12, '')::uuid, $13)`,
		lic.ID, lic.InstallationID, lic.KeyID, lic.FormatVersion, lic.Seats, lic.Edition, lic.Term,
		lic.IssuedAt, lic.ExpiresAt, lic.MaintenanceUntil, string(lic.SignedFile), actorID, now); err != nil {
		return Installation{}, IssuedLicense{}, mapPGErr(err)
	}
	offlineAudit := map[string]any{
		"license_id": lic.ID, "seats": lic.Seats, "edition": lic.Edition, "term": lic.Term, "key_id": lic.KeyID,
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.offline_sign", "installation", req.InstanceID, offlineAudit); err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	inst, err := s.GetInstallation(ctx, req.InstanceID, now)
	return inst, lic, err
}

func (s *PGStore) RekeyInstallation(ctx context.Context, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel string, now time.Time) (Installation, error) {
	inst, _, err := s.RekeyInstallationWithSet(ctx, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel, now, nil)
	return inst, err
}

func (s *PGStore) RekeyInstallationWithSet(ctx context.Context, instID, newCustomerID, publicKey, keyFingerprint, reason, actorID, actorLabel string, now time.Time, signerV3 SetSigner) (Installation, *LicenseSetRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Installation{}, nil, err
	}
	defer tx.Rollback(ctx)

	var oldCustomerID, oldFP string
	var supportsV3 bool
	var lastSeq int64
	var mdmSeq *int64
	err = tx.QueryRow(ctx, `SELECT customer_id::text, key_fingerprint, supports_v3, last_sequence, mdm_installed_sequence
		FROM license_installation WHERE id = $1::uuid FOR UPDATE`, instID).
		Scan(&oldCustomerID, &oldFP, &supportsV3, &lastSeq, &mdmSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return Installation{}, nil, ErrNotFound
	}
	if err != nil {
		return Installation{}, nil, mapPGErr(err)
	}

	targetCustomerID := oldCustomerID
	if newCustomerID != "" {
		var custActive bool
		if err := tx.QueryRow(ctx, `SELECT active FROM license_customer WHERE id = $1::uuid`, newCustomerID).Scan(&custActive); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return Installation{}, nil, ErrNotFound
			}
			return Installation{}, nil, mapPGErr(err)
		}
		if !custActive {
			return Installation{}, nil, ErrCustomerInactive
		}
		targetCustomerID = newCustomerID
	}

	newFP := strings.ToLower(strings.TrimSpace(keyFingerprint))
	keyChanged := !strings.EqualFold(oldFP, newFP)
	if _, err := tx.Exec(ctx, `UPDATE license_installation
		SET customer_id = $2::uuid,
			public_key = $3,
			key_fingerprint = $4,
			duplicate_warning = false,
			duplicate_warning_reason = '',
			duplicate_warning_at = NULL,
			updated_at = $5
		WHERE id = $1::uuid`,
		instID, targetCustomerID, strings.TrimSpace(publicKey), newFP, now); err != nil {
		return Installation{}, nil, mapPGErr(err)
	}
	var rekeySet *LicenseSetRecord
	if keyChanged {
		// Supersede/revoke prior active licenses bound to the old key fingerprint so
		// post-rekey check-ins never return an old SignedFile that fails client verification.
		if _, err := tx.Exec(ctx, `UPDATE license_issued
			SET revoked_at = $2,
				revoked_reason = $3,
				revoked_by = NULLIF($4, '')::uuid
			WHERE installation_id = $1::uuid AND revoked_at IS NULL`,
			instID, now, "installation rekeyed", actorID); err != nil {
			return Installation{}, nil, mapPGErr(err)
		}

		var latestSetFmt int
		if err := tx.QueryRow(ctx, `SELECT format_version FROM license_license_set WHERE installation_id = $1::uuid ORDER BY sequence DESC LIMIT 1`, instID).Scan(&latestSetFmt); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Installation{}, nil, mapPGErr(err)
		}

		if (supportsV3 || latestSetFmt >= license.SetFormatVersion) && signerV3 != nil {
			pkgRows, perr := tx.Query(ctx, `SELECT `+licensePackageCols+` FROM license_package WHERE installation_id = $1::uuid AND ended_at IS NULL ORDER BY issued_at ASC, kind, id`, instID)
			if perr != nil {
				return Installation{}, nil, mapPGErr(perr)
			}
			var activePkgs []license.Package
			for pkgRows.Next() {
				p, serr := scanLicensePackageRow(pkgRows)
				if serr != nil {
					pkgRows.Close()
					return Installation{}, nil, serr
				}
				activePkgs = append(activePkgs, license.Package{
					PackageID: p.ID, Kind: p.Kind, Seats: p.Seats, Edition: p.Edition, Term: p.Term,
					IssuedAt: p.IssuedAt.UTC(), ExpiresAt: utcTimePtr(p.ExpiresAt), MaintenanceUntil: utcTimePtr(p.MaintenanceUntil),
				})
			}
			if rerr := pkgRows.Err(); rerr != nil {
				pkgRows.Close()
				return Installation{}, nil, rerr
			}
			pkgRows.Close()

			if len(activePkgs) > 0 || latestSetFmt >= license.SetFormatVersion {
				activePkgs = sortCanonicalPackages(activePkgs)
				seq := NextSequence(lastSeq, mdmSeq)
				sf, raw, keyID, serr := signerV3(instID, newFP, activePkgs, seq, now)
				if serr != nil {
					return Installation{}, nil, serr
				}
				setRec := LicenseSetRecord{
					ID: newUUIDString(), InstallationID: ids.Normalize(instID), Sequence: sf.Set.Sequence,
					KeyID: keyID, FormatVersion: license.SetFormatVersion, IssuedAt: sf.Set.IssuedAt,
					SignedFile: raw, SHA256: license.SetHash(sf.Set), Reason: "rekey", IssuedBy: actorID, CreatedAt: now.UTC(),
				}
				if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, issued_by, created_at)
					VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, NULLIF($10, '')::uuid, $11)`,
					setRec.ID, setRec.InstallationID, setRec.Sequence, setRec.KeyID, setRec.FormatVersion, setRec.IssuedAt, string(setRec.SignedFile), setRec.SHA256, setRec.Reason, actorID, setRec.CreatedAt); err != nil {
					return Installation{}, nil, mapPGErr(err)
				}
				if _, err := tx.Exec(ctx, `UPDATE license_package SET updated_set_id = $2::uuid, updated_at = $3 WHERE installation_id = $1::uuid AND ended_at IS NULL`, instID, setRec.ID, now); err != nil {
					return Installation{}, nil, mapPGErr(err)
				}
				authState := computeAuthoritativeSetState(sf.Set, now)
				if _, err := tx.Exec(ctx, `UPDATE license_installation SET last_sequence = GREATEST(last_sequence, $2), license_state = $3, updated_at = $4 WHERE id = $1::uuid`, instID, setRec.Sequence, authState, now); err != nil {
					return Installation{}, nil, mapPGErr(err)
				}
				rekeySet = &setRec
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE license_package SET ended_at = $2, ended_reason = 'void', ended_by = NULLIF($3, '')::uuid, updated_at = $2
				WHERE installation_id = $1::uuid AND ended_at IS NULL`, instID, now, actorID); err != nil {
				return Installation{}, nil, mapPGErr(err)
			}
			var latestID, latestTerm string
			var latestExp, latestRev *time.Time
			err = tx.QueryRow(ctx, `SELECT id::text, term, expires_at, revoked_at
				FROM license_issued
				WHERE installation_id = $1::uuid
				ORDER BY issued_at DESC, created_at DESC, (revoked_at IS NULL) DESC, id DESC
				LIMIT 1`, instID).Scan(&latestID, &latestTerm, &latestExp, &latestRev)
			var authState string
			if err == nil {
				authState = computeAuthoritativeLicenseState(&IssuedLicense{
					ID: latestID, Term: latestTerm, ExpiresAt: latestExp, RevokedAt: latestRev,
				}, now)
			} else if errors.Is(err, pgx.ErrNoRows) {
				authState = computeAuthoritativeLicenseState(nil, now)
			} else {
				return Installation{}, nil, mapPGErr(err)
			}
			if _, err := tx.Exec(ctx, `UPDATE license_installation SET license_state = $2, updated_at = $3 WHERE id = $1::uuid`, instID, authState, now); err != nil {
				return Installation{}, nil, mapPGErr(err)
			}
		}
	}
	auditDetails := map[string]any{
		"old_customer_id": oldCustomerID,
		"new_customer_id": targetCustomerID,
		"old_fingerprint": oldFP,
		"new_fingerprint": newFP,
		"reason":          strings.TrimSpace(reason),
	}
	if rekeySet != nil {
		auditDetails["rekey_set_id"] = rekeySet.ID
		auditDetails["rekey_set_sequence"] = rekeySet.Sequence
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "installation.rekey", "installation", instID, auditDetails); err != nil {
		return Installation{}, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Installation{}, nil, err
	}
	inst, err := s.GetInstallation(ctx, instID, now)
	return inst, rekeySet, err
}

func (s *PGStore) IssueLicense(ctx context.Context, lic IssuedLicense, expectedKeyFingerprint, actorID, actorLabel string, now time.Time) (IssuedLicense, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return IssuedLicense{}, err
	}
	defer tx.Rollback(ctx)

	var custActive bool
	var currentFP string
	err = tx.QueryRow(ctx, `SELECT c.active, i.key_fingerprint
		FROM license_installation i
		JOIN license_customer c ON c.id = i.customer_id
		WHERE i.id = $1::uuid
		FOR UPDATE OF i`, lic.InstallationID).Scan(&custActive, &currentFP)
	if errors.Is(err, pgx.ErrNoRows) {
		return IssuedLicense{}, ErrNotFound
	}
	if err != nil {
		return IssuedLicense{}, mapPGErr(err)
	}
	if !custActive {
		return IssuedLicense{}, ErrCustomerInactive
	}
	if strings.TrimSpace(expectedKeyFingerprint) == "" || !strings.EqualFold(strings.TrimSpace(currentFP), strings.TrimSpace(expectedKeyFingerprint)) {
		return IssuedLicense{}, ErrInstallationKeyMismatch
	}

	if lic.Kind == LicenseKindTrial {
		// The installation row is locked FOR UPDATE above, so two concurrent trials cannot both pass.
		var anyLic, anyTrial bool
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) > 0, COALESCE(bool_or(kind = 'trial'), false)
			FROM license_issued WHERE installation_id = $1::uuid`, lic.InstallationID).Scan(&anyLic, &anyTrial); err != nil {
			return IssuedLicense{}, mapPGErr(err)
		}
		if err := trialVerdict(anyLic, anyTrial); err != nil {
			return IssuedLicense{}, err
		}
	}
	lic.ID = newUUIDString()
	lic.CreatedAt = now
	if _, err := tx.Exec(ctx, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, issued_by, kind, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, NULLIF($12, '')::uuid, $13, $14)`,
		lic.ID, lic.InstallationID, lic.KeyID, lic.FormatVersion, lic.Seats, lic.Edition, lic.Term,
		lic.IssuedAt, lic.ExpiresAt, lic.MaintenanceUntil, string(lic.SignedFile), actorID, lic.Kind, now); err != nil {
		return IssuedLicense{}, mapPGErr(err)
	}
	authState := computeAuthoritativeLicenseState(&lic, now)
	if _, err := tx.Exec(ctx, `UPDATE license_installation SET license_state = $2, updated_at = $3 WHERE id = $1::uuid`, lic.InstallationID, authState, now); err != nil {
		return IssuedLicense{}, err
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.issue", "installation", lic.InstallationID, map[string]any{
		"license_id": lic.ID, "seats": lic.Seats, "edition": lic.Edition, "term": lic.Term, "key_id": lic.KeyID,
	}); err != nil {
		return IssuedLicense{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return IssuedLicense{}, err
	}
	return lic, nil
}

const licenseCols = `id::text, installation_id::text, key_id, format_version, seats, edition, term, issued_at, expires_at,
	maintenance_until, signed_file, revoked_at, revoked_reason, COALESCE(revoked_by::text, ''), COALESCE(issued_by::text, ''), kind, created_at`

func scanLicense(sc pgScanner) (IssuedLicense, error) {
	var l IssuedLicense
	var signed []byte
	err := sc.Scan(&l.ID, &l.InstallationID, &l.KeyID, &l.FormatVersion, &l.Seats, &l.Edition, &l.Term, &l.IssuedAt, &l.ExpiresAt,
		&l.MaintenanceUntil, &signed, &l.RevokedAt, &l.RevokedReason, &l.RevokedBy, &l.IssuedBy, &l.Kind, &l.CreatedAt)
	l.SignedFile = json.RawMessage(signed)
	return l, err
}

func (s *PGStore) ListInstallationLicenses(ctx context.Context, instID string) ([]IssuedLicense, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+licenseCols+` FROM license_issued WHERE installation_id = $1::uuid
		ORDER BY issued_at DESC, created_at DESC, (revoked_at IS NULL) DESC, id DESC`, instID)
	if err != nil {
		return nil, mapPGErr(err)
	}
	defer rows.Close()
	out := []IssuedLicense{}
	for rows.Next() {
		l, err := scanLicense(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func escapeILIKE(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (s *PGStore) ListLicenses(ctx context.Context, filter GlobalLicenseFilter, now time.Time) (GlobalLicensesPage, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	nowUTC := now.UTC()
	graceCutoff := nowUTC.Add(-LicenseGraceWindow)
	soonCutoff := nowUTC.Add(ExpiringSoonWindow)

	// A package (v3) server is listed by its packages; its older license records are history.
	const cte = `WITH packaged AS (
		SELECT installation_id FROM (
			SELECT DISTINCT ON (installation_id) installation_id, format_version
			FROM license_license_set ORDER BY installation_id, sequence DESC
		) latest_set WHERE format_version >= 3
	),
	ranked AS (
		SELECT
			l.id::text AS id,
			l.installation_id::text AS installation_id,
			l.key_id,
			l.format_version,
			l.seats,
			l.edition,
			l.term,
			l.issued_at,
			l.expires_at,
			l.maintenance_until,
			l.revoked_at,
			l.revoked_reason,
			COALESCE(l.revoked_by::text, '') AS revoked_by,
			COALESCE(l.issued_by::text, '') AS issued_by,
			COALESCE(NULLIF(op.display_name, ''), op.email, '') AS issued_by_label,
			l.kind,
			l.created_at,
			i.name AS installation_name,
			i.customer_id::text AS customer_id,
			c.name AS customer_name,
			i.last_checkin_at,
			i.installed_issued_at,
			(ROW_NUMBER() OVER (
				PARTITION BY l.installation_id
				ORDER BY l.issued_at DESC, l.created_at DESC, (l.revoked_at IS NULL) DESC, l.id DESC
			) = 1) AS is_latest,
			LAG(l.seats) OVER (
				PARTITION BY l.installation_id
				ORDER BY l.issued_at ASC, l.created_at ASC, (l.revoked_at IS NULL) ASC, l.id ASC
			) AS prev_seats,
			COALESCE(LAG(l.edition) OVER (
				PARTITION BY l.installation_id
				ORDER BY l.issued_at ASC, l.created_at ASC, (l.revoked_at IS NULL) ASC, l.id ASC
			), '') AS prev_edition
		FROM license_issued l
		JOIN license_installation i ON i.id = l.installation_id
		JOIN license_customer c ON c.id = i.customer_id
		LEFT JOIN license_operator op ON op.id = l.issued_by
	),
	computed AS (
		SELECT id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at,
			maintenance_until, revoked_at, revoked_reason, revoked_by, issued_by, issued_by_label, kind,
			created_at, installation_name, customer_id, customer_name, last_checkin_at,
			CASE
				WHEN revoked_at IS NOT NULL THEN 'dicabut'
				WHEN NOT is_latest OR installation_id IN (SELECT installation_id::text FROM packaged) THEN 'digantikan'
				WHEN term <> 'perpetual' AND expires_at IS NOT NULL AND expires_at < $2 THEN 'kedaluwarsa'
				ELSE 'aktif'
			END AS status,
			CASE
				WHEN revoked_at IS NOT NULL THEN 'dicabut'
				WHEN NOT is_latest OR installation_id IN (SELECT installation_id::text FROM packaged) THEN 'digantikan'
				WHEN term <> 'perpetual' AND expires_at IS NOT NULL AND expires_at < $2 THEN 'kedaluwarsa'
				WHEN installed_issued_at IS NOT NULL AND issued_at <= installed_issued_at THEN 'terpasang'
				ELSE 'terbit_belum_diambil'
			END AS delivery_state,
			prev_seats, prev_edition, '' AS package_kind
		FROM ranked
		UNION ALL
		SELECT p.id::text, p.installation_id::text, COALESCE(s.key_id, ''), 3, p.seats, p.edition, p.term, p.issued_at, p.expires_at,
			p.maintenance_until,
			CASE WHEN p.ended_reason = 'void' THEN p.ended_at END, '',
			CASE WHEN p.ended_reason = 'void' THEN COALESCE(p.ended_by::text, '') ELSE '' END,
			COALESCE(s.issued_by::text, ''), COALESCE(NULLIF(op.display_name, ''), op.email, ''),
			CASE WHEN p.kind = 'trial' THEN 'trial' ELSE '' END,
			p.created_at, i.name, i.customer_id::text, c.name, i.last_checkin_at,
			CASE
				WHEN p.ended_reason = 'void' THEN 'dicabut'
				WHEN p.ended_at IS NOT NULL THEN 'digantikan'
				WHEN p.term <> 'perpetual' AND p.expires_at IS NOT NULL AND p.expires_at < $1 THEN 'kedaluwarsa'
				ELSE 'aktif'
			END,
			CASE
				WHEN p.ended_reason = 'void' THEN 'dicabut'
				WHEN p.ended_at IS NOT NULL THEN 'digantikan'
				WHEN p.term <> 'perpetual' AND p.expires_at IS NOT NULL AND p.expires_at < $1 THEN 'kedaluwarsa'
				WHEN i.mdm_installed_sequence >= i.last_sequence THEN 'terpasang'
				ELSE 'terbit_belum_diambil'
			END,
			NULL, '', p.kind
		FROM license_package p
		JOIN packaged ON packaged.installation_id = p.installation_id
		JOIN license_installation i ON i.id = p.installation_id
		JOIN license_customer c ON c.id = i.customer_id
		LEFT JOIN license_license_set s ON s.id = p.created_set_id
		LEFT JOIN license_operator op ON op.id = s.issued_by
	)`

	// $1=nowUTC, $2=graceCutoff, $3=soonCutoff, $4=customerID, $5=status, $6=deliveryState, $7=expiring, $8=likePattern
	likePattern := ""
	if q := strings.TrimSpace(filter.Query); q != "" {
		likePattern = "%" + escapeILIKE(q) + "%"
	}
	const whereClause = `
		WHERE ($4 = '' OR customer_id = lower($4))
		  AND ($5 = '' OR ($5 IN ('terpasang', 'terbit_belum_diambil') AND delivery_state = $5) OR ($5 NOT IN ('terpasang', 'terbit_belum_diambil') AND status = $5))
		  AND ($6 = '' OR delivery_state = $6)
		  AND (
			$7 = ''
			OR ($7 = '30d' AND revoked_at IS NULL AND status = 'aktif' AND term <> 'perpetual' AND expires_at IS NOT NULL AND expires_at >= $1 AND expires_at <= $3)
			OR ($7 = 'expired' AND status = 'kedaluwarsa')
			OR ($7 = 'perpetual' AND term = 'perpetual')
		  )
		  AND (
			$8 = ''
			OR ('LIC-' || upper(left(replace(id, '-', ''), 8))) ILIKE $8 ESCAPE '\'
			OR id ILIKE $8 ESCAPE '\'
			OR customer_name ILIKE $8 ESCAPE '\'
			OR installation_name ILIKE $8 ESCAPE '\'
			OR installation_id ILIKE $8 ESCAPE '\'
			OR edition ILIKE $8 ESCAPE '\'
			OR revoked_reason ILIKE $8 ESCAPE '\'
		  )`

	args := []any{
		nowUTC,
		graceCutoff,
		soonCutoff,
		strings.TrimSpace(filter.CustomerID),
		strings.TrimSpace(filter.Status),
		strings.TrimSpace(filter.DeliveryState),
		strings.TrimSpace(filter.Expiring),
		likePattern,
	}

	page := GlobalLicensesPage{
		Licenses: []GlobalLicenseView{},
		Limit:    limit,
		Offset:   offset,
	}

	if err := s.pool.QueryRow(ctx, cte+`
		SELECT
			count(*),
			count(*) FILTER (WHERE status = 'aktif'),
			count(*) FILTER (WHERE delivery_state = 'terpasang'),
			count(*) FILTER (WHERE delivery_state = 'terbit_belum_diambil'),
			count(*) FILTER (WHERE status = 'dicabut'),
			count(*) FILTER (WHERE status = 'digantikan'),
			count(*) FILTER (WHERE status = 'kedaluwarsa'),
			(SELECT count(*) FROM computed`+whereClause+`)
		FROM computed`, args...).Scan(
		&page.Summary.Total,
		&page.Summary.Aktif,
		&page.Summary.Terpasang,
		&page.Summary.Pending,
		&page.Summary.Dicabut,
		&page.Summary.Digantikan,
		&page.Summary.Kedaluwarsa,
		&page.Total,
	); err != nil {
		return GlobalLicensesPage{}, mapPGErr(err)
	}

	pageArgs := make([]any, 0, len(args)+2)
	pageArgs = append(pageArgs, args...)
	pageArgs = append(pageArgs, limit, offset)
	rows, err := s.pool.Query(ctx, cte+`
		SELECT id, installation_id, key_id, format_version, seats, edition, term,
			issued_at, expires_at, maintenance_until, revoked_at, revoked_reason,
			revoked_by, issued_by, issued_by_label, kind, created_at,
			installation_name, customer_id, customer_name, last_checkin_at,
			status, delivery_state, prev_seats, prev_edition, package_kind
		FROM computed`+whereClause+`
		ORDER BY created_at DESC, issued_at DESC, id DESC
		LIMIT $9 OFFSET $10`, pageArgs...)
	if err != nil {
		return GlobalLicensesPage{}, mapPGErr(err)
	}
	defer rows.Close()

	for rows.Next() {
		var v GlobalLicenseView
		var prevSeats *int
		var prevEdition, packageKind string
		if err := rows.Scan(
			&v.ID, &v.InstallationID, &v.KeyID, &v.FormatVersion, &v.Seats, &v.Edition, &v.Term,
			&v.IssuedAt, &v.ExpiresAt, &v.MaintenanceUntil, &v.RevokedAt, &v.RevokedReason,
			&v.RevokedBy, &v.IssuedBy, &v.IssuedByLabel, &v.Kind, &v.CreatedAt,
			&v.InstallationName, &v.CustomerID, &v.CustomerName, &v.LastCheckInAt,
			&v.Status, &v.DeliveryState, &prevSeats, &prevEdition, &packageKind,
		); err != nil {
			return GlobalLicensesPage{}, err
		}
		if packageKind != "" {
			v.ActionKind = packageActionKind(packageKind)
		} else {
			v.ActionKind = deriveActionKind(v.IssuedLicense, prevSeats, prevEdition)
		}
		page.Licenses = append(page.Licenses, v)
	}
	if err := rows.Err(); err != nil {
		return GlobalLicensesPage{}, err
	}
	return page, nil
}

func (s *PGStore) GetLicense(ctx context.Context, id string) (IssuedLicense, error) {
	l, err := scanLicense(s.pool.QueryRow(ctx, `SELECT `+licenseCols+` FROM license_issued WHERE id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return IssuedLicense{}, ErrNotFound
	}
	return l, mapPGErr(err)
}

func (s *PGStore) RevokeLicense(ctx context.Context, licenseID, reason string, actorID, actorLabel string, now time.Time) (IssuedLicense, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return IssuedLicense{}, err
	}
	defer tx.Rollback(ctx)

	// Lock the installation first: the revoke bookkeeping below (state, packages)
	// must serialize with concurrent issue/renew transactions.
	var lockedID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM license_installation WHERE id = (SELECT installation_id FROM license_issued WHERE id = $1::uuid) FOR UPDATE`, licenseID).
		Scan(&lockedID)
	if errors.Is(err, pgx.ErrNoRows) {
		return IssuedLicense{}, ErrNotFound
	}
	if err != nil {
		return IssuedLicense{}, mapPGErr(err)
	}

	var lic IssuedLicense
	var revAt *time.Time
	err = tx.QueryRow(ctx, `SELECT id::text, installation_id::text, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, revoked_at, revoked_reason, COALESCE(issued_by::text, ''), kind, created_at
		FROM license_issued WHERE id = $1::uuid FOR UPDATE`, licenseID).
		Scan(&lic.ID, &lic.InstallationID, &lic.KeyID, &lic.FormatVersion, &lic.Seats, &lic.Edition, &lic.Term, &lic.IssuedAt, &lic.ExpiresAt, &lic.MaintenanceUntil, &lic.SignedFile, &revAt, &lic.RevokedReason, &lic.IssuedBy, &lic.Kind, &lic.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return IssuedLicense{}, ErrNotFound
	}
	if err != nil {
		return IssuedLicense{}, mapPGErr(err)
	}
	if revAt != nil {
		return IssuedLicense{}, ErrAlreadyRevoked
	}
	reason = strings.TrimSpace(reason)
	if _, err := tx.Exec(ctx, `UPDATE license_issued SET revoked_at = $2, revoked_reason = $3, revoked_by = NULLIF($4, '')::uuid WHERE id = $1::uuid`,
		licenseID, now, reason, actorID); err != nil {
		return IssuedLicense{}, err
	}
	lic.RevokedAt = &now
	lic.RevokedReason = reason
	lic.RevokedBy = actorID

	// A server on a v3 package set is licensed by that set; a license_issued row there is a
	// leftover and revoking it touches only that row. Cancelling the whole server is done by
	// voiding its packages.
	setFormat, err := latestSetFormatTx(ctx, tx, lic.InstallationID)
	if err != nil {
		return IssuedLicense{}, err
	}

	var latestID, latestTerm string
	var latestExp, latestRev *time.Time
	err = tx.QueryRow(ctx, `SELECT id::text, term, expires_at, revoked_at
		FROM license_issued
		WHERE installation_id = $1::uuid
		ORDER BY issued_at DESC, created_at DESC, (revoked_at IS NULL) DESC, id DESC
		LIMIT 1`, lic.InstallationID).Scan(&latestID, &latestTerm, &latestExp, &latestRev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return IssuedLicense{}, mapPGErr(err)
	}
	if err == nil && latestID == lic.ID && setFormat < license.SetFormatVersion {
		authState := computeAuthoritativeLicenseState(&IssuedLicense{
			ID: latestID, Term: latestTerm, ExpiresAt: latestExp, RevokedAt: latestRev,
		}, now)
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET license_state = $2, updated_at = $3 WHERE id = $1::uuid`, lic.InstallationID, authState, now); err != nil {
			return IssuedLicense{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE license_package SET ended_at = $2, ended_reason = 'void', ended_by = NULLIF($3, '')::uuid, updated_at = $2
			WHERE installation_id = $1::uuid AND ended_at IS NULL`, lic.InstallationID, now, actorID); err != nil {
			return IssuedLicense{}, mapPGErr(err)
		}
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.revoke", "license", lic.ID, map[string]any{
		"installation_id": lic.InstallationID, "reason": reason,
	}); err != nil {
		return IssuedLicense{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return IssuedLicense{}, err
	}
	return lic, nil
}

// RedeemRegistrationCode atomically claims a one-time registration code and records (or
// re-registers) the caller's installation identity. The code row is locked FOR UPDATE so at
// most one claim succeeds; the installation write uses ON CONFLICT (id) so a first write is
// atomic even when no row exists yet, and a rejected customer/key leaves the code unconsumed.
func (s *PGStore) RedeemRegistrationCode(ctx context.Context, codeHash string, payload RegistrationPayload, clientIP string, now time.Time) (Installation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Installation{}, err
	}
	defer tx.Rollback(ctx)

	var rc RegistrationCode
	err = tx.QueryRow(ctx, `SELECT id::text, customer_id::text, label, expires_at, used_at, COALESCE(used_by_installation_id::text, ''), revoked_at, created_at
		FROM license_registration_code WHERE code_hash = $1 FOR UPDATE`, codeHash).
		Scan(&rc.ID, &rc.CustomerID, &rc.Label, &rc.ExpiresAt, &rc.UsedAt, &rc.UsedByInstallationID, &rc.RevokedAt, &rc.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Installation{}, ErrNotFound
	}
	if err != nil {
		return Installation{}, err
	}
	if rc.UsedAt != nil {
		return Installation{}, ErrCodeUsed
	}
	if rc.RevokedAt != nil {
		return Installation{}, ErrCodeRevoked
	}
	if !now.Before(rc.ExpiresAt) {
		return Installation{}, ErrCodeExpired
	}

	var custName string
	var custActive bool
	if err := tx.QueryRow(ctx, `SELECT name, active FROM license_customer WHERE id = $1::uuid`, rc.CustomerID).Scan(&custName, &custActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Installation{}, ErrNotFound
		}
		return Installation{}, mapPGErr(err)
	}
	if !custActive {
		return Installation{}, ErrCustomerInactive
	}

	instID := ids.Normalize(payload.InstanceID)
	if !ids.IsUUID(instID) {
		return Installation{}, ErrNotFound
	}
	newFP := strings.ToLower(strings.TrimSpace(payload.KeyFingerprint))

	// One statement covers both first writes and re-registrations: the primary-key conflict
	// target makes concurrent first writes atomic even though no row exists to lock, and the
	// guarded DO UPDATE keeps the record bound to its original customer and key material.
	// A zero-row result means the guard rejected the claim, translated below into the precise
	// domain error; the deferred rollback then leaves the code unconsumed.
	tag, err := tx.Exec(ctx, `INSERT INTO license_installation
			(id, customer_id, name, platform, region, public_key, key_fingerprint, server_version, license_state, last_ip,
			 last_registration_at, last_registration_status, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, 'unlicensed', $9, $10, 'succeeded', $10, $10)
		ON CONFLICT (id) DO UPDATE SET
			name = COALESCE(NULLIF(EXCLUDED.name, ''), license_installation.name),
			platform = COALESCE(NULLIF(EXCLUDED.platform, ''), license_installation.platform),
			region = COALESCE(NULLIF(EXCLUDED.region, ''), license_installation.region),
			server_version = COALESCE(NULLIF(EXCLUDED.server_version, ''), license_installation.server_version),
			last_ip = EXCLUDED.last_ip,
			last_registration_at = EXCLUDED.last_registration_at,
			last_registration_status = EXCLUDED.last_registration_status,
			updated_at = EXCLUDED.updated_at
		WHERE license_installation.customer_id = EXCLUDED.customer_id
			AND lower(license_installation.key_fingerprint) = lower(EXCLUDED.key_fingerprint)`,
		instID, rc.CustomerID, strings.TrimSpace(payload.Name), strings.TrimSpace(payload.Platform), strings.TrimSpace(payload.Region),
		strings.TrimSpace(payload.PublicKey), newFP, strings.TrimSpace(payload.ServerVersion), clientIP, now)
	if err != nil {
		return Installation{}, mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		var existingCustomerID, existingFP string
		if err := tx.QueryRow(ctx, `SELECT customer_id::text, key_fingerprint FROM license_installation WHERE id = $1::uuid`, instID).
			Scan(&existingCustomerID, &existingFP); err == nil {
			if existingCustomerID != rc.CustomerID {
				return Installation{}, ErrCustomerMismatch
			}
			return Installation{}, ErrInstallationKeyMismatch
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return Installation{}, mapPGErr(err)
		}
		return Installation{}, ErrInstallationKeyMismatch
	}

	if _, err := tx.Exec(ctx, `UPDATE license_registration_code SET used_at = $2, used_by_installation_id = $3::uuid WHERE id = $1::uuid`,
		rc.ID, now, instID); err != nil {
		return Installation{}, err
	}
	if err := insertAuditTx(ctx, tx, now, "installation", instID, strings.TrimSpace(payload.Name), "installation.register", "installation", instID, map[string]any{
		"customer_id": rc.CustomerID, "customer_name": custName, "code_id": rc.ID, "code_prefix": registrationCodePrefix(rc.ID), "client_ip": clientIP,
	}); err != nil {
		return Installation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Installation{}, err
	}
	return s.GetInstallation(ctx, instID, now)
}

func (s *PGStore) ListRegistrationCodes(ctx context.Context) ([]RegistrationCode, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id::text, r.customer_id::text, c.name, r.code_hash, r.label, r.expires_at,
			r.used_at, COALESCE(r.used_by_installation_id::text, ''), r.revoked_at, COALESCE(r.created_by::text, ''), r.created_at
		FROM license_registration_code r
		JOIN license_customer c ON c.id = r.customer_id
		ORDER BY r.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RegistrationCode{}
	for rows.Next() {
		var rc RegistrationCode
		if err := rows.Scan(&rc.ID, &rc.CustomerID, &rc.CustomerName, &rc.CodeHash, &rc.Label, &rc.ExpiresAt,
			&rc.UsedAt, &rc.UsedByInstallationID, &rc.RevokedAt, &rc.CreatedBy, &rc.CreatedAt); err != nil {
			return nil, err
		}
		rc.CodePrefix = registrationCodePrefix(rc.ID)
		out = append(out, rc)
	}
	return out, rows.Err()
}

func (s *PGStore) CreateRegistrationCode(ctx context.Context, in RegistrationCodeCreate, now time.Time) (RegistrationCode, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RegistrationCode{}, err
	}
	defer tx.Rollback(ctx)
	var custName string
	var custActive bool
	if err := tx.QueryRow(ctx, `SELECT name, active FROM license_customer WHERE id = $1::uuid`, in.CustomerID).Scan(&custName, &custActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RegistrationCode{}, ErrNotFound
		}
		return RegistrationCode{}, mapPGErr(err)
	}
	if !custActive {
		return RegistrationCode{}, ErrCustomerInactive
	}
	id := newUUIDString()
	var rc RegistrationCode
	err = tx.QueryRow(ctx, `INSERT INTO license_registration_code
		(id, customer_id, code_hash, code_prefix, label, expires_at, created_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8)
		RETURNING id::text, customer_id::text, label, expires_at, COALESCE(created_by::text, ''), created_at`,
		id, in.CustomerID, in.CodeHash, registrationCodePrefix(id), strings.TrimSpace(in.Label), in.ExpiresAt, in.CreatedBy, now).
		Scan(&rc.ID, &rc.CustomerID, &rc.Label, &rc.ExpiresAt, &rc.CreatedBy, &rc.CreatedAt)
	if err != nil {
		return RegistrationCode{}, mapPGErr(err)
	}
	rc.CodePrefix = registrationCodePrefix(rc.ID)
	rc.CustomerName = custName
	if err := insertAuditTx(ctx, tx, now, "operator", in.CreatedBy, in.ActorLabel, "registration_code.create", "registration_code", rc.ID, map[string]any{
		"customer_id": rc.CustomerID, "customer_name": custName, "code_prefix": rc.CodePrefix, "expires_at": rc.ExpiresAt,
	}); err != nil {
		return RegistrationCode{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RegistrationCode{}, err
	}
	return rc, nil
}

func (s *PGStore) RevokeRegistrationCode(ctx context.Context, id, actorID, actorLabel string, now time.Time) (RegistrationCode, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RegistrationCode{}, err
	}
	defer tx.Rollback(ctx)
	var rc RegistrationCode
	err = tx.QueryRow(ctx, `SELECT id::text, customer_id::text, label, expires_at, used_at, revoked_at, created_at
		FROM license_registration_code WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&rc.ID, &rc.CustomerID, &rc.Label, &rc.ExpiresAt, &rc.UsedAt, &rc.RevokedAt, &rc.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return RegistrationCode{}, ErrNotFound
	}
	if err != nil {
		return RegistrationCode{}, mapPGErr(err)
	}
	if rc.RevokedAt != nil {
		return RegistrationCode{}, ErrAlreadyRevoked
	}
	if rc.UsedAt != nil {
		return RegistrationCode{}, ErrCodeUsed
	}
	if _, err := tx.Exec(ctx, `UPDATE license_registration_code SET revoked_at = $2 WHERE id = $1::uuid`, id, now); err != nil {
		return RegistrationCode{}, err
	}
	rc.RevokedAt = &now
	rc.CodePrefix = registrationCodePrefix(rc.ID)
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "registration_code.revoke", "registration_code", rc.ID, map[string]any{"code_prefix": rc.CodePrefix}); err != nil {
		return RegistrationCode{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RegistrationCode{}, err
	}
	return rc, nil
}

func (s *PGStore) ClearDuplicateWarning(ctx context.Context, instID, actorID, actorLabel string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE license_installation SET duplicate_warning = false, duplicate_warning_reason = '', duplicate_warning_at = NULL, updated_at = $2 WHERE id = $1::uuid`, instID, now)
	if err != nil {
		return mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "installation.clear_duplicate_warning", "installation", instID, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PGStore) ListActivationCodes(ctx context.Context) ([]ActivationCode, error) {
	rows, err := s.pool.Query(ctx, `SELECT a.id::text, a.customer_id::text, c.name, a.code_prefix, a.label, a.seats, a.edition, a.term,
			a.duration_months, a.expires_at, a.used_at, COALESCE(a.used_by_installation_id::text, ''), a.revoked_at, COALESCE(a.created_by::text, ''), a.created_at
		FROM license_activation_code a
		JOIN license_customer c ON c.id = a.customer_id
		ORDER BY a.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivationCode{}
	for rows.Next() {
		var ac ActivationCode
		if err := rows.Scan(&ac.ID, &ac.CustomerID, &ac.CustomerName, &ac.CodePrefix, &ac.Label, &ac.Seats, &ac.Edition, &ac.Term,
			&ac.DurationMonths, &ac.ExpiresAt, &ac.UsedAt, &ac.UsedByInstallationID, &ac.RevokedAt, &ac.CreatedBy, &ac.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ac)
	}
	return out, rows.Err()
}

func (s *PGStore) CreateActivationCode(ctx context.Context, in ActivationCodeCreate, now time.Time) (ActivationCode, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ActivationCode{}, err
	}
	defer tx.Rollback(ctx)
	var custName string
	var custActive bool
	if err := tx.QueryRow(ctx, `SELECT name, active FROM license_customer WHERE id = $1::uuid`, in.CustomerID).Scan(&custName, &custActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ActivationCode{}, ErrNotFound
		}
		return ActivationCode{}, mapPGErr(err)
	}
	if !custActive {
		return ActivationCode{}, ErrCustomerInactive
	}
	id := newUUIDString()
	var ac ActivationCode
	err = tx.QueryRow(ctx, `INSERT INTO license_activation_code
		(id, customer_id, code_hash, code_prefix, label, seats, edition, term, duration_months, expires_at, created_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, '')::uuid, $12)
		RETURNING id::text, customer_id::text, code_prefix, label, seats, edition, term, duration_months, expires_at, COALESCE(created_by::text, ''), created_at`,
		id, in.CustomerID, in.CodeHash, in.CodePrefix, strings.TrimSpace(in.Label), in.Seats, in.Edition, in.Term, in.DurationMonths, in.ExpiresAt, in.CreatedBy, now).
		Scan(&ac.ID, &ac.CustomerID, &ac.CodePrefix, &ac.Label, &ac.Seats, &ac.Edition, &ac.Term, &ac.DurationMonths, &ac.ExpiresAt, &ac.CreatedBy, &ac.CreatedAt)
	if err != nil {
		return ActivationCode{}, mapPGErr(err)
	}
	ac.CustomerName = custName
	if err := insertAuditTx(ctx, tx, now, "operator", in.CreatedBy, in.ActorLabel, "activation_code.create", "activation_code", ac.ID, map[string]any{
		"customer_id": ac.CustomerID, "customer_name": custName, "seats": ac.Seats, "edition": ac.Edition, "term": ac.Term, "code_prefix": ac.CodePrefix,
	}); err != nil {
		return ActivationCode{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ActivationCode{}, err
	}
	return ac, nil
}

func (s *PGStore) RevokeActivationCode(ctx context.Context, id, actorID, actorLabel string, now time.Time) (ActivationCode, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ActivationCode{}, err
	}
	defer tx.Rollback(ctx)
	var ac ActivationCode
	err = tx.QueryRow(ctx, `SELECT id::text, customer_id::text, code_prefix, label, seats, edition, term, duration_months, expires_at, used_at, revoked_at, created_at
		FROM license_activation_code WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&ac.ID, &ac.CustomerID, &ac.CodePrefix, &ac.Label, &ac.Seats, &ac.Edition, &ac.Term, &ac.DurationMonths, &ac.ExpiresAt, &ac.UsedAt, &ac.RevokedAt, &ac.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ActivationCode{}, ErrNotFound
	}
	if err != nil {
		return ActivationCode{}, mapPGErr(err)
	}
	if ac.RevokedAt != nil {
		return ActivationCode{}, ErrAlreadyRevoked
	}
	if ac.UsedAt != nil {
		return ActivationCode{}, ErrCodeUsed
	}
	if _, err := tx.Exec(ctx, `UPDATE license_activation_code SET revoked_at = $2 WHERE id = $1::uuid`, id, now); err != nil {
		return ActivationCode{}, err
	}
	ac.RevokedAt = &now
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "activation_code.revoke", "activation_code", ac.ID, map[string]any{"code_prefix": ac.CodePrefix}); err != nil {
		return ActivationCode{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ActivationCode{}, err
	}
	return ac, nil
}

func (s *PGStore) RedeemActivationCode(ctx context.Context, codeHash string, payload ActivationPayload, clientIP string, now time.Time, issueFn func(code ActivationCode) (IssuedLicense, error)) (Installation, IssuedLicense, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	defer tx.Rollback(ctx)

	var ac ActivationCode
	err = tx.QueryRow(ctx, `SELECT id::text, customer_id::text, code_prefix, label, seats, edition, term, duration_months, expires_at, used_at, revoked_at, created_at
		FROM license_activation_code WHERE code_hash = $1 FOR UPDATE`, codeHash).
		Scan(&ac.ID, &ac.CustomerID, &ac.CodePrefix, &ac.Label, &ac.Seats, &ac.Edition, &ac.Term, &ac.DurationMonths, &ac.ExpiresAt, &ac.UsedAt, &ac.RevokedAt, &ac.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Installation{}, IssuedLicense{}, ErrNotFound
	}
	if err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	if ac.UsedAt != nil {
		return Installation{}, IssuedLicense{}, ErrCodeUsed
	}
	if ac.RevokedAt != nil {
		return Installation{}, IssuedLicense{}, ErrCodeRevoked
	}
	if now.After(ac.ExpiresAt) {
		return Installation{}, IssuedLicense{}, ErrCodeExpired
	}

	var custActive bool
	if err := tx.QueryRow(ctx, `SELECT active FROM license_customer WHERE id = $1::uuid`, ac.CustomerID).Scan(&custActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Installation{}, IssuedLicense{}, ErrNotFound
		}
		return Installation{}, IssuedLicense{}, mapPGErr(err)
	}
	if !custActive {
		return Installation{}, IssuedLicense{}, ErrCustomerInactive
	}

	// Immutable binding: reject activation for an existing installation if customer or key fingerprint differs.
	newFP := strings.ToLower(strings.TrimSpace(payload.KeyFingerprint))
	var existingCustomerID, existingFP string
	err = tx.QueryRow(ctx, `SELECT customer_id::text, key_fingerprint FROM license_installation WHERE id = $1::uuid FOR UPDATE`, payload.InstanceID).
		Scan(&existingCustomerID, &existingFP)
	if err == nil {
		if existingCustomerID != ac.CustomerID {
			return Installation{}, IssuedLicense{}, ErrCustomerMismatch
		}
		if !strings.EqualFold(existingFP, newFP) {
			return Installation{}, IssuedLicense{}, ErrInstallationKeyMismatch
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Installation{}, IssuedLicense{}, mapPGErr(err)
	}

	lic, err := issueFn(ac)
	if err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	lic.ID = newUUIDString()
	lic.InstallationID = payload.InstanceID
	lic.CreatedAt = now
	authState := computeAuthoritativeLicenseState(&lic, now)

	tag, err := tx.Exec(ctx, `INSERT INTO license_installation
		(id, customer_id, name, platform, region, public_key, key_fingerprint, server_version, license_state, last_ip, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)
		ON CONFLICT (id) DO UPDATE SET
			name = COALESCE(NULLIF(EXCLUDED.name, ''), license_installation.name),
			platform = COALESCE(NULLIF(EXCLUDED.platform, ''), license_installation.platform),
			region = COALESCE(NULLIF(EXCLUDED.region, ''), license_installation.region),
			server_version = COALESCE(NULLIF(EXCLUDED.server_version, ''), license_installation.server_version),
			license_state = EXCLUDED.license_state,
			last_ip = EXCLUDED.last_ip,
			updated_at = EXCLUDED.updated_at
		WHERE license_installation.customer_id = EXCLUDED.customer_id
			AND lower(license_installation.key_fingerprint) = lower(EXCLUDED.key_fingerprint)`,
		payload.InstanceID, ac.CustomerID, strings.TrimSpace(payload.Name), strings.TrimSpace(payload.Platform), strings.TrimSpace(payload.Region),
		strings.TrimSpace(payload.PublicKey), newFP, strings.TrimSpace(payload.ServerVersion),
		authState, clientIP, now)
	if err != nil {
		return Installation{}, IssuedLicense{}, mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		if err := tx.QueryRow(ctx, `SELECT customer_id::text, key_fingerprint FROM license_installation WHERE id = $1::uuid`, payload.InstanceID).
			Scan(&existingCustomerID, &existingFP); err == nil {
			if existingCustomerID != ac.CustomerID {
				return Installation{}, IssuedLicense{}, ErrCustomerMismatch
			}
			return Installation{}, IssuedLicense{}, ErrInstallationKeyMismatch
		}
		return Installation{}, IssuedLicense{}, ErrInstallationKeyMismatch
	}
	if _, err := tx.Exec(ctx, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12)`,
		lic.ID, lic.InstallationID, lic.KeyID, lic.FormatVersion, lic.Seats, lic.Edition, lic.Term,
		lic.IssuedAt, lic.ExpiresAt, lic.MaintenanceUntil, string(lic.SignedFile), now); err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE license_activation_code SET used_at = $2, used_by_installation_id = $3::uuid WHERE id = $1::uuid`,
		ac.ID, now, payload.InstanceID); err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	if err := insertAuditTx(ctx, tx, now, "installation", payload.InstanceID, payload.Name, "installation.activate", "installation", payload.InstanceID, map[string]any{
		"customer_id": ac.CustomerID, "code_prefix": ac.CodePrefix, "license_id": lic.ID, "client_ip": clientIP,
	}); err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Installation{}, IssuedLicense{}, err
	}
	inst, err := s.GetInstallation(ctx, payload.InstanceID, now)
	return inst, lic, err
}

func (s *PGStore) ListCustomerInstallations(ctx context.Context, customerID string, now time.Time) ([]Installation, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+installationSelectCols+` `+installationSelectJoins+` WHERE i.customer_id = $1::uuid ORDER BY i.created_at DESC, i.id`, customerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Installation{}
	for rows.Next() {
		inst, err := scanInstallationWithLatest(rows, now)
		if err != nil {
			return nil, err
		}
		out = append(out, enrichInstallation(inst, now))
	}
	return out, rows.Err()
}

// ListInstallationActivity returns the newest activity for one installation inside one
// customer. The customer predicate is part of the SQL statement, so a caller that passes a
// mismatched pair gets no rows even if it forgets to check first.
func (s *PGStore) ListInstallationActivity(ctx context.Context, instID, customerID string, limit int) ([]InstallationActivity, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT id, installation_id::text, customer_id::text, occurred_at, kind, summary,
			old_state, new_state, COALESCE(task_id::text, '')
		FROM license_installation_activity
		WHERE installation_id = $1::uuid AND customer_id = $2::uuid
		ORDER BY occurred_at DESC, id DESC
		LIMIT $3`, instID, customerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InstallationActivity{}
	for rows.Next() {
		var a InstallationActivity
		if err := rows.Scan(&a.ID, &a.InstallationID, &a.CustomerID, &a.OccurredAt, &a.Kind, &a.Summary,
			&a.OldState, &a.NewState, &a.TaskID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *PGStore) RecordCheckIn(ctx context.Context, payload CheckInPayload, clientIP string, now time.Time) (Installation, error) {
	return s.RecordCheckInWithTrustCaps(ctx, payload, clientIP, nil, now)
}

func (s *PGStore) RecordCheckInWithTrustCaps(ctx context.Context, payload CheckInPayload, clientIP string, caps *VerifiedTrustCaps, now time.Time) (Installation, error) {
	res, err := s.RecordCheckInWithCaps(ctx, payload, clientIP, caps, nil, now, nil, nil)
	return res.Installation, err
}

func (s *PGStore) RecordCheckInWithCaps(ctx context.Context, payload CheckInPayload, clientIP string, caps *VerifiedTrustCaps, licCaps *VerifiedLicenseCaps, now time.Time, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner) (CheckInStoreResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CheckInStoreResult{}, err
	}
	defer tx.Rollback(ctx)

	var prevIP, keyFP string
	var prevCheckin, prevDupAt *time.Time
	var prevDupWarn, prevSupportsV3, prevLegacyOnV3 bool
	var prevLastSeq int64
	var prevHealthRaw, prevCurRaw []byte
	err = tx.QueryRow(ctx, `SELECT last_ip, last_checkin_at, duplicate_warning, duplicate_warning_at, last_health_json, current_snapshot,
			key_fingerprint, supports_v3, last_sequence, legacy_mdm_on_v3
		FROM license_installation WHERE id = $1::uuid FOR UPDATE`, payload.InstanceID).
		Scan(&prevIP, &prevCheckin, &prevDupWarn, &prevDupAt, &prevHealthRaw, &prevCurRaw,
			&keyFP, &prevSupportsV3, &prevLastSeq, &prevLegacyOnV3)
	if errors.Is(err, pgx.ErrNoRows) {
		return CheckInStoreResult{}, ErrNotFound
	}
	if err != nil {
		return CheckInStoreResult{}, mapPGErr(err)
	}

	var latestLic *IssuedLicense
	if lic, lerr := scanLicense(tx.QueryRow(ctx, `SELECT `+licenseCols+`
		FROM license_issued
		WHERE installation_id = $1::uuid
		ORDER BY issued_at DESC, created_at DESC, (revoked_at IS NULL) DESC, id DESC
		LIMIT 1`, payload.InstanceID)); lerr == nil {
		latestLic = &lic
	} else if !errors.Is(lerr, pgx.ErrNoRows) {
		return CheckInStoreResult{}, mapPGErr(lerr)
	}

	var latestSet *LicenseSetRecord
	if setRec, serr := scanLicenseSetRow(tx.QueryRow(ctx, `SELECT `+licenseSetCols+`
		FROM license_license_set
		WHERE installation_id = $1::uuid
		ORDER BY sequence DESC
		LIMIT 1`, payload.InstanceID)); serr == nil {
		latestSet = &setRec
	} else if !errors.Is(serr, pgx.ErrNoRows) {
		return CheckInStoreResult{}, mapPGErr(serr)
	}

	var res CheckInStoreResult
	supportsV3 := prevSupportsV3
	legacyOnV3 := prevLegacyOnV3
	lastSeq := prevLastSeq
	var mdmSeq *int64
	var mdmSHA string
	var convertedAt *time.Time
	var graceForfeited *time.Time
	var authState string

	if licCaps != nil && licCaps.SupportsV3 {
		supportsV3 = true
		legacyOnV3 = false
		seqCopy := licCaps.InstalledSequence
		mdmSeq = &seqCopy
		mdmSHA = licCaps.InstalledSHA256

		// Direct conversion v2 -> v3 on first capable check-in (ADR 0066 §3.7).
		needsConvert := false
		var v2ToConvert *license.Payload
		var convertTrial bool
		if latestSet != nil && latestSet.FormatVersion == 2 && (latestLic == nil || latestLic.RevokedAt == nil) {
			var f license.File
			if json.Unmarshal(latestSet.SignedFile, &f) == nil && f.License.Edition != "" {
				lp := f.License
				v2ToConvert = &lp
				needsConvert = true
				convertTrial = latestLic != nil && latestLic.Kind == LicenseKindTrial
			}
		} else if latestSet == nil && latestLic != nil && latestLic.RevokedAt == nil && latestLic.FormatVersion == 2 {
			var f license.File
			if json.Unmarshal(latestLic.SignedFile, &f) == nil && f.License.Edition != "" {
				lp := f.License
				v2ToConvert = &lp
				needsConvert = true
				convertTrial = latestLic.Kind == LicenseKindTrial
			}
		}

		if needsConvert && v2ToConvert != nil && signerV3 != nil {
			pkg := license.LegacyV2Package(*v2ToConvert)
			if convertTrial {
				pkg.Kind = license.PackageKindTrial
				pkg.Edition = "essential"
				pkg.Term = "monthly"
			}
			// Reuse the projection row's id and issued_at: the kind must be final before the
			// lookup (a backfilled trial is stored as kind trial), and a rollback v2 artifact
			// carries issued_at = rollback time with the package's original (possibly past)
			// expires_at, which the signer rejects.
			var existingPkgID string
			var existingPkgIssuedAt *time.Time
			if perr := tx.QueryRow(ctx, `SELECT id::text, issued_at FROM license_package WHERE installation_id = $1::uuid AND ended_at IS NULL AND kind = $2 LIMIT 1`, payload.InstanceID, pkg.Kind).Scan(&existingPkgID, &existingPkgIssuedAt); perr == nil && existingPkgID != "" {
				pkg.PackageID = ids.Normalize(existingPkgID)
				if existingPkgIssuedAt != nil {
					pkg.IssuedAt = existingPkgIssuedAt.UTC()
				}
			}
			if convertTrial {
				exp := pkg.IssuedAt.AddDate(0, 1, 0)
				pkg.ExpiresAt = &exp
				pkg.MaintenanceUntil = nil
			}
			newSeq := NextSequence(lastSeq, mdmSeq)
			sf, raw, keyID, serr := signerV3(payload.InstanceID, keyFP, []license.Package{pkg}, newSeq, now)
			if serr != nil {
				return CheckInStoreResult{}, serr
			}
			setRec := LicenseSetRecord{
				ID: newUUIDString(), InstallationID: ids.Normalize(payload.InstanceID), Sequence: sf.Set.Sequence,
				KeyID: keyID, FormatVersion: license.SetFormatVersion, IssuedAt: sf.Set.IssuedAt,
				SignedFile: raw, SHA256: license.SetHash(sf.Set), Reason: "convert_v3", CreatedAt: now.UTC(),
			}
			if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, created_at)
				VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, $10)`,
				setRec.ID, setRec.InstallationID, setRec.Sequence, setRec.KeyID, setRec.FormatVersion, setRec.IssuedAt, string(setRec.SignedFile), setRec.SHA256, setRec.Reason, setRec.CreatedAt); err != nil {
				return CheckInStoreResult{}, mapPGErr(err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO license_package
				(id, installation_id, kind, seats, edition, term, issued_at, expires_at, maintenance_until,
				 ended_reason, created_set_id, updated_set_id, created_at, updated_at)
				VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, '', $10::uuid, $10::uuid, $11, $11)
				ON CONFLICT (id) DO UPDATE SET
					kind = EXCLUDED.kind, seats = EXCLUDED.seats, edition = EXCLUDED.edition, term = EXCLUDED.term,
					issued_at = EXCLUDED.issued_at, expires_at = EXCLUDED.expires_at, maintenance_until = EXCLUDED.maintenance_until,
					updated_set_id = EXCLUDED.updated_set_id, updated_at = EXCLUDED.updated_at
				WHERE license_package.installation_id = EXCLUDED.installation_id AND license_package.ended_at IS NULL`,
				pkg.PackageID, ids.Normalize(payload.InstanceID), pkg.Kind, pkg.Seats, pkg.Edition, pkg.Term, pkg.IssuedAt, pkg.ExpiresAt, pkg.MaintenanceUntil, setRec.ID, now.UTC()); err != nil {
				return CheckInStoreResult{}, mapPGErr(err)
			}
			lastSeq = setRec.Sequence
			latestSet = &setRec
			tConv := now.UTC()
			convertedAt = &tConv
			graceForfeited = license.LegacyGraceForfeitedUntil(*v2ToConvert, now)
			authState = computeAuthoritativeSetState(sf.Set, now)
			if err := insertAuditTx(ctx, tx, now, "system", "", "system:checkin", "license.convert_v3", "installation", payload.InstanceID, map[string]any{
				"set_id":                setRec.ID,
				"sequence":              setRec.Sequence,
				"package_id":            pkg.PackageID,
				"seats":                 pkg.Seats,
				"edition":               pkg.Edition,
				"term":                  pkg.Term,
				"expires_at":            pkg.ExpiresAt,
				"grace_forfeited_until": graceForfeited,
				"resulting_state":       authState,
			}); err != nil {
				return CheckInStoreResult{}, err
			}
			res.License = setRec.SignedFile
			seqOut := setRec.Sequence
			res.LicenseSequence = &seqOut
			res.LicenseSHA256 = setRec.SHA256
		} else if latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion && !revokedLicenseActive(latestLic, latestSet) {
			if s, serr := decodeStoredSet(latestSet.SignedFile); serr == nil {
				authState = computeAuthoritativeSetState(s, now)
			} else {
				authState = "expired"
			}
			if licCaps.InstalledSequence <= latestSet.Sequence {
				res.License = latestSet.SignedFile
				seqOut := latestSet.Sequence
				res.LicenseSequence = &seqOut
				res.LicenseSHA256 = latestSet.SHA256
			}
			if licCaps.InstalledSequence == latestSet.Sequence && licCaps.InstalledSHA256 != "" && latestSet.SHA256 != "" && !strings.EqualFold(licCaps.InstalledSHA256, latestSet.SHA256) {
				if err := insertAuditTx(ctx, tx, now, "installation", payload.InstanceID, payload.InstanceID, "license.set_conflict", "installation", payload.InstanceID, map[string]any{
					"sequence": latestSet.Sequence, "ls_sha256": latestSet.SHA256, "mdm_sha256": licCaps.InstalledSHA256,
				}); err != nil {
					return CheckInStoreResult{}, err
				}
			}
			if licCaps.InstalledSequence > latestSet.Sequence {
				if err := insertAuditTx(ctx, tx, now, "installation", payload.InstanceID, payload.InstanceID, "license.mdm_ahead", "installation", payload.InstanceID, map[string]any{
					"server_sequence": latestSet.Sequence, "mdm_installed_sequence": licCaps.InstalledSequence,
				}); err != nil {
					return CheckInStoreResult{}, err
				}
			}
		} else if latestLic != nil {
			authState = computeAuthoritativeLicenseState(latestLic, now)
			if latestLic.RevokedAt != nil {
				res.Revoked = true
				res.RevokedAt = latestLic.RevokedAt
				res.RevokedReason = latestLic.RevokedReason
			} else if licenseMatchesInstallation(latestLic.SignedFile, payload.InstanceID, keyFP) {
				res.License = latestLic.SignedFile
			}
		} else {
			authState = "unlicensed"
		}
	} else {
		// Legacy MDM check-in (no X-Cendoryx-License-Caps or no v3 support).
		if revokedLicenseActive(latestLic, latestSet) {
			authState = "revoked"
			res.Revoked = true
			res.RevokedAt = latestLic.RevokedAt
			res.RevokedReason = latestLic.RevokedReason
		} else if latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion {
			// Load active packages to decide between legacy_mdm_on_v3 block vs supported v2 rollback (ADR 0066 §3.6 no. 5).
			pkgRows, perr := tx.Query(ctx, `SELECT `+licensePackageCols+` FROM license_package WHERE installation_id = $1::uuid AND ended_at IS NULL`, payload.InstanceID)
			if perr != nil {
				return CheckInStoreResult{}, mapPGErr(perr)
			}
			var activePkgs []LicensePackageRecord
			for pkgRows.Next() {
				p, serr := scanLicensePackageRow(pkgRows)
				if serr != nil {
					pkgRows.Close()
					return CheckInStoreResult{}, serr
				}
				activePkgs = append(activePkgs, p)
			}
			if rerr := pkgRows.Err(); rerr != nil {
				pkgRows.Close()
				return CheckInStoreResult{}, rerr
			}
			pkgRows.Close()

			if len(activePkgs) == 1 && activePkgs[0].Kind == license.PackageKindBase && signerV2 != nil {
				p := activePkgs[0]
				lp := license.Payload{
					FormatVersion:          2,
					InstanceID:             ids.Normalize(payload.InstanceID),
					InstanceKeyFingerprint: strings.ToLower(strings.TrimSpace(keyFP)),
					Seats:                  p.Seats,
					Edition:                p.Edition,
					Term:                   p.Term,
					IssuedAt:               now.UTC(),
					ExpiresAt:              utcTimePtr(p.ExpiresAt),
					MaintenanceUntil:       utcTimePtr(p.MaintenanceUntil),
				}
				lf, raw, keyID, serr := signerV2(lp)
				if serr != nil {
					return CheckInStoreResult{}, serr
				}
				licKind := ""
				if p.Kind == license.PackageKindTrial {
					licKind = LicenseKindTrial
				}
				v2Lic := IssuedLicense{
					ID: newUUIDString(), InstallationID: ids.Normalize(payload.InstanceID), KeyID: keyID, FormatVersion: 2,
					Seats: lf.License.Seats, Edition: lf.License.Edition, Term: lf.License.Term,
					IssuedAt: lf.License.IssuedAt, ExpiresAt: lf.License.ExpiresAt, MaintenanceUntil: lf.License.MaintenanceUntil,
					SignedFile: raw, Kind: licKind, CreatedAt: now.UTC(),
				}
				if _, err := tx.Exec(ctx, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, kind, created_at)
					VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13)`,
					v2Lic.ID, v2Lic.InstallationID, v2Lic.KeyID, v2Lic.FormatVersion, v2Lic.Seats, v2Lic.Edition, v2Lic.Term,
					v2Lic.IssuedAt, v2Lic.ExpiresAt, v2Lic.MaintenanceUntil, string(v2Lic.SignedFile), v2Lic.Kind, v2Lic.CreatedAt); err != nil {
					return CheckInStoreResult{}, mapPGErr(err)
				}
				seq := NextSequence(lastSeq, nil)
				v2Set := LicenseSetRecord{
					ID: newUUIDString(), InstallationID: ids.Normalize(payload.InstanceID), Sequence: seq,
					KeyID: keyID, FormatVersion: 2, IssuedAt: lf.License.IssuedAt,
					SignedFile: raw, SHA256: license.LegacyV2CanonicalSHA256(lf.License), Reason: "rollback_v2", CreatedAt: now.UTC(),
				}
				if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, created_at)
					VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, $10)`,
					v2Set.ID, v2Set.InstallationID, v2Set.Sequence, v2Set.KeyID, v2Set.FormatVersion, v2Set.IssuedAt, string(v2Set.SignedFile), v2Set.SHA256, v2Set.Reason, v2Set.CreatedAt); err != nil {
					return CheckInStoreResult{}, mapPGErr(err)
				}
				lastSeq = seq
				supportsV3 = false
				legacyOnV3 = false
				authState = computeAuthoritativeLicenseState(&v2Lic, now)
				if err := insertAuditTx(ctx, tx, now, "system", "", "system:checkin", "license.rollback_v2", "installation", payload.InstanceID, map[string]any{
					"license_id": v2Lic.ID, "set_id": v2Set.ID, "sequence": v2Set.Sequence, "package_id": p.ID,
				}); err != nil {
					return CheckInStoreResult{}, err
				}
				res.License = v2Lic.SignedFile
			} else {
				legacyOnV3 = true
				if s, serr := decodeStoredSet(latestSet.SignedFile); serr == nil {
					authState = computeAuthoritativeSetState(s, now)
				} else {
					authState = "expired"
				}
			}
		} else {
			supportsV3 = false
			legacyOnV3 = false
			authState = computeAuthoritativeLicenseState(latestLic, now)
			if latestLic != nil {
				if latestLic.RevokedAt != nil {
					res.Revoked = true
					res.RevokedAt = latestLic.RevokedAt
					res.RevokedReason = latestLic.RevokedReason
				} else if licenseMatchesInstallation(latestLic.SignedFile, payload.InstanceID, keyFP) {
					res.License = latestLic.SignedFile
				}
			}
		}
	}

	dupReason := ""
	var dupAt *time.Time
	shouldAuditDup := false
	if prevIP != "" && clientIP != "" && prevIP != clientIP && prevCheckin != nil && now.Sub(*prevCheckin) < RapidIPChangeWindow {
		dupReason = fmt.Sprintf("check-in IP changed rapidly (%s -> %s)", prevIP, clientIP)
		dupAt = &now
		// Coalesce rapid-IP flapping audits to at most once per hour while duplicate_warning remains active.
		if !prevDupWarn || prevDupAt == nil || now.Sub(*prevDupAt) >= time.Hour {
			shouldAuditDup = true
		}
	}

	var updAt *time.Time
	if rawUpd := strings.TrimSpace(payload.LastUpdateAt); rawUpd != "" {
		if ts, perr := time.Parse(time.RFC3339, rawUpd); perr == nil {
			u := ts.UTC()
			updAt = &u
		}
	}

	// Metadata-only inventory: only a health-bearing check-in can produce a new snapshot, so a
	// legacy payload leaves last_health_json and both snapshots untouched. Once a baseline
	// exists, a changed snapshot becomes the new previous_snapshot and appends one
	// checkin_diff activity row; an unchanged repeat adds nothing.
	healthJSON := prevHealthRaw
	var prevSnapshotJSON []byte // nil keeps the stored previous_snapshot
	var newSnapshotJSON []byte
	var diffOld, diffNew []byte
	hasBaseline := false
	var oldState InstallationSnapshot
	if len(prevCurRaw) > 0 && string(prevCurRaw) != "{}" {
		if err := json.Unmarshal(prevCurRaw, &oldState); err == nil {
			hasBaseline = true
		}
	}
	if payload.Health != nil {
		h, herr := json.Marshal(payload.Health)
		if herr != nil {
			return CheckInStoreResult{}, herr
		}
		healthJSON = h
		newState := checkInSnapshot(payload, caps)
		newState.LicenseState = authState
		encoded, herr := json.Marshal(newState)
		if herr != nil {
			return CheckInStoreResult{}, herr
		}
		newSnapshotJSON = encoded
		if hasBaseline && !snapshotsEqual(oldState, newState) {
			prevSnapshotJSON, _ = json.Marshal(oldState)
			diffOld = prevSnapshotJSON
			diffNew = encoded
		}
	}

	trustedKeyJSON := "[]"
	trustSource := ""
	var trustedKeysAt *time.Time
	if caps != nil {
		idsSlice := caps.TrustedKeyIDs
		if idsSlice == nil {
			idsSlice = []string{}
		}
		b, merr := json.Marshal(idsSlice)
		if merr != nil {
			return CheckInStoreResult{}, merr
		}
		trustedKeyJSON = string(b)
		trustSource = caps.TrustSource
		t := now.UTC()
		trustedKeysAt = &t
	}

	if _, err := tx.Exec(ctx, `UPDATE license_installation SET
		server_version = COALESCE(NULLIF($2, ''), server_version),
		agent_version = COALESCE(NULLIF($3, ''), agent_version),
		device_count = $4,
		seats_used = $5,
		license_state = $6,
		last_checkin_at = $7,
		last_ip = $8,
		duplicate_warning = CASE WHEN $9 THEN true ELSE duplicate_warning END,
		duplicate_warning_reason = CASE WHEN $9 THEN $10 ELSE duplicate_warning_reason END,
		duplicate_warning_at = CASE WHEN $9 THEN $11 ELSE duplicate_warning_at END,
		last_update_status = COALESCE(NULLIF($12, ''), last_update_status),
		last_update_version = COALESCE(NULLIF($13, ''), last_update_version),
		last_update_at = COALESCE($14, last_update_at),
		trusted_key_ids = $15::jsonb,
		trust_source = $16,
		trusted_keys_at = $17,
		last_health_json = $18::jsonb,
		previous_snapshot = COALESCE($19::jsonb, previous_snapshot),
		current_snapshot = COALESCE($20::jsonb, current_snapshot),
		installed_issued_at = COALESCE($21, installed_issued_at),
		supports_v3 = $22,
		last_sequence = GREATEST(last_sequence, $23),
		mdm_installed_sequence = COALESCE($24, mdm_installed_sequence),
		mdm_installed_sha256 = CASE WHEN $24 IS NOT NULL THEN $25 ELSE mdm_installed_sha256 END,
		legacy_mdm_on_v3 = $26,
		converted_v3_at = COALESCE(converted_v3_at, $27),
		grace_forfeited_until = COALESCE(grace_forfeited_until, $28),
		updated_at = $7
		WHERE id = $1::uuid`,
		payload.InstanceID, strings.TrimSpace(payload.ServerVersion), strings.TrimSpace(payload.AgentVersion),
		payload.DeviceCount, payload.SeatsUsed, authState, now, clientIP,
		shouldAuditDup, dupReason, dupAt,
		strings.TrimSpace(payload.LastUpdateStatus), strings.TrimSpace(payload.LastUpdateVersion), updAt,
		trustedKeyJSON, trustSource, trustedKeysAt, jsonOrEmptyObject(healthJSON), nullableJSON(prevSnapshotJSON), nullableJSON(newSnapshotJSON), parseInstalledIssuedAt(payload.InstalledIssuedAt),
		supportsV3, lastSeq, mdmSeq, mdmSHA, legacyOnV3, convertedAt, graceForfeited); err != nil {
		return CheckInStoreResult{}, err
	}
	if diffOld != nil {
		var custID string
		if err := tx.QueryRow(ctx, `SELECT customer_id::text FROM license_installation WHERE id = $1::uuid`, payload.InstanceID).Scan(&custID); err != nil {
			return CheckInStoreResult{}, mapPGErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO license_installation_activity
			(installation_id, customer_id, occurred_at, kind, summary, old_state, new_state)
			VALUES ($1::uuid, $2::uuid, $3, 'checkin_diff', 'Check-in changed reported state', $4::jsonb, $5::jsonb)`,
			payload.InstanceID, custID, now, string(diffOld), string(diffNew)); err != nil {
			return CheckInStoreResult{}, err
		}
	}
	if shouldAuditDup {
		if err := insertAuditTx(ctx, tx, now, "installation", payload.InstanceID, payload.InstanceID, "installation.duplicate_identity", "installation", payload.InstanceID, map[string]any{
			"reason": dupReason, "client_ip": clientIP,
		}); err != nil {
			return CheckInStoreResult{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return CheckInStoreResult{}, err
	}
	inst, err := s.GetInstallation(ctx, payload.InstanceID, now)
	if err != nil {
		return CheckInStoreResult{}, err
	}
	res.Installation = inst
	return res, nil
}

func (s *PGStore) UpdateInstallationTrustCaps(ctx context.Context, instID string, caps VerifiedTrustCaps, now time.Time) error {
	idsSlice := caps.TrustedKeyIDs
	if idsSlice == nil {
		idsSlice = []string{}
	}
	b, err := json.Marshal(idsSlice)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `UPDATE license_installation
		SET trusted_key_ids = $2::jsonb, trust_source = $3, trusted_keys_at = $4, updated_at = $4
		WHERE id = $1::uuid`,
		instID, string(b), caps.TrustSource, now.UTC())
	if err != nil {
		return mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PGStore) FlagDuplicateIdentity(ctx context.Context, instID, reason, clientIP string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE license_installation SET duplicate_warning = true, duplicate_warning_reason = $2, duplicate_warning_at = $3, updated_at = $3 WHERE id = $1::uuid`,
		instID, reason, now)
	if err != nil {
		return mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := insertAuditTx(ctx, tx, now, "installation", instID, instID, "installation.duplicate_identity", "installation", instID, map[string]any{
		"reason": reason, "client_ip": clientIP,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PGStore) RecordAudit(ctx context.Context, entry AuditEntry) error {
	details := entry.Details
	if len(details) == 0 {
		details = json.RawMessage(`{}`)
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO license_audit_log (occurred_at, actor_type, actor_id, actor_label, action, target_type, target_id, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb)`,
		entry.OccurredAt, entry.ActorType, entry.ActorID, entry.ActorLabel, entry.Action, entry.TargetType, entry.TargetID, string(details))
	return err
}

func (s *PGStore) ListAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `SELECT id, occurred_at, actor_type, actor_id, actor_label, action, target_type, target_id, details
		FROM license_audit_log ORDER BY occurred_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.OccurredAt, &e.ActorType, &e.ActorID, &e.ActorLabel, &e.Action, &e.TargetType, &e.TargetID, &e.Details); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PGStore) ReplaceAuthorityKeys(ctx context.Context, recs []AuthorityKeyRecord) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	now := time.Now().UTC()
	if _, err := tx.Exec(ctx, `UPDATE license_authority_key
		SET active = false,
			state = CASE WHEN state = 'active' THEN 'retired' ELSE state END,
			retired_at = CASE WHEN state = 'active' THEN COALESCE(retired_at, $1) ELSE retired_at END
		WHERE active = true OR state = 'active'`, now); err != nil {
		return err
	}
	for _, r := range recs {
		r = normalizeAuthorityKeyRecord(r)
		if _, err := tx.Exec(ctx, `INSERT INTO license_authority_key
			(key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (key_id) DO UPDATE SET
				public_key = EXCLUDED.public_key,
				private_key_sealed = EXCLUDED.private_key_sealed,
				active = EXCLUDED.active,
				state = EXCLUDED.state,
				min_mdm_version = EXCLUDED.min_mdm_version,
				prepared_at = EXCLUDED.prepared_at,
				activated_at = EXCLUDED.activated_at,
				retired_at = EXCLUDED.retired_at,
				revoked_at = EXCLUDED.revoked_at,
				created_at = EXCLUDED.created_at`,
			r.KeyID, r.PublicKey, r.PrivateKeySealed, r.Active, r.State, r.MinMDMVersion,
			r.PreparedAt, r.ActivatedAt, r.RetiredAt, r.RevokedAt, r.CreatedAt); err != nil {
			return mapPGErr(err)
		}
	}
	return tx.Commit(ctx)
}

func (s *PGStore) RecoverAuthorityAndSecrets(ctx context.Context, recs []AuthorityKeyRecord, box *secretbox.Box, resetUnreadableSecrets bool, now time.Time) (RecoveryResetReport, error) {
	if box == nil {
		return RecoveryResetReport{}, errors.New("master key box is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RecoveryResetReport{}, err
	}
	defer tx.Rollback(ctx)

	var completedAt *time.Time
	err = tx.QueryRow(ctx, `SELECT completed_at FROM license_setup_state WHERE singleton = true FOR UPDATE`).Scan(&completedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return RecoveryResetReport{}, err
	}

	byID := make(map[string]AuthorityKeyRecord, len(recs))
	var activeKeyID string
	for _, r := range recs {
		byID[r.KeyID] = r
		if r.Active {
			activeKeyID = r.KeyID
		}
	}

	// Lock existing authority keys and validate compatibility before any mutation.
	keyRows, err := tx.Query(ctx, `SELECT key_id, public_key, private_key_sealed FROM license_authority_key ORDER BY key_id FOR UPDATE`)
	if err != nil {
		return RecoveryResetReport{}, err
	}
	type existingKey struct {
		keyID, pub, sealed string
	}
	var existingKeys []existingKey
	for keyRows.Next() {
		var ek existingKey
		if err := keyRows.Scan(&ek.keyID, &ek.pub, &ek.sealed); err != nil {
			keyRows.Close()
			return RecoveryResetReport{}, err
		}
		existingKeys = append(existingKeys, ek)
	}
	if rerr := keyRows.Err(); rerr != nil {
		keyRows.Close()
		return RecoveryResetReport{}, rerr
	}
	keyRows.Close()

	for _, ek := range existingKeys {
		if inc, ok := byID[ek.keyID]; ok {
			if ek.pub != inc.PublicKey {
				var hasIssued bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM license_issued WHERE key_id = $1)`, ek.keyID).Scan(&hasIssued); err != nil {
					return RecoveryResetReport{}, err
				}
				if completedAt != nil || hasIssued {
					return RecoveryResetReport{}, fmt.Errorf("%w: key %s", ErrRecoveryKeyMismatch, ek.keyID)
				}
			}
		} else {
			if _, err := box.Open(ek.sealed, authorityKeyLabel(ek.keyID)); err != nil {
				return RecoveryResetReport{}, fmt.Errorf("%w: existing authority key %s is not in recovery pack and cannot be opened with current master key", ErrRecoveryKeyMismatch, ek.keyID)
			}
		}
	}

	// Inspect operator TOTP secrets and encrypted settings for readability under box.
	opRows, err := tx.Query(ctx, `SELECT id::text, email, totp_secret_sealed FROM license_operator ORDER BY created_at, email FOR UPDATE`)
	if err != nil {
		return RecoveryResetReport{}, err
	}
	type unreadableOp struct {
		id, email string
	}
	var unreadableOps []unreadableOp
	for opRows.Next() {
		var id, email, sealed string
		if err := opRows.Scan(&id, &email, &sealed); err != nil {
			opRows.Close()
			return RecoveryResetReport{}, err
		}
		if sealed == "" {
			continue
		}
		if _, err := box.Open(sealed, operatorTOTPLabel(email)); err != nil {
			unreadableOps = append(unreadableOps, unreadableOp{id: id, email: email})
		}
	}
	if rerr := opRows.Err(); rerr != nil {
		opRows.Close()
		return RecoveryResetReport{}, rerr
	}
	opRows.Close()

	setRows, err := tx.Query(ctx, `SELECT key, value FROM license_server_settings ORDER BY key FOR UPDATE`)
	if err != nil {
		return RecoveryResetReport{}, err
	}
	var unreadableSettings []string
	for setRows.Next() {
		var k string
		var v []byte
		if err := setRows.Scan(&k, &v); err != nil {
			setRows.Close()
			return RecoveryResetReport{}, err
		}
		if isUnreadableSealedSetting(k, v, box) {
			unreadableSettings = append(unreadableSettings, k)
		}
	}
	if rerr := setRows.Err(); rerr != nil {
		setRows.Close()
		return RecoveryResetReport{}, rerr
	}
	setRows.Close()
	sort.Strings(unreadableSettings)

	if (len(unreadableOps) > 0 || len(unreadableSettings) > 0) && !resetUnreadableSecrets {
		return RecoveryResetReport{}, fmt.Errorf("%w (%d operator 2FA secret(s), %d encrypted setting(s))",
			ErrUnreadableSecretsRequireReset, len(unreadableOps), len(unreadableSettings))
	}

	// All pre-checks passed; apply mutations atomically inside the same transaction.
	if _, err := tx.Exec(ctx, `UPDATE license_authority_key
		SET active = false,
			state = CASE WHEN state = 'active' THEN 'retired' ELSE state END,
			retired_at = CASE WHEN state = 'active' THEN COALESCE(retired_at, $1) ELSE retired_at END
		WHERE active = true OR state = 'active'`, now); err != nil {
		return RecoveryResetReport{}, err
	}
	for _, r := range recs {
		r = normalizeAuthorityKeyRecord(r)
		if _, err := tx.Exec(ctx, `INSERT INTO license_authority_key
			(key_id, public_key, private_key_sealed, active, state, min_mdm_version, prepared_at, activated_at, retired_at, revoked_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (key_id) DO UPDATE SET
				public_key = EXCLUDED.public_key,
				private_key_sealed = EXCLUDED.private_key_sealed,
				active = EXCLUDED.active,
				state = EXCLUDED.state,
				min_mdm_version = EXCLUDED.min_mdm_version,
				prepared_at = EXCLUDED.prepared_at,
				activated_at = EXCLUDED.activated_at,
				retired_at = EXCLUDED.retired_at,
				revoked_at = EXCLUDED.revoked_at,
				created_at = EXCLUDED.created_at`,
			r.KeyID, r.PublicKey, r.PrivateKeySealed, r.Active, r.State, r.MinMDMVersion,
			r.PreparedAt, r.ActivatedAt, r.RetiredAt, r.RevokedAt, r.CreatedAt); err != nil {
			return RecoveryResetReport{}, mapPGErr(err)
		}
	}

	report := RecoveryResetReport{
		ResetOperators:  make([]string, 0, len(unreadableOps)),
		ClearedSettings: append([]string{}, unreadableSettings...),
	}
	for _, op := range unreadableOps {
		if _, err := tx.Exec(ctx, `UPDATE license_operator SET totp_secret_sealed = '', totp_last_step = NULL, totp_deferred = false, updated_at = $2 WHERE id = $1::uuid`, op.id, now); err != nil {
			return RecoveryResetReport{}, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM license_operator_session WHERE operator_id = $1::uuid`, op.id); err != nil {
			return RecoveryResetReport{}, err
		}
		if err := insertAuditTx(ctx, tx, now, "cli", op.id, "restore-recovery-pack", "operator.2fa_reset", "operator", op.id, map[string]any{
			"email":  op.email,
			"reason": "recovery_new_master_key",
		}); err != nil {
			return RecoveryResetReport{}, err
		}
		report.ResetOperators = append(report.ResetOperators, op.email)
	}

	clearedJSON, _ := json.Marshal(sealedSetting{Sealed: ""})
	for _, k := range unreadableSettings {
		if _, err := tx.Exec(ctx, `UPDATE license_server_settings SET value = $2::jsonb, updated_by = 'restore-recovery-pack', updated_at = $3 WHERE key = $1`,
			k, string(clearedJSON), now); err != nil {
			return RecoveryResetReport{}, err
		}
	}

	if _, err := tx.Exec(ctx, `INSERT INTO license_setup_state (singleton, recovery_pack_downloaded_at)
		VALUES (true, $1)
		ON CONFLICT (singleton) DO UPDATE SET recovery_pack_downloaded_at = EXCLUDED.recovery_pack_downloaded_at`, now); err != nil {
		return RecoveryResetReport{}, err
	}

	tsJSON, _ := json.Marshal(now.UTC().Format(time.RFC3339))
	staleFalse, _ := json.Marshal(false)
	for k, val := range map[string][]byte{
		SettingLastRecoveryPackAt: tsJSON,
		SettingRecoveryPackStale:  staleFalse,
	} {
		if _, err := tx.Exec(ctx, `INSERT INTO license_server_settings (key, value, updated_by, updated_at)
			VALUES ($1, $2::jsonb, 'restore-recovery-pack', $3)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
			k, string(val), now); err != nil {
			return RecoveryResetReport{}, err
		}
	}

	if err := insertAuditTx(ctx, tx, now, "cli", "", "restore-recovery-pack", "authority_key.recovery_pack_restored", "authority_key", activeKeyID, map[string]any{
		"restored_keys":            len(recs),
		"active_key_id":            activeKeyID,
		"reset_unreadable_secrets": resetUnreadableSecrets,
		"totp_reset_count":         len(report.ResetOperators),
		"cleared_settings":         report.ClearedSettings,
	}); err != nil {
		return RecoveryResetReport{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return RecoveryResetReport{}, err
	}
	return report, nil
}

func (s *PGStore) CountOperators(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*)::int FROM license_operator`).Scan(&n)
	return n, err
}

func (s *PGStore) GetSetupState(ctx context.Context) (SetupState, error) {
	var st SetupState
	err := s.pool.QueryRow(ctx, `SELECT code_hash, code_created_at, recovery_pack_downloaded_at, completed_at FROM license_setup_state WHERE singleton = true`).
		Scan(&st.CodeHash, &st.CodeCreatedAt, &st.RecoveryPackDownloadedAt, &st.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SetupState{}, nil
	}
	return st, err
}

func (s *PGStore) SetSetupCodeHash(ctx context.Context, hash []byte, now time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO license_setup_state (singleton, code_hash, code_created_at)
		VALUES (true, $1, $2)
		ON CONFLICT (singleton) DO UPDATE SET code_hash = EXCLUDED.code_hash, code_created_at = EXCLUDED.code_created_at`, hash, now)
	return err
}

func (s *PGStore) MarkRecoveryPackDownloaded(ctx context.Context, now time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO license_setup_state (singleton, recovery_pack_downloaded_at)
		VALUES (true, $1)
		ON CONFLICT (singleton) DO UPDATE SET recovery_pack_downloaded_at = EXCLUDED.recovery_pack_downloaded_at`, now)
	return err
}

func (s *PGStore) CompleteSetup(ctx context.Context, in OperatorCreate, initialSettings map[string][]byte, now time.Time) (Operator, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Operator{}, err
	}
	defer tx.Rollback(ctx)

	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*)::int FROM license_operator`).Scan(&count); err != nil {
		return Operator{}, err
	}
	var completedAt *time.Time
	_ = tx.QueryRow(ctx, `SELECT completed_at FROM license_setup_state WHERE singleton = true FOR UPDATE`).Scan(&completedAt)
	if count > 0 || completedAt != nil {
		return Operator{}, ErrDuplicate
	}

	id := newUUIDString()
	email := auth.NormalizeEmail(in.Email)
	var op Operator
	if err := tx.QueryRow(ctx, `INSERT INTO license_operator (id, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $8, true, $7, $7)
		RETURNING id::text, email, display_name, role, password_hash, totp_secret_sealed, totp_deferred, active, created_at, updated_at`,
		id, email, strings.TrimSpace(in.DisplayName), in.Role, in.PasswordHash, in.TOTPSecretSealed, now, in.SkipTOTPEnrollment && in.TOTPSecretSealed == "").
		Scan(&op.ID, &op.Email, &op.DisplayName, &op.Role, &op.PasswordHash, &op.TOTPSecretSealed, &op.TotpDeferred, &op.Active, &op.CreatedAt, &op.UpdatedAt); err != nil {
		return Operator{}, mapPGErr(err)
	}

	for k, v := range initialSettings {
		if _, err := tx.Exec(ctx, `INSERT INTO license_server_settings (key, value, updated_by, updated_at)
			VALUES ($1, $2::jsonb, $3, $4)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
			k, string(v), op.Email, now); err != nil {
			return Operator{}, err
		}
	}

	if _, err := tx.Exec(ctx, `INSERT INTO license_setup_state (singleton, code_hash, completed_at)
		VALUES (true, NULL, $1)
		ON CONFLICT (singleton) DO UPDATE SET code_hash = NULL, completed_at = EXCLUDED.completed_at`, now); err != nil {
		return Operator{}, err
	}

	if err := insertAuditTx(ctx, tx, now, "operator", op.ID, op.Email, "setup.complete", "operator", op.ID, map[string]any{"email": op.Email}); err != nil {
		return Operator{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Operator{}, err
	}
	op.TOTPEnabled = op.TOTPSecretSealed != ""
	return op, nil
}

func (s *PGStore) GetAllServerSettings(ctx context.Context) (map[string][]byte, error) {
	rows, err := s.pool.Query(ctx, `SELECT key, value FROM license_server_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]byte)
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *PGStore) PutServerSettings(ctx context.Context, values map[string][]byte, updatedBy string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for k, v := range values {
		if _, err := tx.Exec(ctx, `INSERT INTO license_server_settings (key, value, updated_by, updated_at)
			VALUES ($1, $2::jsonb, $3, $4)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
			k, string(v), updatedBy, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *PGStore) InsertBackupRun(ctx context.Context, run BackupRun) (BackupRun, error) {
	run.ID = newUUIDString()
	_, err := s.pool.Exec(ctx, `INSERT INTO license_backup_run (id, trigger, status, started_at) VALUES ($1::uuid, $2, $3, $4)`,
		run.ID, run.Trigger, run.Status, run.StartedAt)
	return run, err
}

func (s *PGStore) FinishBackupRun(ctx context.Context, id, status, fileName string, sizeBytes int64, sha256, errMsg string, finishedAt time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE license_backup_run
		SET status = $2, file_name = $3, size_bytes = $4, sha256 = $5, error_message = $6, finished_at = $7
		WHERE id = $1::uuid`, id, status, fileName, sizeBytes, sha256, errMsg, finishedAt)
	return err
}

func (s *PGStore) ListBackupRuns(ctx context.Context, limit int) ([]BackupRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `SELECT id::text, trigger, status, file_name, size_bytes, sha256, error_message, started_at, finished_at
		FROM license_backup_run ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BackupRun{}
	for rows.Next() {
		var r BackupRun
		if err := rows.Scan(&r.ID, &r.Trigger, &r.Status, &r.FileName, &r.SizeBytes, &r.SHA256, &r.ErrorMessage, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func insertAuditTx(ctx context.Context, tx pgx.Tx, at time.Time, actorType, actorID, actorLabel, action, targetType, targetID string, details map[string]any) error {
	b, _ := json.Marshal(details)
	_, err := tx.Exec(ctx, `INSERT INTO license_audit_log (occurred_at, actor_type, actor_id, actor_label, action, target_type, target_id, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb)`,
		at, actorType, actorID, actorLabel, action, targetType, targetID, string(b))
	return err
}

func mapPGErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrDuplicate
		case "22P02":
			return ErrNotFound
		}
	}
	return err
}

func (s *PGStore) CreateReleaseToken(ctx context.Context, label, prefix string, tokenHash []byte, createdBy string, now time.Time) (ReleaseToken, error) {
	id := newUUIDString()
	var tok ReleaseToken
	var cb *string
	err := s.pool.QueryRow(ctx, `INSERT INTO license_release_token (id, label, token_prefix, token_hash, created_by, created_at)
		VALUES ($1::uuid, $2, $3, $4, NULLIF($5, '')::uuid, $6)
		RETURNING id::text, label, token_prefix, COALESCE(created_by::text, ''), revoked_at, last_used_at, created_at`,
		id, strings.TrimSpace(label), prefix, tokenHash, createdBy, now).
		Scan(&tok.ID, &tok.Label, &tok.TokenPrefix, &cb, &tok.RevokedAt, &tok.LastUsedAt, &tok.CreatedAt)
	if cb != nil {
		tok.CreatedBy = *cb
	}
	return tok, mapPGErr(err)
}

func (s *PGStore) ListReleaseTokens(ctx context.Context) ([]ReleaseToken, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, label, token_prefix, COALESCE(created_by::text, ''), revoked_at, last_used_at, created_at
		FROM license_release_token ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleaseToken{}
	for rows.Next() {
		var tok ReleaseToken
		if err := rows.Scan(&tok.ID, &tok.Label, &tok.TokenPrefix, &tok.CreatedBy, &tok.RevokedAt, &tok.LastUsedAt, &tok.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
	return out, rows.Err()
}

func (s *PGStore) RevokeReleaseToken(ctx context.Context, id, actorID, actorLabel string, now time.Time) (ReleaseToken, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReleaseToken{}, err
	}
	defer tx.Rollback(ctx)
	var tok ReleaseToken
	err = tx.QueryRow(ctx, `SELECT id::text, label, token_prefix, COALESCE(created_by::text, ''), revoked_at, last_used_at, created_at
		FROM license_release_token WHERE id = $1::uuid FOR UPDATE`, id).
		Scan(&tok.ID, &tok.Label, &tok.TokenPrefix, &tok.CreatedBy, &tok.RevokedAt, &tok.LastUsedAt, &tok.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseToken{}, ErrNotFound
	}
	if err != nil {
		return ReleaseToken{}, mapPGErr(err)
	}
	if tok.RevokedAt != nil {
		return ReleaseToken{}, ErrAlreadyRevoked
	}
	if err := tx.QueryRow(ctx, `UPDATE license_release_token SET revoked_at = $2 WHERE id = $1::uuid
		RETURNING id::text, label, token_prefix, COALESCE(created_by::text, ''), revoked_at, last_used_at, created_at`, id, now).
		Scan(&tok.ID, &tok.Label, &tok.TokenPrefix, &tok.CreatedBy, &tok.RevokedAt, &tok.LastUsedAt, &tok.CreatedAt); err != nil {
		return ReleaseToken{}, err
	}
	if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "release_token.revoke", "release_token", tok.ID, map[string]any{"label": tok.Label}); err != nil {
		return ReleaseToken{}, err
	}
	return tok, tx.Commit(ctx)
}

func (s *PGStore) AuthenticateReleaseToken(ctx context.Context, tokenHash []byte, now time.Time) (ReleaseToken, error) {
	var tok ReleaseToken
	err := s.pool.QueryRow(ctx, `UPDATE license_release_token SET last_used_at = $2
		WHERE token_hash = $1 AND revoked_at IS NULL
		RETURNING id::text, label, token_prefix, COALESCE(created_by::text, ''), revoked_at, last_used_at, created_at`, tokenHash, now).
		Scan(&tok.ID, &tok.Label, &tok.TokenPrefix, &tok.CreatedBy, &tok.RevokedAt, &tok.LastUsedAt, &tok.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseToken{}, ErrNotFound
	}
	return tok, err
}

func (s *PGStore) MaxCendoryxAndroidVersionCode(ctx context.Context) (int64, error) {
	var maxCode int64
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(MAX(android_version_code), 0) FROM license_release WHERE product = 'cendoryx'`).Scan(&maxCode)
	return maxCode, err
}

func (s *PGStore) HasRelease(ctx context.Context, product, version string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM license_release WHERE product = $1 AND version = $2)`, product, version).Scan(&exists)
	return exists, err
}

func pgReleaseAdvisoryKey(product, version string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte("release:"))
	_, _ = h.Write([]byte(product))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(version))
	return int64(h.Sum64())
}

func (s *PGStore) WithReleaseLock(ctx context.Context, product, version string, fn func(context.Context) error) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	key := pgReleaseAdvisoryKey(product, version)
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, key); err != nil {
		return err
	}
	unlocked := false
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, key); err == nil {
			unlocked = true
		}
		// If the session-scoped advisory lock could not be released, do not
		// return this connection to the pool with the lock still held; close it.
		if !unlocked {
			if hijacked := conn.Hijack(); hijacked != nil {
				_ = hijacked.Close(context.Background())
			}
		}
	}()
	return fn(ctx)
}

func (s *PGStore) CleanupRuntimeRetention(ctx context.Context, now time.Time) (int64, int64, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	sessCutoff := now.Add(-24 * time.Hour)
	throttleCutoff := now.Add(-7 * 24 * time.Hour)

	sessTag, err := s.pool.Exec(ctx, `DELETE FROM license_operator_session WHERE expires_at < $1`, sessCutoff)
	if err != nil {
		return 0, 0, err
	}
	throtTag, err := s.pool.Exec(ctx, `DELETE FROM license_login_throttle
		WHERE (locked_until IS NULL OR locked_until < $1)
		  AND (last_failure_at IS NULL OR last_failure_at < $1)`, throttleCutoff)
	if err != nil {
		return sessTag.RowsAffected(), 0, err
	}
	return sessTag.RowsAffected(), throtTag.RowsAffected(), nil
}

const pgReleaseColumns = `id::text, product, version, channel, COALESCE(published_channel, ''), min_from_version, release_notes, released_at, signer_key_id, verified,
	android_package, android_version_code, android_version_name, android_sig_checksum, manifest_json, artifacts_json, storage_rel_dir, uploaded_by,
	yanked_at, yanked_reason, yanked_by, created_at`

func scanReleaseRecord(sc pgScanner) (ReleaseRecord, error) {
	var r ReleaseRecord
	var manifestBytes, artifactsBytes []byte
	err := sc.Scan(
		&r.ID, &r.Product, &r.Version, &r.Channel, &r.PublishedChannel, &r.MinFromVersion, &r.ReleaseNotes, &r.ReleasedAt, &r.SignerKeyID, &r.Verified,
		&r.AndroidPackage, &r.AndroidVersionCode, &r.AndroidVersionName, &r.AndroidSigChecksum, &manifestBytes, &artifactsBytes, &r.StorageRelDir, &r.UploadedBy,
		&r.YankedAt, &r.YankedReason, &r.YankedBy, &r.CreatedAt,
	)
	if err != nil {
		return ReleaseRecord{}, err
	}
	r.Manifest = json.RawMessage(manifestBytes)
	_ = json.Unmarshal(artifactsBytes, &r.Artifacts)
	r.EffectiveChannel = r.effectiveChannel()
	return r, nil
}

func (s *PGStore) CreateRelease(ctx context.Context, rec ReleaseRecord, actorType, actorID, actorLabel string, now time.Time) (ReleaseRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReleaseRecord{}, err
	}
	defer tx.Rollback(ctx)
	if rec.Product == release.ProductCendoryx && rec.AndroidVersionCode > 0 {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(15015)`); err != nil {
			return ReleaseRecord{}, err
		}
		var maxCode int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(android_version_code), 0) FROM license_release WHERE product = 'cendoryx'`).Scan(&maxCode); err != nil {
			return ReleaseRecord{}, err
		}
		if rec.AndroidVersionCode <= maxCode {
			return ReleaseRecord{}, fmt.Errorf("%w: got %d, must be > %d", ErrVersionCodeRegression, rec.AndroidVersionCode, maxCode)
		}
	}
	id := newUUIDString()
	artsJSON, _ := json.Marshal(rec.Artifacts)
	out, err := scanReleaseRecord(tx.QueryRow(ctx, `INSERT INTO license_release
		(id, product, version, channel, min_from_version, release_notes, released_at, signer_key_id, verified,
		 android_package, android_version_code, android_version_name, android_sig_checksum, manifest_json, artifacts_json, storage_rel_dir, uploaded_by, created_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14::jsonb, $15::jsonb, $16, $17, $18)
		RETURNING `+pgReleaseColumns,
		id, rec.Product, rec.Version, rec.Channel, rec.MinFromVersion, rec.ReleaseNotes, rec.ReleasedAt, rec.SignerKeyID, rec.Verified,
		rec.AndroidPackage, rec.AndroidVersionCode, rec.AndroidVersionName, rec.AndroidSigChecksum, string(rec.Manifest), string(artsJSON), rec.StorageRelDir, rec.UploadedBy, now))
	if err != nil {
		return ReleaseRecord{}, mapPGErr(err)
	}
	if err := insertAuditTx(ctx, tx, now, actorType, actorID, actorLabel, "release.upload", "release", out.ID,
		map[string]any{"product": out.Product, "version": out.Version, "channel": out.Channel, "signer_key_id": out.SignerKeyID, "android_version_code": out.AndroidVersionCode}); err != nil {
		return ReleaseRecord{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PGStore) ListReleases(ctx context.Context, product string) ([]ReleaseRecord, error) {
	q := `SELECT ` + pgReleaseColumns + ` FROM license_release`
	var args []any
	if product != "" {
		q += ` WHERE product = $1`
		args = append(args, product)
	}
	q += ` ORDER BY released_at DESC, created_at DESC`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleaseRecord{}
	for rows.Next() {
		r, err := scanReleaseRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PGStore) GetRelease(ctx context.Context, id string) (ReleaseRecord, error) {
	r, err := scanReleaseRecord(s.pool.QueryRow(ctx, `SELECT `+pgReleaseColumns+` FROM license_release WHERE id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseRecord{}, ErrNotFound
	}
	if err != nil {
		return ReleaseRecord{}, mapPGErr(err)
	}
	return r, nil
}

func (s *PGStore) PromoteRelease(ctx context.Context, id, channel, actor string) (ReleaseRecord, error) {
	if !release.ValidChannel(channel) {
		return ReleaseRecord{}, fmt.Errorf("invalid channel %q", channel)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReleaseRecord{}, err
	}
	defer tx.Rollback(ctx)
	out, err := scanReleaseRecord(tx.QueryRow(ctx, `UPDATE license_release SET published_channel = $2 WHERE id = $1::uuid RETURNING `+pgReleaseColumns, id, channel))
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseRecord{}, ErrNotFound
	}
	if err != nil {
		return ReleaseRecord{}, mapPGErr(err)
	}
	if err := insertAuditTx(ctx, tx, time.Now().UTC(), "operator", "", actor, "release.promote", "release", out.ID,
		map[string]any{"product": out.Product, "version": out.Version, "channel": channel}); err != nil {
		return ReleaseRecord{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PGStore) YankRelease(ctx context.Context, id, reason, actor string, now time.Time) (ReleaseRecord, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	reason = strings.TrimSpace(reason)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReleaseRecord{}, err
	}
	defer tx.Rollback(ctx)
	out, err := scanReleaseRecord(tx.QueryRow(ctx, `UPDATE license_release SET yanked_at = $2, yanked_reason = $3, yanked_by = $4 WHERE id = $1::uuid RETURNING `+pgReleaseColumns,
		id, now.UTC(), reason, actor))
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseRecord{}, ErrNotFound
	}
	if err != nil {
		return ReleaseRecord{}, mapPGErr(err)
	}
	if err := insertAuditTx(ctx, tx, now.UTC(), "operator", "", actor, "release.yank", "release", out.ID,
		map[string]any{"product": out.Product, "version": out.Version, "reason": reason}); err != nil {
		return ReleaseRecord{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PGStore) UnyankRelease(ctx context.Context, id, actor string) (ReleaseRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ReleaseRecord{}, err
	}
	defer tx.Rollback(ctx)
	out, err := scanReleaseRecord(tx.QueryRow(ctx, `UPDATE license_release SET yanked_at = NULL, yanked_reason = '', yanked_by = '' WHERE id = $1::uuid RETURNING `+pgReleaseColumns, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ReleaseRecord{}, ErrNotFound
	}
	if err != nil {
		return ReleaseRecord{}, mapPGErr(err)
	}
	if err := insertAuditTx(ctx, tx, time.Now().UTC(), "operator", "", actor, "release.unyank", "release", out.ID,
		map[string]any{"product": out.Product, "version": out.Version}); err != nil {
		return ReleaseRecord{}, err
	}
	return out, tx.Commit(ctx)
}

func (s *PGStore) SetInstallationPin(ctx context.Context, id, version, actor string) (Installation, error) {
	now := time.Now().UTC()
	version = strings.TrimSpace(version)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Installation{}, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE license_installation SET pinned_version = $2, updated_at = $3 WHERE id = $1::uuid`, id, version, now)
	if err != nil {
		return Installation{}, mapPGErr(err)
	}
	if tag.RowsAffected() == 0 {
		return Installation{}, ErrNotFound
	}
	if err := insertAuditTx(ctx, tx, now, "operator", "", actor, "installation.pin", "installation", id,
		map[string]any{"pinned_version": version}); err != nil {
		return Installation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Installation{}, err
	}
	return s.GetInstallation(ctx, id, now)
}

func (s *PGStore) InsertUpdateRun(ctx context.Context, run UpdateRun) (UpdateRun, error) {
	if run.ID == "" {
		run.ID = newUUIDString()
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	if run.Product == "" {
		run.Product = release.ProductLicenseServer
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO license_update_run
		(id, product, from_version, to_version, trigger, status, backup_path, rollback_reason, error_message, triggered_by, updater_run_id, started_at, finished_at)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		run.ID, run.Product, run.FromVersion, run.ToVersion, run.Trigger, run.Status,
		run.BackupPath, run.RollbackReason, run.ErrorMessage, run.TriggeredBy, run.UpdaterRunID, run.StartedAt.UTC(), run.FinishedAt)
	return run, err
}

func (s *PGStore) SetUpdaterRunID(ctx context.Context, id, updaterRunID, toVersion string) error {
	_, err := s.pool.Exec(ctx, `UPDATE license_update_run
		SET updater_run_id = COALESCE(NULLIF($2, ''), updater_run_id),
			to_version = COALESCE(NULLIF($3, ''), to_version)
		WHERE id = $1::uuid`, id, updaterRunID, toVersion)
	return err
}

func (s *PGStore) FinishUpdateRun(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error {
	if finishedAt.IsZero() {
		finishedAt = time.Now().UTC()
	}
	_, err := s.pool.Exec(ctx, `UPDATE license_update_run
		SET status = $2, to_version = COALESCE(NULLIF($3, ''), to_version),
			backup_path = COALESCE(NULLIF($4, ''), backup_path),
			rollback_reason = $5, error_message = $6, finished_at = $7
		WHERE id = $1::uuid`, id, status, toVersion, backupPath, rollbackReason, errMsg, finishedAt.UTC())
	return err
}

func (s *PGStore) ListUpdateRuns(ctx context.Context, limit int) ([]UpdateRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.pool.Query(ctx, `SELECT id::text, product, from_version, to_version, trigger, status,
		backup_path, rollback_reason, error_message, triggered_by, updater_run_id, started_at, finished_at
		FROM license_update_run ORDER BY started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UpdateRun{}
	for rows.Next() {
		var r UpdateRun
		if err := rows.Scan(&r.ID, &r.Product, &r.FromVersion, &r.ToVersion, &r.Trigger, &r.Status,
			&r.BackupPath, &r.RollbackReason, &r.ErrorMessage, &r.TriggeredBy, &r.UpdaterRunID, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
