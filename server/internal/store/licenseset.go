package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

// ADR 0066 Fase A: MDM-side persistence for the installed v3 license set. These
// helpers are the storage/anti-replay half of the v3 adoption (the lifecycle/HTTP
// wiring of Fase C calls them). instance_settings['license.signed_file'] remains the
// authoritative signed artifact; license_set / license_package are the projection the
// privileged role (or the migrator) writes.

// InstalledLicenseSet is the stored projection of the installed license artifact:
// format_version 2 with sequence 0 for a legacy v2 file backfilled at migration 0067,
// or format_version 3 with sequence >= 1 for an installed v3 set.
type InstalledLicenseSet struct {
	FormatVersion       int
	SetID               string
	Sequence            int64
	KeyID               string
	IssuedAt            time.Time
	CanonicalSHA256     string
	ConvertedFromV2     bool
	GraceForfeitedUntil *time.Time
	NoticeAckAt         *time.Time
	SignedFile          json.RawMessage
	InstalledAt         time.Time
}

// InstalledState converts the stored projection to the license anti-replay fingerprint.
func (s *InstalledLicenseSet) InstalledState() license.InstalledState {
	if s == nil {
		return license.InstalledState{}
	}
	return license.InstalledState{FormatVersion: s.FormatVersion, Sequence: s.Sequence, CanonicalSHA256: s.CanonicalSHA256}
}

