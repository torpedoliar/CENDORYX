package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// Alert notifications (ADR 0010): an alert raised inside the event transaction enqueues one
// row per configured channel; a background worker drains the queue. Network I/O never runs
// inside the DB transaction, and a destination captured at enqueue time is not rewritten
// by a later configuration change.
const (
	// NotificationMaxAttempts bounds the retries of one notification before it is marked
	// failed (the alert itself stays visible in the dashboard either way).
	NotificationMaxAttempts = 8
	// notificationRetryBase doubles per failed attempt up to notificationRetryCap, so the 8
	// attempts span about two hours (1+2+4+8+16+32+60 min): a mail-server or Telegram outage
	// of that length still delivers, instead of burning every attempt within minutes.
	notificationRetryBase = time.Minute
	notificationRetryCap  = time.Hour
	// notificationLease is how long a claim protects a row from a second claim. A worker
	// that dies mid-send leaves the row reclaimable after the lease.
	notificationLease = 5 * time.Minute
	// notificationBatch caps one claim round.
	notificationBatch = 50
	// notificationRetentionDays keeps finished rows as delivery history, not forever.
	notificationRetentionDays = 90
)

// AlertDelivery is where notifications go. An empty target disables that channel.
type AlertDelivery struct {
	EmailTo      string
	TelegramChat string
	// EmailTransport/TelegramTransport say whether the deployment can actually send on that
	// channel (SMTP server / bot token configured). A tenant recipient set in the dashboard
	// is only queued when its channel has a transport; otherwise the row would sit in the
	// queue with nothing to drain it.
	EmailTransport    bool
	TelegramTransport bool
}

// AlertNotification is one queued delivery.
type AlertNotification struct {
	ID          string
	TenantID    string
	AlertID     string
	Channel     string
	Destination string
	Subject     string
	Body        string
	Attempts    int
}

// SetAlertDelivery records the configured channels for future enqueues. Safe to call after
// Open; rows already queued keep the destination they carried.
func (p *PG) SetAlertDelivery(d AlertDelivery) {
	p.deliveryMu.Lock()
	p.delivery = d
	p.deliveryMu.Unlock()
}

func (p *PG) alertDelivery() AlertDelivery {
	p.deliveryMu.RLock()
	defer p.deliveryMu.RUnlock()
	return p.delivery
}

// enqueueAlertNotifications queues a company alert. The server default recipient stands in
// for a missing company recipient only while the server holds one company: otherwise it
// would send one company's staff and phones to somebody else.
func (p *PG) enqueueAlertNotifications(ctx context.Context, tx pgx.Tx, tenantID, alertID, alertType, severity, summary string, now time.Time) error {
	fallback := p.alertDelivery()
	several, err := serverHasSeveralTenants(ctx, tx)
	if err != nil {
		return err
	}
	if several {
		fallback.EmailTo, fallback.TelegramChat = "", ""
	}
	return queueAlertNotifications(ctx, tx, fallback, tenantID, alertID, alertType, severity, summary, now)
}

// queueAlertNotifications inserts one queued row per configured channel, inside the
// caller's alert transaction. It is a no-op when no channel is configured. A per-tenant
// destination (T13 settings) wins over fallback, and an explicit empty value disables that
// channel for the tenant.
func queueAlertNotifications(ctx context.Context, tx pgx.Tx, fallback AlertDelivery, tenantID, alertID, alertType, severity, summary string, now time.Time) error {
	d, err := tenantAlertDelivery(ctx, tx, tenantID, fallback)
	if err != nil {
		return err
	}
	return insertAlertNotifications(ctx, tx, d, tenantID, alertID, alertType, severity, summary, now)
}

