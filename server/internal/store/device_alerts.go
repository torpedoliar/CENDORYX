package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// DeriveConditionAlerts turns device state into attention conditions (roadmap Fase 1,
// ADR 0010): a device unseen for over the offline threshold, a low battery that is not
// on charge, and low free storage. Each condition is deduplicated by its OPEN or
// acknowledged alert — an ongoing condition needs one alert, not a per-sweep drumbeat;
// the condition clearing resolves the alert and so reopens the tap if it returns. A
// freshly raised alert also enqueues the configured Email/Telegram notifications in the
// same transaction, exactly like the custody pipeline.
const (
	DeviceOfflineThreshold = time.Hour
	LowBatteryPercent      = 15
	LowStorageFreeBytes    = int64(1) << 30 // 1 GiB
)

func (p *PG) DeriveConditionAlerts(ctx context.Context, tenantID string, now time.Time) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	raised := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		// A device whose last heartbeat is older than the threshold is offline. A device
		// that has never sent a heartbeat is not offline — it was never online.
		rows, err := tx.Query(ctx, `SELECT d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text),
			       floor(extract(epoch FROM ($2 - d.last_seen_at)) / 3600)::int
			  FROM device d
			 WHERE d.last_seen_at IS NOT NULL AND d.last_seen_at < $1
			   AND NOT EXISTS (SELECT 1 FROM alert a
			                    WHERE a.device_id = d.id AND a.type = 'device.offline'
			                      AND a.status IN ('open', 'acknowledged'))`,
			now.Add(-DeviceOfflineThreshold), now)
		if err != nil {
			return fmt.Errorf("query offline devices: %w", err)
		}
		type offlineRow struct {
			id, name string
			hours    int
		}
		var offline []offlineRow
		for rows.Next() {
			var r offlineRow
			if err := rows.Scan(&r.id, &r.name, &r.hours); err != nil {
				rows.Close()
				return fmt.Errorf("scan offline device: %w", err)
			}
			offline = append(offline, r)
		}
		rows.Close()
		for _, r := range offline {
			summary := fmt.Sprintf("%s offline for %dh (no heartbeat since %s)", r.name, r.hours, now.Add(-DeviceOfflineThreshold).UTC().Format("15:04"))
			if err := p.raiseConditionAlert(ctx, tx, tenantID, r.id, "device.offline", "warning", summary, now); err != nil {
				return err
			}
			raised++
		}

		// A battery at or below the threshold is attention only when the device is not on
		// charge (charging IS NOT TRUE keeps not-reported devices silent rather than noisy).
		rows, err = tx.Query(ctx, `SELECT d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text), d.battery_percent
			  FROM device d
			 WHERE d.battery_percent IS NOT NULL AND d.battery_percent <= $1
			   AND (d.charging IS NOT TRUE)
			   AND NOT EXISTS (SELECT 1 FROM alert a
			                    WHERE a.device_id = d.id AND a.type = 'device.battery_low'
			                      AND a.status IN ('open', 'acknowledged'))`,
			LowBatteryPercent)
		if err != nil {
			return fmt.Errorf("query low-battery devices: %w", err)
		}
		type lowRow struct {
			id, name string
			percent  int
		}
		var lows []lowRow
		type storageRow struct {
			id, name string
			freeMib  int
		}
		for rows.Next() {
			var r lowRow
			if err := rows.Scan(&r.id, &r.name, &r.percent); err != nil {
				rows.Close()
				return fmt.Errorf("scan low-battery device: %w", err)
			}
			lows = append(lows, r)
		}
		rows.Close()
		for _, r := range lows {
			summary := fmt.Sprintf("%s battery at %d%% and not charging", r.name, r.percent)
			if err := p.raiseConditionAlert(ctx, tx, tenantID, r.id, "device.battery_low", "warning", summary, now); err != nil {
				return err
			}
			raised++
		}

		// Storage: the WMS apps and their caches fill rugged devices quietly.
		rows, err = tx.Query(ctx, `SELECT d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text),
			       floor(d.storage_free_bytes / 1048576)::int AS free_mib
			  FROM device d
			 WHERE d.storage_free_bytes IS NOT NULL AND d.storage_free_bytes < $1
			   AND NOT EXISTS (SELECT 1 FROM alert a
			                    WHERE a.device_id = d.id AND a.type = 'device.storage_low'
			                      AND a.status IN ('open', 'acknowledged'))`,
			LowStorageFreeBytes)
		if err != nil {
			return fmt.Errorf("query low-storage devices: %w", err)
		}
		var storages []storageRow
		for rows.Next() {
			var r storageRow
			if err := rows.Scan(&r.id, &r.name, &r.freeMib); err != nil {
				rows.Close()
				return fmt.Errorf("scan low-storage device: %w", err)
			}
			storages = append(storages, r)
		}
		rows.Close()
		for _, r := range storages {
			summary := fmt.Sprintf("%s storage low: %d MiB free", r.name, r.freeMib)
			if err := p.raiseConditionAlert(ctx, tx, tenantID, r.id, "device.storage_low", "warning", summary, now); err != nil {
				return err
			}
			raised++
		}

		// Conditions that cleared resolve their own alerts, reopening the dedup tap. The
		// schema (0005) requires an acknowledgement before any non-open status: an
		// automatic resolution IS the system having looked, so acknowledged_at records
		// when the condition cleared for unacknowledged alerts.
		if _, err := tx.Exec(ctx, `UPDATE alert a SET status = 'resolved', resolved_at = $1,
			       acknowledged_at = COALESCE(a.acknowledged_at, $1)
			  FROM device d
			 WHERE a.device_id = d.id AND a.status = 'open'
			   AND ((a.type = 'device.offline' AND d.last_seen_at IS NOT NULL AND d.last_seen_at >= $2)
			     OR (a.type = 'device.battery_low' AND (d.battery_percent IS NULL OR d.battery_percent > $3 OR d.charging IS TRUE))
			     OR (a.type = 'device.storage_low' AND (d.storage_free_bytes IS NULL OR d.storage_free_bytes >= $4)))`,
			now, now.Add(-DeviceOfflineThreshold), LowBatteryPercent, LowStorageFreeBytes); err != nil {
			return fmt.Errorf("resolve cleared condition alerts: %w", err)
		}
		return nil
	})
	if err != nil {
		return raised, err
	}
	return raised, nil
}

// raiseConditionAlert inserts one deduplicated alert and queues its notifications inside
// the caller's transaction. The dedup check (open/acknowledged per device+type) ran in the
// caller's query; the insert is unconditional here.
func (p *PG) raiseConditionAlert(ctx context.Context, tx pgx.Tx, tenantID, deviceID, alertType, severity, summary string, now time.Time) error {
	var alertID string
	if err := tx.QueryRow(ctx, `INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary, raised_at)
			VALUES (gen_random_uuid(), $1::uuid, $2::uuid, $3, $4, 'open', $5, $6)
			RETURNING id::text`,
		tenantID, deviceID, alertType, severity, summary, now.UTC()).Scan(&alertID); err != nil {
		return fmt.Errorf("raise condition alert: %w", err)
	}
	return p.enqueueAlertNotifications(ctx, tx, tenantID, alertID, alertType, severity, summary, now)
}
