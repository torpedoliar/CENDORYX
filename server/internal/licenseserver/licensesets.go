package licenseserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

// ADR 0066 Fase A: License Server storage for v3 license sets and packages. These are
// the persistence primitives the Fase B endpoints (issue/renew/void/check-in) build on;
// Fase A wires the schema, MemStore parity, and the backfilled projection so both
// stores behave identically.

// ErrSequenceConflict is returned when a set cannot be stored because the installation
// already has a different set at the same sequence (race or stale caller).
var ErrSequenceConflict = errors.New("license set sequence conflict")

// LicenseSetRecord is one row of license_license_set: a signed v2 backfill (sequence 0)
// or a signed v3 set (sequence >= 1). SignedFile is the complete signed artifact.
type LicenseSetRecord struct {
	ID             string          `json:"id"`
	InstallationID string          `json:"installation_id"`
	Sequence       int64           `json:"sequence"`
	KeyID          string          `json:"key_id"`
	FormatVersion  int             `json:"format_version"`
	IssuedAt       time.Time       `json:"issued_at"`
	SignedFile     json.RawMessage `json:"signed_file,omitempty"`
	SHA256         string          `json:"sha256,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	IssuedBy       string          `json:"issued_by,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

// LicensePackageRecord is one row of license_package: the queryable projection of a
// package in the installation's current set. EndedAt/EndedReason mark void or
// trial-superseded packages; the signed set row stays the source of truth.
type LicensePackageRecord struct {
	ID               string     `json:"id"`
	InstallationID   string     `json:"installation_id"`
	Kind             string     `json:"kind"`
	Seats            int        `json:"seats"`
	Edition          string     `json:"edition"`
	Term             string     `json:"term"`
	IssuedAt         time.Time  `json:"issued_at"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	MaintenanceUntil *time.Time `json:"maintenance_until,omitempty"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
	EndedReason      string     `json:"ended_reason,omitempty"`
	EndedBy          string     `json:"ended_by,omitempty"`
	EndedSetID       string     `json:"ended_set_id,omitempty"`
	CreatedSetID     string     `json:"created_set_id,omitempty"`
	UpdatedSetID     string     `json:"updated_set_id,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// LicenseSetInstallationState is the v3 conversion bookkeeping stored on
// license_installation (ADR 0066 §4.1).
type LicenseSetInstallationState struct {
	SupportsV3           bool       `json:"supports_v3"`
	LastSequence         int64      `json:"last_sequence"`
	TrialUsedAt          *time.Time `json:"trial_used_at,omitempty"`
	MDMInstalledSequence *int64     `json:"mdm_installed_sequence,omitempty"`
	MDMInstalledSHA256   string     `json:"mdm_installed_sha256,omitempty"`
	LegacyMDMOnV3        bool       `json:"legacy_mdm_on_v3"`
	ConvertedV3At        *time.Time `json:"converted_v3_at,omitempty"`
	GraceForfeitedUntil  *time.Time `json:"grace_forfeited_until,omitempty"`
}

// PackageFromSet converts a signed-set package to its projection row.
func PackageFromSet(installationID string, pkg license.Package, setID string, now time.Time) LicensePackageRecord {
	return LicensePackageRecord{
		ID:               pkg.PackageID,
		InstallationID:   installationID,
		Kind:             pkg.Kind,
		Seats:            pkg.Seats,
		Edition:          pkg.Edition,
		Term:             pkg.Term,
		IssuedAt:         pkg.IssuedAt.UTC(),
		ExpiresAt:        utcTimePtr(pkg.ExpiresAt),
		MaintenanceUntil: utcTimePtr(pkg.MaintenanceUntil),
		CreatedSetID:     setID,
		UpdatedSetID:     setID,
		CreatedAt:        now.UTC(),
		UpdatedAt:        now.UTC(),
	}
}

// LegacyPackageFromV2 converts a verified v2 payload to the projected base package row
// (sequence 0 backfill). Its package_id is deterministic: license.LegacyPackageIDForV2.
func LegacyPackageFromV2(installationID string, p license.Payload, now time.Time) LicensePackageRecord {
	pkg := license.LegacyV2Package(p)
	return LicensePackageRecord{
		ID:               pkg.PackageID,
		InstallationID:   installationID,
		Kind:             license.PackageKindBase,
		Seats:            pkg.Seats,
		Edition:          pkg.Edition,
		Term:             pkg.Term,
		IssuedAt:         pkg.IssuedAt.UTC(),
		ExpiresAt:        utcTimePtr(pkg.ExpiresAt),
		MaintenanceUntil: utcTimePtr(pkg.MaintenanceUntil),
		CreatedAt:        now.UTC(),
		UpdatedAt:        now.UTC(),
	}
}

// ProjectPackages evaluates the package projection of a stored set record at now:
// v3 records are decoded from the signed set and evaluated with license.AggregateSet
// (serve-time filtering, no grace); v2 records are projected as one base package with
// the legacy state vocabulary. RevokedAt/revoked rows return an empty list.
func ProjectPackages(set *LicenseSetRecord, now time.Time) ([]PackageStatusView, error) {
	out := []PackageStatusView{}
	if set == nil {
		return out, nil
	}
	if set.FormatVersion >= license.SetFormatVersion {
		s, err := decodeStoredSet(set.SignedFile)
		if err != nil {
			return nil, err
		}
		agg := license.AggregateSet(s, now)
		for _, ps := range agg.Packages {
			out = append(out, PackageStatusView{
				PackageID: ps.Package.PackageID, Kind: ps.Package.Kind, Seats: ps.Package.Seats,
				Edition: ps.Package.Edition, Term: ps.Package.Term, IssuedAt: ps.Package.IssuedAt,
				ExpiresAt: ps.Package.ExpiresAt, MaintenanceUntil: ps.Package.MaintenanceUntil,
				Counted: ps.Counted, Status: ps.Status, DaysLeft: ps.DaysLeft,
			})
		}
		return out, nil
	}
	var f license.File
	if err := json.Unmarshal(set.SignedFile, &f); err != nil {
		return nil, err
	}
	pkg := license.LegacyV2Package(f.License)
	st := license.PackageStatusExpired
	counted := false
	switch f.License.Evaluate(now, true) {
	case license.StateValid, license.StateGrace:
		st = license.PackageStatusActive
		counted = true
	}
	var days *int
	if counted && pkg.ExpiresAt != nil {
		d := int(pkg.ExpiresAt.UTC().Sub(now.UTC()) / (24 * time.Hour))
		if d < 0 {
			d = 0
		}
		days = &d
	}
	out = append(out, PackageStatusView{
		PackageID: pkg.PackageID, Kind: pkg.Kind, Seats: pkg.Seats, Edition: pkg.Edition, Term: pkg.Term,
		IssuedAt: pkg.IssuedAt, ExpiresAt: pkg.ExpiresAt, MaintenanceUntil: pkg.MaintenanceUntil,
		Counted: counted, Status: st, DaysLeft: days, LegacyV2: true,
	})
	return out, nil
}

// PackageStatusView is the derived per-package status shown to operators. For a legacy
// v2 backfill record, Active includes the 14-day grace window (LegacyV2=true) — the
// same semantics as computeAuthoritativeLicenseState for v2 installations.
type PackageStatusView struct {
	PackageID        string     `json:"package_id"`
	Kind             string     `json:"kind"`
	Seats            int        `json:"seats"`
	Edition          string     `json:"edition"`
	Term             string     `json:"term"`
	IssuedAt         time.Time  `json:"issued_at"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	MaintenanceUntil *time.Time `json:"maintenance_until,omitempty"`
	Counted          bool       `json:"counted"`
	Status           string     `json:"status"`
	DaysLeft         *int       `json:"days_left,omitempty"`
	LegacyV2         bool       `json:"legacy_v2,omitempty"`
}

func decodeStoredSet(raw json.RawMessage) (license.Set, error) {
	var f license.SetFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return license.Set{}, err
	}
	if f.Set.FormatVersion != license.SetFormatVersion {
		return license.Set{}, errors.New("stored set has unexpected format_version")
	}
	return f.Set, nil
}

func utcTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// NextSequence implements the ADR 0066 §4.1 allocation rule inside the caller's
// FOR UPDATE transaction (or the MemStore lock): one past the greatest of the last
// allocated sequence and the sequence the MDM reports as installed (mdm_ahead).
func NextSequence(lastSequence int64, mdmInstalled *int64) int64 {
	next := lastSequence
	if mdmInstalled != nil && *mdmInstalled > next {
		next = *mdmInstalled
	}
	return next + 1
}

// validateSetRecordForStore mirrors the database CHECK constraints so invalid data is
// rejected with a clear error before a round trip.
func validateSetRecordForStore(rec LicenseSetRecord) error {
	if !ids.IsUUID(ids.Normalize(rec.InstallationID)) {
		return errors.New("installation_id must be a UUID")
	}
	if rec.Sequence < 0 {
		return errors.New("sequence must be >= 0")
	}
	if rec.FormatVersion != 2 && rec.FormatVersion != license.SetFormatVersion {
		return errors.New("format_version must be 2 or 3")
	}
	if rec.FormatVersion == license.SetFormatVersion && rec.Sequence < 1 {
		return errors.New("v3 set sequence must be >= 1")
	}
	if len(rec.SignedFile) == 0 || !json.Valid(rec.SignedFile) {
		return errors.New("signed_file must be valid JSON")
	}
	return nil
}

func validatePackageRecordForStore(p LicensePackageRecord) error {
	if !ids.IsUUID(ids.Normalize(p.ID)) {
		return errors.New("package id must be a UUID")
	}
	switch p.Kind {
	case license.PackageKindBase, license.PackageKindSeats, license.PackageKindEdition, license.PackageKindTrial:
	default:
		return errors.New("unknown package kind")
	}
	if p.Seats < 1 || p.Seats > 1_000_000 {
		return errors.New("seats must be 1..1000000")
	}
	if p.Kind == license.PackageKindEdition && p.Seats != 1 {
		return errors.New("edition package must have seats 1")
	}
	if !license.Editions[p.Edition] {
		return errors.New("unknown edition")
	}
	if !license.Terms[p.Term] {
		return errors.New("unknown term")
	}
	// Mirror the license_package CHECK constraints (migration 0015): term packages need
	// expires_at, perpetual packages need maintenance_until and no expires_at.
	if p.Term == "perpetual" {
		if p.ExpiresAt != nil || p.MaintenanceUntil == nil {
			return errors.New("perpetual package requires maintenance_until and no expires_at")
		}
	} else if p.ExpiresAt == nil || p.MaintenanceUntil != nil {
		return errors.New("term package requires expires_at and no maintenance_until")
	}
	return nil
}

func normalizeLicPackage(p LicensePackageRecord) LicensePackageRecord {
	p.InstallationID = ids.Normalize(p.InstallationID)
	p.ID = ids.Normalize(p.ID)
	p.IssuedAt = p.IssuedAt.UTC()
	p.ExpiresAt = utcTimePtr(p.ExpiresAt)
	p.MaintenanceUntil = utcTimePtr(p.MaintenanceUntil)
	p.EndedAt = utcTimePtr(p.EndedAt)
	p.CreatedAt = p.CreatedAt.UTC()
	p.UpdatedAt = p.UpdatedAt.UTC()
	return p
}

func normalizeLicSet(r LicenseSetRecord) LicenseSetRecord {
	r.InstallationID = ids.Normalize(r.InstallationID)
	r.ID = ids.Normalize(r.ID)
	r.IssuedAt = r.IssuedAt.UTC()
	r.CreatedAt = r.CreatedAt.UTC()
	r.Reason = strings.TrimSpace(r.Reason)
	r.SHA256 = strings.ToLower(strings.TrimSpace(r.SHA256))
	return r
}

// ---- License Server store: v3 sets & packages (PGStore + MemStore) ----------------

// InsertLicenseSet stores one signed set under the installation row lock and updates
// last_sequence. It returns ErrSequenceConflict when the installation already has a
// different set at that sequence (UNIQUE (installation_id, sequence)); a byte-identical
// re-delivery of the same sequence/hash returns the stored record unchanged (idempotent).
// rec.Sequence == 0 allocates the next sequence (NextSequence over last_sequence and the
// MDM-reported mdm_installed_sequence) INSIDE the FOR UPDATE transaction, so concurrent
// callers serialize on the installation row and get 1, 2, 3... instead of colliding.
// rec.Sequence > 0 is stored as given (callers that pre-allocated, tests, backfill).
func (s *PGStore) InsertLicenseSet(ctx context.Context, rec LicenseSetRecord, actorID, actorLabel string, now time.Time) (LicenseSetRecord, error) {
	if rec.ID == "" {
		rec.ID = newUUIDString()
	}
	rec = normalizeLicSet(rec)
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now.UTC()
	}
	if rec.Sequence < 0 {
		return LicenseSetRecord{}, errors.New("sequence must be >= 0")
	}
	if rec.Sequence > 0 {
		// Validate value rules before taking the lock; sequence 0 is allocated (v3) or
		// kept (v2 backfill) inside the transaction and validated there.
		if err := validateSetRecordForStore(rec); err != nil {
			return LicenseSetRecord{}, err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LicenseSetRecord{}, err
	}
	defer tx.Rollback(ctx)
	var last int64
	var mdm *int64
	if err := tx.QueryRow(ctx, `SELECT last_sequence, mdm_installed_sequence FROM license_installation WHERE id = $1::uuid FOR UPDATE`,
		rec.InstallationID).Scan(&last, &mdm); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return LicenseSetRecord{}, ErrNotFound
		}
		return LicenseSetRecord{}, mapPGErr(err)
	}
	// A v2 record with sequence 0 is the legacy backfill projection; everything else with
	// sequence 0 asks for the next v3 sequence, allocated under this row lock.
	if rec.Sequence == 0 && rec.FormatVersion != 2 {
		rec.FormatVersion = license.SetFormatVersion
		rec.Sequence = NextSequence(last, mdm)
	}
	if err := validateSetRecordForStore(rec); err != nil {
		return LicenseSetRecord{}, err
	}
	if existing, err := scanLicenseSetRow(tx.QueryRow(ctx, `SELECT `+licenseSetCols+` FROM license_license_set WHERE installation_id = $1::uuid AND sequence = $2`,
		rec.InstallationID, rec.Sequence)); err == nil {
		if existing.SHA256 != "" && rec.SHA256 != "" && existing.SHA256 == rec.SHA256 {
			return existing, nil
		}
		return LicenseSetRecord{}, ErrSequenceConflict
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return LicenseSetRecord{}, mapPGErr(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, issued_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, NULLIF($10, '')::uuid, $11)`,
		rec.ID, rec.InstallationID, rec.Sequence, rec.KeyID, rec.FormatVersion, rec.IssuedAt, string(rec.SignedFile), rec.SHA256, rec.Reason, actorID, rec.CreatedAt); err != nil {
		if mapPGErr(err) == ErrDuplicate {
			// A concurrent insert won the UNIQUE (installation_id, sequence) race.
			return LicenseSetRecord{}, ErrSequenceConflict
		}
		return LicenseSetRecord{}, mapPGErr(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE license_installation SET last_sequence = GREATEST(last_sequence, $2), updated_at = $3 WHERE id = $1::uuid`,
		rec.InstallationID, rec.Sequence, now.UTC()); err != nil {
		return LicenseSetRecord{}, err
	}
	if err := insertAuditTx(ctx, tx, now.UTC(), "operator", actorID, actorLabel, "license.set_issue", "installation", rec.InstallationID, map[string]any{
		"set_id": rec.ID, "sequence": rec.Sequence, "format_version": rec.FormatVersion, "reason": rec.Reason, "sha256": rec.SHA256,
	}); err != nil {
		return LicenseSetRecord{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return LicenseSetRecord{}, err
	}
	return rec, nil
}

