package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Enrollment errors. Redemption distinguishes its refusals for the server log and tests;
// the future agent endpoint should still answer all of them with one generic status so a
// token's state cannot be probed (ADR 0029).
var (
	ErrEnrollmentNotFound  = errors.New("enrollment token not found")
	ErrEnrollmentExpired   = errors.New("enrollment token has expired")
	ErrEnrollmentRevoked   = errors.New("enrollment token was revoked")
	ErrEnrollmentExhausted = errors.New("enrollment token has no uses left")
	ErrGroupNotFound       = errors.New("group not found")
)

// EnrollmentToken is the stored side of an enrollment bearer token. It never carries the
// raw token: only its SHA-256 is persisted, and the raw value exists once, in the issue
// response.
type EnrollmentToken struct {
	ID            string
	TenantID      string
	GroupID       string
	ServerAddress string
	ExpiresAt     *time.Time
	MaxUses       *int
	UsesCount     int
	RevokedAt     *time.Time
	CreatedAt     time.Time
	// WifiSSID is shown in the list; the sealed password never leaves the store's callers.
	WifiSSID     string
	WifiSecurity string
	WifiHidden   bool
}

// Status derives the lifecycle label shown in the dashboard (ADR 0014): revoked wins over
// exhausted, which wins over expired.
func (t EnrollmentToken) Status(now time.Time) string {
	switch {
	case t.RevokedAt != nil:
		return "revoked"
	case t.MaxUses != nil && t.UsesCount >= *t.MaxUses:
		return "exhausted"
	case t.ExpiresAt != nil && !now.Before(*t.ExpiresAt):
		return "expired"
	default:
		return "active"
	}
}

// IssueEnrollment is what an admin asks for. TokenHash is computed by the caller from a
// freshly generated raw token; the store never sees the raw value.
type IssueEnrollment struct {
	GroupID       string
	ServerAddress string
	TokenHash     []byte
	ExpiresAt     time.Time
	MaxUses       int
	// Wi-Fi for factory-reset provisioning (Task 4). The password arrives sealed with the
	// master key; the store never sees it in the clear. Empty SSID = no Wi-Fi.
	WifiSSID           string
	WifiPasswordSealed []byte
	WifiSecurity       string // WPA, WEP or NONE
	WifiHidden         bool
}

// EnrollmentPage carries one page plus an opaque next token.
type EnrollmentPage struct {
	Tokens    []EnrollmentToken
	NextToken string
}

type EnrollmentBatchDevice struct {
	ID           string     `json:"id"`
	SerialNumber *string    `json:"serial_number,omitempty"`
	LastSeenAt   *time.Time `json:"last_seen_at,omitempty"`
}

// RejectionCooldown bounds how often repeated refusals for the same
// (token_id, reason_code, serial_hint) tuple emit a new rejection/audit row.
const RejectionCooldown = 10 * time.Minute

type EnrollmentRejection struct {
	ID           string    `json:"id"`
	Category     string    `json:"category"`
	ReasonCode   string    `json:"reason_code"`
	SerialHint   string    `json:"serial_number,omitempty"`
	OccurredAt   time.Time `json:"occurred_at"`
	LastSeenAt   time.Time `json:"last_seen_at"`
	AttemptCount int       `json:"attempt_count"`
}

type EnrollmentBatchProgress struct {
	Token             EnrollmentToken
	ActiveDeviceCount int
	Devices           []EnrollmentBatchDevice
	RecentRejections  []EnrollmentRejection
	NextToken         string
}

