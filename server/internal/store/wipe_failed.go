package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The agent acknowledges a wipe before it resets (ADR 0053), so "succeeded" only means the
// handset took the command. A handset that shows up again with the same enrollment did not
// reset (4-25). The agent's own "failed" report is weaker evidence: a reset can still start
// seconds after it, so it reads as not confirmed until the handset shows up again.
const (
	// wipeUnconfirmed starts the failure reason of a wipe only the agent reported failed.
	wipeUnconfirmed = "not confirmed: "
	// WipeFailedAlert is the critical alert that asks the admin to send the wipe again.
	WipeFailedAlert = "device.wipe_failed"
	// wipeContactMargin ignores requests already in flight when the wipe was acknowledged.
	wipeContactMargin = time.Minute
)

// failSurvivedWipesTx fails the wipes of one active device that has contacted the server
// since: the succeeded ones, and the ones not confirmed yet. A wipe from before the current
// enrollment never counts: that reset worked.
func (p *PG) failSurvivedWipesTx(ctx context.Context, tx pgx.Tx, tn, dn string, now time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE command c SET status = 'failed', finished_at = $2,
		       failure_reason = 'the handset contacted the server again: the factory reset did not happen'
		  FROM device d
		 WHERE d.id = c.device_id AND c.device_id = $1::uuid AND c.command_type = 'wipe'
		   AND (c.status = 'succeeded' OR (c.status = 'failed' AND starts_with(c.failure_reason, $4)))
		   AND d.retired_at IS NULL AND c.created_at >= d.enrolled_at
		   AND d.last_seen_at > c.acknowledged_at + make_interval(secs => $3)`, dn, now, wipeContactMargin.Seconds(), wipeUnconfirmed)
	if err != nil {
		return fmt.Errorf("fail survived wipe: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	return p.raiseWipeFailedTx(ctx, tx, tn, dn, "did not reset: its data is still on it. Send the wipe again.", now)
}

// raiseWipeFailedTx keeps exactly one open wipe alert per device, saying the latest verdict.
func (p *PG) raiseWipeFailedTx(ctx context.Context, tx pgx.Tx, tn, dn, what string, now time.Time) error {
	if _, err := tx.Exec(ctx, `UPDATE alert SET status = 'resolved', resolved_at = $3, acknowledged_at = COALESCE(acknowledged_at, $3)
		 WHERE device_id = $1::uuid AND type = $2 AND status IN ('open', 'acknowledged')`, dn, WipeFailedAlert, now); err != nil {
		return fmt.Errorf("replace wipe alert: %w", err)
	}
	var name string
	if err := tx.QueryRow(ctx, "SELECT COALESCE(NULLIF(serial_number, ''), id::text) FROM device WHERE id = $1::uuid", dn).Scan(&name); err != nil {
		return fmt.Errorf("read wiped device: %w", err)
	}
	return p.raiseConditionAlert(ctx, tx, tn, dn, WipeFailedAlert, "critical", name+" "+what, now)
}
