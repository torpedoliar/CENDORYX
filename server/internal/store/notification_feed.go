package store

import (
	"context"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// NotificationViewer is who is looking at the bell. The capability flags filter the event
// sources in SQL; RLS only separates tenants, so AdminID also scopes every read state.
type NotificationViewer struct {
	AdminID         string
	InstanceAdmin   bool // server events: backups, updates, approval tasks
	EnrollmentIssue bool // refused enrollments
	// InstallationID is the one whose approval tasks the approval panel lists; empty = none.
	InstallationID string
}

// NotificationSubject names the handset of a group that holds exactly one.
type NotificationSubject struct {
	DeviceID string
	Name     string
	Retired  bool
}

// NotificationGroup is one line of the bell: one kind of event at one site.
type NotificationGroup struct {
	Key, Type, Category, Severity string
	Count                         int
	LatestAt                      time.Time
	Unread                        bool
	SiteID, SiteName              *string
	Subject                       *NotificationSubject
	ExpiresAt                     *time.Time // approval tasks only
}

// NotificationFeed is the newest groups; Unread counts all of them, shown or not.
type NotificationFeed struct {
	Unread    int
	Truncated bool
	Groups    []NotificationGroup
}

// NotificationRead marks one group read up to the newest event the viewer was shown.
type NotificationRead struct {
	Key  string
	UpTo time.Time
}

// NotificationStore is the narrow interface behind the notification endpoints.
type NotificationStore interface {
	ListNotifications(ctx context.Context, tenantID string, v NotificationViewer, resolved bool, now time.Time) (NotificationFeed, error)
	MarkNotificationsRead(ctx context.Context, tenantID string, v NotificationViewer, reads []NotificationRead, now time.Time) error
	MarkAllNotificationsRead(ctx context.Context, tenantID string, v NotificationViewer, upTo, now time.Time) error
}

// notificationKinds places each event type in the bell. A type missing here is still shown,
// as category "other".
var notificationKinds = map[string]struct{ category, severity string }{
	"device.wipe_failed":         {"device", "critical"},
	"device.geofence":            {"device", "warning"},
	"device.offline":             {"device", "warning"},
	"device.battery_low":         {"device", "warning"},
	"device.storage_low":         {"device", "warning"},
	"enrollment_rejection":       {"device", "info"},
	"operator.unknown":           {"people", "warning"},
	"shift.not_shared_mode":      {"people", "warning"},
	"license.server_unreachable": {"license", "critical"},
	"license.set_conflict":       {"license", "critical"},
	"license.v2_grace_forfeited": {"license", "critical"},
	"license.package_expiring":   {"license", "warning"},
	"license.package_expired":    {"license", "warning"},
	"license.package_voided":     {"license", "warning"},
	"backup.failed":              {"server", "critical"},
	"update_run":                 {"server", "critical"},
	"remote_task_execution":      {"server", "warning"},
	"update.available":           {"server", "info"},
	"update.overdue_30":          {"server", "warning"},
	"update.overdue_60":          {"server", "critical"},
	"update.security":            {"server", "critical"},
	"update.unsupported":         {"server", "critical"},
	"update.not_started":         {"server", "warning"},
}

// maxNotificationGroups caps one answer; the feed says when there is more.
const maxNotificationGroups = 100

// The event sources of the bell. $1 = instance admin, $2 = enrollment.issue, $3 = now,
// $4 = installation id (approval tasks follow the panel, which lists only its own).
// A refused enrollment has no recovery of its own: like a refused login it counts 24 hours.
const (
	activeEvents = `SELECT a.type, a.device_id, a.raised_at AS at, NULL::timestamptz AS expires_at
	  FROM alert a
	 WHERE a.status IN ('open', 'acknowledged') AND ($1 OR (a.type <> 'backup.failed' AND a.type NOT LIKE 'update.%'))
	UNION ALL
	SELECT 'update_run', NULL, COALESCE(u.finished_at, u.started_at), NULL
	  FROM update_run u
	 WHERE $1 AND u.product = 'cendoryx' AND u.status IN ('failed', 'rolled_back')
	   AND NOT EXISTS (SELECT 1 FROM update_run s
	                    WHERE s.product = u.product AND s.status = 'succeeded' AND s.started_at > u.started_at)
	UNION ALL
	SELECT 'remote_task_execution', NULL, t.created_at, t.expires_at
	  FROM remote_task_execution t
	 WHERE $1 AND t.installation_id = NULLIF($4, '')::uuid
	   AND t.status = 'pending_customer_approval' AND t.expires_at > $3::timestamptz
	UNION ALL
	SELECT 'enrollment_rejection', NULL, r.occurred_at, NULL
	  FROM enrollment_rejection r
	 WHERE $2 AND r.last_seen_at > $3::timestamptz - interval '24 hours'`

	// Finished events of the last 7 days, dated when they ended.
	finishedEvents = `SELECT a.type, a.device_id, a.resolved_at AS at, NULL::timestamptz AS expires_at
	  FROM alert a
	 WHERE a.status = 'resolved' AND a.resolved_at > $3::timestamptz - interval '7 days'
	   AND ($1 OR (a.type <> 'backup.failed' AND a.type NOT LIKE 'update.%'))
	UNION ALL
	SELECT 'update_run', NULL, e.ended, NULL
	  FROM update_run u
	  CROSS JOIN LATERAL (SELECT min(COALESCE(s.finished_at, s.started_at)) AS ended FROM update_run s
	                       WHERE s.product = u.product AND s.status = 'succeeded' AND s.started_at > u.started_at) e
	 WHERE $1 AND u.product = 'cendoryx' AND u.status IN ('failed', 'rolled_back')
	   AND e.ended > $3::timestamptz - interval '7 days'
	UNION ALL
	SELECT 'remote_task_execution', NULL, d.ended, NULL
	  FROM remote_task_execution t
	  CROSS JOIN LATERAL (SELECT CASE
	         WHEN t.approval_mode = 'admin' THEN t.approved_at
	         WHEN t.approval_mode = '' AND t.status IN ('pending_customer_approval', 'expired')
	              AND t.expires_at <= $3::timestamptz THEN t.expires_at
	       END AS ended) d
	 WHERE $1 AND t.installation_id = NULLIF($4, '')::uuid AND d.ended > $3::timestamptz - interval '7 days'
	UNION ALL
	SELECT 'enrollment_rejection', NULL, r.last_seen_at + interval '24 hours', NULL
	  FROM enrollment_rejection r
	 WHERE $2 AND r.last_seen_at <= $3::timestamptz - interval '24 hours'
	   AND r.last_seen_at > $3::timestamptz - interval '8 days'`
)

// notificationGroups collects the events into one row per type and site.
func notificationGroups(events string) string {
	return `WITH ev AS (` + events + `), g AS (
	SELECT ev.type, d.site_id, ev.type || COALESCE(':' || d.site_id::text, '') AS key,
	       COALESCE(NULLIF(count(DISTINCT ev.device_id), 0), count(*))::int AS count,
	       max(ev.at) AS latest_at, min(ev.expires_at) AS expires_at,
	       min(ev.device_id::text) AS one_device
	  FROM ev LEFT JOIN device d ON d.id = ev.device_id
	 GROUP BY ev.type, d.site_id) `
}

func (p *PG) ListNotifications(ctx context.Context, tenantID string, v NotificationViewer, resolved bool, now time.Time) (NotificationFeed, error) {
	events, unread := activeEvents, "r.read_up_to IS NULL OR g.latest_at > r.read_up_to"
	if resolved {
		events, unread = finishedEvents, "false"
	}
	out := NotificationFeed{Groups: []NotificationGroup{}}
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, notificationGroups(events)+`, u AS (
		SELECT g.*, (`+unread+`) AS unread
		  FROM g LEFT JOIN notification_read r ON r.admin_user_id = $5::uuid AND r.group_key = g.key)
		SELECT u.key, u.type, u.count, u.latest_at, u.expires_at, u.unread, s.id::text, s.name,
		       d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text), d.retired_at IS NOT NULL,
		       (count(*) FILTER (WHERE u.unread) OVER ())::int
		  FROM u
		  LEFT JOIN site s ON s.id = u.site_id
		  LEFT JOIN device d ON u.count = 1 AND d.id = u.one_device::uuid
		 ORDER BY u.latest_at DESC, u.key
		 LIMIT $6`, v.InstanceAdmin, v.EnrollmentIssue, now, v.InstallationID, v.AdminID, maxNotificationGroups+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var g NotificationGroup
			var deviceID, deviceName *string
			var retired bool
			if err := rows.Scan(&g.Key, &g.Type, &g.Count, &g.LatestAt, &g.ExpiresAt, &g.Unread, &g.SiteID, &g.SiteName,
				&deviceID, &deviceName, &retired, &out.Unread); err != nil {
				return err
			}
			kind, known := notificationKinds[g.Type]
			if !known {
				kind.category, kind.severity = "other", "warning"
			}
			g.Category, g.Severity = kind.category, kind.severity
			if deviceID != nil {
				g.Subject = &NotificationSubject{DeviceID: *deviceID, Name: *deviceName, Retired: retired}
			}
			out.Groups = append(out.Groups, g)
		}
		return rows.Err()
	})
	if err != nil {
		return NotificationFeed{}, fmt.Errorf("list notifications: %w", err)
	}
	if len(out.Groups) > maxNotificationGroups {
		out.Groups, out.Truncated = out.Groups[:maxNotificationGroups], true
	}
	return out, nil
}