// EnrollmentBatchProgress reads token metadata, active devices, and recent rejections in its tenant.
func (p *PG) EnrollmentBatchProgress(ctx context.Context, tenantID, tokenID string, pageSize int, pageToken string) (EnrollmentBatchProgress, error) {
	var out EnrollmentBatchProgress
	if !ids.IsUUID(tokenID) {
		return out, ErrEnrollmentNotFound
	}
	offset, err := decodeToken(pageToken)
	if err != nil {
		return out, err
	}
	tokenID = ids.Normalize(tokenID)
	out.Devices = make([]EnrollmentBatchDevice, 0, pageSize)
	out.RecentRejections = make([]EnrollmentRejection, 0)
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		token, err := scanEnrollment(tx.QueryRow(ctx, `SELECT `+enrollmentColumns+` FROM enrollment_token WHERE id=$1`, tokenID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEnrollmentNotFound
		}
		if err != nil {
			return err
		}
		out.Token = token
		const active = ` FROM device WHERE enrolled_via_token_id=$1 AND retired_at IS NULL`
		if err := tx.QueryRow(ctx, `SELECT count(*)`+active, tokenID).Scan(&out.ActiveDeviceCount); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id::text, serial_number, last_seen_at`+active+` ORDER BY id LIMIT $2 OFFSET $3`, tokenID, pageSize+1, offset)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d EnrollmentBatchDevice
			if err := rows.Scan(&d.ID, &d.SerialNumber, &d.LastSeenAt); err != nil {
				rows.Close()
				return err
			}
			out.Devices = append(out.Devices, d)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()

		rejRows, err := tx.Query(ctx, `SELECT id::text, category, reason_code, serial_hint, occurred_at, last_seen_at, attempt_count
			FROM enrollment_rejection
			WHERE token_id = $1
			ORDER BY last_seen_at DESC, occurred_at DESC, id DESC
			LIMIT 20`, tokenID)
		if err != nil {
			return err
		}
		defer rejRows.Close()
		for rejRows.Next() {
			var r EnrollmentRejection
			if err := rejRows.Scan(&r.ID, &r.Category, &r.ReasonCode, &r.SerialHint, &r.OccurredAt, &r.LastSeenAt, &r.AttemptCount); err != nil {
				return err
			}
			out.RecentRejections = append(out.RecentRejections, r)
		}
		return rejRows.Err()
	})
	if len(out.Devices) > pageSize {
		out.Devices = out.Devices[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, err
}

func maskLikeADBScript(s string) string {
	switch n := len(s); {
	case n == 0:
		return ""
	case n <= 4:
		return "****"
	case n <= 7:
		return s[:1] + "***" + s[n-1:]
	default:
		return "****" + s[n-4:]
	}
}

// SanitizeSerialHint strips non-printable characters and masks serials/keys consistently
// with the ADB script's ****<last4> rule so secrets never land in rejection or audit rows.
func SanitizeSerialHint(serialNumber, deviceKey string) string {
	clean := func(raw string) string {
		var b strings.Builder
		for _, r := range strings.TrimSpace(raw) {
			if r >= 0x20 && r <= 0x7e {
				b.WriteRune(r)
			}
		}
		s := b.String()
		if len(s) > 64 {
			s = s[len(s)-64:]
		}
		return s
	}
	if s := clean(serialNumber); s != "" {
		return maskLikeADBScript(s)
	}
	if k := clean(deviceKey); k != "" {
		return "key:" + maskLikeADBScript(k)
	}
	return ""
}

// RecordEnrollmentRejection persists one refused enrollment attempt for a known token,
// coalescing per (token_id, reason_code, serial_hint) within RejectionCooldown.
func (p *PG) RecordEnrollmentRejection(ctx context.Context, tenantID, tokenID, category, reasonCode, serialNumber, deviceKey string, now time.Time) error {
	return p.RecordEnrollmentRejectionAttempts(ctx, tenantID, tokenID, category, reasonCode, serialNumber, deviceKey, 1, now)
}

// RecordEnrollmentRejectionAttempts persists or coalesces attempts for a known token and
// records an immutable enrollment.refused audit row only when a new cooldown window starts.
func (p *PG) RecordEnrollmentRejectionAttempts(ctx context.Context, tenantID, tokenID, category, reasonCode, serialNumber, deviceKey string, attempts int, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(tokenID) {
		return nil
	}
	if attempts < 1 {
		attempts = 1
	}
	tn := ids.Normalize(tenantID)
	tid := ids.Normalize(tokenID)
	hint := SanitizeSerialHint(serialNumber, deviceKey)
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	cooldownStart := now.Add(-RejectionCooldown)
	return p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('cendoryx.rej:' || $1 || ':' || $2 || ':' || $3 || ':' || $4, 0))",
			tn, tid, reasonCode, hint); err != nil {
			return fmt.Errorf("lock enrollment rejection coalesce: %w", err)
		}
		var existingID string
		err := tx.QueryRow(ctx, `UPDATE enrollment_rejection
			   SET last_seen_at = GREATEST(last_seen_at, $5),
			       attempt_count = attempt_count + $6
			 WHERE id = (
			     SELECT id FROM enrollment_rejection
			      WHERE tenant_id = $1::uuid
			        AND token_id = $2::uuid
			        AND reason_code = $3
			        AND serial_hint = $4
			        AND occurred_at >= $7
			      ORDER BY occurred_at DESC
			      LIMIT 1
			 )
			 RETURNING id::text`,
			tn, tid, reasonCode, hint, now, attempts, cooldownStart).Scan(&existingID)
		if err == nil {
			// Coalesced inside the cooldown window: suppress duplicate audit_event rows too.
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("coalesce enrollment rejection: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO enrollment_rejection (id, tenant_id, token_id, category, reason_code, serial_hint, occurred_at, last_seen_at, attempt_count)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6, $6, $7)`,
			tn, tid, category, reasonCode, hint, now, attempts); err != nil {
			return fmt.Errorf("record enrollment rejection: %w", err)
		}
		details := map[string]string{
			"token_id":    tid,
			"category":    category,
			"reason_code": reasonCode,
		}
		if hint != "" {
			details["serial_hint"] = hint
		}
		actor := AuditActor{Kind: "agent", Identifier: "enrollment-token:" + tid}
		if err := recordAudit(ctx, tx, tn, nil, actor, "enrollment.refused", details); err != nil {
			return fmt.Errorf("record refusal audit: %w", err)
		}
		return nil
	})
}

