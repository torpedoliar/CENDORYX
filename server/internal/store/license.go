package store

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

const (
	SettingLicenseSignedFile  = "license.signed_file"
	SettingLicenseConnection  = "license.connection"
	SettingLicenseHighWaterAt = "license.high_water_at"
)

// LicenseRecord is the installation's live license (ADR 0008 / ADR 0059). The payload jsonb
// was signature-verified before it was stored; the server never re-signs and the runtime
// role holds no INSERT/UPDATE on license tables, so a compromised process cannot forge entitlement.
type LicenseRecord struct {
	TenantID               string
	InstanceID             string
	FormatVersion          int
	KeyID                  string
	InstanceKeyFingerprint string
	Seats                  int
	Edition                string
	Term                   string
	IssuedAt               time.Time
	ExpiresAt              *time.Time
	MaintenanceUntil       *time.Time
	Payload                []byte // the verified canonical payload jsonb
	Signature              string
}

// LicenseState is what the dashboard's license card shows (roadmap Fase 3): entitlement
// plus how much of it the tenant already uses.
type LicenseState struct {
	Record      *LicenseRecord
	DevicesUsed int
}

// LicenseStore reads licensing state and performs seat counting. Activation is a CLI path
// under a privileged role; the runtime role can read but never write entitlement.
type LicenseStore interface {
	GetLicense(ctx context.Context, tenantID string) (*LicenseRecord, error)
	CountTenantDevices(ctx context.Context, tenantID string) (int, error)
	LicenseState(ctx context.Context, tenantID string) (LicenseState, error)
}

var (
	// ErrLicenseReadUnavailable indicates a transient DB or installation-identity read
	// failure while evaluating license state. Callers must not treat this as expired or
	// lock out dashboard recovery (ADR 0050).
	ErrLicenseReadUnavailable = errors.New("license state unavailable")

	// ErrLicenseInvalid indicates a stored license failed signature, keyring,
	// installation-binding, payload validation, or v1 cutoff checks.
	ErrLicenseInvalid = errors.New("license record failed verification")

	// ErrManagedLicenseInvalid is preserved for existing callers; it aliases ErrLicenseInvalid.
	ErrManagedLicenseInvalid = ErrLicenseInvalid

	ErrLicenseExpired  = errors.New("license has expired")
	ErrLicenseRevoked  = errors.New("license has been revoked")
	ErrLicenseRequired = errors.New("valid license is required")
)

// ManagedLicenseInvalidError wraps the underlying verification error while matching
// errors.Is(err, ErrLicenseInvalid), errors.Is(err, ErrManagedLicenseInvalid), and
// the underlying license sentinel error.
type ManagedLicenseInvalidError struct {
	Err error
}

func (e *ManagedLicenseInvalidError) Error() string {
	if e == nil || e.Err == nil {
		return ErrLicenseInvalid.Error()
	}
	return fmt.Sprintf("%s: %v", ErrLicenseInvalid, e.Err)
}

func (e *ManagedLicenseInvalidError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *ManagedLicenseInvalidError) Is(target error) bool {
	return target == ErrLicenseInvalid || target == ErrManagedLicenseInvalid
}

// EffectiveLicenseStatus classifies the single canonical license evaluation result.
type EffectiveLicenseStatus string

const (
	LicenseStatusNone        EffectiveLicenseStatus = "none"
	LicenseStatusValid       EffectiveLicenseStatus = "valid"
	LicenseStatusGrace       EffectiveLicenseStatus = "grace"
	LicenseStatusExpired     EffectiveLicenseStatus = "expired"
	LicenseStatusRevoked     EffectiveLicenseStatus = "revoked"
	LicenseStatusUnlicensed  EffectiveLicenseStatus = "unlicensed"
	LicenseStatusInvalid     EffectiveLicenseStatus = "invalid"
	LicenseStatusUnavailable EffectiveLicenseStatus = "unavailable"
)

