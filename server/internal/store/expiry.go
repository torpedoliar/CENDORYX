package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Command expiry (ADR 0034 recorded the gap, ADR 0036 closes it).
//
//	queued | sent, expires_at <= now  ->  expired
//
// Nothing else moves: a command that was never delivered cannot be cancelled any more and
// never became a result. The CHECK in migrations/0006 requires expired to carry finished_at
// and no cancelled_at, which is exactly what the single UPDATE below writes.
const (
	// ExpirySweepInterval is how often the background sweeper looks for due commands.
	ExpirySweepInterval = time.Minute
	// ExpiryBatchSize is how many commands one ExpireCommands call transitions by default.
	ExpiryBatchSize = 500
	// ExpiryMaxBatch caps a caller-supplied limit, so one call cannot rewrite an unbounded
	// number of rows in a single transaction.
	ExpiryMaxBatch = 2000
	// expiryMaxBatchesPerTenant bounds one sweep when a tenant has a large backlog.
	expiryMaxBatchesPerTenant = 20
	// expirySweepTimeout bounds one whole sweep (every tenant), not one tenant.
	expirySweepTimeout = 30 * time.Second
)

// expiryActor records the sweep in the audit trail. It is not an admin: expiring a command
// is derived state, not a decision somebody made (see ADR 0036 for the granularity rule).
var expiryActor = AuditActor{Kind: "system", Identifier: "expiry-sweeper"}

// CommandSummary counts a tenant's commands per status. Zeroes are real answers, so the
// dashboard never has to guess what is missing.
type CommandSummary struct {
	Queued       int
	Sent         int
	Acknowledged int
	Succeeded    int
	Failed       int
	Cancelled    int
	Expired      int
	Total        int
}

// ExpiryStore is what the sweeper and the summary endpoint need. ExpiryTenants is the single
// cross-tenant read in the product; it returns tenant ids only (see its comment).
type ExpiryStore interface {
	ExpireCommands(ctx context.Context, tenantID string, now time.Time, limit int) (int, error)
	ExpiryTenants(ctx context.Context) ([]string, error)
	CommandSummary(ctx context.Context, tenantID string) (CommandSummary, error)
}

// ExpireCommands turns at most limit due commands of one tenant into expired, in one
// statement, and records one audit row when it actually changed something. It returns how
// many commands it expired. A limit below 1 means ExpiryBatchSize; above ExpiryMaxBatch it
// is clamped, because a single transaction should not rewrite an unbounded backlog.
func (p *PG) ExpireCommands(ctx context.Context, tenantID string, now time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if limit < 1 {
		limit = ExpiryBatchSize
	}
	if limit > ExpiryMaxBatch {
		limit = ExpiryMaxBatch
	}
	tn := ids.Normalize(tenantID)
	now = now.UTC()
	expired := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE command
			   SET status = 'expired', finished_at = GREATEST($2::timestamptz, created_at),
			       payload = CASE WHEN command_type = 'reset_password' THEN '{}'::jsonb ELSE payload END
			 WHERE id IN (
			   SELECT id FROM command
			    WHERE tenant_id = $1::uuid
			      AND status IN ('queued', 'sent')
			      AND expires_at <= $2
			    ORDER BY expires_at
			    LIMIT $3)
			 RETURNING id::text`, tn, now, limit)
		if err != nil {
			return fmt.Errorf("expire commands: %w", err)
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil // no transition, no audit row (ADR 0025)
		}
		expired = len(ids)
		details := map[string]string{"expired_count": strconv.Itoa(len(ids))}
		if err := recordAudit(ctx, tx, tn, nil, expiryActor, "device.command.expire", details); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return expired, nil
}

// ExpiryTenants lists every tenant the sweeper must visit. This is the only cross-tenant
// read in the product, and it is deliberate: RLS is FORCE'd and the runtime role is
// NOBYPASSRLS, so a single UPDATE across tenants would match nothing. Migration 0010 opens
// exactly one SELECT policy on tenant, gated by app.expiry_sweep = 'on', which the server
// sets only here. It returns ids and nothing else; every command row is still expired by
// ExpireCommands inside that tenant's own RLS scope.
func (p *PG) ExpiryTenants(ctx context.Context) ([]string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.expiry_sweep', 'on', true)"); err != nil {
		return nil, fmt.Errorf("set sweep context: %w", err)
	}
	rows, err := tx.Query(ctx, "SELECT id::text FROM tenant ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tenants := make([]string, 0, 8)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		tenants = append(tenants, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return tenants, nil
}

// CommandSummary counts the tenant's commands per status in one round trip. RLS pins it to
// the tenant; the caller's tenant always comes from the session.
func (p *PG) CommandSummary(ctx context.Context, tenantID string) (CommandSummary, error) {
	if !ids.IsUUID(tenantID) {
		return CommandSummary{}, ErrInvalidTenant
	}
	var s CommandSummary
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT
			   count(*) FILTER (WHERE status = 'queued'),
			   count(*) FILTER (WHERE status = 'sent'),
			   count(*) FILTER (WHERE status = 'acknowledged'),
			   count(*) FILTER (WHERE status = 'succeeded'),
			   count(*) FILTER (WHERE status = 'failed'),
			   count(*) FILTER (WHERE status = 'cancelled'),
			   count(*) FILTER (WHERE status = 'expired')
			  FROM command`).
			Scan(&s.Queued, &s.Sent, &s.Acknowledged, &s.Succeeded, &s.Failed, &s.Cancelled, &s.Expired)
	})
	if err != nil {
		return CommandSummary{}, err
	}
	s.Total = s.Queued + s.Sent + s.Acknowledged + s.Succeeded + s.Failed + s.Cancelled + s.Expired
	return s, nil
}