// queueServerNotifications sends an alert about the server itself to the server's recipient.
// Only when the server has none and holds one company does that company's recipient stand
// in, channel by channel; with several companies nobody is mailed.
func queueServerNotifications(ctx context.Context, tx pgx.Tx, server AlertDelivery, tenantID, alertID, alertType, severity, summary string, now time.Time) error {
	several, err := serverHasSeveralTenants(ctx, tx)
	if err != nil {
		return err
	}
	if !several {
		own, err := tenantAlertDelivery(ctx, tx, tenantID, AlertDelivery{})
		if err != nil {
			return err
		}
		if server.EmailTo == "" {
			server.EmailTo = own.EmailTo
		}
		if server.TelegramChat == "" {
			server.TelegramChat = own.TelegramChat
		}
	}
	return insertAlertNotifications(ctx, tx, server, tenantID, alertID, alertType, severity, summary, now)
}

// insertAlertNotifications words the alert and queues it for each usable channel of d.
func insertAlertNotifications(ctx context.Context, tx pgx.Tx, d AlertDelivery, tenantID, alertID, alertType, severity, summary string, now time.Time) error {
	subject, body, err := alertMessage(ctx, tx, ids.Normalize(alertID), alertType, severity, summary, now)
	if err != nil {
		return err
	}
	insert := func(channel, destination string) error {
		if _, err := tx.Exec(ctx, `INSERT INTO alert_notification
				(id, tenant_id, alert_id, channel, destination, subject, body)
				VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, $5, $6)`,
			ids.Normalize(tenantID), ids.Normalize(alertID), channel, destination, subject, body); err != nil {
			return fmt.Errorf("enqueue %s notification: %w", channel, err)
		}
		return nil
	}
	if d.EmailTo != "" && d.EmailTransport {
		if err := insert("email", d.EmailTo); err != nil {
			return err
		}
	}
	if d.TelegramChat != "" && d.TelegramTransport {
		if err := insert("telegram", d.TelegramChat); err != nil {
			return err
		}
	}
	return nil
}