// LicenseConnectionSummary holds non-entitlement metadata from instance_settings['license.connection'].
type LicenseConnectionSummary struct {
	URL           string     `json:"url"`
	LastCheckIn   *time.Time `json:"last_check_in,omitempty"`
	Unreachable   bool       `json:"unreachable"`
	Revoked       bool       `json:"revoked"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	RevokedReason string     `json:"revoked_reason,omitempty"`
}

// EffectiveLicense is the single canonical result returned by ResolveEffectiveLicense.
// Every entitlement caller (GET /v1/license, licenseWriteBlocked, editionGate, checkSeat,
// updates, telemetry, and startup) routes through this evaluation.
type EffectiveLicense struct {
	Status           EffectiveLicenseStatus
	Configured       bool
	Source           string // "managed", "instance_license", "tenant_license", or ""
	FormatVersion    int
	Record           *LicenseRecord
	Payload          *license.Payload
	Set              *license.Set
	Aggregate        *license.Aggregate
	InstalledSet     *InstalledLicenseSet
	DevicesUsed      int
	OverCapacity     bool
	LegacyV1         bool
	StrictUnlicensed bool
	Error            error
	EffectiveNow     time.Time
	HighWaterAt      time.Time
	Connection       LicenseConnectionSummary
}

// EffectiveSeats returns total active seats for v2 or v3 licensing.
func (e EffectiveLicense) EffectiveSeats() int {
	if e.Aggregate != nil {
		return e.Aggregate.SeatsTotal
	}
	if e.Payload != nil {
		return e.Payload.Seats
	}
	return 0
}

// EffectiveEdition returns the edition allowed for feature gating. Dev mode (none) and
// Phase 1 unlicensed (StrictUnlicensed == false) return "" (unrestricted). Expired,
// revoked, invalid, unavailable, and Phase 2 strict unlicensed fall back to "essential".
func (e EffectiveLicense) EffectiveEdition() string {
	switch e.Status {
	case LicenseStatusNone:
		return ""
	case LicenseStatusValid, LicenseStatusGrace:
		if e.Aggregate != nil && e.Aggregate.Edition != "" {
			return e.Aggregate.Edition
		}
		if e.Payload != nil && e.Payload.Edition != "" {
			return e.Payload.Edition
		}
		return "essential"
	case LicenseStatusUnlicensed:
		if e.StrictUnlicensed {
			return "essential"
		}
		return ""
	default:
		return "essential"
	}
}

// LicenseReplacementFloor carries non-entitlement monotonicity metadata from the existing
// installed license so recovery/upgrade paths can enforce anti-rollback even when an old
// managed license fails signature or key verification against embedded authority keys.
type LicenseReplacementFloor struct {
	FormatVersion int
	IssuedAt      time.Time
	Parseable     bool
}

// SetManagedLicenseVerifier is called only during startup, before serving requests.
func (p *PG) SetManagedLicenseVerifier(verify func([]byte) (license.File, error)) {
	p.managedLicenseVerifier = verify
}

// SetLicenseVerifier configures the canonical authority keyring, installation identity
// provider, and Phase 1/Phase 2 transition policy used by ResolveEffectiveLicense.
func (p *PG) SetLicenseVerifier(ring license.KeyRing, identityFn func() (string, string), policy license.Policy) {
	p.licenseRing = ring
	p.licenseIdentityFn = identityFn
	p.licensePolicy = policy
}

// SetLicensePolicy updates the Phase 1/Phase 2 transition policy (used by tests and startup).
func (p *PG) SetLicensePolicy(policy license.Policy) {
	p.licensePolicy = policy
}

// SetLicenseNow overrides the clock used by GetInstanceLicense/GetLicense/LicenseState (tests only).
func (p *PG) SetLicenseNow(nowFn func() time.Time) {
	p.licenseNowFn = nowFn
}

func (p *PG) licenseNow() time.Time {
	if p.licenseNowFn != nil {
		return p.licenseNowFn().UTC()
	}
	return time.Now().UTC()
}

func (p *PG) hasLicenseEnforcement() bool {
	return p.licenseRing.Len() > 0 || p.managedLicenseVerifier != nil
}

type licenseQueryDB interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func parseRFC3339Setting(raw []byte) time.Time {
	if len(raw) == 0 {
		return time.Time{}
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func parseIdentityFromSettings(rows map[string][]byte) (string, string, error) {
	var instID, instFP string
	if rawID, ok := rows["instance.id"]; ok && len(rawID) > 0 {
		var s string
		if err := json.Unmarshal(rawID, &s); err != nil {
			return "", "", fmt.Errorf("decode instance.id: %w", err)
		}
		s = strings.TrimSpace(s)
		if s != "" && !ids.IsUUID(s) {
			return "", "", errors.New("instance.id is not a UUID")
		}
		instID = ids.Normalize(s)
	}
	if rawPub, ok := rows["instance.public_key"]; ok && len(rawPub) > 0 {
		var pubB64 string
		if err := json.Unmarshal(rawPub, &pubB64); err != nil {
			return "", "", fmt.Errorf("decode instance.public_key: %w", err)
		}
		pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
		if err != nil || len(pubBytes) != ed25519.PublicKeySize {
			return "", "", errors.New("invalid instance.public_key length or encoding")
		}
		sum := sha256.Sum256(pubBytes)
		instFP = hex.EncodeToString(sum[:])
	}
	return instID, instFP, nil
}

// AdvanceLicenseHighWaterMark persists license.high_water_at monotonically when now is
// strictly after the stored value.
//
// Residual risk (on-prem threat model): a host root user who simultaneously rolls back the
// OS clock and deletes or rewrites instance_settings['license.high_water_at'] in PostgreSQL
// can reset the local clock-rollback floor.
func (p *PG) AdvanceLicenseHighWaterMark(ctx context.Context, now time.Time, updatedBy string) (time.Time, error) {
	nowUTC := now.UTC()
	var raw []byte
	err := p.pool.QueryRow(ctx, `SELECT value FROM instance_settings WHERE key = $1`, SettingLicenseHighWaterAt).Scan(&raw)
	if err != nil && !errors.Is(err, pgxErrNoRows) {
		return time.Time{}, fmt.Errorf("read license high-water mark: %w", err)
	}
	stored := parseRFC3339Setting(raw)
	if !nowUTC.After(stored) {
		return stored, nil
	}
	encoded, err := json.Marshal(nowUTC.Format(time.RFC3339))
	if err != nil {
		return stored, err
	}
	if _, err := p.PutInstanceSettings(ctx, map[string][]byte{SettingLicenseHighWaterAt: encoded}, updatedBy, SettingsAudit{}, false, nowUTC); err != nil {
		return stored, err
	}
	return nowUTC, nil
}

func recordFromVerifiedPayload(lp license.Payload, sig string) (*LicenseRecord, error) {
	canonical, err := json.Marshal(lp)
	if err != nil {
		return nil, err
	}
	return &LicenseRecord{
		InstanceID:             lp.InstanceID,
		FormatVersion:          lp.EffectiveFormatVersion(),
		KeyID:                  lp.KeyID,
		InstanceKeyFingerprint: lp.InstanceKeyFingerprint,
		Seats:                  lp.Seats,
		Edition:                lp.Edition,
		Term:                   lp.Term,
		IssuedAt:               lp.IssuedAt,
		ExpiresAt:              lp.ExpiresAt,
		MaintenanceUntil:       lp.MaintenanceUntil,
		Payload:                canonical,
		Signature:              sig,
	}, nil
}

func verifyStoredPayload(rawPayload []byte, sig string, ring license.KeyRing, instID, instFP string, bindV2 bool) (license.Payload, error) {
	var lp license.Payload
	if err := json.Unmarshal(rawPayload, &lp); err != nil {
		return license.Payload{}, fmt.Errorf("%w: %v", license.ErrMalformed, err)
	}
	rawFile, err := json.Marshal(license.File{License: lp, Signature: sig})
	if err != nil {
		return license.Payload{}, fmt.Errorf("%w: %v", license.ErrMalformed, err)
	}
	if bindV2 {
		return license.VerifyForInstallation(rawFile, ring, instID, instFP)
	}
	return license.VerifyWithKeyRing(rawFile, ring)
}

// ResolveEffectiveLicense is the single canonical license evaluator for the MDM server.
// Priority 1: instance_settings['license.signed_file'] (VerifyManagedFile).
// Priority 2: instance_license singleton (reconstruct File from license_payload+signature, VerifyForInstallation).
// Priority 3: legacy per-tenant license row (reconstruct File, VerifyWithKeyRing).
// Raw SQL seats, edition, and term columns are never trusted directly.
func (p *PG) ResolveEffectiveLicense(ctx context.Context, tenantID string, now time.Time) EffectiveLicense {
	return p.resolveEffectiveLicenseWithDB(ctx, p.pool, tenantID, now)
}

func (p *PG) resolveEffectiveLicenseWithDB(ctx context.Context, db licenseQueryDB, tenantID string, now time.Time) EffectiveLicense {
	nowUTC := now.UTC()
	if !p.hasLicenseEnforcement() {
		return EffectiveLicense{
			Status:       LicenseStatusNone,
			Configured:   false,
			EffectiveNow: nowUTC,
		}
	}

	settingsMap := map[string][]byte{}
	rows, err := db.Query(ctx, `SELECT key, value FROM instance_settings
		WHERE key IN ($1, $2, $3, 'instance.id', 'instance.public_key')`,
		SettingLicenseSignedFile, SettingLicenseConnection, SettingLicenseHighWaterAt)
	if err != nil {
		return EffectiveLicense{
			Status:           LicenseStatusUnavailable,
			Configured:       true,
			StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
			Error:            fmt.Errorf("%w: read license settings: %v", ErrLicenseReadUnavailable, err),
			EffectiveNow:     nowUTC,
		}
	}
	for rows.Next() {
		var k string
		var v []byte
		if scanErr := rows.Scan(&k, &v); scanErr != nil {
			rows.Close()
			return EffectiveLicense{
				Status:           LicenseStatusUnavailable,
				Configured:       true,
				StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
				Error:            fmt.Errorf("%w: scan license settings: %v", ErrLicenseReadUnavailable, scanErr),
				EffectiveNow:     nowUTC,
			}
		}
		settingsMap[k] = v
	}
	if err := rows.Err(); err != nil {
		return EffectiveLicense{
			Status:           LicenseStatusUnavailable,
			Configured:       true,
			StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
			Error:            fmt.Errorf("%w: iterate license settings: %v", ErrLicenseReadUnavailable, err),
			EffectiveNow:     nowUTC,
		}
	}

	var conn LicenseConnectionSummary
	if rawConn := settingsMap[SettingLicenseConnection]; len(rawConn) > 0 {
		_ = json.Unmarshal(rawConn, &conn)
	}
	hwm := parseRFC3339Setting(settingsMap[SettingLicenseHighWaterAt])

	var instID, instFP string
	if p.licenseIdentityFn != nil {
		instID, instFP = p.licenseIdentityFn()
	}
	if instID == "" || instFP == "" {
		dbID, dbFP, idErr := parseIdentityFromSettings(settingsMap)
		if idErr != nil {
			return EffectiveLicense{
				Status:           LicenseStatusUnavailable,
				Configured:       true,
				StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
				Error:            fmt.Errorf("%w: read installation identity: %v", ErrLicenseReadUnavailable, idErr),
				EffectiveNow:     license.EffectiveTime(nowUTC, hwm, time.Time{}, conn.LastCheckIn),
				HighWaterAt:      hwm,
				Connection:       conn,
			}
		}
		if instID == "" {
			instID = dbID
		}
		if instFP == "" {
			instFP = dbFP
		}
	}

	invalidResult := func(source string, verifyErr error) EffectiveLicense {
		return EffectiveLicense{
			Status:           LicenseStatusInvalid,
			Configured:       true,
			Source:           source,
			StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
			Error:            &ManagedLicenseInvalidError{Err: verifyErr},
			EffectiveNow:     license.EffectiveTime(nowUTC, hwm, time.Time{}, conn.LastCheckIn),
			HighWaterAt:      hwm,
			Connection:       conn,
		}
	}
	unavailableResult := func(msg string, dbErr error) EffectiveLicense {
		return EffectiveLicense{
			Status:           LicenseStatusUnavailable,
			Configured:       true,
			StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
			Error:            fmt.Errorf("%w: %s: %v", ErrLicenseReadUnavailable, msg, dbErr),
			EffectiveNow:     license.EffectiveTime(nowUTC, hwm, time.Time{}, conn.LastCheckIn),
			HighWaterAt:      hwm,
			Connection:       conn,
		}
	}

	var (
		verifiedLP  license.Payload
		verifiedSig string
		verifiedSet *license.Set
		source      string
	)

	var curSet *InstalledLicenseSet
	{
		var s InstalledLicenseSet
		var signed []byte
		qErr := db.QueryRow(ctx, `SELECT format_version, set_id::text, sequence, key_id, issued_at, canonical_sha256,
				converted_from_v2, grace_forfeited_until, notice_ack_at, signed_file, installed_at
			FROM license_set WHERE singleton`).
			Scan(&s.FormatVersion, &s.SetID, &s.Sequence, &s.KeyID, &s.IssuedAt, &s.CanonicalSHA256,
				&s.ConvertedFromV2, &s.GraceForfeitedUntil, &s.NoticeAckAt, &signed, &s.InstalledAt)
		if qErr == nil {
			s.SignedFile = json.RawMessage(signed)
			curSet = &s
		}
	}

	// Priority 1: instance_settings['license.signed_file'].
	if rawManaged, ok := settingsMap[SettingLicenseSignedFile]; ok {
		if p.licenseRing.Len() > 0 {
			fmtVer, lp, v3set, vErr := license.VerifyAnySet(rawManaged, p.licenseRing, instID, instFP, time.Time{})
			if vErr != nil {
				return invalidResult("managed", vErr)
			}
			if fmtVer >= license.SetFormatVersion {
				verifiedSet = &v3set
				var sf license.SetFile
				if json.Unmarshal(rawManaged, &sf) == nil {
					verifiedSig = sf.Signature
				}
			} else {
				verifiedLP = lp
				var f license.File
				if json.Unmarshal(rawManaged, &f) == nil {
					verifiedSig = f.Signature
				}
			}
			source = "managed"
		} else if p.managedLicenseVerifier != nil {
			f, vErr := p.managedLicenseVerifier(rawManaged)
			if vErr != nil {
				return invalidResult("managed", vErr)
			}
			var sf license.SetFile
			if curSet != nil && curSet.FormatVersion >= license.SetFormatVersion &&
				json.Unmarshal(rawManaged, &sf) == nil && sf.Set.FormatVersion >= license.SetFormatVersion {
				verifiedSet = &sf.Set
				verifiedSig = sf.Signature
			} else {
				verifiedLP = f.License
				verifiedSig = f.Signature
			}
			source = "managed"
		} else {
			return invalidResult("managed", license.ErrUnknownKeyID)
		}
	}

	// Priority 2: instance_license (singleton = true) — reconstruct File and verify cryptographically.
	if source == "" {
		var rawPayload []byte
		var sig string
		err := db.QueryRow(ctx, `SELECT license_payload, signature FROM instance_license WHERE singleton`).
			Scan(&rawPayload, &sig)
		if err == nil {
			lp, vErr := verifyStoredPayload(rawPayload, sig, p.licenseRing, instID, instFP, true)
			if vErr != nil {
				return invalidResult("instance_license", vErr)
			}
			verifiedLP = lp
			verifiedSig = sig
			source = "instance_license"
		} else if !errors.Is(err, pgxErrNoRows) {
			return unavailableResult("read instance license", err)
		}
	}

	// Priority 3: legacy per-tenant license row (when tenantID is known).
	if source == "" && tenantID != "" {
		if !ids.IsUUID(tenantID) {
			return unavailableResult("invalid tenant", ErrInvalidTenant)
		}
		var rawPayload []byte
		var sig string
		var qErr error
		if _, isPool := db.(interface {
			Begin(context.Context) (pgx.Tx, error)
		}); isPool {
			qErr = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT license_payload, signature FROM license WHERE tenant_id = $1::uuid`,
					ids.Normalize(tenantID)).Scan(&rawPayload, &sig)
			})
		} else {
			qErr = db.QueryRow(ctx, `SELECT license_payload, signature FROM license WHERE tenant_id = $1::uuid`,
				ids.Normalize(tenantID)).Scan(&rawPayload, &sig)
		}
		if qErr == nil {
			lp, vErr := verifyStoredPayload(rawPayload, sig, p.licenseRing, "", "", false)
			if vErr != nil {
				return invalidResult("tenant_license", vErr)
			}
			verifiedLP = lp
			verifiedSig = sig
			source = "tenant_license"
		} else if !errors.Is(qErr, pgxErrNoRows) {
			return unavailableResult("read tenant license", qErr)
		}
	}

	if source == "" {
		effNow := license.EffectiveTime(nowUTC, hwm, time.Time{}, conn.LastCheckIn)
		st := LicenseStatusUnlicensed
		if conn.Revoked {
			st = LicenseStatusRevoked
		}
		return EffectiveLicense{
			Status:           st,
			Configured:       true,
			InstalledSet:     curSet,
			StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
			EffectiveNow:     effNow,
			HighWaterAt:      hwm,
			Connection:       conn,
		}
	}

	if verifiedSet != nil {
		effNow := license.EffectiveTime(nowUTC, hwm, verifiedSet.IssuedAt, conn.LastCheckIn)
		agg := license.AggregateSet(*verifiedSet, effNow)
		st := LicenseStatusValid
		if conn.Revoked {
			st = LicenseStatusRevoked
		} else if agg.State != license.StateValid {
			st = LicenseStatusExpired
		}
		synLP := agg.Payload(*verifiedSet)
		rec, err := recordFromVerifiedPayload(*synLP, verifiedSig)
		if err != nil {
			return unavailableResult("marshal verified license set", err)
		}
		if tenantID != "" && ids.IsUUID(tenantID) {
			rec.TenantID = ids.Normalize(tenantID)
		}
		devicesUsed := 0
		if cntErr := db.QueryRow(ctx, "SELECT public.cendoryx_installation_device_count()").Scan(&devicesUsed); cntErr != nil && !isPgUndefinedFunction(cntErr) {
			return unavailableResult("count installation devices", cntErr)
		}
		return EffectiveLicense{
			Status:           st,
			Configured:       true,
			Source:           source,
			FormatVersion:    verifiedSet.FormatVersion,
			Record:           rec,
			Payload:          synLP,
			Set:              verifiedSet,
			Aggregate:        &agg,
			InstalledSet:     curSet,
			DevicesUsed:      devicesUsed,
			OverCapacity:     st == LicenseStatusValid && agg.OverCapacity(devicesUsed),
			StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
			EffectiveNow:     effNow,
			HighWaterAt:      hwm,
			Connection:       conn,
		}
	}

	if curSet != nil && curSet.FormatVersion >= license.SetFormatVersion {
		return invalidResult(source, license.ErrDowngradeV2)
	}

	legacyV1 := verifiedLP.EffectiveFormatVersion() < 2
	if legacyV1 && p.licensePolicy.RejectStoredV1 {
		res := invalidResult(source, license.ErrLegacyV1Cutoff)
		res.LegacyV1 = true
		return res
	}

	rec, err := recordFromVerifiedPayload(verifiedLP, verifiedSig)
	if err != nil {
		return unavailableResult("marshal verified license", err)
	}
	if tenantID != "" && ids.IsUUID(tenantID) {
		rec.TenantID = ids.Normalize(tenantID)
	}
	effNow := license.EffectiveTime(nowUTC, hwm, verifiedLP.IssuedAt, conn.LastCheckIn)
	st := LicenseStatusValid
	if conn.Revoked {
		st = LicenseStatusRevoked
	} else {
		switch verifiedLP.Evaluate(effNow, true) {
		case license.StateGrace:
			st = LicenseStatusGrace
		case license.StateExpired:
			st = LicenseStatusExpired
		}
	}
	return EffectiveLicense{
		Status:           st,
		Configured:       true,
		Source:           source,
		FormatVersion:    verifiedLP.EffectiveFormatVersion(),
		Record:           rec,
		Payload:          &verifiedLP,
		InstalledSet:     curSet,
		LegacyV1:         legacyV1,
		StrictUnlicensed: p.licensePolicy.StrictUnlicensed,
		EffectiveNow:     effNow,
		HighWaterAt:      hwm,
		Connection:       conn,
	}
}

