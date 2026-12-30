package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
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

// UpdateOffer is what the release list says now, seen from the installed version. Available
// is the newest version offered (the installed one when there is nothing newer) and empty
// when the list could not be read.
type UpdateOffer struct {
	Installed, Available  string
	Security, Unsupported bool
}

// System keys in instance_settings: the newest version on offer, and since when this server
// has been behind.
const (
	settingUpdateAvailableVersion = "updates.available_version"
	settingUpdateAvailableSince   = "updates.available_since"
)

// The update reminder, mildest first. The summary ends with the offered version.
var updateLevels = []struct{ kind, severity, summary string }{
	{"update.available", "info", "Update available: "},
	{"update.overdue_30", "warning", "Update overdue by 30 days: "},
	{"update.overdue_60", "critical", "Update overdue by 60 days: "},
	{"update.security", "critical", "Security update available: "},
	{"update.unsupported", "critical", "Installed version no longer supported, update to: "},
}

const resolveUpdateAlerts = `UPDATE alert SET status = 'resolved', resolved_at = $1,
	acknowledged_at = COALESCE(acknowledged_at, $1)
	WHERE status IN ('open', 'acknowledged') AND `

func newerVersion(a, b string) bool {
	c, ok := release.CompareSemver(a, b)
	return ok && c > 0
}

// UpdateAvailability returns the version on offer and when this server first saw that it was
// behind; an empty version means it knows of nothing newer.
func (p *PG) UpdateAvailability(ctx context.Context) (string, time.Time, error) {
	return readUpdateAvailability(ctx, p.pool)
}

func readUpdateAvailability(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (string, time.Time, error) {
	var version, since string
	if err := q.QueryRow(ctx, `SELECT COALESCE(max(value #>> '{}') FILTER (WHERE key = $1), ''),
		       COALESCE(max(value #>> '{}') FILTER (WHERE key = $2), '')
		  FROM instance_settings WHERE key IN ($1, $2)`,
		settingUpdateAvailableVersion, settingUpdateAvailableSince).Scan(&version, &since); err != nil {
		return "", time.Time{}, fmt.Errorf("read update availability: %w", err)
	}
	at, err := time.Parse(time.RFC3339Nano, since)
	if version == "" || err != nil {
		return version, time.Time{}, nil
	}
	return version, at, nil
}

// SyncUpdateReminder keeps at most one update reminder open in every organisation: it raises
// the level the offer calls for, closes the milder one, and closes all of them once the
// offered version is installed. A level is raised once per count and never steps down, so a
// reminder an admin closed by hand does not come back and send the same message again.
func (p *PG) SyncUpdateReminder(ctx context.Context, o UpdateOffer, now time.Time) error {
	if _, ok := release.CompareSemver(o.Installed, o.Installed); !ok {
		return nil // a development build has nothing to compare
	}
	now = now.UTC().Truncate(time.Microsecond) // as the database will return it
	lock, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin update reminder: %w", err)
	}
	defer func() { _ = lock.Rollback(ctx) }()
	// One sweep at a time. A second one leaves instead of waiting on a pool connection.
	var locked bool
	if err := lock.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('cendoryx.update-reminder', 0))`).Scan(&locked); err != nil || !locked {
		return err
	}
	stored, since, err := readUpdateAvailability(ctx, lock)
	if err != nil {
		return err
	}
	target := o.Available
	if target == "" {
		target = stored
	}
	if target == "" {
		target = o.Installed // nothing newer has ever been seen
	}
	// Catching up with what was on offer ends that count; a later version starts a new one.
	if stored != "" && !newerVersion(stored, o.Installed) {
		since = time.Time{}
	}
	behind := newerVersion(target, o.Installed)
	if behind && since.IsZero() {
		since = now
	}

	level := -1
	if behind {
		days := int(now.Sub(since).Hours() / 24)
		switch {
		case o.Unsupported:
			level = 4
		case o.Security:
			level = 3
		case days >= 60:
			level = 2
		case days >= 30:
			level = 1
		default:
			level = 0
		}
	}
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return fmt.Errorf("list tenants for update reminder: %w", err)
	}
	mail, err := p.serverMessageTenant(ctx, tenants)
	if err != nil {
		return fmt.Errorf("update reminder recipient: %w", err)
	}
	for _, tid := range tenants {
		if err := p.withTenantWrite(ctx, tid, func(tx pgx.Tx) error {
			return p.syncTenantUpdateReminder(ctx, tx, tid, mail, o.Installed, target, level, since, now)
		}); err != nil {
			return fmt.Errorf("sync update reminder: %w", err)
		}
	}

	// Stored last: a sweep that failed half way decides the same way next time.
	version, sinceText := "", ""
	if behind {
		version, sinceText = target, since.Format(time.RFC3339Nano)
	}
	if _, err := lock.Exec(ctx, `INSERT INTO instance_settings (key, value, updated_by, updated_at)
		VALUES ($1, to_jsonb($2::text), 'system', $5), ($3, to_jsonb($4::text), 'system', $5)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at
		WHERE instance_settings.value IS DISTINCT FROM EXCLUDED.value`,
		settingUpdateAvailableVersion, version, settingUpdateAvailableSince, sinceText, now); err != nil {
		return fmt.Errorf("store update availability: %w", err)
	}
	return lock.Commit(ctx)
}

// syncTenantUpdateReminder applies one sweep to one organisation; level is -1 when this
// server is not behind.
func (p *PG) syncTenantUpdateReminder(ctx context.Context, tx pgx.Tx, tenantID, mail, installed, target string, level int, since, now time.Time) error {
	// A missed schedule is closed by its own version: it can name an uploaded file that no
	// release list ever offered.
	rows, err := tx.Query(ctx, `SELECT id::text, summary FROM alert WHERE type = 'update.not_started' AND status IN ('open', 'acknowledged')`)
	if err != nil {
		return err
	}
	var caughtUp []string
	var id, summary string
	if _, err := pgx.ForEachRow(rows, []any{&id, &summary}, func() error {
		if _, version, _ := strings.Cut(summary, ": "); !newerVersion(version, installed) {
			caughtUp = append(caughtUp, id)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(caughtUp) > 0 {
		if _, err := tx.Exec(ctx, resolveUpdateAlerts+`id = ANY($2::uuid[])`, now, caughtUp); err != nil {
			return err
		}
	}
	kinds := make([]string, len(updateLevels))
	for i, l := range updateLevels {
		kinds[i] = l.kind
	}
	if level < 0 {
		_, err := tx.Exec(ctx, resolveUpdateAlerts+`type = ANY($2)`, now, kinds)
		return err
	}
	// Left over from a count that ended.
	if _, err := tx.Exec(ctx, resolveUpdateAlerts+`type = ANY($2) AND raised_at < $3`, now, kinds, since); err != nil {
		return err
	}
	var raised bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM alert WHERE type = ANY($1) AND raised_at >= $2)`,
		kinds[level:], since).Scan(&raised); err != nil || raised {
		return err
	}
	if _, err := tx.Exec(ctx, resolveUpdateAlerts+`type = ANY($2)`, now, kinds); err != nil {
		return err
	}
	l := updateLevels[level]
	return p.insertUpdateAlert(ctx, tx, tenantID, mail, l.kind, l.severity, l.summary+target, now)
}

