package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Enrollment completion errors. The agent endpoint answers all of them with one generic
// status, so a caller cannot probe a token's state (ADR 0029).
var (
	ErrDeviceAlreadyEnrolled = errors.New("device is already enrolled with another token")
	ErrDeviceKeyInvalid      = errors.New("device_key is missing or malformed")
	ErrDeviceUnauthenticated = errors.New("device credential is not valid")
	// ErrDeviceSerialConflict means another device in this tenant already claims that serial.
	// Two handsets sharing a serial is a data problem the operator must resolve, not a bug.
	ErrDeviceSerialConflict = errors.New("another device already uses that serial number")
	// ErrDeviceSiteMismatch refuses reactivating a retired device through a token of another
	// site: its custody history is keyed by (site, device), so the row cannot move sites.
	ErrDeviceSiteMismatch = errors.New("retired device belongs to another site")
	// ErrDeviceCredentialInUse refuses a same-token re-enroll after the device already used
	// its credential: only a lost-response retry may rotate (re-enroll hijack, go-live audit).
	ErrDeviceCredentialInUse = errors.New("device already used its credential; retire it to re-enroll")
)

// credentialTTL bounds the interim bearer credential. ADR 0032 replaces it with 30-day
// client certificates once the CA exists; until then the agent re-enrolls to rotate.
const credentialTTL = 90 * 24 * time.Hour

// EnrollmentRequest is what the agent presents. DeviceKey is the hardware identity the
// agent derives once and keeps: it is what makes a retried enrollment idempotent instead of
// creating a second device.
type EnrollmentRequest struct {
	DeviceKey    string
	Platform     string
	SerialNumber string
	Model        string
	// Hardware facts from the enrollment report (roadmap Fase 1). Empty when the agent
	// could not read them; the heartbeat refreshes them either way.
	Manufacturer string
	OsVersion    string
	SdkInt       *int
}

// EnrolledDevice is what a successful enrollment hands back. Credential is the raw secret
// and exists only in this response; the database keeps its SHA-256.
type EnrolledDevice struct {
	DeviceID string
	TenantID string
	SiteID   string
	GroupID  string
	// DeviceMode is the group's custody mode (ADR 0009): the agent shows named Check In
	// only on shared_login, so it learns the mode with every authenticated request.
	DeviceMode      string
	Credential      string
	CredentialUntil time.Time
	Rotated         bool
}