// RecordTokenRefusalByHash resolves an enrollment token by its SHA-256 hash and records
// (or coalesces) a refusal only when the token exists; unknown hashes write nothing.
func (p *PG) RecordTokenRefusalByHash(ctx context.Context, tokenHash []byte, category, reasonCode, serialNumber, deviceKey string, attempts int, now time.Time) error {
	if len(tokenHash) != sha256.Size {
		return nil
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	var tenantID, tokenID string
	lookupErr := func() error {
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, "SELECT set_config('app.enrollment_token_hash', $1, true)", hex.EncodeToString(tokenHash)); err != nil {
			return fmt.Errorf("set token context: %w", err)
		}
		return tx.QueryRow(ctx, "SELECT tenant_id::text, id::text FROM enrollment_token WHERE token_hash = $1", tokenHash).Scan(&tenantID, &tokenID)
	}()
	if errors.Is(lookupErr, pgx.ErrNoRows) {
		return nil
	}
	if lookupErr != nil {
		return lookupErr
	}
	return p.RecordEnrollmentRejectionAttempts(ctx, tenantID, tokenID, category, reasonCode, serialNumber, deviceKey, attempts, now)
}

// RecordTokenRefusalByRawToken resolves a raw enrollment token by its SHA-256 hash and
// records a refusal only when the token exists; unknown tokens write nothing.
func (p *PG) RecordTokenRefusalByRawToken(ctx context.Context, rawToken, category, reasonCode, serialNumber, deviceKey string, now time.Time) error {
	if rawToken == "" {
		return nil
	}
	return p.RecordTokenRefusalByHash(ctx, HashEnrollmentToken(rawToken), category, reasonCode, serialNumber, deviceKey, 1, now)
}

// Redemption is what a successful redeem hands the future agent path: where the device
// belongs. The tenant comes from the token, never from the device.
type Redemption struct {
	TokenID   string
	TenantID  string
	GroupID   string
	UsesCount int
}