// ClaimAlertNotifications leases up to limit queued deliveries for one tenant, bumping
// attempts. An expired lease is reclaimable, so a crashed worker cannot strand a row.
func (p *PG) ClaimAlertNotifications(ctx context.Context, tenantID string, now time.Time, limit int) ([]AlertNotification, error) {
	if !ids.IsUUID(tenantID) {
		return nil, ErrInvalidTenant
	}
	if limit < 1 {
		limit = notificationBatch
	}
	out := make([]AlertNotification, 0, limit)
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		// RLS (withTenantWrite) pins the tenant; the parameters are time and bounds only.
		rows, err := tx.Query(ctx, `UPDATE alert_notification
			   SET status = 'sending', attempts = attempts + 1, locked_until = $1::timestamptz + make_interval(secs => $2)
			 WHERE id IN (
			   SELECT id FROM alert_notification
			    WHERE (status = 'queued' AND (locked_until IS NULL OR locked_until <= $1::timestamptz))
			       OR (status = 'sending' AND locked_until IS NOT NULL AND locked_until < $1::timestamptz)
			    ORDER BY created_at
			    LIMIT $3
			    FOR UPDATE SKIP LOCKED)
			 RETURNING id::text, tenant_id::text, alert_id::text, channel, destination, subject, body, attempts`,
			now.UTC(), notificationLease.Seconds(), limit)
		if err != nil {
			return fmt.Errorf("claim notifications: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var n AlertNotification
			if err := rows.Scan(&n.ID, &n.TenantID, &n.AlertID, &n.Channel, &n.Destination, &n.Subject, &n.Body, &n.Attempts); err != nil {
				return err
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	return out, err
}

// FinishAlertNotification records the outcome: sent, failed (attempts exhausted), or back
// to queued for the next round.
func (p *PG) FinishAlertNotification(ctx context.Context, tenantID, id string, sent bool, lastError string, now time.Time) error {
	if !ids.IsUUID(tenantID) || !ids.IsUUID(id) {
		return ErrInvalidFilter
	}
	return p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE alert_notification
			   SET status = CASE WHEN $3 THEN 'sent'
			                     WHEN attempts >= $4 THEN 'failed'
			                     ELSE 'queued' END,
			       -- A queued retry waits out its backoff in locked_until (the claim skips it):
			       -- base * 2^(attempts-1), capped.
			       locked_until = CASE WHEN $3 OR attempts >= $4 THEN NULL
			                           ELSE $6::timestamptz + make_interval(secs => LEAST($8::float8, $7::float8 * power(2, GREATEST(attempts - 1, 0))))
			                      END,
			       last_error = CASE WHEN $3 THEN NULL ELSE NULLIF($5, '') END,
			       sent_at = CASE WHEN $3 THEN $6::timestamptz ELSE NULL END
			 WHERE id = $1::uuid AND tenant_id = $2::uuid`,
			ids.Normalize(id), ids.Normalize(tenantID), sent, NotificationMaxAttempts, lastError, now.UTC(),
			notificationRetryBase.Seconds(), notificationRetryCap.Seconds())
		return err
	})
}

// ProcessPendingNotifications drains one tenant's queue through send. It returns how many
// were delivered and how many ended failed. A send error is recorded on the row, never
// returned for the whole batch: one broken channel must not stop the other rows.
func (p *PG) ProcessPendingNotifications(ctx context.Context, tenantID string, now time.Time, send func(context.Context, AlertNotification) error) (sent, failed int, err error) {
	claimed, err := p.ClaimAlertNotifications(ctx, tenantID, now, notificationBatch)
	if err != nil {
		return 0, 0, err
	}
	var failures []error
	for _, n := range claimed {
		if ctx.Err() != nil {
			// Out of budget: stop claiming more work. Unfinished attempts stay 'sending'
			// and are reclaimed after the lease, never half-finished silently.
			break
		}
		sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		sendErr := send(sendCtx, n)
		cancel()
		if sendErr == nil {
			if ferr := p.FinishAlertNotification(ctx, tenantID, n.ID, true, "", now); ferr != nil {
				failures = append(failures, ferr)
			} else {
				sent++
			}
			continue
		}
		if ferr := p.FinishAlertNotification(ctx, tenantID, n.ID, false, sendErr.Error(), now); ferr != nil {
			failures = append(failures, ferr)
		} else if n.Attempts >= NotificationMaxAttempts {
			failed++
		}
	}
	return sent, failed, errors.Join(failures...)
}

// SweepAlertNotifications deletes finished rows older than the retention window, bounded
// per call like the other sweeps.
func (p *PG) SweepAlertNotifications(ctx context.Context, tenantID string, cutoff time.Time, limit int) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	if limit < 1 {
		limit = 5000
	}
	deleted := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM alert_notification
			 WHERE id IN (
			   SELECT id FROM alert_notification
			    WHERE status IN ('sent', 'failed') AND created_at < $1
			    ORDER BY created_at
			    LIMIT $2)`,
			cutoff.UTC(), limit)
		if err != nil {
			return fmt.Errorf("delete old notifications: %w", err)
		}
		deleted = int(tag.RowsAffected())
		return nil
	})
	return deleted, err
}

// RunNotificationWorker drains the queue every interval until ctx is cancelled. send is
// supplied by the caller (the notify package in production; a fake in tests).
func (p *PG) RunNotificationWorker(ctx context.Context, interval time.Duration, send func(context.Context, AlertNotification) error) {
	if interval <= 0 {
		interval = time.Minute
	}
	for {
		// One round may legitimately run 50 sends x 10 s; the old 30 s budget killed the
		// batch mid-way and left rows leased instead of finished.
		sweepCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		cutoff := time.Now().UTC().Add(-time.Duration(notificationRetentionDays) * 24 * time.Hour)
		sent, failed := 0, 0
		var failures []error
		for _, tenantID := range p.tenantIDsForSweep(sweepCtx) {
			n, m, err := p.ProcessPendingNotifications(sweepCtx, tenantID, time.Now(), send)
			sent += n
			failed += m
			if err != nil {
				failures = append(failures, err)
			}
			if _, err := p.SweepAlertNotifications(sweepCtx, tenantID, cutoff, 5000); err != nil {
				failures = append(failures, err)
			}
		}
		cancel()
		if len(failures) > 0 {
			slog.Error("notification sweep finished with errors", "error", errors.Join(failures...))
		}
		if sent > 0 || failed > 0 {
			slog.Info("alert notifications delivered", "sent", sent, "failed", failed)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}