// RaiseUpdateNotStarted tells every organisation that an approved update did not start. Call
// it once, after winning the transition to missed or blocked.
func (p *PG) RaiseUpdateNotStarted(ctx context.Context, version string, now time.Time) error {
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return fmt.Errorf("list tenants for update alert: %w", err)
	}
	mail, err := p.serverMessageTenant(ctx, tenants)
	if err != nil {
		return fmt.Errorf("update alert recipient: %w", err)
	}
	for _, tid := range tenants {
		if err := p.withTenantWrite(ctx, tid, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, resolveUpdateAlerts+`type = 'update.not_started'`, now.UTC()); err != nil {
				return err
			}
			return p.insertUpdateAlert(ctx, tx, tid, mail, "update.not_started", "warning", "Scheduled update did not start: "+version, now)
		}); err != nil {
			return fmt.Errorf("raise update not started: %w", err)
		}
	}
	return nil
}

// serverMessageTenant picks the one organisation whose alert row carries the server's own
// message, the server admin's: one event is one message however many organisations exist.
func (p *PG) serverMessageTenant(ctx context.Context, tenants []string) (string, error) {
	tid, err := p.InstanceAuditTenantID(ctx)
	if errors.Is(err, pgx.ErrNoRows) { // no admin yet
		if len(tenants) == 0 {
			return "", nil
		}
		return tenants[0], nil
	}
	return tid, err
}

// insertUpdateAlert writes one organisation's update alert inside the caller's transaction,
// so closing the old reminder and raising the new one happen together. Every organisation
// gets the row for the server admin's bell; only mail's row is sent out.
func (p *PG) insertUpdateAlert(ctx context.Context, tx pgx.Tx, tenantID, mail, kind, severity, summary string, now time.Time) error {
	var alertID string
	if err := tx.QueryRow(ctx, `INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary, raised_at)
		VALUES (gen_random_uuid(), $1::uuid, NULL, $2, $3, 'open', $4, $5) RETURNING id::text`,
		ids.Normalize(tenantID), kind, severity, summary, now.UTC()).Scan(&alertID); err != nil {
		return fmt.Errorf("insert %s alert: %w", kind, err)
	}
	if tenantID != mail {
		return nil
	}
	return queueServerNotifications(ctx, tx, p.alertDelivery(), tenantID, alertID, kind, severity, summary, now)
}
