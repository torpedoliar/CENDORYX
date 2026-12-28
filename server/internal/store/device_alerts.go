package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/jackc/pgx/v5"
)

// DeriveConditionAlerts turns device state into attention conditions (roadmap Fase 1,
// ADR 0010): a device unseen for over the offline threshold, a low battery that is not
// on charge, and low free storage. Each condition is deduplicated by its OPEN or
// acknowledged alert — an ongoing condition needs one alert, not a per-sweep drumbeat;
// the condition clearing resolves the alert, acknowledged or not, and so reopens the tap
// if it returns. The same sweep closes the other alerts whose cause has ended. A
// freshly raised alert also enqueues the configured Email/Telegram notifications in the
// same transaction, exactly like the custody pipeline.
const (
	DeviceOfflineThreshold = time.Hour
	LowBatteryPercent      = 15
	LowStorageFreeBytes    = int64(1) << 30 // 1 GiB
	refusedLoginAlertAge   = 24 * time.Hour
)

func (p *PG) DeriveConditionAlerts(ctx context.Context, tenantID string, now time.Time) (int, error) {
	if !ids.IsUUID(tenantID) {
		return 0, ErrInvalidTenant
	}
	raised := 0
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		// The offline window is per tenant when configured (T13), else the deployment default.
		threshold, err := tenantOfflineThreshold(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		threshold = max(threshold, onlineWindow)
		// A device whose last heartbeat is older than the threshold is offline. A device
		// that has never sent a heartbeat is not offline — it was never online.
		rows, err := tx.Query(ctx, `SELECT d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text),
			       d.last_seen_at,
			       floor(extract(epoch FROM ($2 - d.last_seen_at)) / 60)::int,
			       COALESCE(s.time_zone, '')
			  FROM device d
			  LEFT JOIN site s ON s.id = d.site_id
			 WHERE d.retired_at IS NULL AND d.last_seen_at IS NOT NULL
			   AND d.last_seen_at < $1
			   AND NOT EXISTS (SELECT 1 FROM alert a
			                    WHERE a.device_id = d.id AND a.type = 'device.offline'
			                      AND a.status IN ('open', 'acknowledged'))`,
			now.Add(-threshold), now)
		if err != nil {
			return fmt.Errorf("query offline devices: %w", err)
		}
		type offlineRow struct {
			id, name string
			lastSeen time.Time
			minutes  int
			zone     string
		}
		var offline []offlineRow
		for rows.Next() {
			var r offlineRow
			if err := rows.Scan(&r.id, &r.name, &r.lastSeen, &r.minutes, &r.zone); err != nil {
				rows.Close()
				return fmt.Errorf("scan offline device: %w", err)
			}
			offline = append(offline, r)
		}
		rows.Close()
		fallback := noticeZone(ctx, tx)
		for _, r := range offline {
			loc := siteZone(r.zone)
			if loc == nil {
				loc = fallback
			}
			summary := fmt.Sprintf("%s offline since %s (%dm without a heartbeat, threshold %dm)",
				r.name, r.lastSeen.In(loc).Format("2006-01-02 15:04 MST"), r.minutes, int(threshold.Minutes()))
			if err := p.raiseConditionAlert(ctx, tx, tenantID, r.id, "device.offline", "warning", summary, now); err != nil {
				return err
			}
			raised++
		}

		// A battery at or below the threshold is attention only when the device is not on
		// charge (charging IS NOT TRUE keeps not-reported devices silent rather than noisy).
		rows, err = tx.Query(ctx, `SELECT d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text), d.battery_percent
			  FROM device d
			 WHERE d.retired_at IS NULL AND d.battery_percent IS NOT NULL AND d.battery_percent <= $1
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
			 WHERE d.retired_at IS NULL AND d.storage_free_bytes IS NOT NULL AND d.storage_free_bytes < $1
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
			 WHERE a.device_id = d.id AND a.status IN ('open', 'acknowledged')
			   AND ((a.type = 'device.offline' AND d.last_seen_at >= $2)
			     OR (a.type = 'device.battery_low' AND (d.battery_percent IS NULL OR d.battery_percent > $3 OR d.charging IS TRUE))
			     OR (a.type = 'device.storage_low' AND (d.storage_free_bytes IS NULL OR d.storage_free_bytes >= $4)))`,
			now, now.Add(-threshold), LowBatteryPercent, LowStorageFreeBytes); err != nil {
			return fmt.Errorf("resolve cleared condition alerts: %w", err)
		}
		return resolveEndedAlerts(ctx, tx, now)
	})
	if err != nil {
		return raised, err
	}
	return raised, nil
}