func isPgUndefinedFunction(err error) bool {
	return err != nil && strings.Contains(err.Error(), "42883")
}

// GetLicenseReplacementFloor reads non-entitlement format_version and issued_at metadata
// from instance_settings['license.signed_file'] (falling back to instance_license) without
// trusting unverified claims as entitlement or requiring signature verification to succeed.
func (p *PG) GetLicenseReplacementFloor(ctx context.Context) (*LicenseReplacementFloor, error) {
	var raw []byte
	err := p.pool.QueryRow(ctx, `SELECT value FROM instance_settings WHERE key = 'license.signed_file'`).Scan(&raw)
	hasManaged := false
	if err == nil {
		hasManaged = true
		var f license.File
		if json.Unmarshal(raw, &f) == nil && !f.License.IssuedAt.IsZero() {
			fv := f.License.FormatVersion
			if fv == 0 && f.License.InstanceID != "" {
				fv = 1
			}
			return &LicenseReplacementFloor{
				FormatVersion: fv,
				IssuedAt:      f.License.IssuedAt,
				Parseable:     true,
			}, nil
		}
	} else if !errors.Is(err, pgxErrNoRows) {
		return nil, err
	}

	var fv int
	var issuedAt time.Time
	err = p.pool.QueryRow(ctx, `SELECT format_version, issued_at FROM instance_license WHERE singleton`).Scan(&fv, &issuedAt)
	if err == nil {
		return &LicenseReplacementFloor{
			FormatVersion: fv,
			IssuedAt:      issuedAt,
			Parseable:     true,
		}, nil
	}
	if errors.Is(err, pgxErrNoRows) {
		if hasManaged {
			return &LicenseReplacementFloor{Parseable: false}, nil
		}
		return nil, nil
	}
	return nil, err
}