// EnrollmentStore issues, lists, revokes and redeems enrollment tokens.
type EnrollmentStore interface {
	IssueEnrollmentToken(ctx context.Context, tenantID string, req IssueEnrollment, now time.Time, actor AuditActor) (EnrollmentToken, error)
	IssueEnrollmentTokens(ctx context.Context, tenantID string, reqs []IssueEnrollment, now time.Time, actor AuditActor) ([]EnrollmentToken, error)
	ListEnrollmentTokens(ctx context.Context, tenantID string, pageSize int, pageToken string) (EnrollmentPage, error)
	RevokeEnrollmentToken(ctx context.Context, tenantID, tokenID string, now time.Time, actor AuditActor) (EnrollmentToken, error)
	RedeemEnrollmentToken(ctx context.Context, rawToken string, now time.Time) (Redemption, error)
	// EnrollDevice is the agent path: it turns one token use into a device plus its first
	// credential (ADR 0033), idempotent per (token, device_key).
	EnrollDevice(ctx context.Context, rawToken string, req EnrollmentRequest, now time.Time) (EnrolledDevice, error)
	// AuthenticateDevice resolves a raw bearer secret to its device.
	AuthenticateDevice(ctx context.Context, raw string, now time.Time) (EnrolledDevice, error)
	// AuthenticateDeviceByCert resolves an mTLS client certificate's SHA-256 DER
	// fingerprint to its device (ADR 0043). kind is 'mtls-cert'.
	AuthenticateDeviceByCert(ctx context.Context, certDER []byte, now time.Time) (EnrolledDevice, error)
	// IssueDeviceCertificate persists a freshly issued mTLS client certificate as the
	// device's single live credential (revokes the previous one in the same transaction).
	IssueDeviceCertificate(ctx context.Context, tenantID, deviceID string, cert DeviceCertificate, now time.Time) error
	// BeginDeviceNonce issues a single-use attestation challenge for an enrolled device's
	// RENEWED key (ADR 0032 §2/§3): same ten-minute single-use discipline, device-bound.
	BeginDeviceNonce(ctx context.Context, tenantID, deviceID string, now time.Time) (string, time.Time, error)
	// ConsumeDeviceNonce marks one device nonce used for the same device.
	ConsumeDeviceNonce(ctx context.Context, tenantID, deviceID, rawNonce string, now time.Time) error
	// BeginEnrollmentNonce issues a single-use attestation challenge bound to the token.
	BeginEnrollmentNonce(ctx context.Context, rawToken string, now time.Time) (string, time.Time, error)
	// ConsumeEnrollmentNonce marks one nonce used for the same token.
	ConsumeEnrollmentNonce(ctx context.Context, rawToken, rawNonce string, now time.Time) error
}

const enrollmentColumns = `id::text, tenant_id::text, group_id::text, server_address, expires_at, max_uses, uses_count, revoked_at, created_at,
	COALESCE(wifi_ssid, ''), COALESCE(wifi_security, ''), wifi_hidden`

func scanEnrollment(row pgx.Row) (EnrollmentToken, error) {
	var t EnrollmentToken
	err := row.Scan(&t.ID, &t.TenantID, &t.GroupID, &t.ServerAddress, &t.ExpiresAt, &t.MaxUses, &t.UsesCount, &t.RevokedAt, &t.CreatedAt,
		&t.WifiSSID, &t.WifiSecurity, &t.WifiHidden)
	if errors.Is(err, pgxErrNoRows) {
		return EnrollmentToken{}, ErrEnrollmentNotFound
	}
	return t, err
}

// HashEnrollmentToken derives the stored form of a raw enrollment token.
func HashEnrollmentToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func (p *PG) IssueEnrollmentToken(ctx context.Context, tenantID string, req IssueEnrollment, now time.Time, actor AuditActor) (EnrollmentToken, error) {
	out, err := p.IssueEnrollmentTokens(ctx, tenantID, []IssueEnrollment{req}, now, actor)
	if err != nil {
		return EnrollmentToken{}, err
	}
	return out[0], nil
}

