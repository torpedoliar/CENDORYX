package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// TenantSettings is the per-tenant operational row (T13): a NULL column means "use the
// deployment default", never a silent zero. The alert destinations are recipients only —
// transport credentials stay deployment configuration.
type TenantSettings struct {
	OfflineThresholdMinutes *int
	AlertEmailTo            *string
	AlertTelegramChatID     *string
	UpdatedBy               string
	UpdatedAt               time.Time
	// SeveralTenants is not a column: with more than one company on the server, a NULL
	// recipient sends nothing instead of falling back to the server default.
	SeveralTenants bool
}

// SettingsStore reads and writes the tenant settings row. The runtime role holds no DELETE,
// so a settings row is created or updated, never dropped by the service.
type SettingsStore interface {
	GetTenantSettings(ctx context.Context, tenantID string) (TenantSettings, error)
	UpsertTenantSettings(ctx context.Context, tenantID string, s TenantSettings, now time.Time, actor AuditActor) (TenantSettings, error)
}

// GetTenantSettings returns the zero value when the tenant has never saved settings.
func (p *PG) GetTenantSettings(ctx context.Context, tenantID string) (TenantSettings, error) {
	var s TenantSettings
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		several, err := serverHasSeveralTenants(ctx, tx)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `SELECT offline_threshold_minutes, alert_email_to, alert_telegram_chat_id, updated_by, updated_at
			  FROM tenant_settings WHERE tenant_id = $1::uuid`, ids.Normalize(tenantID)).
			Scan(&s.OfflineThresholdMinutes, &s.AlertEmailTo, &s.AlertTelegramChatID, &s.UpdatedBy, &s.UpdatedAt)
		if errors.Is(err, pgxErrNoRows) {
			s, err = TenantSettings{}, nil
		}
		s.SeveralTenants = several
		return err
	})
	if err != nil {
		return TenantSettings{}, fmt.Errorf("get tenant settings: %w", err)
	}
	return s, nil
}

// UpsertTenantSettings writes the whole row (a full replacement: sending null clears a
// field back to the deployment default) and audits the change in the same transaction.
func (p *PG) UpsertTenantSettings(ctx context.Context, tenantID string, s TenantSettings, now time.Time, actor AuditActor) (TenantSettings, error) {
	if !ids.IsUUID(tenantID) {
		return TenantSettings{}, ErrInvalidTenant
	}
	tn := ids.Normalize(tenantID)
	var out TenantSettings
	var threshold string
	if s.OfflineThresholdMinutes != nil {
		threshold = fmt.Sprint(*s.OfflineThresholdMinutes)
	}
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO tenant_settings
			(tenant_id, offline_threshold_minutes, alert_email_to, alert_telegram_chat_id, updated_by, updated_at)
			VALUES ($1::uuid, $2, $3, $4, $5, $6)
			ON CONFLICT (tenant_id) DO UPDATE SET
				offline_threshold_minutes = EXCLUDED.offline_threshold_minutes,
				alert_email_to = EXCLUDED.alert_email_to,
				alert_telegram_chat_id = EXCLUDED.alert_telegram_chat_id,
				updated_by = EXCLUDED.updated_by,
				updated_at = EXCLUDED.updated_at
			RETURNING offline_threshold_minutes, alert_email_to, alert_telegram_chat_id, updated_by, updated_at`,
			tn, s.OfflineThresholdMinutes, s.AlertEmailTo, s.AlertTelegramChatID, actor.Identifier, now).
			Scan(&out.OfflineThresholdMinutes, &out.AlertEmailTo, &out.AlertTelegramChatID, &out.UpdatedBy, &out.UpdatedAt); err != nil {
			return fmt.Errorf("upsert tenant settings: %w", err)
		}
		several, err := serverHasSeveralTenants(ctx, tx)
		if err != nil {
			return err
		}
		out.SeveralTenants = several
		details := map[string]string{"offline_threshold_minutes": threshold}
		if s.AlertEmailTo != nil {
			details["alert_email_to"] = *s.AlertEmailTo
		}
		if s.AlertTelegramChatID != nil {
			details["alert_telegram_chat_id"] = *s.AlertTelegramChatID
		}
		if err := recordAudit(ctx, tx, tn, nil, actor, "tenant.settings_update", details); err != nil {
			return fmt.Errorf("record audit: %w", err)
		}
		return nil
	})
	if err != nil {
		return TenantSettings{}, err
	}
	return out, nil
}

// tenantOfflineThreshold resolves the offline window inside the alert transaction: the
// tenant's setting when present, otherwise the deployment default. Bounded by the column
// CHECK, so an out-of-range value can never reach here.
func tenantOfflineThreshold(ctx context.Context, tx pgx.Tx, tenantID string) (time.Duration, error) {
	var minutes *int
	err := tx.QueryRow(ctx, `SELECT offline_threshold_minutes FROM tenant_settings WHERE tenant_id = $1::uuid`,
		ids.Normalize(tenantID)).Scan(&minutes)
	if errors.Is(err, pgxErrNoRows) {
		return DeviceOfflineThreshold, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read offline threshold: %w", err)
	}
	if minutes == nil {
		return DeviceOfflineThreshold, nil
	}
	return time.Duration(*minutes) * time.Minute, nil
}

// serverHasSeveralTenants says whether this server holds more than one company. The sweep
// flag (migration 0010) lets the runtime role see past its own tenant row; it is switched off
// again so the rest of the transaction stays scoped.
func serverHasSeveralTenants(ctx context.Context, tx pgx.Tx) (bool, error) {
	if _, err := tx.Exec(ctx, "SELECT set_config('app.expiry_sweep', 'on', true)"); err != nil {
		return false, fmt.Errorf("count tenants: %w", err)
	}
	var n int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT 1 FROM tenant LIMIT 2) t").Scan(&n); err != nil {
		return false, fmt.Errorf("count tenants: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.expiry_sweep', 'off', true)"); err != nil {
		return false, fmt.Errorf("count tenants: %w", err)
	}
	return n > 1, nil
}

// tenantAlertDelivery resolves the destinations for a notification enqueue: a per-tenant
// value wins over the deployment default, and an explicit empty string disables that
// channel for the tenant. No row (or a NULL column) keeps the deployment default.
func tenantAlertDelivery(ctx context.Context, tx pgx.Tx, tenantID string, fallback AlertDelivery) (AlertDelivery, error) {
	var email, telegram *string
	err := tx.QueryRow(ctx, `SELECT alert_email_to, alert_telegram_chat_id FROM tenant_settings WHERE tenant_id = $1::uuid`,
		ids.Normalize(tenantID)).Scan(&email, &telegram)
	if errors.Is(err, pgxErrNoRows) {
		return fallback, nil
	}
	if err != nil {
		return fallback, fmt.Errorf("read alert delivery: %w", err)
	}
	out := fallback
	if email != nil {
		out.EmailTo = *email
	}
	if telegram != nil {
		out.TelegramChat = *telegram
	}
	return out, nil
}