// tenantIDsForSweep lists the tenants the retention sweep visits. The existing tenant list
// read is reused; errors yield no tenants (the next sweep retries).
func (p *PG) tenantIDsForSweep(ctx context.Context) []string {
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return nil
	}
	return tenants
}

// SweepExpired runs one pass over every tenant, in bounded batches, and returns how many
// commands it expired. One tenant failing does not stop the others: the errors are joined
// and reported together.
func (p *PG) SweepExpired(ctx context.Context, now time.Time) (int, error) {
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return 0, fmt.Errorf("list tenants: %w", err)
	}
	total := 0
	var failures []error
	for _, tenantID := range tenants {
		for batch := 0; batch < expiryMaxBatchesPerTenant; batch++ {
			n, err := p.ExpireCommands(ctx, tenantID, now, ExpiryBatchSize)
			if err != nil {
				failures = append(failures, fmt.Errorf("tenant %s: %w", tenantID, err))
				break
			}
			total += n
			if n < ExpiryBatchSize {
				break
			}
		}
	}
	return total, errors.Join(failures...)
}

// nonceRetention keeps an expired nonce for a day of slack before the sweeper drops it:
// clock skew and the server's own ten-minute windows must never race a cleanup.
const nonceRetention = 24 * time.Hour

// EventRetentionDays is the default window device_event telemetry is kept (migration 0019).
// Events are not the audit log; keeping a quarter of history is enough for the dashboard and
// bounded storage.
const EventRetentionDays = 90

// RejectionRetentionDays bounds how long operator-visible enrollment_rejection rows are kept
// (migration 0059); the immutable audit_event trail preserves long-term history.
const RejectionRetentionDays = 30

// ShiftSessionMaxOpenHours caps how long a shift_session may stay open. A device that goes
// offline mid-shift leaves a session no logout will ever close; left alone, the custody
// history would report an operator holding a device for weeks. After the limit the sweeper
// closes it as late_offline.
const ShiftSessionMaxOpenHours = 72

// WipeRetireGracePeriod is how long a succeeded wipe command with retire_on_wipe waits
// before the sweeper retires the device. Keeping credentials active across this window
// lets an agent that missed the 200 ack response replay the ack and execute the reset, and
// lets a handset whose reset failed show up: agents report every 15 minutes.
// shortcut: a handset silent for longer (Doze, no network) is released unnoticed; keeping
// the credential past retirement would be needed to catch it.
const WipeRetireGracePeriod = 45 * time.Minute