// IssueEnrollmentTokens issues every token in a single transaction so a mid-batch failure
// leaves no orphan tokens behind.
func (p *PG) IssueEnrollmentTokens(ctx context.Context, tenantID string, reqs []IssueEnrollment, now time.Time, actor AuditActor) ([]EnrollmentToken, error) {
	if len(reqs) == 0 {
		return nil, errors.New("at least one enrollment request is required")
	}
	for _, req := range reqs {
		if !ids.IsUUID(req.GroupID) {
			return nil, ErrGroupNotFound
		}
		if len(req.TokenHash) != sha256.Size {
			return nil, errors.New("token hash must be a SHA-256 digest")
		}
	}
	tn := ids.Normalize(tenantID)
	out := make([]EnrollmentToken, 0, len(reqs))
	err := p.withPolicyTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		verifiedGroups := make(map[string]bool)
		for _, req := range reqs {
			gid := ids.Normalize(req.GroupID)
			if !verifiedGroups[gid] {
				// The group is resolved under RLS first: another tenant's group reads as absent
				// instead of surfacing as a foreign-key violation.
				var exists bool
				if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM device_group WHERE id = $1)", gid).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return ErrGroupNotFound
				}
				verifiedGroups[gid] = true
			}
			var ssid, security any
			var sealed []byte
			if req.WifiSSID != "" {
				ssid, security, sealed = req.WifiSSID, req.WifiSecurity, req.WifiPasswordSealed
				if security == "" {
					security = "NONE"
				}
			}
			t, err := scanEnrollment(tx.QueryRow(ctx, `INSERT INTO enrollment_token
				(id, tenant_id, group_id, token_hash, server_address, expires_at, max_uses, created_at,
				 wifi_ssid, wifi_password_ciphertext, wifi_security, wifi_hidden)
				VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
				RETURNING `+enrollmentColumns, tn, gid, req.TokenHash, req.ServerAddress, req.ExpiresAt, req.MaxUses, now,
				ssid, sealed, security, req.WifiHidden && req.WifiSSID != ""))
			if err != nil {
				return fmt.Errorf("issue enrollment token: %w", err)
			}
			details := map[string]string{"token_id": t.ID, "group_id": gid,
				"expires_at": req.ExpiresAt.UTC().Format(time.RFC3339), "max_uses": fmt.Sprint(req.MaxUses)}
			if err := recordAudit(ctx, tx, tn, nil, actor, "enrollment.issue", details); err != nil {
				return fmt.Errorf("record audit: %w", err)
			}
			out = append(out, t)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *PG) ListEnrollmentTokens(ctx context.Context, tenantID string, pageSize int, pageToken string) (EnrollmentPage, error) {
	offset, err := decodeToken(pageToken)
	if err != nil {
		return EnrollmentPage{}, err
	}
	out := EnrollmentPage{Tokens: make([]EnrollmentToken, 0, pageSize)}
	err = p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT "+enrollmentColumns+" FROM enrollment_token ORDER BY created_at DESC, id LIMIT $1 OFFSET $2", pageSize+1, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanEnrollment(rows)
			if err != nil {
				return err
			}
			out.Tokens = append(out.Tokens, t)
		}
		return rows.Err()
	})
	if err != nil {
		return EnrollmentPage{}, err
	}
	if len(out.Tokens) > pageSize {
		out.Tokens = out.Tokens[:pageSize]
		out.NextToken = encodeToken(offset + pageSize)
	}
	return out, nil
}