// GetInstanceLicense prefers a verified dashboard license, then verified instance_license (ADR 0059).
func (p *PG) GetInstanceLicense(ctx context.Context) (*LicenseRecord, error) {
	eff := p.resolveEffectiveLicenseWithDB(ctx, p.pool, "", p.licenseNow())
	if eff.Error != nil {
		return nil, eff.Error
	}
	return eff.Record, nil
}

// GetLicense returns the active verified installation license (or legacy per-tenant fallback).
func (p *PG) GetLicense(ctx context.Context, tenantID string) (*LicenseRecord, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	eff := p.resolveEffectiveLicenseWithDB(ctx, p.pool, tenantID, p.licenseNow())
	if eff.Error != nil {
		return nil, eff.Error
	}
	return eff.Record, nil
}

// CountInstallationDevices returns the number of active (non-retired) devices across
// every tenant in the installation using a SECURITY DEFINER helper (ADR 0059).
func (p *PG) CountInstallationDevices(ctx context.Context) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, "SELECT public.cendoryx_installation_device_count()").Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count installation devices: %w", err)
	}
	return n, nil
}

func (p *PG) CountTenantDevices(ctx context.Context, tenantID string) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	var n int
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM device WHERE tenant_id = $1::uuid AND retired_at IS NULL", ids.Normalize(tenantID)).Scan(&n)
	})
	return n, err
}