// SweepRetireOnWipe retires active devices whose wipe command carrying retire_on_wipe=true
// was acknowledged succeeded at or before now - WipeRetireGracePeriod. Devices already
// retired manually during the grace window are skipped without error.
func (p *PG) SweepRetireOnWipe(ctx context.Context, tenantID string, now time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if limit < 1 {
		limit = ExpiryBatchSize
	}
	if limit > ExpiryMaxBatch {
		limit = ExpiryMaxBatch
	}
	tn := ids.Normalize(tenantID)
	now = now.UTC()
	cutoff := now.Add(-WipeRetireGracePeriod)

	var deviceIDs []string
	err := p.withTenant(ctx, tn, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.device_id::text
			  FROM command c
			  JOIN device d ON d.id = c.device_id
			 WHERE c.tenant_id = $1::uuid
			   AND d.retired_at IS NULL
			   AND c.command_type = 'wipe'
			   AND c.status = 'succeeded'
			   AND (c.payload ->> 'retire_on_wipe') = 'true'
			   AND c.acknowledged_at IS NOT NULL
			   AND c.acknowledged_at <= $2
			   AND c.created_at >= d.enrolled_at
			 GROUP BY c.device_id
			 ORDER BY MIN(c.acknowledged_at), c.device_id::text
			 LIMIT $3`, tn, cutoff, limit)
		if err != nil {
			return fmt.Errorf("find wipe-retire devices: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			deviceIDs = append(deviceIDs, id)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, err
	}

	retired := 0
	for _, dn := range deviceIDs {
		err := p.withTenantWrite(ctx, tn, func(tx pgx.Tx) error {
			var retiredAt *time.Time
			var enrolledAt time.Time
			if err := tx.QueryRow(ctx, "SELECT retired_at, enrolled_at FROM device WHERE id = $1 FOR UPDATE", dn).
				Scan(&retiredAt, &enrolledAt); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return fmt.Errorf("lock device: %w", err)
			}
			if retiredAt != nil {
				return nil
			}
			// A doorbell alone also proves the handset is still there: judge before retiring.
			if err := p.failSurvivedWipesTx(ctx, tx, tn, dn, now); err != nil {
				return err
			}
			var stillDue bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (
				SELECT 1 FROM command c
				 WHERE c.device_id = $1::uuid
				   AND c.command_type = 'wipe'
				   AND c.status = 'succeeded'
				   AND (c.payload ->> 'retire_on_wipe') = 'true'
				   AND c.acknowledged_at IS NOT NULL
				   AND c.acknowledged_at <= $2
				   AND c.created_at >= $3
			)`, dn, cutoff, enrolledAt).Scan(&stillDue); err != nil {
				return fmt.Errorf("recheck wipe-retire: %w", err)
			}
			if !stillDue {
				return nil
			}
			if _, err := retireDeviceTx(ctx, tx, tn, dn, expiryActor, now, "wiped", "wiped", false); err != nil {
				if errors.Is(err, ErrDeviceRetired) {
					return nil
				}
				return err
			}
			retired++
			return nil
		})
		if err != nil {
			return retired, err
		}
	}
	return retired, nil
}