// GetInstalledLicenseSet reads the singleton license_set projection. Returns (nil, nil)
// when the migration backfill found no license to project.
func (p *PG) GetInstalledLicenseSet(ctx context.Context) (*InstalledLicenseSet, error) {
	var s InstalledLicenseSet
	var signed []byte
	err := p.pool.QueryRow(ctx, `SELECT format_version, set_id::text, sequence, key_id, issued_at, canonical_sha256,
			converted_from_v2, grace_forfeited_until, notice_ack_at, signed_file, installed_at
		FROM license_set WHERE singleton`).
		Scan(&s.FormatVersion, &s.SetID, &s.Sequence, &s.KeyID, &s.IssuedAt, &s.CanonicalSHA256,
			&s.ConvertedFromV2, &s.GraceForfeitedUntil, &s.NoticeAckAt, &signed, &s.InstalledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.SignedFile = json.RawMessage(signed)
	return &s, nil
}

// ListInstalledLicensePackages lists the projected packages of the installed set.
func (p *PG) ListInstalledLicensePackages(ctx context.Context) ([]license.Package, error) {
	rows, err := p.pool.Query(ctx, `SELECT package_id::text, kind, seats, edition, term, issued_at, expires_at, maintenance_until
		FROM license_package ORDER BY (kind = 'base') DESC, kind, package_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []license.Package{}
	for rows.Next() {
		var pkg license.Package
		if err := rows.Scan(&pkg.PackageID, &pkg.Kind, &pkg.Seats, &pkg.Edition, &pkg.Term, &pkg.IssuedAt, &pkg.ExpiresAt, &pkg.MaintenanceUntil); err != nil {
			return nil, err
		}
		out = append(out, pkg)
	}
	return out, rows.Err()
}

// InstallLicenseSet persists a verified v3 set: it replaces the singleton license_set
// and its license_package projection atomically, records instance_settings
// ['license.signed_file'] = the signed set, and applies the anti-replay verdict
// (license.CheckSetOrder) against the currently installed projection inside the
// transaction. It returns the verdict; SetVerdictIdempotent and SetVerdictStale /
// SetVerdictConflict leave the stored license untouched. v2 artifacts installed while a
// v3 set is stored are rejected with license.ErrDowngradeV2.
//
// Callers MUST have verified the signature and installation binding first
// (license.VerifySetForInstallation).
func (p *PG) InstallLicenseSet(ctx context.Context, raw []byte, set license.Set, convertedFromV2 bool, graceForfeitedUntil *time.Time, now time.Time) (license.SetVerdict, error) {
	if err := set.Validate(); err != nil {
		return "", err
	}
	hash := license.SetHash(set)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	if err := lockLicenseSetTx(ctx, tx); err != nil {
		return "", err
	}
	cur, err := readInstalledSetTx(ctx, tx)
	if err != nil {
		return "", err
	}
	verdict := license.CheckSetOrder(cur.InstalledState(), set)
	if verdict != license.SetVerdictAccept {
		return verdict, nil
	}
	// A legacy v2 artifact being replaced by a v3 set: the grace it may have had is
	// forfeited (ADR 0066 §3.7); the caller passes the grace end when applicable.
	setRow := []byte(raw)
	var gfu *time.Time
	if graceForfeitedUntil != nil {
		u := graceForfeitedUntil.UTC()
		gfu = &u
	}
	if _, err := tx.Exec(ctx, `INSERT INTO license_set (singleton, format_version, set_id, sequence, key_id, issued_at, canonical_sha256,
			converted_from_v2, grace_forfeited_until, signed_file, installed_at)
		VALUES (true, $1, $2::uuid, $3, $4, $5, $6, $7, $8, $9::jsonb, $10)
		ON CONFLICT (singleton) DO UPDATE SET
			format_version = EXCLUDED.format_version, set_id = EXCLUDED.set_id, sequence = EXCLUDED.sequence,
			key_id = EXCLUDED.key_id, issued_at = EXCLUDED.issued_at, canonical_sha256 = EXCLUDED.canonical_sha256,
			converted_from_v2 = CASE
				WHEN EXCLUDED.converted_from_v2 THEN true
				WHEN license_set.format_version >= 3 THEN license_set.converted_from_v2
				ELSE false
			END,
			grace_forfeited_until = CASE
				WHEN EXCLUDED.converted_from_v2 THEN EXCLUDED.grace_forfeited_until
				WHEN license_set.format_version >= 3 THEN license_set.grace_forfeited_until
				ELSE NULL
			END,
			notice_ack_at = CASE
				WHEN EXCLUDED.converted_from_v2 THEN NULL
				WHEN license_set.format_version >= 3 THEN license_set.notice_ack_at
				ELSE NULL
			END,
			signed_file = EXCLUDED.signed_file, installed_at = EXCLUDED.installed_at`,
		set.FormatVersion, set.SetID, set.Sequence, set.KeyID, set.IssuedAt.UTC(), hash, convertedFromV2, gfu, string(setRow), now.UTC()); err != nil {
		return "", fmt.Errorf("store license_set: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM license_package`); err != nil {
		return "", fmt.Errorf("clear license_package projection: %w", err)
	}
	for _, pkg := range set.Packages {
		if _, err := tx.Exec(ctx, `INSERT INTO license_package (package_id, set_sequence, kind, seats, edition, term, issued_at, expires_at, maintenance_until)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9)`,
			pkg.PackageID, set.Sequence, pkg.Kind, pkg.Seats, pkg.Edition, pkg.Term, pkg.IssuedAt.UTC(), pkg.ExpiresAt, pkg.MaintenanceUntil); err != nil {
			return "", fmt.Errorf("store license_package: %w", err)
		}
	}
	// Keep license.signed_file in sync as the single authoritative stored artifact and
	// notify every API process to reload settings (same channel as PutInstanceSettings).
	if err := putLicenseSignedFileTx(ctx, tx, setRow, now); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return license.SetVerdictAccept, nil
}

// RecordLegacyV2LicenseSet persists the legacy v2 artifact as the synthetic sequence-0
// projection (format_version 2) when the installation is still in the v2 regime.
// Putting a v2 artifact into the projection follows the legacy CheckReplacementFloor
// rule: a strictly newer issued_at replaces the projection; otherwise (equal/older)
// the stored projection is kept. Once a v3 set is installed a v2 artifact is refused
// with license.ErrDowngradeV2.
func (p *PG) RecordLegacyV2LicenseSet(ctx context.Context, raw []byte, payload license.Payload, now time.Time) error {
	sig := ""
	var f license.File
	if json.Unmarshal(raw, &f) == nil {
		sig = f.Signature
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockLicenseSetTx(ctx, tx); err != nil {
		return err
	}
	cur, err := readInstalledSetTx(ctx, tx)
	if err != nil {
		return err
	}
	if cur != nil {
		if err := license.CheckLegacyV2Replacement(cur.InstalledState()); err != nil {
			return err
		}
		if cur.FormatVersion == 2 && cur.Sequence == 0 && !payload.IssuedAt.UTC().After(cur.IssuedAt.UTC()) {
			// Legacy CheckReplacementFloor keeps the installed (newer or equal) projection.
			// The incoming artifact is older or equal and must never reach
			// instance_settings['license.signed_file'] (priority 1 of
			// ResolveEffectiveLicense): a synced setting is left untouched, and an empty
			// setting is healed from the installed projection cur.SignedFile — never
			// from raw. A populated setting that differs from the projection is left as
			// is (reconciling a divergent authoritative artifact is the caller's job).
			current, qerr := readSignedFileTx(ctx, tx)
			if qerr != nil {
				return qerr
			}
			if len(current) == 0 && len(cur.SignedFile) > 0 {
				if err := putLicenseSignedFileTx(ctx, tx, []byte(cur.SignedFile), now); err != nil {
					return err
				}
				return tx.Commit(ctx)
			}
			return nil
		}
	}
	pkg := license.LegacyV2Package(payload)
	if _, err := tx.Exec(ctx, `INSERT INTO license_set (singleton, format_version, set_id, sequence, key_id, issued_at, canonical_sha256, signed_file, installed_at)
		VALUES (true, 2, $1::uuid, 0, $2, $3, $4, $5::jsonb, $6)
		ON CONFLICT (singleton) DO UPDATE SET
			format_version = 2, set_id = EXCLUDED.set_id, sequence = 0, key_id = EXCLUDED.key_id, issued_at = EXCLUDED.issued_at,
			canonical_sha256 = EXCLUDED.canonical_sha256, converted_from_v2 = false, grace_forfeited_until = NULL,
			notice_ack_at = NULL, signed_file = EXCLUDED.signed_file, installed_at = EXCLUDED.installed_at`,
		ids.Normalize(payload.InstanceID), payload.KeyID, payload.IssuedAt.UTC(), canonicalV2Hash(payload, sig), string(raw), now.UTC()); err != nil {
		return fmt.Errorf("store legacy license_set: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM license_package`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO license_package (package_id, set_sequence, kind, seats, edition, term, issued_at, expires_at, maintenance_until)
		VALUES ($1::uuid, 0, 'base', $2, $3, $4, $5, $6, $7)`,
		pkg.PackageID, pkg.Seats, pkg.Edition, pkg.Term, pkg.IssuedAt, pkg.ExpiresAt, pkg.MaintenanceUntil); err != nil {
		return fmt.Errorf("store legacy license_package: %w", err)
	}
	if err := putLicenseSignedFileTx(ctx, tx, raw, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func canonicalV2Hash(payload license.Payload, sig string) string {
	// The legacy fingerprint is the canonical v2 payload hash plus a short prefix of the
	// signature. It is not used for v3 idempotence (which hashes the signed v3 set).
	s := strings.TrimSpace(sig)
	if len(s) > 16 {
		s = s[:16]
	}
	return license.LegacyV2CanonicalSHA256(payload) + ":" + s
}

// licenseSetAdvisoryLock serializes every license_set writer (InstallLicenseSet,
// RecordLegacyV2LicenseSet) across transactions and processes. SELECT ... FOR UPDATE on
// the singleton row cannot do it while the table is empty (no row to lock), so two
// concurrent first installs could both read cur == nil and the later INSERT ... ON
// CONFLICT would overwrite the winner unconditionally. The transaction-scoped advisory
// lock releases on commit/rollback.
const licenseSetAdvisoryLock = "cendoryx.license_set:singleton"

func lockLicenseSetTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", licenseSetAdvisoryLock); err != nil {
		return fmt.Errorf("lock license_set: %w", err)
	}
	return nil
}

// readSignedFileTx returns instance_settings['license.signed_file'] (nil when absent).
func readSignedFileTx(ctx context.Context, tx pgx.Tx) ([]byte, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT value FROM instance_settings WHERE key = $1`, SettingLicenseSignedFile).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read license.signed_file: %w", err)
	}
	return raw, nil
}

// putLicenseSignedFileTx upserts instance_settings['license.signed_file'] and emits the
// same NOTIFY as PutInstanceSettings so other API processes reload without a restart.
func putLicenseSignedFileTx(ctx context.Context, tx pgx.Tx, raw []byte, now time.Time) error {
	if _, err := tx.Exec(ctx, `INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES ($1, $2::jsonb, 'license:set', $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		SettingLicenseSignedFile, string(raw), now.UTC()); err != nil {
		return fmt.Errorf("store license.signed_file: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT pg_notify($1, $2)", SettingsChannel, SettingLicenseSignedFile); err != nil {
		return fmt.Errorf("notify settings change: %w", err)
	}
	return nil
}

func readInstalledSetTx(ctx context.Context, tx pgx.Tx) (*InstalledLicenseSet, error) {
	var s InstalledLicenseSet
	var signed []byte
	err := tx.QueryRow(ctx, `SELECT format_version, set_id::text, sequence, key_id, issued_at, canonical_sha256,
			converted_from_v2, grace_forfeited_until, notice_ack_at, signed_file, installed_at
		FROM license_set WHERE singleton FOR UPDATE`).
		Scan(&s.FormatVersion, &s.SetID, &s.Sequence, &s.KeyID, &s.IssuedAt, &s.CanonicalSHA256,
			&s.ConvertedFromV2, &s.GraceForfeitedUntil, &s.NoticeAckAt, &signed, &s.InstalledAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.SignedFile = json.RawMessage(signed)
	return &s, nil
}

// AckLicenseSetNotice records that an administrator dismissed the v2->v3 conversion
// notice on the MDM dashboard. It never changes entitlement or the stored signed file.
func (p *PG) AckLicenseSetNotice(ctx context.Context, now time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE license_set SET notice_ack_at = COALESCE(notice_ack_at, $1) WHERE singleton`, now.UTC())
	return err
}

// LicenseReminderEntry represents one deduplicated package expiry/void/superseded log row
// in license_reminder_log (ADR 0066 §7).
type LicenseReminderEntry struct {
	PackageID string
	Threshold string
	Ref       string
	AlertKind string
	SentAt    time.Time
}

// RecordLicenseReminders inserts primary (plus any earlier missed thresholds in alsoMark)
// into license_reminder_log inside one transaction and returns true only if primary was
// newly inserted (not yet logged).
func (p *PG) RecordLicenseReminders(ctx context.Context, primary LicenseReminderEntry, alsoMark []LicenseReminderEntry, now time.Time) (bool, error) {
	nowUTC := now.UTC()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	for _, m := range alsoMark {
		if _, err := tx.Exec(ctx, `INSERT INTO license_reminder_log (package_id, threshold, ref, alert_kind, sent_at)
			VALUES ($1::uuid, $2, $3, $4, $5)
			ON CONFLICT (package_id, threshold, ref) DO NOTHING`,
			ids.Normalize(m.PackageID), m.Threshold, m.Ref, m.AlertKind, nowUTC); err != nil {
			return false, err
		}
	}
	var inserted bool
	err = tx.QueryRow(ctx, `INSERT INTO license_reminder_log (package_id, threshold, ref, alert_kind, sent_at)
		VALUES ($1::uuid, $2, $3, $4, $5)
		ON CONFLICT (package_id, threshold, ref) DO NOTHING
		RETURNING true`,
		ids.Normalize(primary.PackageID), primary.Threshold, primary.Ref, primary.AlertKind, nowUTC).Scan(&inserted)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return inserted, nil
}

// ListLicenseReminders lists recorded reminder entries matching one or more thresholds
// logged at or after since.
func (p *PG) ListLicenseReminders(ctx context.Context, thresholds []string, since time.Time) ([]LicenseReminderEntry, error) {
	if len(thresholds) == 0 {
		return nil, nil
	}
	rows, err := p.pool.Query(ctx, `SELECT package_id::text, threshold, ref, alert_kind, sent_at
		FROM license_reminder_log
		WHERE threshold = ANY($1) AND sent_at >= $2
		ORDER BY sent_at DESC, package_id`, thresholds, since.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LicenseReminderEntry{}
	for rows.Next() {
		var e LicenseReminderEntry
		if err := rows.Scan(&e.PackageID, &e.Threshold, &e.Ref, &e.AlertKind, &e.SentAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RaiseLicenseAlert raises an installation-wide license alert for every active tenant and
// enqueues notifications ONLY to explicitly configured and transport-ready destinations.
func (p *PG) RaiseLicenseAlert(ctx context.Context, kind, severity, summary string, now time.Time) error {
	return p.raiseInstanceAlert(ctx, kind, severity, summary, now)
}