// LicenseState assembles the dashboard view with installation-wide device seat usage.
func (p *PG) LicenseState(ctx context.Context, tenantID string) (LicenseState, error) {
	eff := p.resolveEffectiveLicenseWithDB(ctx, p.pool, tenantID, p.licenseNow())
	if eff.Error != nil {
		return LicenseState{}, eff.Error
	}
	if eff.Record == nil {
		return LicenseState{}, nil
	}
	n, err := p.CountInstallationDevices(ctx)
	if err != nil {
		return LicenseState{}, fmt.Errorf("%w: %v", ErrLicenseReadUnavailable, err)
	}
	return LicenseState{Record: eff.Record, DevicesUsed: n}, nil
}

// ActivateInstanceLicense stores the verified v1 or v2 installation license in the singleton
// instance_license table. Callers MUST verify the signature (and v2 identity binding) first;
// the runtime role holds only SELECT on instance_license.
func (p *PG) ActivateInstanceLicense(ctx context.Context, lp license.Payload, payload []byte, signature string, now time.Time) (LicenseRecord, error) {
	if lp.Seats < 1 || !license.Editions[lp.Edition] || !license.Terms[lp.Term] || !ids.IsUUID(lp.InstanceID) {
		return LicenseRecord{}, errors.New("refusing to store an invalid payload")
	}
	fmtVer := lp.FormatVersion
	if fmtVer == 0 {
		fmtVer = 1
	}
	var r LicenseRecord
	var storedPayload []byte
	err := p.pool.QueryRow(ctx, `INSERT INTO instance_license (
			singleton, instance_id, format_version, key_id, instance_key_fingerprint,
			seats, edition, term, issued_at, expires_at, maintenance_until,
			license_payload, signature, created_at, updated_at
		) VALUES (true, $1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, $12, $13, $13)
		ON CONFLICT (singleton) DO UPDATE SET
			instance_id = EXCLUDED.instance_id,
			format_version = EXCLUDED.format_version,
			key_id = EXCLUDED.key_id,
			instance_key_fingerprint = EXCLUDED.instance_key_fingerprint,
			seats = EXCLUDED.seats,
			edition = EXCLUDED.edition,
			term = EXCLUDED.term,
			issued_at = EXCLUDED.issued_at,
			expires_at = EXCLUDED.expires_at,
			maintenance_until = EXCLUDED.maintenance_until,
			license_payload = EXCLUDED.license_payload,
			signature = EXCLUDED.signature,
			updated_at = EXCLUDED.updated_at
		RETURNING instance_id::text, format_version, key_id, instance_key_fingerprint,
			seats, edition, term, issued_at, expires_at, maintenance_until, license_payload, signature`,
		ids.Normalize(lp.InstanceID), fmtVer, lp.KeyID, lp.InstanceKeyFingerprint,
		lp.Seats, lp.Edition, lp.Term, lp.IssuedAt, lp.ExpiresAt, lp.MaintenanceUntil,
		payload, signature, now.UTC()).
		Scan(&r.InstanceID, &r.FormatVersion, &r.KeyID, &r.InstanceKeyFingerprint,
			&r.Seats, &r.Edition, &r.Term, &r.IssuedAt, &r.ExpiresAt, &r.MaintenanceUntil, &storedPayload, &r.Signature)
	if err != nil {
		return LicenseRecord{}, err
	}
	r.Payload = storedPayload
	return r, nil
}

// ActivateLicense stores the verified license into instance_license (keeping legacy callers working).
func (p *PG) ActivateLicense(ctx context.Context, tenantID string, lp license.Payload, payload []byte, signature string, now time.Time) (LicenseRecord, error) {
	r, err := p.ActivateInstanceLicense(ctx, lp, payload, signature, now)
	if err != nil {
		return LicenseRecord{}, err
	}
	r.TenantID = ids.Normalize(tenantID)
	return r, nil
}