// SweepStaleShiftSessions closes one tenant's shift sessions that have been open past
// ShiftSessionMaxOpenHours, bounded per call like the other sweeps. ended_at is set to
// started_at plus the limit — not to the sweep time — because the real end is unknown:
// a capped duration plus the late_offline close_reason is honest about that, and the value
// stays deterministic if a sweep ever re-runs. It runs inside the tenant's RLS scope and
// only writes the columns the runtime role holds (ended_at, close_reason).
func (p *PG) SweepStaleShiftSessions(ctx context.Context, tenantID string, now time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if limit < 1 {
		limit = 5000
	}
	closed := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE shift_session
			   SET ended_at = started_at + make_interval(hours => $2),
			       close_reason = 'late_offline'
			 WHERE id IN (
			   SELECT id FROM shift_session
			    WHERE tenant_id = $1::uuid
			      AND ended_at IS NULL
			      AND started_at < $3
			    ORDER BY started_at
			    LIMIT $4)`,
			ids.Normalize(tenantID), ShiftSessionMaxOpenHours, now.UTC().Add(-time.Duration(ShiftSessionMaxOpenHours)*time.Hour), limit)
		if err != nil {
			return fmt.Errorf("close stale shift sessions: %w", err)
		}
		closed = int(tag.RowsAffected())
		return nil
	})
	return closed, err
}

// SweepEnrollmentRejections deletes one tenant's enrollment_rejection rows whose
// last_seen_at is older than cutoff, bounded per call inside the tenant's RLS scope.
func (p *PG) SweepEnrollmentRejections(ctx context.Context, tenantID string, cutoff time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if limit < 1 {
		limit = 5000
	}
	deleted := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM enrollment_rejection
			 WHERE id IN (
			   SELECT id FROM enrollment_rejection
			    WHERE tenant_id = $1::uuid AND last_seen_at < $2
			    ORDER BY last_seen_at
			    LIMIT $3)`,
			ids.Normalize(tenantID), cutoff.UTC(), limit)
		if err != nil {
			return fmt.Errorf("delete old enrollment rejections: %w", err)
		}
		deleted = int(tag.RowsAffected())
		return nil
	})
	return deleted, err
}