func validDeviceKey(k string) bool {
	if len(k) < 8 || len(k) > 200 {
		return false
	}
	for _, c := range k {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == ':', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

func newDeviceCredential() (raw string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	sum := HashEnrollmentToken(raw)
	return raw, sum, nil
}

func classifyEnrollmentRejection(err error) (category, reasonCode string, ok bool) {
	switch {
	case errors.Is(err, ErrEnrollmentExpired):
		return "token", "token_expired", true
	case errors.Is(err, ErrEnrollmentRevoked):
		return "token", "token_revoked", true
	case errors.Is(err, ErrEnrollmentExhausted):
		return "token", "token_exhausted", true
	case errors.Is(err, ErrGroupNotFound):
		return "token", "group_not_found", true
	case errors.Is(err, ErrSeatLimitReached):
		return "license", "seat_limit_reached", true
	case errors.Is(err, ErrDeviceAlreadyEnrolled):
		return "device", "device_already_enrolled", true
	case errors.Is(err, ErrDeviceSerialConflict):
		return "device", "device_serial_conflict", true
	case errors.Is(err, ErrDeviceSiteMismatch):
		return "device", "device_site_mismatch", true
	case errors.Is(err, ErrDeviceCredentialInUse):
		return "device", "device_credential_in_use", true
	default:
		return "", "", false
	}
}

// EnrollDevice completes enrollment: it consumes one token use, creates the device and
// issues its credential, all in one transaction. It is idempotent per (token, device_key):
// a retry after a lost response rotates the credential and consumes nothing further, so a
// flaky factory network cannot burn a single-use token and strand a handset.
// When enrollment fails after resolving a known token row, the rejection and an
// enrollment.refused audit event are recorded in a separate short transaction so the
// main transaction's rollback does not discard them.
func (p *PG) EnrollDevice(ctx context.Context, rawToken string, req EnrollmentRequest, now time.Time) (EnrolledDevice, error) {
	out, tok, err := p.enrollDeviceTx(ctx, rawToken, req, now)
	if err != nil && tok != nil {
		if category, reasonCode, ok := classifyEnrollmentRejection(err); ok {
			recCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if recErr := p.RecordEnrollmentRejection(recCtx, tok.TenantID, tok.ID, category, reasonCode, req.SerialNumber, req.DeviceKey, now); recErr != nil {
				slog.Warn("record enrollment rejection failed", "token_id", tok.ID, "reason_code", reasonCode, "error", recErr)
			}
		}
	}
	return out, err
}

func (p *PG) enrollDeviceTx(ctx context.Context, rawToken string, req EnrollmentRequest, now time.Time) (EnrolledDevice, *EnrollmentToken, error) {
	if rawToken == "" {
		return EnrolledDevice{}, nil, ErrEnrollmentNotFound
	}
	if !validDeviceKey(req.DeviceKey) {
		return EnrolledDevice{}, nil, ErrDeviceKeyInvalid
	}
	if req.Platform == "" {
		req.Platform = "android"
	}
	if req.Platform != "android" && req.Platform != "windows" {
		return EnrolledDevice{}, nil, ErrDeviceKeyInvalid
	}
	hash := HashEnrollmentToken(rawToken)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return EnrolledDevice{}, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.enrollment_token_hash', $1, true)", hex.EncodeToString(hash)); err != nil {
		return EnrolledDevice{}, nil, fmt.Errorf("set token context: %w", err)
	}

	// Resolve the token without consuming it: the use is only spent once the device exists.
	tok, err := scanEnrollment(tx.QueryRow(ctx, "SELECT "+enrollmentColumns+" FROM enrollment_token WHERE token_hash = $1", hash))
	if err != nil {
		return EnrolledDevice{}, nil, err
	}
	// Revoked and expired are absolute: neither may mint a new credential, not even for the
	// device that enrolled with this token before. "Exhausted" is deliberately NOT checked
	// here — a handset retrying its own enrollment has already spent the use it needs.
	switch tok.Status(now) {
	case "revoked":
		return EnrolledDevice{}, &tok, ErrEnrollmentRevoked
	case "expired":
		return EnrolledDevice{}, &tok, ErrEnrollmentExpired
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tok.TenantID); err != nil {
		return EnrolledDevice{}, &tok, fmt.Errorf("set tenant context: %w", err)
	}
	actor := AuditActor{Kind: "agent", Identifier: "device:" + req.DeviceKey}

	var existingID, existingToken string
	var existingRetired *time.Time
	err = tx.QueryRow(ctx, "SELECT id::text, COALESCE(enrolled_via_token_id::text, ''), retired_at FROM device WHERE device_key = $1 FOR UPDATE", req.DeviceKey).
		Scan(&existingID, &existingToken, &existingRetired)
	switch {
	case err == nil && existingRetired != nil:
		// A retired handset enrolling again (migration 0038): reactivate the same row in the
		// token's group so the hardware keeps one history. It needs a token use and a seat
		// exactly like a new device, because retirement gave both back.
		out, err := p.reactivateDevice(ctx, tx, tok, existingID, req, actor, now)
		return out, &tok, err
	case err == nil:
		// Same handset, retrying the same enrollment: rotate, never duplicate.
		if existingToken != tok.ID {
			return EnrolledDevice{}, &tok, ErrDeviceAlreadyEnrolled
		}
		// The same-token retry exists for one case only: the enroll response was lost, so the
		// handset never received (let alone used) its credential. The agent discards the token
		// after a successful enroll and never presents it again. Once the device has
		// authenticated even once, a replay of the token is someone else holding the QR plus
		// the serial-derived device key; rotating would hand them the identity and cut the
		// real handset off. Recovery for a dead credential is retire + a new token.
		var used bool
		if err := tx.QueryRow(ctx, "SELECT last_seen_at IS NOT NULL AND last_seen_at > enrolled_at FROM device WHERE id = $1", existingID).Scan(&used); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("read device activity: %w", err)
		}
		if used {
			return EnrolledDevice{}, &tok, ErrDeviceCredentialInUse
		}
		if _, err := endEnrollmentCommands(ctx, tx, existingID, now); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("cancel pending commands: %w", err)
		}
		raw, sum, err := newDeviceCredential()
		if err != nil {
			return EnrolledDevice{}, &tok, err
		}
		if _, err := tx.Exec(ctx, "UPDATE device_credential SET revoked_at = $2 WHERE device_id = $1 AND revoked_at IS NULL", existingID, now); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("revoke previous credential: %w", err)
		}
		// A re-enrolled handset may have been reinstalled: its outbox sequence counter starts
		// again at 0 while this device row's watermark survives. Reset the watermark so new
		// events are not refused as out_of_order forever; replay safety comes from the
		// per-event client_event_id unique key, never from the sequence.
		if _, err := tx.Exec(ctx, "UPDATE device SET event_seq = -1 WHERE id = $1", existingID); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("reset event watermark: %w", err)
		}
		// Re-installing or re-provisioning also ended any custody the device was holding:
		// the operator's session is closed in the same transaction, so history cannot keep
		// reporting a holder on a handset that just forgot everything.
		if _, err := tx.Exec(ctx, `UPDATE shift_session
			   SET ended_at = GREATEST($2::timestamptz, started_at), close_reason = 're_enrolled'
			 WHERE device_id = $1 AND ended_at IS NULL`, existingID, now); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("close shift session on re-enroll: %w", err)
		}
		until := now.Add(credentialTTL)
		if _, err := tx.Exec(ctx, `INSERT INTO device_credential (id, tenant_id, device_id, kind, secret_hash, created_at, expires_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'bearer', $3, $4, $5)`, tok.TenantID, existingID, sum, now, until); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("issue credential: %w", err)
		}
		var siteID string
		if err := tx.QueryRow(ctx, "SELECT site_id::text FROM device WHERE id = $1", existingID).Scan(&siteID); err != nil {
			return EnrolledDevice{}, &tok, err
		}
		details := map[string]string{"device_id": existingID, "token_id": tok.ID, "rotated": "true"}
		if err := recordAudit(ctx, tx, tok.TenantID, &existingID, actor, "device.reenroll", details); err != nil {
			return EnrolledDevice{}, &tok, fmt.Errorf("record audit: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return EnrolledDevice{}, &tok, err
		}
		return EnrolledDevice{DeviceID: existingID, TenantID: tok.TenantID, SiteID: siteID, GroupID: tok.GroupID,
			Credential: raw, CredentialUntil: until, Rotated: true}, &tok, nil
	case errors.Is(err, pgx.ErrNoRows):
		// normal path below
	default:
		return EnrolledDevice{}, &tok, fmt.Errorf("look up device: %w", err)
	}

	// A new handset needs a use, so exhaustion is only fatal here.
	if tok.Status(now) == "exhausted" {
		return EnrolledDevice{}, &tok, ErrEnrollmentExhausted
	}

	// Seat enforcement (roadmap Fase 3, ADR 0008/0050) applies to NEW devices only: a
	// handset retrying or rotating its own enrollment (handled above) already holds its
	// seat. No license row means licensing is not in force for this tenant (dev, or a SaaS
	// tenant awaiting activation) and nothing is refused.
	if err := p.checkSeat(ctx, tx, tok.TenantID); err != nil {
		return EnrolledDevice{}, &tok, err
	}

	// A new handset: spend one use, then create the device. Both happen in this transaction,
	// so a failure after the spend rolls the spend back.
	var uses int
	err = tx.QueryRow(ctx, `UPDATE enrollment_token SET uses_count = uses_count + 1
		 WHERE id = $1 AND revoked_at IS NULL
		   AND (expires_at IS NULL OR expires_at > $2)
		   AND (max_uses IS NULL OR uses_count < max_uses)
		RETURNING uses_count`, tok.ID, now).Scan(&uses)
	if errors.Is(err, pgx.ErrNoRows) {
		return EnrolledDevice{}, &tok, ErrEnrollmentExhausted
	}
	if err != nil {
		return EnrolledDevice{}, &tok, fmt.Errorf("consume enrollment token: %w", err)
	}

	var siteID string
	if err := tx.QueryRow(ctx, "SELECT site_id::text FROM device_group WHERE id = $1", tok.GroupID).Scan(&siteID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EnrolledDevice{}, &tok, ErrGroupNotFound
		}
		return EnrolledDevice{}, &tok, fmt.Errorf("resolve group site: %w", err)
	}
	var serial *string
	if req.SerialNumber != "" {
		s := req.SerialNumber
		serial = &s
	}
	var deviceID string
	if err := tx.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key, enrolled_via_token_id,
			manufacturer, model, os_version, sdk_int)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $6, $7, $8::uuid,
			        NULLIF($9, ''), NULLIF($10, ''), NULLIF($11, ''), $12)
			RETURNING id::text`, tok.TenantID, siteID, tok.GroupID, req.Platform, serial, now, req.DeviceKey, tok.ID,
		req.Manufacturer, req.Model, req.OsVersion, req.SdkInt).Scan(&deviceID); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "device_serial_unique" {
			return EnrolledDevice{}, &tok, ErrDeviceSerialConflict
		}
		return EnrolledDevice{}, &tok, fmt.Errorf("create device: %w", err)
	}

	raw, sum, err := newDeviceCredential()
	if err != nil {
		return EnrolledDevice{}, &tok, err
	}
	until := now.Add(credentialTTL)
	if _, err := tx.Exec(ctx, `INSERT INTO device_credential (id, tenant_id, device_id, kind, secret_hash, created_at, expires_at)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'bearer', $3, $4, $5)`, tok.TenantID, deviceID, sum, now, until); err != nil {
		return EnrolledDevice{}, &tok, fmt.Errorf("issue credential: %w", err)
	}
	details := map[string]string{"device_id": deviceID, "token_id": tok.ID, "platform": req.Platform,
		"uses_count": fmt.Sprint(uses)}
	if req.Model != "" {
		details["model"] = req.Model
	}
	if err := recordAudit(ctx, tx, tok.TenantID, &deviceID, actor, "device.enroll", details); err != nil {
		return EnrolledDevice{}, &tok, fmt.Errorf("record audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return EnrolledDevice{}, &tok, err
	}
	return EnrolledDevice{DeviceID: deviceID, TenantID: tok.TenantID, SiteID: siteID, GroupID: tok.GroupID,
		Credential: raw, CredentialUntil: until}, &tok, nil
}

// reactivateDevice brings a retired device back with a fresh token: one token use, one seat,
// the token's group and site, a reset event watermark and policy report, a new credential and
// a device.reenroll audit row marked reactivated. The caller holds the row lock.
func (p *PG) reactivateDevice(ctx context.Context, tx pgx.Tx, tok EnrollmentToken, deviceID string, req EnrollmentRequest, actor AuditActor, now time.Time) (EnrolledDevice, error) {
	if tok.Status(now) == "exhausted" {
		return EnrolledDevice{}, ErrEnrollmentExhausted
	}
	if err := p.checkSeat(ctx, tx, tok.TenantID); err != nil {
		return EnrolledDevice{}, err
	}
	var uses int
	err := tx.QueryRow(ctx, `UPDATE enrollment_token SET uses_count = uses_count + 1
		 WHERE id = $1 AND revoked_at IS NULL
		   AND (expires_at IS NULL OR expires_at > $2)
		   AND (max_uses IS NULL OR uses_count < max_uses)
		RETURNING uses_count`, tok.ID, now).Scan(&uses)
	if errors.Is(err, pgx.ErrNoRows) {
		return EnrolledDevice{}, ErrEnrollmentExhausted
	}
	if err != nil {
		return EnrolledDevice{}, fmt.Errorf("consume enrollment token: %w", err)
	}
	var siteID string
	if err := tx.QueryRow(ctx, "SELECT site_id::text FROM device_group WHERE id = $1", tok.GroupID).Scan(&siteID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EnrolledDevice{}, ErrGroupNotFound
		}
		return EnrolledDevice{}, fmt.Errorf("resolve group site: %w", err)
	}
	var currentSite string
	if err := tx.QueryRow(ctx, "SELECT site_id::text FROM device WHERE id = $1", deviceID).Scan(&currentSite); err != nil {
		return EnrolledDevice{}, fmt.Errorf("read device site: %w", err)
	}
	if currentSite != siteID {
		return EnrolledDevice{}, ErrDeviceSiteMismatch
	}
	if _, err := endEnrollmentCommands(ctx, tx, deviceID, now); err != nil {
		return EnrolledDevice{}, fmt.Errorf("cancel pending commands: %w", err)
	}
	// The handset forgot everything when it was reset, so the watermark and the last policy
	// report describe a previous life: start them again.
	if _, err := tx.Exec(ctx, `UPDATE device SET retired_at = NULL, enrolled_at = $2, last_seen_at = $2,
		       group_id = $3::uuid, enrolled_via_token_id = $4::uuid, event_seq = -1,
		       policy_version_seen = NULL, applied_policy_version = NULL, policy_apply_state = NULL, policy_apply_detail = NULL
		 WHERE id = $1`, deviceID, now, tok.GroupID, tok.ID); err != nil {
		return EnrolledDevice{}, fmt.Errorf("reactivate device: %w", err)
	}
	raw, sum, err := newDeviceCredential()
	if err != nil {
		return EnrolledDevice{}, err
	}
	until := now.Add(credentialTTL)
	if _, err := tx.Exec(ctx, `INSERT INTO device_credential (id, tenant_id, device_id, kind, secret_hash, created_at, expires_at)
		VALUES (gen_random_uuid(), $1::uuid, $2::uuid, 'bearer', $3, $4, $5)`, tok.TenantID, deviceID, sum, now, until); err != nil {
		return EnrolledDevice{}, fmt.Errorf("issue credential: %w", err)
	}
	details := map[string]string{"device_id": deviceID, "token_id": tok.ID, "reactivated": "true",
		"platform": req.Platform, "uses_count": fmt.Sprint(uses)}
	if err := recordAudit(ctx, tx, tok.TenantID, &deviceID, actor, "device.reenroll", details); err != nil {
		return EnrolledDevice{}, fmt.Errorf("record audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return EnrolledDevice{}, err
	}
	return EnrolledDevice{DeviceID: deviceID, TenantID: tok.TenantID, SiteID: siteID, GroupID: tok.GroupID,
		Credential: raw, CredentialUntil: until}, nil
}

// AuthenticateDevice resolves a raw bearer secret to its device. kind is pinned to
// 'bearer' so a certificate fingerprint can never authenticate down the secret path.
func (p *PG) AuthenticateDevice(ctx context.Context, raw string, now time.Time) (EnrolledDevice, error) {
	if raw == "" {
		return EnrolledDevice{}, ErrDeviceUnauthenticated
	}
	return p.authenticateByHash(ctx, HashEnrollmentToken(raw), "bearer", now)
}

// AuthenticateDeviceByCert resolves an mTLS client certificate to its device (ADR 0043).
// The fingerprint is the SHA-256 of the certificate DER; the kind stays 'mtls-cert'.
func (p *PG) AuthenticateDeviceByCert(ctx context.Context, certDER []byte, now time.Time) (EnrolledDevice, error) {
	if len(certDER) == 0 {
		return EnrolledDevice{}, ErrDeviceUnauthenticated
	}
	sum := sha256.Sum256(certDER)
	return p.authenticateByHash(ctx, sum[:], "mtls-cert", now)
}

// authenticateByHash resolves a credential by its stored hash and kind. It runs before any
// tenant context exists, so it uses the narrow app.device_credential_hash policy from
// migration 0008 — the same shape as the enrollment token lookup (ADR 0043 reuses it rather
// than a SECURITY DEFINER function). This is the revocation point: a revoked or expired row
// simply matches nothing.
func (p *PG) authenticateByHash(ctx context.Context, hash []byte, kind string, now time.Time) (EnrolledDevice, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return EnrolledDevice{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.device_credential_hash', $1, true)", hex.EncodeToString(hash)); err != nil {
		return EnrolledDevice{}, fmt.Errorf("set credential context: %w", err)
	}
	// Step 1: the credential row is visible through the narrow hash policy, and it names the
	// tenant. Step 2: read the device under that tenant, because device is RLS-scoped and a
	// join would otherwise see nothing at all.
	var d EnrolledDevice
	var tenantID string
	err = tx.QueryRow(ctx, `SELECT tenant_id::text, device_id::text
		  FROM device_credential
		 WHERE secret_hash = $1 AND kind = $2 AND revoked_at IS NULL AND expires_at > $3`, hash, kind, now).
		Scan(&tenantID, &d.DeviceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return EnrolledDevice{}, ErrDeviceUnauthenticated
	}
	if err != nil {
		return EnrolledDevice{}, fmt.Errorf("read credential: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return EnrolledDevice{}, fmt.Errorf("set tenant context: %w", err)
	}
	if err := tx.QueryRow(ctx, `SELECT d.tenant_id::text, d.site_id::text, d.group_id::text, g.device_mode
		  FROM device d
		  JOIN device_group g ON g.tenant_id = d.tenant_id AND g.id = d.group_id
		 WHERE d.id = $1 AND d.retired_at IS NULL`, d.DeviceID).
		Scan(&d.TenantID, &d.SiteID, &d.GroupID, &d.DeviceMode); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EnrolledDevice{}, ErrDeviceUnauthenticated
		}
		return EnrolledDevice{}, fmt.Errorf("read device: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return EnrolledDevice{}, err
	}
	return d, nil
}

// checkSeat refuses a new device once the installation's activated license is full. An
// installation-scoped transaction advisory lock serialises concurrent enrollments across all
// tenants, so two handsets enrolling at once cannot both take the last seat. Both the lock
// and SECURITY DEFINER device counter need no cross-tenant SELECT privilege on device.
func (p *PG) checkSeat(ctx context.Context, tx pgx.Tx, tenantID string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('cendoryx.seat:instance', 0))"); err != nil {
		return fmt.Errorf("lock seats: %w", err)
	}
	var seats int
	var installationWide bool
	rec, err := p.managedLicense(ctx, tx)
	if err != nil {
		return err
	}
	if rec != nil {
		seats = rec.Seats
	} else {
		err = tx.QueryRow(ctx, "SELECT seats FROM instance_license WHERE singleton").Scan(&seats)
	}
	if err == nil {
		installationWide = true
	} else if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, "SELECT seats FROM license WHERE tenant_id = $1::uuid", tenantID).Scan(&seats)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // unlicensed: allowed
	}
	if err != nil {
		return fmt.Errorf("read license: %w", err)
	}
	if installationWide {
		var used int
		if err := tx.QueryRow(ctx, "SELECT public.cendoryx_installation_device_count()").Scan(&used); err != nil {
			return fmt.Errorf("count seats: %w", err)
		}
		if used >= seats {
			return ErrSeatLimitReached
		}
		return nil
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('cendoryx.seat:' || $1::text, 0))", tenantID); err != nil {
		return fmt.Errorf("lock seats: %w", err)
	}
	var used int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM device WHERE tenant_id = $1::uuid AND retired_at IS NULL", tenantID).Scan(&used); err != nil {
		return fmt.Errorf("count seats: %w", err)
	}
	if used >= seats {
		return ErrSeatLimitReached
	}
	return nil
}