// RevokeEnrollmentToken revokes once. Revoking an already revoked token returns it
// unchanged and writes no second audit row (transitions only, ADR 0025). Devices already
// enrolled with it are unaffected (ADR 0014).
func (p *PG) RevokeEnrollmentToken(ctx context.Context, tenantID, tokenID string, now time.Time, actor AuditActor) (EnrollmentToken, error) {
	if !ids.IsUUID(tokenID) {
		return EnrollmentToken{}, ErrEnrollmentNotFound
	}
	id, tn := ids.Normalize(tokenID), ids.Normalize(tenantID)
	var out EnrollmentToken
	err := p.withPolicyTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		t, err := scanEnrollment(tx.QueryRow(ctx, "UPDATE enrollment_token SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL RETURNING "+enrollmentColumns, id, now))
		if err == nil {
			if err := recordAudit(ctx, tx, tn, nil, actor, "enrollment.revoke", map[string]string{"token_id": t.ID, "group_id": t.GroupID}); err != nil {
				return fmt.Errorf("record audit: %w", err)
			}
			out = t
			return nil
		}
		if !errors.Is(err, ErrEnrollmentNotFound) {
			return fmt.Errorf("revoke enrollment token: %w", err)
		}
		// No transition: already revoked (idempotent), or not visible to this tenant.
		t, err = scanEnrollment(tx.QueryRow(ctx, "SELECT "+enrollmentColumns+" FROM enrollment_token WHERE id = $1", id))
		if err != nil {
			return err
		}
		out = t
		return nil
	})
	if err != nil {
		return EnrollmentToken{}, err
	}
	return out, nil
}

// RedeemEnrollmentToken consumes one use of a token, atomically. It runs without a
// session: the token itself names its row through the narrow app.enrollment_token_hash
// RLS policy (migration 0007), and the tenant is then taken from that row. One UPDATE
// checks revoked, expired and remaining uses and increments uses_count, so two concurrent
// redeems of a single-use token serialise on the row lock and exactly one succeeds. The
// use is audited as 'enrollment.redeem' in the same transaction. Inserting the device is
// the agent path's job and is not done here yet.
func (p *PG) RedeemEnrollmentToken(ctx context.Context, rawToken string, now time.Time) (Redemption, error) {
	if rawToken == "" {
		return Redemption{}, ErrEnrollmentNotFound
	}
	hash := HashEnrollmentToken(rawToken)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return Redemption{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.enrollment_token_hash', $1, true)", hex.EncodeToString(hash)); err != nil {
		return Redemption{}, fmt.Errorf("set token context: %w", err)
	}
	var r Redemption
	err = tx.QueryRow(ctx, `UPDATE enrollment_token SET uses_count = uses_count + 1
	 WHERE token_hash = $1 AND revoked_at IS NULL
	   AND (expires_at IS NULL OR expires_at > $2)
	   AND (max_uses IS NULL OR uses_count < max_uses)
	RETURNING id::text, tenant_id::text, group_id::text, uses_count`, hash, now).Scan(&r.TokenID, &r.TenantID, &r.GroupID, &r.UsesCount)
	if errors.Is(err, pgxErrNoRows) {
		t, rerr := scanEnrollment(tx.QueryRow(ctx, "SELECT "+enrollmentColumns+" FROM enrollment_token WHERE token_hash = $1", hash))
		if rerr != nil {
			return Redemption{}, rerr
		}
		switch t.Status(now) {
		case "revoked":
			return Redemption{}, ErrEnrollmentRevoked
		case "exhausted":
			return Redemption{}, ErrEnrollmentExhausted
		default:
			return Redemption{}, ErrEnrollmentExpired
		}
	}
	if err != nil {
		return Redemption{}, fmt.Errorf("redeem enrollment token: %w", err)
	}
	// The audit row belongs to the token's tenant; the INSERT policy requires the GUC.
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", r.TenantID); err != nil {
		return Redemption{}, fmt.Errorf("set tenant context: %w", err)
	}
	actor := AuditActor{Kind: "agent", Identifier: "enrollment-token:" + r.TokenID}
	details := map[string]string{"token_id": r.TokenID, "group_id": r.GroupID, "uses_count": fmt.Sprint(r.UsesCount)}
	if err := recordAudit(ctx, tx, r.TenantID, nil, actor, "enrollment.redeem", details); err != nil {
		return Redemption{}, fmt.Errorf("record audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Redemption{}, err
	}
	return r, nil
}
