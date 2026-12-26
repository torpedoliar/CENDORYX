package store

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnrollmentResult is what became of one handset's attempt with one enrollment token. It
// says no more than the enroll response already tells the token holder: accepted, or the
// refusal category (token, device, license). All empty means nothing is known yet.
// Possible is a refusal on this token that named no serial: it may be another handset's, so
// it is only a likely cause, never the verdict.
type EnrollmentResult struct {
	Accepted bool
	Refused  string
	Possible string
}

// EnrollmentResulter is the optional store extension behind POST /v1/agent/enroll/result,
// which lets the USB script print success only when the server really has the handset.
type EnrollmentResulter interface {
	EnrollmentResult(ctx context.Context, rawToken, serialNumber string, now time.Time) (EnrollmentResult, error)
}

// EnrollmentResult reads under the token's own tenant. An unknown token reads as "nothing
// known", exactly like a handset that has not arrived.
func (p *PG) EnrollmentResult(ctx context.Context, rawToken, serialNumber string, now time.Time) (EnrollmentResult, error) {
	var out EnrollmentResult
	if rawToken == "" || serialNumber == "" {
		return out, nil
	}
	hash := HashEnrollmentToken(rawToken)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.enrollment_token_hash', $1, true)", hex.EncodeToString(hash)); err != nil {
		return out, fmt.Errorf("set token context: %w", err)
	}
	var tokenID, tenantID string
	var maxUses *int
	err = tx.QueryRow(ctx, "SELECT id::text, tenant_id::text, max_uses FROM enrollment_token WHERE token_hash = $1", hash).
		Scan(&tokenID, &tenantID, &maxUses)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("read token: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID); err != nil {
		return out, fmt.Errorf("set tenant context: %w", err)
	}
	// An agent that could not read its serial stores none; a single-use token still names it.
	single := maxUses != nil && *maxUses == 1
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM device WHERE enrolled_via_token_id = $1::uuid AND retired_at IS NULL
		AND (serial_number = $2 OR ($3 AND serial_number IS NULL)))`, tokenID, serialNumber, single).Scan(&out.Accepted); err != nil {
		return out, fmt.Errorf("read enrolled device: %w", err)
	}
	if out.Accepted {
		return out, nil
	}
	var category string
	var named bool
	err = tx.QueryRow(ctx, `SELECT category, serial_hint = $2 FROM enrollment_rejection
		 WHERE token_id = $1::uuid AND (serial_hint = $2 OR serial_hint = '' OR serial_hint LIKE 'key:%')
		   AND last_seen_at >= $3
		 ORDER BY serial_hint = $2 DESC, last_seen_at DESC LIMIT 1`, tokenID, SanitizeSerialHint(serialNumber, ""), now.Add(-RejectionCooldown)).Scan(&category, &named)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("read refusal: %w", err)
	}
	if named {
		out.Refused = category
	} else {
		out.Possible = category
	}
	return out, nil
}