// resolveEndedAlerts closes the alerts that do not follow device state: a refused login a
// day later, a failed backup after a successful one, an unreachable License Server after a
// later answer, and a license set alert after a newer set is installed. A package alert
// stays when that newer set still has the package expired or inside the reminder window.
// The comparisons are strict: a set's own alerts may carry its install instant.
func resolveEndedAlerts(ctx context.Context, tx pgx.Tx, now time.Time) error {
	due, err := duePackageRefs(ctx, tx, now)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE alert a SET status = 'resolved', resolved_at = $1,
		       acknowledged_at = COALESCE(a.acknowledged_at, $1)
		 WHERE a.status IN ('open', 'acknowledged')
		   AND ((a.type IN ('operator.unknown', 'shift.not_shared_mode') AND a.raised_at <= $2)
		     OR (a.type = 'backup.failed' AND EXISTS (SELECT 1 FROM backup_run b
		           WHERE b.status = 'succeeded' AND b.finished_at > a.raised_at))
		     OR (a.type = 'license.server_unreachable' AND EXISTS (SELECT 1 FROM instance_settings s
		           WHERE s.key = 'license.connection' AND s.value->>'unreachable' = 'false'
		             AND (s.value->>'last_check_in')::timestamptz > a.raised_at))
		     OR (a.type IN ('license.package_expiring', 'license.package_expired', 'license.package_voided',
		                    'license.v2_grace_forfeited', 'license.set_conflict')
		         AND EXISTS (SELECT 1 FROM license_set l WHERE l.installed_at > a.raised_at)
		         AND NOT EXISTS (SELECT 1 FROM unnest($3::text[]) ref WHERE strpos(a.summary, ref) > 0)))`,
		now, now.Add(-refusedLoginAlertAge), due); err != nil {
		return fmt.Errorf("resolve ended alerts: %w", err)
	}
	return nil
}

// duePackageRefs names the installed packages that are expired or inside the reminder window.
func duePackageRefs(ctx context.Context, tx pgx.Tx, now time.Time) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT package_id::text FROM license_package WHERE expires_at <= $1`,
		now.AddDate(0, 0, license.ExpiryReminderDays[0]))
	if err != nil {
		return nil, fmt.Errorf("query due license packages: %w", err)
	}
	refs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("scan due license packages: %w", err)
	}
	for i, id := range refs {
		refs[i] = license.ShortPackageRef(id)
	}
	return refs, nil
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

// checkGeofence evaluates one location event against the device site's circular fence
// (roadmap T10): outside raises one deduplicated device.geofence alert, coming back
// inside resolves it. A site without coordinates has no fence — nothing is raised, and
// the location events remain plain history. Haversine over the stored event payload.
func (p *PG) checkGeofence(ctx context.Context, tx pgx.Tx, tenantID, deviceID string, payload []byte) error {
	var lat, lng float64
	if err := json.Unmarshal(payload, &struct {
		Lat *float64 `json:"lat"`
		Lng *float64 `json:"lng"`
	}{Lat: &lat, Lng: &lng}); err != nil {
		return nil // the whitelist already validated the shape; nothing to check
	}
	var slat, slng *float64
	var radius *int
	if err := tx.QueryRow(ctx, `SELECT s.latitude, s.longitude, s.radius_m
		  FROM site s JOIN device d ON d.site_id = s.id
		 WHERE d.id = $1::uuid AND s.tenant_id = $2::uuid`,
		ids.Normalize(deviceID), ids.Normalize(tenantID)).Scan(&slat, &slng, &radius); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return fmt.Errorf("read site fence: %w", err)
	}
	if slat == nil || slng == nil || radius == nil {
		return nil // no fence on this site
	}
	var open bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert
		    WHERE device_id = $1::uuid AND type = 'device.geofence' AND status IN ('open','acknowledged'))`,
		ids.Normalize(deviceID)).Scan(&open); err != nil {
		return fmt.Errorf("check open geofence alert: %w", err)
	}
	outside := haversineMeters(lat, lng, *slat, *slng) > float64(*radius)
	switch {
	case outside && !open:
		var name string
		_ = tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(serial_number,''), id::text) FROM device WHERE id = $1::uuid`,
			ids.Normalize(deviceID)).Scan(&name)
		if err := p.raiseConditionAlert(ctx, tx, tenantID, deviceID, "device.geofence", "warning",
			fmt.Sprintf("%s left the site geofence (%.0f m from centre)", name, haversineMeters(lat, lng, *slat, *slng)), time.Now().UTC()); err != nil {
			return err
		}
	case !outside && open:
		if _, err := tx.Exec(ctx, `UPDATE alert SET status = 'resolved', resolved_at = $1,
			       acknowledged_at = COALESCE(acknowledged_at, $1)
			  WHERE device_id = $2::uuid AND type = 'device.geofence' AND status IN ('open','acknowledged')`,
			time.Now().UTC(), ids.Normalize(deviceID)); err != nil {
			return fmt.Errorf("resolve geofence alert: %w", err)
		}
	}
	return nil
}

// haversineMeters is the great-circle distance in meters between two WGS-84 points.
func haversineMeters(lat1, lng1, lat2, lng2 float64) float64 {
	const r = 6371000.0
	rad := math.Pi / 180
	dLat := (lat2 - lat1) * rad
	dLng := (lng2 - lng1) * rad
	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1*rad)*math.Cos(lat2*rad)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * r * math.Asin(math.Sqrt(a))
}