// MarkNotificationsRead records what one admin has seen. Only keys that name a group this
// viewer can see are stored; a time in the future is cut to now and nothing moves back.
func (p *PG) MarkNotificationsRead(ctx context.Context, tenantID string, v NotificationViewer, reads []NotificationRead, now time.Time) error {
	keys, times := make([]string, len(reads)), make([]time.Time, len(reads))
	for i, r := range reads {
		keys[i], times[i] = r.Key, r.UpTo
	}
	return p.markRead(ctx, tenantID, v, now, `SELECT $5::uuid, $6::uuid, g.key, LEAST(i.up_to, $3::timestamptz)
	  FROM g JOIN (SELECT key, max(up_to) AS up_to FROM unnest($7::text[], $8::timestamptz[]) AS x(key, up_to) GROUP BY key) i
	    ON i.key = g.key`, keys, times)
}

// MarkAllNotificationsRead marks every active group up to the time of the data on screen.
func (p *PG) MarkAllNotificationsRead(ctx context.Context, tenantID string, v NotificationViewer, upTo, now time.Time) error {
	return p.markRead(ctx, tenantID, v, now, `SELECT $5::uuid, $6::uuid, g.key, LEAST($7::timestamptz, $3::timestamptz) FROM g`, upTo)
}

func (p *PG) markRead(ctx context.Context, tenantID string, v NotificationViewer, now time.Time, selection string, args ...any) error {
	err := p.withTenantWrite(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, notificationGroups(activeEvents)+
			`INSERT INTO notification_read (tenant_id, admin_user_id, group_key, read_up_to) `+selection+`
			ON CONFLICT (tenant_id, admin_user_id, group_key)
			DO UPDATE SET read_up_to = GREATEST(notification_read.read_up_to, EXCLUDED.read_up_to)`,
			append([]any{v.InstanceAdmin, v.EnrollmentIssue, now, v.InstallationID, ids.Normalize(tenantID), v.AdminID}, args...)...)
		return err
	})
	if err != nil {
		return fmt.Errorf("mark notifications read: %w", err)
	}
	return nil
}