// SweepEvents deletes one tenant's telemetry older than cutoff, bounded per call so a large
// backlog is drained over several sweeps instead of one huge transaction. It runs inside the
// tenant's RLS scope: the DELETE only ever sees that tenant's rows.
func (p *PG) SweepEvents(ctx context.Context, tenantID string, cutoff time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if limit < 1 {
		limit = 5000
	}
	deleted := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM device_event
			 WHERE id IN (
			   SELECT id FROM device_event
			    WHERE tenant_id = $1::uuid AND created_at < $2
			    ORDER BY created_at
			    LIMIT $3)`,
			ids.Normalize(tenantID), cutoff.UTC(), limit)
		if err != nil {
			return fmt.Errorf("delete old events: %w", err)
		}
		deleted = int(tag.RowsAffected())
		return nil
	})
	return deleted, err
}

// SweepNonces deletes single-use nonces whose window closed more than nonceRetention ago.
// It is cross-tenant by design: nonces are operational secrets keyed by hash, not tenant
// rows, and the DELETE policies from migration 0017 bound every deletion to expired rows.
func (p *PG) SweepNonces(ctx context.Context, now time.Time) (enrollment, device int, err error) {
	cutoff := now.UTC().Add(-nonceRetention)
	var errs []error
	tag, err := p.pool.Exec(ctx, "DELETE FROM enrollment_nonce WHERE expires_at < $1", cutoff)
	if err != nil {
		errs = append(errs, fmt.Errorf("sweep enrollment nonces: %w", err))
	} else {
		enrollment = int(tag.RowsAffected())
	}
	tag, err = p.pool.Exec(ctx, "DELETE FROM device_nonce WHERE expires_at < $1", cutoff)
	if err != nil {
		errs = append(errs, fmt.Errorf("sweep device nonces: %w", err))
	} else {
		device = int(tag.RowsAffected())
	}
	return enrollment, device, errors.Join(errs...)
}

// RunExpirySweeper is the background job: expire due commands now, then once per interval,
// until SIGINT/SIGTERM stops the process. Start it with `go` from the server's main. It
// installs its own signal context so the caller needs no extra plumbing, and it never
// blocks shutdown: the ticker is dropped as soon as the signal arrives.
func (p *PG) RunExpirySweeper(interval time.Duration) {
	if interval <= 0 {
		interval = ExpirySweepInterval
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for {
		sweepCtx, cancel := context.WithTimeout(ctx, expirySweepTimeout)
		n, err := p.SweepExpired(sweepCtx, time.Now())
		enrollN, deviceN, nonceErr := p.SweepNonces(sweepCtx, time.Now())
		// Event telemetry retention, per tenant, bounded per sweep. The same tenant walk
		// closes shift sessions left open past the custody limit (late_offline).
		eventCutoff := time.Now().UTC().Add(-time.Duration(EventRetentionDays) * 24 * time.Hour)
		rejectionCutoff := time.Now().UTC().Add(-time.Duration(RejectionRetentionDays) * 24 * time.Hour)
		eventsDeleted := 0
		rejectionsDeleted := 0
		staleShifts := 0
		conditionAlerts := 0
		wipeRetired := 0
		for _, tenantID := range p.tenantIDsForSweep(sweepCtx) {
			n, err := p.SweepEvents(sweepCtx, tenantID, eventCutoff, 5000)
			if err != nil {
				nonceErr = errors.Join(nonceErr, err)
				break
			}
			eventsDeleted += n
			if r, err := p.SweepEnrollmentRejections(sweepCtx, tenantID, rejectionCutoff, 5000); err != nil {
				nonceErr = errors.Join(nonceErr, err)
			} else {
				rejectionsDeleted += r
			}
			m, err := p.SweepStaleShiftSessions(sweepCtx, tenantID, time.Now(), 5000)
			if err != nil {
				nonceErr = errors.Join(nonceErr, err)
				continue
			}
			staleShifts += m
			// Device-condition alerts (roadmap Fase 1): offline / low battery / low storage,
			// deduplicated per device+type and auto-resolved when the condition clears.
			a, err := p.DeriveConditionAlerts(sweepCtx, tenantID, time.Now())
			if err != nil {
				nonceErr = errors.Join(nonceErr, err)
				continue
			}
			conditionAlerts += a
			rw, err := p.SweepRetireOnWipe(sweepCtx, tenantID, time.Now(), ExpiryBatchSize)
			if err != nil {
				nonceErr = errors.Join(nonceErr, err)
				continue
			}
			wipeRetired += rw
		}
		cancel()
		if err != nil {
			slog.Error("expiry sweep finished with errors", "expired", n, "error", err)
		} else if n > 0 {
			slog.Info("expired stale commands", "count", n)
		}
		if nonceErr != nil {
			slog.Error("retention sweep finished with errors", "error", nonceErr)
		}
		if enrollN+deviceN > 0 {
			slog.Info("dropped expired nonces", "enrollment", enrollN, "device", deviceN)
		}
		if eventsDeleted > 0 {
			slog.Info("dropped expired events", "count", eventsDeleted)
		}
		if rejectionsDeleted > 0 {
			slog.Info("dropped expired enrollment rejections", "count", rejectionsDeleted)
		}
		if staleShifts > 0 {
			slog.Info("closed stale shift sessions as late_offline", "count", staleShifts)
		}
		if conditionAlerts > 0 {
			slog.Info("raised device condition alerts", "count", conditionAlerts)
		}
		if wipeRetired > 0 {
			slog.Info("auto-retired devices after wipe grace period", "count", wipeRetired)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// SweepCustodyRetention deletes CLOSED custody sessions older than the tenant's window
// (T14, ADR 0010). Open sessions are never touched — a live shift is in-progress custody,
// not history. Bounded per sweep so one very old tenant cannot monopolize the walk.
func (p *PG) SweepCustodyRetention(ctx context.Context, tenantID string, cutoff time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	tag, err := p.pool.Exec(ctx, `DELETE FROM shift_session
		 WHERE tenant_id = $1::uuid AND ended_at IS NOT NULL AND ended_at < $2
		   AND id IN (SELECT id FROM shift_session WHERE tenant_id = $1::uuid AND ended_at < $2 LIMIT $3)`,
		ids.Normalize(tenantID), cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("sweep custody retention: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// TenantIDs lists every tenant the retention/ops jobs visit. Mirrors tenantIDsForSweep but
// exported for the privileged CLI (T14).
func (p *PG) TenantIDs(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, "SELECT id::text FROM tenant ORDER BY id")
	if err != nil {
		return nil, err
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