const licenseSetCols = `id::text, installation_id::text, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, COALESCE(issued_by::text, ''), created_at`

func scanLicenseSetRow(sc pgScanner) (LicenseSetRecord, error) {
	var r LicenseSetRecord
	var signed []byte
	err := sc.Scan(&r.ID, &r.InstallationID, &r.Sequence, &r.KeyID, &r.FormatVersion, &r.IssuedAt, &signed, &r.SHA256, &r.Reason, &r.IssuedBy, &r.CreatedAt)
	r.SignedFile = json.RawMessage(signed)
	return r, err
}

// ListLicenseSets returns every stored set of an installation, newest sequence first.
func (s *PGStore) ListLicenseSets(ctx context.Context, instID string) ([]LicenseSetRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+licenseSetCols+` FROM license_license_set WHERE installation_id = $1::uuid ORDER BY sequence DESC`, ids.Normalize(instID))
	if err != nil {
		return nil, mapPGErr(err)
	}
	defer rows.Close()
	out := []LicenseSetRecord{}
	for rows.Next() {
		r, err := scanLicenseSetRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LatestLicenseSet returns the highest-sequence stored set of an installation, or
// (nil, nil) when the installation has no set yet.
func (s *PGStore) LatestLicenseSet(ctx context.Context, instID string) (*LicenseSetRecord, error) {
	r, err := scanLicenseSetRow(s.pool.QueryRow(ctx, `SELECT `+licenseSetCols+` FROM license_license_set WHERE installation_id = $1::uuid ORDER BY sequence DESC LIMIT 1`, ids.Normalize(instID)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, mapPGErr(err)
	}
	return &r, nil
}

const licensePackageCols = `id::text, installation_id::text, kind, seats, edition, term, issued_at, expires_at, maintenance_until,
	ended_at, ended_reason, COALESCE(ended_by::text, ''), COALESCE(ended_set_id::text, ''), COALESCE(created_set_id::text, ''),
	COALESCE(updated_set_id::text, ''), created_at, updated_at`

func scanLicensePackageRow(sc pgScanner) (LicensePackageRecord, error) {
	var p LicensePackageRecord
	err := sc.Scan(&p.ID, &p.InstallationID, &p.Kind, &p.Seats, &p.Edition, &p.Term, &p.IssuedAt, &p.ExpiresAt, &p.MaintenanceUntil,
		&p.EndedAt, &p.EndedReason, &p.EndedBy, &p.EndedSetID, &p.CreatedSetID, &p.UpdatedSetID, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// UpsertLicensePackage inserts or updates the projected package row (by package_id).
// It does not change ended_* columns; use VoidLicensePackage for that.
func (s *PGStore) UpsertLicensePackage(ctx context.Context, p LicensePackageRecord, now time.Time) (LicensePackageRecord, error) {
	if p.ID == "" {
		p.ID = newUUIDString()
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now.UTC()
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now.UTC()
	}
	p = normalizeLicPackage(p)
	if err := validatePackageRecordForStore(p); err != nil {
		return LicensePackageRecord{}, err
	}
	r, err := scanLicensePackageRow(s.pool.QueryRow(ctx, `INSERT INTO license_package
		(id, installation_id, kind, seats, edition, term, issued_at, expires_at, maintenance_until,
		 ended_reason, created_set_id, updated_set_id, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, '', NULLIF($10, '')::uuid, NULLIF($11, '')::uuid, $12, $13)
		ON CONFLICT (id) DO UPDATE SET
			kind = EXCLUDED.kind, seats = EXCLUDED.seats, edition = EXCLUDED.edition, term = EXCLUDED.term,
			issued_at = EXCLUDED.issued_at, expires_at = EXCLUDED.expires_at, maintenance_until = EXCLUDED.maintenance_until,
			updated_set_id = EXCLUDED.updated_set_id, updated_at = EXCLUDED.updated_at
		WHERE license_package.installation_id = EXCLUDED.installation_id AND license_package.ended_at IS NULL
		RETURNING `+licensePackageCols,
		p.ID, p.InstallationID, p.Kind, p.Seats, p.Edition, p.Term, p.IssuedAt, p.ExpiresAt, p.MaintenanceUntil,
		p.CreatedSetID, p.UpdatedSetID, p.CreatedAt, p.UpdatedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the row belongs to another installation (package_id is a global primary
		// key: never return another installation's package) or it is an ended package,
		// which must stay ended and is returned unchanged instead of being resurrected.
		existing, qerr := scanLicensePackageRow(s.pool.QueryRow(ctx, `SELECT `+licensePackageCols+` FROM license_package WHERE id = $1::uuid AND installation_id = $2::uuid`, p.ID, p.InstallationID))
		if qerr != nil {
			if errors.Is(qerr, pgx.ErrNoRows) {
				return LicensePackageRecord{}, ErrSequenceConflict
			}
			return LicensePackageRecord{}, mapPGErr(qerr)
		}
		return existing, nil
	}
	if err != nil {
		if mapPGErr(err) == ErrDuplicate {
			return LicensePackageRecord{}, ErrSequenceConflict
		}
		return LicensePackageRecord{}, mapPGErr(err)
	}
	return r, nil
}

// VoidLicensePackage ends a projected package with ended_reason 'void' or
// 'trial_superseded'. Voiding an already-ended package returns ErrAlreadyRevoked.
func (s *PGStore) VoidLicensePackage(ctx context.Context, instID, packageID, reason, endedSetID, actorID string, now time.Time) (LicensePackageRecord, error) {
	if reason != "void" && reason != "trial_superseded" {
		return LicensePackageRecord{}, errors.New("ended reason must be void or trial_superseded")
	}
	row := s.pool.QueryRow(ctx, `UPDATE license_package
		SET ended_at = $4, ended_reason = $3, ended_by = NULLIF($5, '')::uuid, ended_set_id = NULLIF($6, '')::uuid, updated_at = $4
		WHERE id = $1::uuid AND installation_id = $2::uuid AND ended_at IS NULL
		RETURNING `+licensePackageCols, ids.Normalize(packageID), ids.Normalize(instID), reason, now.UTC(), actorID, endedSetID)
	p, err := scanLicensePackageRow(row)
	if errors.Is(err, pgx.ErrNoRows) {
		var exists bool
		if qerr := s.pool.QueryRow(ctx, `SELECT true FROM license_package WHERE id = $1::uuid AND installation_id = $2::uuid`, ids.Normalize(packageID), ids.Normalize(instID)).Scan(&exists); qerr != nil {
			if errors.Is(qerr, pgx.ErrNoRows) {
				return LicensePackageRecord{}, ErrNotFound
			}
			return LicensePackageRecord{}, mapPGErr(qerr)
		}
		return LicensePackageRecord{}, ErrAlreadyRevoked
	}
	return p, mapPGErr(err)
}

// ListLicensePackages lists the projected packages of an installation: active rows
// (ended_at IS NULL) first, then ended rows, newest issued_at first.
func (s *PGStore) ListLicensePackages(ctx context.Context, instID string) ([]LicensePackageRecord, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+licensePackageCols+` FROM license_package WHERE installation_id = $1::uuid
		ORDER BY (ended_at IS NULL) DESC, issued_at DESC, kind, id`, ids.Normalize(instID))
	if err != nil {
		return nil, mapPGErr(err)
	}
	defer rows.Close()
	out := []LicensePackageRecord{}
	for rows.Next() {
		p, err := scanLicensePackageRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetLicenseSetInstallationState reads the v3 conversion bookkeeping of an installation.
func (s *PGStore) GetLicenseSetInstallationState(ctx context.Context, instID string) (LicenseSetInstallationState, error) {
	var st LicenseSetInstallationState
	var trial, conv, grace *time.Time
	err := s.pool.QueryRow(ctx, `SELECT supports_v3, last_sequence, trial_used_at, mdm_installed_sequence, mdm_installed_sha256,
			legacy_mdm_on_v3, converted_v3_at, grace_forfeited_until
		FROM license_installation WHERE id = $1::uuid`, ids.Normalize(instID)).
		Scan(&st.SupportsV3, &st.LastSequence, &trial, &st.MDMInstalledSequence, &st.MDMInstalledSHA256, &st.LegacyMDMOnV3, &conv, &grace)
	if errors.Is(err, pgx.ErrNoRows) {
		return LicenseSetInstallationState{}, ErrNotFound
	}
	if err != nil {
		return LicenseSetInstallationState{}, mapPGErr(err)
	}
	st.TrialUsedAt = utcTimePtr(trial)
	st.ConvertedV3At = utcTimePtr(conv)
	st.GraceForfeitedUntil = utcTimePtr(grace)
	return st, nil
}

// ListInstallationsForSetBackfill lists installations the migration 0015 backfill would
// project: no license_license_set yet, and the single canonical-latest license_issued row
// (issued_at DESC, created_at DESC, non-revoked first, id DESC — the ordering used by
// GetInstallation/ListInstallationLicenses) is non-revoked and format_version 2. A newest
// revoked or non-v2 row wins the latest slot, so that installation is not listed — same
// predicate as migrations-central/0015_license_packages.sql.
func (s *PGStore) ListInstallationsForSetBackfill(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		WITH latest AS (
			SELECT DISTINCT ON (i.installation_id) i.installation_id, i.format_version, i.revoked_at
			FROM license_issued i
			ORDER BY i.installation_id, i.issued_at DESC, i.created_at DESC, (i.revoked_at IS NULL) DESC, i.id DESC
		)
		SELECT l.installation_id::text FROM latest l
		WHERE l.revoked_at IS NULL AND l.format_version = 2
		  AND NOT EXISTS (SELECT 1 FROM license_license_set s WHERE s.installation_id = l.installation_id)
		ORDER BY l.installation_id`)
	if err != nil {
		return nil, mapPGErr(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---- ADR 0066 Fase B: atomic set/package planning, issuance, void & views -----------

type SetSigner func(instanceID, fingerprint string, packages []license.Package, sequence int64, now time.Time) (license.SetFile, []byte, string, error)
type LegacyV2PayloadSigner func(lp license.Payload) (license.File, []byte, string, error)

type LicenseChangeExecRequest struct {
	PlanRequest
	// offline, when set, creates or refreshes the installation from a verified offline
	// request inside the same transaction as the plan.
	offline *offlineSignRequest
}

type offlineSignRequest struct {
	customerID string
	request    OfflineLicenseRequest
	preview    bool // plan only: the transaction is rolled back
}

// offlineSequence: the MDM only needs a higher sequence than the one it holds, and an empty or
// restored database does not know that number. Unix time is above any sequence issued before.
// Applied after the plan hash check so the hash does not change every second.
func offlineSequence(next int64, now time.Time) int64 { return max(next, now.Unix()) }

func offlineSignAudit(o *offlineSignRequest, plan LicensePlan) map[string]any {
	return map[string]any{"customer_id": o.customerID, "server_version": o.request.ServerVersion, "sequence": plan.SequenceAfter}
}

type VoidPackageExecRequest struct {
	ExpectedSequence  *int64 `json:"expected_sequence,omitempty"`
	ExpectedPlanHash  string `json:"expected_plan_hash,omitempty"`
	ConfirmConversion bool   `json:"confirm_conversion,omitempty"`
}

type LicenseChangeResult struct {
	Set           *LicenseSetRecord   `json:"set"`
	Packages      []PackageStatusView `json:"packages"`
	Legacy        bool                `json:"legacy"`
	Sequence      int64               `json:"sequence"`
	Plan          LicensePlan         `json:"plan"`
	IssuedLicense *IssuedLicense      `json:"issued_license,omitempty"`
}

type CheckInStoreResult struct {
	Installation    Installation
	License         json.RawMessage
	LicenseSequence *int64
	LicenseSHA256   string
	Revoked         bool
	RevokedAt       *time.Time
	RevokedReason   string
}

type PackageListEntry struct {
	PackageStatusView
	EndedAt     *time.Time `json:"ended_at,omitempty"`
	EndedReason string     `json:"ended_reason,omitempty"`
}

type InstallationPackagesView struct {
	InstallationID       string                     `json:"installation_id"`
	SupportsV3           bool                       `json:"supports_v3"`
	LegacyMDMOnV3        bool                       `json:"legacy_mdm_on_v3"`
	MDMAhead             bool                       `json:"mdm_ahead"`
	SetConflict          bool                       `json:"set_conflict"`
	LastSequence         int64                      `json:"last_sequence"`
	MDMInstalledSequence *int64                     `json:"mdm_installed_sequence,omitempty"`
	MDMInstalledSHA256   string                     `json:"mdm_installed_sha256,omitempty"`
	ConvertedV3At        *time.Time                 `json:"converted_v3_at,omitempty"`
	GraceForfeitedUntil  *time.Time                 `json:"grace_forfeited_until,omitempty"`
	Aggregate            *InstallationAggregateView `json:"aggregate,omitempty"`
	Packages             []PackageListEntry         `json:"packages"`
}

func BuildInstallationPackagesView(inst Installation, latestSet *LicenseSetRecord, pkgRows []LicensePackageRecord, now time.Time) InstallationPackagesView {
	out := InstallationPackagesView{
		InstallationID:       inst.ID,
		SupportsV3:           inst.SupportsV3,
		LegacyMDMOnV3:        inst.LegacyMDMOnV3,
		MDMAhead:             inst.MDMAhead,
		SetConflict:          inst.SetConflict,
		LastSequence:         inst.LastSequence,
		MDMInstalledSequence: inst.MDMInstalledSequence,
		MDMInstalledSHA256:   inst.MDMInstalledSHA256,
		ConvertedV3At:        inst.ConvertedV3At,
		GraceForfeitedUntil:  inst.GraceForfeitedUntil,
		Aggregate:            ComputeInstallationAggregate(inst, latestSet, now),
		Packages:             make([]PackageListEntry, 0, len(pkgRows)),
	}
	isV3 := inst.LatestSetFormat >= license.SetFormatVersion || (latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion)
	projectedMap := make(map[string]PackageStatusView)
	if latestSet != nil {
		if pv, err := ProjectPackages(latestSet, now); err == nil {
			for _, item := range pv {
				projectedMap[item.PackageID] = item
			}
		}
	}
	for _, r := range pkgRows {
		if r.EndedAt != nil {
			st := "void"
			if r.EndedReason == "trial_superseded" {
				st = "trial_superseded"
			}
			out.Packages = append(out.Packages, PackageListEntry{
				PackageStatusView: PackageStatusView{
					PackageID: r.ID, Kind: r.Kind, Seats: r.Seats, Edition: r.Edition, Term: r.Term,
					IssuedAt: r.IssuedAt, ExpiresAt: r.ExpiresAt, MaintenanceUntil: r.MaintenanceUntil,
					Counted: false, Status: st, LegacyV2: !isV3,
				},
				EndedAt:     r.EndedAt,
				EndedReason: r.EndedReason,
			})
			continue
		}
		if pv, ok := projectedMap[r.ID]; ok {
			out.Packages = append(out.Packages, PackageListEntry{PackageStatusView: pv})
			continue
		}
		// Fallback when package row exists without set projection (e.g. direct v2 activation).
		pkg := license.Package{
			PackageID: r.ID, Kind: r.Kind, Seats: r.Seats, Edition: r.Edition, Term: r.Term,
			IssuedAt: r.IssuedAt, ExpiresAt: r.ExpiresAt, MaintenanceUntil: r.MaintenanceUntil,
		}
		if isV3 {
			counted := license.PackageCounted(pkg, now)
			st := license.PackageStatusExpired
			var days *int
			if counted {
				st = license.PackageStatusActive
				if pkg.Term != "perpetual" && pkg.ExpiresAt != nil {
					d := int(pkg.ExpiresAt.UTC().Sub(now.UTC()) / (24 * time.Hour))
					if d < 0 {
						d = 0
					}
					days = &d
				}
			}
			out.Packages = append(out.Packages, PackageListEntry{
				PackageStatusView: PackageStatusView{
					PackageID: r.ID, Kind: r.Kind, Seats: r.Seats, Edition: r.Edition, Term: r.Term,
					IssuedAt: r.IssuedAt, ExpiresAt: r.ExpiresAt, MaintenanceUntil: r.MaintenanceUntil,
					Counted: counted, Status: st, DaysLeft: days,
				},
			})
		} else {
			lp := license.Payload{
				FormatVersion: 2, InstanceID: inst.ID, Seats: r.Seats, Edition: r.Edition, Term: r.Term,
				IssuedAt: r.IssuedAt, ExpiresAt: r.ExpiresAt, MaintenanceUntil: r.MaintenanceUntil,
			}
			pv := projectV2Packages([]license.Package{pkg}, lp, now)
			if len(pv) > 0 {
				out.Packages = append(out.Packages, PackageListEntry{PackageStatusView: pv[0]})
			}
		}
	}
	return out
}

func (s *PGStore) loadPlanInputTx(ctx context.Context, tx pgx.Tx, instID string, now time.Time, lockForUpdate bool) (PlanInput, string, bool, error) {
	instID = ids.Normalize(instID)
	q := `SELECT i.supports_v3, i.last_sequence, i.trial_used_at, i.mdm_installed_sequence, i.device_count, i.key_fingerprint, c.active
		FROM license_installation i
		JOIN license_customer c ON c.id = i.customer_id
		WHERE i.id = $1::uuid`
	if lockForUpdate {
		q += ` FOR UPDATE OF i`
	}
	var in PlanInput
	in.Now = now.UTC()
	in.InstallationID = instID
	in.EndedPackageIDs = make(map[string]bool)
	var keyFP string
	var custActive bool
	var trialAt *time.Time
	err := tx.QueryRow(ctx, q, instID).Scan(&in.SupportsV3, &in.LastSequence, &trialAt, &in.MDMSequence, &in.DevicesUsed, &keyFP, &custActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return PlanInput{}, "", false, ErrNotFound
	}
	if err != nil {
		return PlanInput{}, "", false, mapPGErr(err)
	}
	in.TrialUsedAt = utcTimePtr(trialAt)

	if setRec, err := scanLicenseSetRow(tx.QueryRow(ctx, `SELECT `+licenseSetCols+` FROM license_license_set WHERE installation_id = $1::uuid ORDER BY sequence DESC LIMIT 1`, instID)); err == nil {
		in.CurrentSet = &setRec
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return PlanInput{}, "", false, mapPGErr(err)
	}

	if lic, err := scanLicense(tx.QueryRow(ctx, `SELECT `+licenseCols+` FROM license_issued WHERE installation_id = $1::uuid ORDER BY issued_at DESC, created_at DESC, (revoked_at IS NULL) DESC, id DESC LIMIT 1`, instID)); err == nil {
		in.HasAnyHistory = true
		if lic.RevokedAt != nil {
			if in.CurrentSet == nil || in.CurrentSet.FormatVersion == 2 {
				in.Revoked = true
			}
		} else {
			in.LegacyV2 = &lic
		}
		if lic.Kind == LicenseKindTrial && in.TrialUsedAt == nil {
			t := lic.CreatedAt.UTC()
			in.TrialUsedAt = &t
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return PlanInput{}, "", false, mapPGErr(err)
	}
	if !in.HasAnyHistory {
		var hasAny bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM license_issued WHERE installation_id = $1::uuid) OR EXISTS(SELECT 1 FROM license_license_set WHERE installation_id = $1::uuid)`, instID).Scan(&hasAny); err == nil {
			in.HasAnyHistory = hasAny
		}
	}

	rows, err := tx.Query(ctx, `SELECT `+licensePackageCols+` FROM license_package WHERE installation_id = $1::uuid ORDER BY (ended_at IS NULL) DESC, issued_at ASC, kind, id`, instID)
	if err != nil {
		return PlanInput{}, "", false, mapPGErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanLicensePackageRow(rows)
		if err != nil {
			return PlanInput{}, "", false, err
		}
		if p.EndedAt != nil {
			in.EndedPackageIDs[ids.Normalize(p.ID)] = true
		} else {
			in.ActivePackages = append(in.ActivePackages, p)
		}
	}
	if err := rows.Err(); err != nil {
		return PlanInput{}, "", false, err
	}
	return in, strings.ToLower(strings.TrimSpace(keyFP)), custActive, nil
}

func (s *PGStore) PlanLicenseChange(ctx context.Context, instID string, req PlanRequest, now time.Time) (LicensePlan, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return LicensePlan{}, err
	}
	defer tx.Rollback(ctx)
	in, _, _, err := s.loadPlanInputTx(ctx, tx, instID, now, false)
	if err != nil {
		return LicensePlan{}, err
	}
	return PlanChange(in, req)
}

func checkPlanPreconditions(plan LicensePlan, expectedHash string, ackDowngrade, confirmConversion bool) error {
	if strings.TrimSpace(expectedHash) != "" && plan.PlanHash != strings.TrimSpace(expectedHash) {
		return &PlanError{
			HTTPCode: http.StatusConflict,
			Code:     "plan_changed",
			Message:  "status instalasi berubah setelah pratinjau; muat ulang pratinjau sebelum menerbitkan",
			Plan:     &plan,
		}
	}
	if slices.Contains(plan.Requires, "acknowledge_downgrade") && !ackDowngrade {
		return &PlanError{
			HTTPCode: http.StatusConflict,
			Code:     "downgrade_requires_confirm",
			Message:  "penurunan seat atau edisi memerlukan konfirmasi eksplisit (acknowledge_downgrade: true)",
			Plan:     &plan,
		}
	}
	if slices.Contains(plan.Requires, "confirm_conversion") && !confirmConversion {
		return &PlanError{
			HTTPCode: http.StatusConflict,
			Code:     "confirm_conversion_required",
			Message:  "konversi ke format v3 menghanguskan sisa masa tenggang v2 dan memerlukan konfirmasi (confirm_conversion: true)",
			Plan:     &plan,
		}
	}
	return nil
}

func planAuditSummary(plan LicensePlan) map[string]any {
	return map[string]any{
		"action":          plan.Action,
		"sequence_before": plan.SequenceBefore,
		"sequence_after":  plan.SequenceAfter,
		"format_before":   plan.FormatBefore,
		"format_after":    plan.FormatAfter,
		"before":          plan.Before,
		"after":           plan.After,
		"grace_forfeited": plan.GraceForfeited,
		"downgrade":       plan.Downgrade,
	}
}

func (s *PGStore) ExecuteLicenseChange(ctx context.Context, instID string, req LicenseChangeExecRequest, signerV3 SetSigner, signerV2 LegacyV2PayloadSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error) {
	now = now.UTC()
	instID = ids.Normalize(instID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	defer tx.Rollback(ctx)

	if o := req.offline; o != nil {
		if err := upsertOfflineInstallationTx(ctx, tx, o.customerID, o.request, "unlicensed", now); err != nil {
			return LicenseChangeResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET supports_v3 = true WHERE id = $1::uuid`, instID); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
	}
	in, keyFP, custActive, err := s.loadPlanInputTx(ctx, tx, instID, now, true)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	if !custActive {
		return LicenseChangeResult{}, ErrCustomerInactive
	}
	plan, err := PlanChange(in, req.PlanRequest)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	if req.offline != nil && req.offline.preview {
		return LicenseChangeResult{Plan: plan}, nil // the deferred rollback discards the upsert
	}
	if err := checkPlanPreconditions(plan, req.ExpectedPlanHash, req.AcknowledgeDowngrade, req.ConfirmConversion); err != nil {
		return LicenseChangeResult{}, err
	}
	if o := req.offline; o != nil {
		plan.SequenceAfter = offlineSequence(plan.SequenceAfter, now)
		if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.offline_sign", "installation", instID, offlineSignAudit(o, plan)); err != nil {
			return LicenseChangeResult{}, err
		}
	}

	var res LicenseChangeResult
	res.Plan = plan
	res.Legacy = plan.LegacyMDM
	res.Packages = plan.PackagesAfter

	if !plan.LegacyMDM {
		if signerV3 == nil {
			return LicenseChangeResult{}, errors.New("v3 set signer is required")
		}
		sf, raw, keyID, err := signerV3(instID, keyFP, plan.nextPackages, plan.SequenceAfter, now)
		if err != nil {
			return LicenseChangeResult{}, err
		}
		setRec := LicenseSetRecord{
			ID:             newUUIDString(),
			InstallationID: instID,
			Sequence:       sf.Set.Sequence,
			KeyID:          keyID,
			FormatVersion:  license.SetFormatVersion,
			IssuedAt:       sf.Set.IssuedAt,
			SignedFile:     raw,
			SHA256:         license.SetHash(sf.Set),
			Reason:         plan.setReason,
			IssuedBy:       actorID,
			CreatedAt:      now,
		}
		if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, issued_by, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, NULLIF($10, '')::uuid, $11)`,
			setRec.ID, setRec.InstallationID, setRec.Sequence, setRec.KeyID, setRec.FormatVersion, setRec.IssuedAt, string(setRec.SignedFile), setRec.SHA256, setRec.Reason, actorID, setRec.CreatedAt); err != nil {
			if mapPGErr(err) == ErrDuplicate {
				return LicenseChangeResult{}, ErrSequenceConflict
			}
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if err := applyPackageMutationsTx(ctx, tx, instID, setRec.ID, plan, actorID, now); err != nil {
			return LicenseChangeResult{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET
			last_sequence = GREATEST(last_sequence, $2),
			license_state = $3,
			trial_used_at = CASE WHEN $4 THEN COALESCE(trial_used_at, $5) ELSE trial_used_at END,
			converted_v3_at = CASE WHEN $6 THEN COALESCE(converted_v3_at, $5) ELSE converted_v3_at END,
			grace_forfeited_until = CASE WHEN $7 THEN COALESCE(grace_forfeited_until, $8) ELSE grace_forfeited_until END,
			updated_at = $5
			WHERE id = $1::uuid`,
			instID, setRec.Sequence, plan.After.State, plan.Action == "trial", now, plan.FormatBefore == 2, plan.GraceForfeited.Applies, plan.GraceForfeited.Until); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if err := emitLicenseChangeAuditsTx(ctx, tx, instID, setRec, plan, req.AcknowledgeDowngrade, actorID, actorLabel, now); err != nil {
			return LicenseChangeResult{}, err
		}
		res.Set = &setRec
		res.Sequence = setRec.Sequence
	} else {
		if signerV2 == nil || plan.legacyV2 == nil {
			return LicenseChangeResult{}, errors.New("v2 license signer is required")
		}
		lp := license.Payload{
			FormatVersion:          2,
			InstanceID:             instID,
			InstanceKeyFingerprint: keyFP,
			Seats:                  plan.legacyV2.Seats,
			Edition:                plan.legacyV2.Edition,
			Term:                   plan.legacyV2.Term,
			IssuedAt:               now,
			ExpiresAt:              utcTimePtr(plan.legacyV2.ExpiresAt),
			MaintenanceUntil:       utcTimePtr(plan.legacyV2.MaintenanceUntil),
		}
		lf, raw, keyID, err := signerV2(lp)
		if err != nil {
			return LicenseChangeResult{}, err
		}
		lic := IssuedLicense{
			ID:               newUUIDString(),
			InstallationID:   instID,
			KeyID:            keyID,
			FormatVersion:    2,
			Seats:            lf.License.Seats,
			Edition:          lf.License.Edition,
			Term:             lf.License.Term,
			IssuedAt:         lf.License.IssuedAt,
			ExpiresAt:        lf.License.ExpiresAt,
			MaintenanceUntil: lf.License.MaintenanceUntil,
			SignedFile:       raw,
			IssuedBy:         actorID,
			Kind:             plan.legacyV2.Kind,
			CreatedAt:        now,
		}
		if _, err := tx.Exec(ctx, `INSERT INTO license_issued (id, installation_id, key_id, format_version, seats, edition, term, issued_at, expires_at, maintenance_until, signed_file, issued_by, kind, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11::jsonb, NULLIF($12, '')::uuid, $13, $14)`,
			lic.ID, lic.InstallationID, lic.KeyID, lic.FormatVersion, lic.Seats, lic.Edition, lic.Term,
			lic.IssuedAt, lic.ExpiresAt, lic.MaintenanceUntil, string(lic.SignedFile), actorID, lic.Kind, now); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		setRec := LicenseSetRecord{
			ID:             newUUIDString(),
			InstallationID: instID,
			Sequence:       plan.SequenceAfter,
			KeyID:          keyID,
			FormatVersion:  2,
			IssuedAt:       lf.License.IssuedAt,
			SignedFile:     raw,
			SHA256:         license.LegacyV2CanonicalSHA256(lf.License),
			Reason:         plan.setReason,
			IssuedBy:       actorID,
			CreatedAt:      now,
		}
		if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, issued_by, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, NULLIF($10, '')::uuid, $11)`,
			setRec.ID, setRec.InstallationID, setRec.Sequence, setRec.KeyID, setRec.FormatVersion, setRec.IssuedAt, string(setRec.SignedFile), setRec.SHA256, setRec.Reason, actorID, setRec.CreatedAt); err != nil {
			if mapPGErr(err) == ErrDuplicate {
				return LicenseChangeResult{}, ErrSequenceConflict
			}
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if err := applyPackageMutationsTx(ctx, tx, instID, setRec.ID, plan, actorID, now); err != nil {
			return LicenseChangeResult{}, err
		}
		authState := computeAuthoritativeLicenseState(&lic, now)
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET
			last_sequence = GREATEST(last_sequence, $2),
			license_state = $3,
			trial_used_at = CASE WHEN $4 THEN COALESCE(trial_used_at, $5) ELSE trial_used_at END,
			updated_at = $5
			WHERE id = $1::uuid`,
			instID, setRec.Sequence, authState, plan.Action == "trial", now); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.issue", "installation", instID, map[string]any{
			"license_id": lic.ID, "seats": lic.Seats, "edition": lic.Edition, "term": lic.Term, "key_id": lic.KeyID,
			"action": plan.Action, "acknowledged_downgrade": req.AcknowledgeDowngrade, "plan": planAuditSummary(plan),
		}); err != nil {
			return LicenseChangeResult{}, err
		}
		res.Set = &setRec
		res.Sequence = setRec.Sequence
		res.IssuedLicense = &lic
	}

	if err := tx.Commit(ctx); err != nil {
		return LicenseChangeResult{}, err
	}
	return res, nil
}

func (s *PGStore) VoidInstallationPackage(ctx context.Context, instID, packageID, reason string, req VoidPackageExecRequest, signerV3 SetSigner, actorID, actorLabel string, now time.Time) (LicenseChangeResult, error) {
	now = now.UTC()
	instID = ids.Normalize(instID)
	packageID = ids.Normalize(packageID)
	reason = strings.TrimSpace(reason)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	defer tx.Rollback(ctx)

	in, keyFP, _, err := s.loadPlanInputTx(ctx, tx, instID, now, true)
	if err != nil {
		return LicenseChangeResult{}, err
	}
	plan, err := PlanChange(in, PlanRequest{
		Action:            "void",
		PackageID:         packageID,
		ExpectedSequence:  req.ExpectedSequence,
		ConfirmConversion: req.ConfirmConversion,
		Reason:            reason,
	})
	if err != nil {
		return LicenseChangeResult{}, err
	}
	if err := checkPlanPreconditions(plan, req.ExpectedPlanHash, false, req.ConfirmConversion); err != nil {
		return LicenseChangeResult{}, err
	}

	var res LicenseChangeResult
	res.Plan = plan
	res.Legacy = plan.LegacyMDM
	res.Packages = plan.PackagesAfter

	if plan.LegacyMDM {
		if _, err := tx.Exec(ctx, `UPDATE license_package SET ended_at = $3, ended_reason = 'void', ended_by = NULLIF($4, '')::uuid, updated_at = $3
			WHERE id = $1::uuid AND installation_id = $2::uuid AND ended_at IS NULL`,
			packageID, instID, now, actorID); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE license_issued SET revoked_at = $2, revoked_reason = $3, revoked_by = NULLIF($4, '')::uuid
			WHERE installation_id = $1::uuid AND revoked_at IS NULL`, instID, now, reason, actorID); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET license_state = 'revoked', updated_at = $2 WHERE id = $1::uuid`, instID, now); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.package_void", "installation", instID, map[string]any{
			"package_id": packageID, "reason": reason, "legacy": true, "plan": planAuditSummary(plan),
		}); err != nil {
			return LicenseChangeResult{}, err
		}
		res.Sequence = plan.SequenceBefore
	} else {
		if signerV3 == nil {
			return LicenseChangeResult{}, errors.New("v3 set signer is required")
		}
		sf, raw, keyID, err := signerV3(instID, keyFP, plan.nextPackages, plan.SequenceAfter, now)
		if err != nil {
			return LicenseChangeResult{}, err
		}
		setRec := LicenseSetRecord{
			ID:             newUUIDString(),
			InstallationID: instID,
			Sequence:       sf.Set.Sequence,
			KeyID:          keyID,
			FormatVersion:  license.SetFormatVersion,
			IssuedAt:       sf.Set.IssuedAt,
			SignedFile:     raw,
			SHA256:         license.SetHash(sf.Set),
			Reason:         "void",
			IssuedBy:       actorID,
			CreatedAt:      now,
		}
		if _, err := tx.Exec(ctx, `INSERT INTO license_license_set (id, installation_id, sequence, key_id, format_version, issued_at, signed_file, sha256, reason, issued_by, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::jsonb, $8, $9, NULLIF($10, '')::uuid, $11)`,
			setRec.ID, setRec.InstallationID, setRec.Sequence, setRec.KeyID, setRec.FormatVersion, setRec.IssuedAt, string(setRec.SignedFile), setRec.SHA256, setRec.Reason, actorID, setRec.CreatedAt); err != nil {
			if mapPGErr(err) == ErrDuplicate {
				return LicenseChangeResult{}, ErrSequenceConflict
			}
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE license_package SET ended_at = $3, ended_reason = 'void', ended_by = NULLIF($4, '')::uuid, ended_set_id = $5::uuid, updated_at = $3
			WHERE id = $1::uuid AND installation_id = $2::uuid AND ended_at IS NULL`,
			packageID, instID, now, actorID, setRec.ID); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE license_installation SET
			last_sequence = GREATEST(last_sequence, $2),
			license_state = $3,
			converted_v3_at = CASE WHEN $4 THEN COALESCE(converted_v3_at, $5) ELSE converted_v3_at END,
			grace_forfeited_until = CASE WHEN $6 THEN COALESCE(grace_forfeited_until, $7) ELSE grace_forfeited_until END,
			updated_at = $5
			WHERE id = $1::uuid`,
			instID, setRec.Sequence, plan.After.State, plan.FormatBefore == 2, now, plan.GraceForfeited.Applies, plan.GraceForfeited.Until); err != nil {
			return LicenseChangeResult{}, mapPGErr(err)
		}
		if plan.FormatBefore == 2 {
			if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.convert_v3", "installation", instID, map[string]any{
				"set_id": setRec.ID, "sequence": setRec.Sequence, "grace_forfeited_until": plan.GraceForfeited.Until, "plan": planAuditSummary(plan),
			}); err != nil {
				return LicenseChangeResult{}, err
			}
		}
		if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.package_void", "installation", instID, map[string]any{
			"package_id": packageID, "reason": reason, "sequence": setRec.Sequence, "set_id": setRec.ID, "plan": planAuditSummary(plan),
		}); err != nil {
			return LicenseChangeResult{}, err
		}
		res.Set = &setRec
		res.Sequence = setRec.Sequence
	}

	if err := tx.Commit(ctx); err != nil {
		return LicenseChangeResult{}, err
	}
	return res, nil
}

func applyPackageMutationsTx(ctx context.Context, tx pgx.Tx, instID, setID string, plan LicensePlan, actorID string, now time.Time) error {
	for _, endID := range plan.endedPackageIDs {
		reason := plan.endedReason
		if reason == "" {
			reason = "void"
		}
		if _, err := tx.Exec(ctx, `UPDATE license_package
			SET ended_at = $3, ended_reason = $4, ended_by = NULLIF($5, '')::uuid, ended_set_id = $6::uuid, updated_at = $3
			WHERE id = $1::uuid AND installation_id = $2::uuid AND ended_at IS NULL`,
			endID, instID, now, reason, actorID, setID); err != nil {
			return mapPGErr(err)
		}
	}
	for _, pkg := range plan.upsertPackages {
		if _, err := tx.Exec(ctx, `INSERT INTO license_package
			(id, installation_id, kind, seats, edition, term, issued_at, expires_at, maintenance_until,
			 ended_reason, created_set_id, updated_set_id, created_at, updated_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, '', $10::uuid, $10::uuid, $11, $11)
			ON CONFLICT (id) DO UPDATE SET
				kind = EXCLUDED.kind, seats = EXCLUDED.seats, edition = EXCLUDED.edition, term = EXCLUDED.term,
				issued_at = EXCLUDED.issued_at, expires_at = EXCLUDED.expires_at, maintenance_until = EXCLUDED.maintenance_until,
				updated_set_id = EXCLUDED.updated_set_id, updated_at = EXCLUDED.updated_at
			WHERE license_package.installation_id = EXCLUDED.installation_id AND license_package.ended_at IS NULL`,
			pkg.PackageID, instID, pkg.Kind, pkg.Seats, pkg.Edition, pkg.Term, pkg.IssuedAt.UTC(), utcTimePtr(pkg.ExpiresAt), utcTimePtr(pkg.MaintenanceUntil),
			setID, now); err != nil {
			return mapPGErr(err)
		}
	}
	return nil
}

func emitLicenseChangeAuditsTx(ctx context.Context, tx pgx.Tx, instID string, setRec LicenseSetRecord, plan LicensePlan, ackDowngrade bool, actorID, actorLabel string, now time.Time) error {
	if plan.FormatBefore == 2 {
		if err := insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.convert_v3", "installation", instID, map[string]any{
			"set_id": setRec.ID, "sequence": setRec.Sequence, "grace_forfeited_until": plan.GraceForfeited.Until, "plan": planAuditSummary(plan),
		}); err != nil {
			return err
		}
	}
	if plan.Action == "renew" {
		return insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.renew", "installation", instID, map[string]any{
			"set_id":                 setRec.ID,
			"sequence":               setRec.Sequence,
			"package_id":             targetPackageID(plan),
			"before":                 plan.targetPackageBefore,
			"after":                  plan.targetPackageAfter,
			"acknowledged_downgrade": ackDowngrade,
			"plan":                   planAuditSummary(plan),
		})
	}
	return insertAuditTx(ctx, tx, now, "operator", actorID, actorLabel, "license.package_issue", "installation", instID, map[string]any{
		"set_id":     setRec.ID,
		"sequence":   setRec.Sequence,
		"action":     plan.Action,
		"package_id": firstUpsertPackageID(plan),
		"plan":       planAuditSummary(plan),
	})
}

func targetPackageID(plan LicensePlan) string {
	if plan.targetPackageBefore != nil {
		return plan.targetPackageBefore.ID
	}
	return ""
}

func firstUpsertPackageID(plan LicensePlan) string {
	if len(plan.upsertPackages) > 0 {
		return plan.upsertPackages[0].PackageID
	}
	return ""
}
