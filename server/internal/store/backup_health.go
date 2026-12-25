package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
)

// BackupRun records one scheduled or manual backup attempt in public.backup_run.
type BackupRun struct {
	ID           string     `json:"id"`
	Trigger      string     `json:"trigger"`
	Status       string     `json:"status"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	Destination  string     `json:"destination"`
	FileName     string     `json:"file_name,omitempty"`
	SizeBytes    int64      `json:"size_bytes"`
	SHA256       string     `json:"sha256,omitempty"`
	ErrorMessage string     `json:"error_message,omitempty"`
	TriggeredBy  string     `json:"triggered_by,omitempty"`
}

// NotificationHealth summarizes the alert notification outbox across the installation.
type NotificationHealth struct {
	Queued  int `json:"queued"`
	Sending int `json:"sending"`
	Failed  int `json:"failed"`
	Sent24h int `json:"sent_24h"`
}

// DeviceHealthSummary summarizes enrolled active devices across the installation.
type DeviceHealthSummary struct {
	Total     int `json:"total"`
	Online    int `json:"online"`
	Offline   int `json:"offline"`
	NeverSeen int `json:"never_seen"`
}

// AgentVersionCount counts active devices reporting one agent version string and code.
type AgentVersionCount struct {
	Version     string `json:"version"`
	VersionCode *int64 `json:"version_code,omitempty"`
	Count       int    `json:"count"`
}

// InstanceHealthMetrics holds database-backed facts for the Health page (pilot plan Task 9).
type InstanceHealthMetrics struct {
	DatabaseOK        bool                `json:"database_ok"`
	DatabaseLatencyMS int64               `json:"database_latency_ms"`
	Notifications     NotificationHealth  `json:"notifications"`
	Devices           DeviceHealthSummary `json:"devices"`
	AgentVersions     []AgentVersionCount `json:"agent_versions"`
	LastBackup        *BackupRun          `json:"last_backup,omitempty"`
}

// InsertBackupRun inserts a new backup_run row (typically status="running") and returns it.
func (p *PG) InsertBackupRun(ctx context.Context, run BackupRun) (BackupRun, error) {
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	err := p.pool.QueryRow(ctx, `INSERT INTO public.backup_run
		(trigger, status, started_at, destination, file_name, size_bytes, sha256, error_message, triggered_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id::text, started_at`,
		run.Trigger, run.Status, run.StartedAt.UTC(), run.Destination,
		run.FileName, run.SizeBytes, run.SHA256, run.ErrorMessage, run.TriggeredBy,
	).Scan(&run.ID, &run.StartedAt)
	if err != nil {
		return BackupRun{}, fmt.Errorf("insert backup run: %w", err)
	}
	return run, nil
}

// FinishBackupRun updates a backup_run row when the backup completes or fails.
func (p *PG) FinishBackupRun(ctx context.Context, id, status, fileName string, sizeBytes int64, sha256, errMsg string, finishedAt time.Time) error {
	if !ids.IsUUID(id) {
		return errors.New("backup run id must be a UUID")
	}
	if finishedAt.IsZero() {
		finishedAt = time.Now().UTC()
	}
	if _, err := p.pool.Exec(ctx, `UPDATE public.backup_run
		SET status = $2, finished_at = $3, file_name = $4, size_bytes = $5, sha256 = $6, error_message = $7
		WHERE id = $1::uuid`,
		ids.Normalize(id), status, finishedAt.UTC(), fileName, sizeBytes, sha256, errMsg,
	); err != nil {
		return fmt.Errorf("finish backup run: %w", err)
	}
	return nil
}

// ListBackupRuns returns the newest limit backup runs (default 30, max 200).
func (p *PG) ListBackupRuns(ctx context.Context, limit int) ([]BackupRun, error) {
	if limit < 1 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT id::text, trigger, status, started_at, finished_at,
		destination, file_name, size_bytes, sha256, error_message, triggered_by
		FROM public.backup_run
		ORDER BY started_at DESC, id DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list backup runs: %w", err)
	}
	defer rows.Close()
	out := make([]BackupRun, 0, limit)
	for rows.Next() {
		var r BackupRun
		if err := rows.Scan(&r.ID, &r.Trigger, &r.Status, &r.StartedAt, &r.FinishedAt,
			&r.Destination, &r.FileName, &r.SizeBytes, &r.SHA256, &r.ErrorMessage, &r.TriggeredBy); err != nil {
			return nil, fmt.Errorf("scan backup run: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate backup runs: %w", err)
	}
	return out, nil
}

// RaiseBackupFailedAlert records a critical backup.failed alert and queues notifications
// across active tenants so Email/Telegram transports deliver the failure warning.
func (p *PG) RaiseBackupFailedAlert(ctx context.Context, summary string, now time.Time) error {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		summary = "Backup failed"
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return p.raiseInstanceAlert(ctx, "backup.failed", "critical", summary, now)
}

func (p *PG) RaiseLicenseOfflineAlert(ctx context.Context, now time.Time) error {
	return p.raiseInstanceAlert(ctx, "license.server_unreachable", "critical", "License expires within 30 days or has expired, and the license server is unreachable.", now)
}

func (p *PG) raiseInstanceAlert(ctx context.Context, kind, severity, summary string, now time.Time) error {
	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return fmt.Errorf("list tenants for instance alert: %w", err)
	}
	for _, tid := range tenants {
		if err := p.withTenantWrite(ctx, tid, func(tx pgx.Tx) error {
			var alertID string
			if err := tx.QueryRow(ctx, `INSERT INTO alert (id, tenant_id, device_id, type, severity, status, summary, raised_at)
				VALUES (gen_random_uuid(), $1::uuid, NULL, $2, $3, 'open', $4, $5)
				RETURNING id::text`,
				ids.Normalize(tid), kind, severity, summary, now.UTC(),
			).Scan(&alertID); err != nil {
				return fmt.Errorf("insert backup.failed alert: %w", err)
			}
			return p.enqueueAlertNotifications(ctx, tx, tid, alertID, kind, severity, summary, now)
		}); err != nil {
			return err
		}
	}
	return nil
}

// InstanceHealthMetrics collects DB connectivity, notification queue, device online/offline
// breakdown, agent version distribution, and the latest backup run.
func (p *PG) InstanceHealthMetrics(ctx context.Context, now time.Time) (InstanceHealthMetrics, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	out := InstanceHealthMetrics{AgentVersions: []AgentVersionCount{}}
	start := time.Now()
	if err := p.pool.Ping(ctx); err != nil {
		return out, fmt.Errorf("ping database: %w", err)
	}
	out.DatabaseOK = true
	out.DatabaseLatencyMS = time.Since(start).Milliseconds()

	if runs, err := p.ListBackupRuns(ctx, 1); err == nil && len(runs) > 0 {
		out.LastBackup = &runs[0]
	}

	tenants, err := p.ExpiryTenants(ctx)
	if err != nil {
		return out, fmt.Errorf("list tenants for health: %w", err)
	}
	type verKey struct {
		version string
		hasCode bool
		code    int64
	}
	versionCounts := make(map[verKey]int)
	since24h := now.Add(-24 * time.Hour)

	for _, tid := range tenants {
		if err := p.withTenant(ctx, tid, func(tx pgx.Tx) error {
			var q, s, f, sent int
			if err := tx.QueryRow(ctx, `SELECT
				count(*) FILTER (WHERE status = 'queued'),
				count(*) FILTER (WHERE status = 'sending'),
				count(*) FILTER (WHERE status = 'failed'),
				count(*) FILTER (WHERE status = 'sent' AND sent_at >= $1)
				FROM alert_notification`, since24h.UTC()).Scan(&q, &s, &f, &sent); err != nil {
				return fmt.Errorf("query notification health: %w", err)
			}
			out.Notifications.Queued += q
			out.Notifications.Sending += s
			out.Notifications.Failed += f
			out.Notifications.Sent24h += sent

			threshold, err := tenantOfflineThreshold(ctx, tx, tid)
			if err != nil {
				return err
			}
			cutoff := now.Add(-threshold).UTC()
			windowsCutoff := now.Add(-max(threshold, windowsOfflineFloor)).UTC()
			var tot, on, off, never int
			if err := tx.QueryRow(ctx, `SELECT
				count(*),
				count(*) FILTER (WHERE last_seen_at >= CASE WHEN platform = 'windows' THEN $2::timestamptz ELSE $1::timestamptz END),
				count(*) FILTER (WHERE last_seen_at < CASE WHEN platform = 'windows' THEN $2::timestamptz ELSE $1::timestamptz END),
				count(*) FILTER (WHERE last_seen_at IS NULL)
				FROM device WHERE retired_at IS NULL`, cutoff, windowsCutoff).Scan(&tot, &on, &off, &never); err != nil {
				return fmt.Errorf("query device health: %w", err)
			}
			out.Devices.Total += tot
			out.Devices.Online += on
			out.Devices.Offline += off
			out.Devices.NeverSeen += never

			rows, err := tx.Query(ctx, `SELECT COALESCE(NULLIF(btrim(agent_version), ''), 'unknown'), agent_version_code, count(*)
				FROM device WHERE retired_at IS NULL
				GROUP BY 1, 2`)
			if err != nil {
				return fmt.Errorf("query agent version counts: %w", err)
			}
			defer rows.Close()
			for rows.Next() {
				var ver string
				var code *int64
				var cnt int
				if err := rows.Scan(&ver, &code, &cnt); err != nil {
					return fmt.Errorf("scan agent version count: %w", err)
				}
				k := verKey{version: ver}
				if code != nil {
					k.hasCode = true
					k.code = *code
				}
				versionCounts[k] += cnt
			}
			return rows.Err()
		}); err != nil {
			return out, err
		}
	}

	for k, cnt := range versionCounts {
		item := AgentVersionCount{Version: k.version, Count: cnt}
		if k.hasCode {
			c := k.code
			item.VersionCode = &c
		}
		out.AgentVersions = append(out.AgentVersions, item)
	}
	sort.Slice(out.AgentVersions, func(i, j int) bool {
		if out.AgentVersions[i].Count != out.AgentVersions[j].Count {
			return out.AgentVersions[i].Count > out.AgentVersions[j].Count
		}
		return out.AgentVersions[i].Version < out.AgentVersions[j].Version
	})
	return out, nil
}
