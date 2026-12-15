package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
)

// UpdateRun records one update or rollback execution in public.update_run (Task 16).
type UpdateRun struct {
	ID             string     `json:"id"`
	Product        string     `json:"product"`
	FromVersion    string     `json:"from_version"`
	ToVersion      string     `json:"to_version"`
	Trigger        string     `json:"trigger"`
	Status         string     `json:"status"`
	BackupPath     string     `json:"backup_path,omitempty"`
	RollbackReason string     `json:"rollback_reason,omitempty"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	TriggeredBy    string     `json:"triggered_by,omitempty"`
	UpdaterRunID   string     `json:"updater_run_id,omitempty"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	NotifiedAt     *time.Time `json:"notified_at,omitempty"`
	// MigrationsApplied and DBRestored are the updater's own evidence that the schema moved
	// (or was rolled back): an upgrade task left mid-flight is never auto-downgraded after them.
	MigrationsApplied bool `json:"migrations_applied,omitempty"`
	DBRestored        bool `json:"db_restored,omitempty"`
}

// InsertUpdateRun inserts a new update_run row and returns it with generated id.
func (p *PG) InsertUpdateRun(ctx context.Context, run UpdateRun) (UpdateRun, error) {
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}
	if run.Status == "" {
		run.Status = "running"
	}
	if run.Product == "" {
		run.Product = "cendoryx"
	}
	err := p.pool.QueryRow(ctx, `INSERT INTO public.update_run
		(product, from_version, to_version, trigger, status, backup_path, rollback_reason, error_message, triggered_by, updater_run_id, started_at, finished_at, notified_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id::text, started_at`,
		run.Product, run.FromVersion, run.ToVersion, run.Trigger, run.Status,
		run.BackupPath, run.RollbackReason, run.ErrorMessage, run.TriggeredBy, run.UpdaterRunID,
		run.StartedAt.UTC(), run.FinishedAt, run.NotifiedAt,
	).Scan(&run.ID, &run.StartedAt)
	if err != nil {
		return UpdateRun{}, fmt.Errorf("insert update run: %w", err)
	}
	return run, nil
}

// FinishUpdateRun updates a running update_run row once completed, rolled back, or failed.
// migrationsApplied and dbRestored carry the updater's own evidence; both are sticky, so a
// later reconciliation can never clear what an earlier one recorded.
func (p *PG) FinishUpdateRun(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time) error {
	return p.FinishUpdateRunWithEvidence(ctx, id, status, toVersion, backupPath, rollbackReason, errMsg, finishedAt, false, false)
}

// FinishUpdateRunWithEvidence finishes a run and records whether migrations ran or the
// database was restored during the attempt.
func (p *PG) FinishUpdateRunWithEvidence(ctx context.Context, id, status, toVersion, backupPath, rollbackReason, errMsg string, finishedAt time.Time, migrationsApplied, dbRestored bool) error {
	if !ids.IsUUID(id) {
		return errors.New("update run id must be a UUID")
	}
	if finishedAt.IsZero() {
		finishedAt = time.Now().UTC()
	}
	if _, err := p.pool.Exec(ctx, `UPDATE public.update_run
		SET status = $2, to_version = COALESCE(NULLIF($3, ''), to_version),
			backup_path = COALESCE(NULLIF($4, ''), backup_path),
			rollback_reason = $5, error_message = $6, finished_at = $7,
			migrations_applied = migrations_applied OR $8,
			db_restored = db_restored OR $9
		WHERE id = $1::uuid`,
		ids.Normalize(id), status, toVersion, backupPath, rollbackReason, errMsg, finishedAt.UTC(),
		migrationsApplied, dbRestored,
	); err != nil {
		return fmt.Errorf("finish update run: %w", err)
	}
	return nil
}

// SetUpdaterRunID records the updater daemon's run ID (and target version if known) on an update_run row.
func (p *PG) SetUpdaterRunID(ctx context.Context, id, updaterRunID, toVersion string) error {
	if !ids.IsUUID(id) {
		return errors.New("update run id must be a UUID")
	}
	if _, err := p.pool.Exec(ctx, `UPDATE public.update_run
		SET updater_run_id = COALESCE(NULLIF($2, ''), updater_run_id),
			to_version = COALESCE(NULLIF($3, ''), to_version)
		WHERE id = $1::uuid`,
		ids.Normalize(id), updaterRunID, toVersion,
	); err != nil {
		return fmt.Errorf("set updater run id: %w", err)
	}
	return nil
}

// MarkUpdateRunNotified records when terminal notifications/audit for an update_run completed.
func (p *PG) MarkUpdateRunNotified(ctx context.Context, id string, notifiedAt time.Time) error {
	if !ids.IsUUID(id) {
		return errors.New("update run id must be a UUID")
	}
	if notifiedAt.IsZero() {
		notifiedAt = time.Now().UTC()
	}
	if _, err := p.pool.Exec(ctx, `UPDATE public.update_run
		SET notified_at = COALESCE(notified_at, $2)
		WHERE id = $1::uuid`,
		ids.Normalize(id), notifiedAt.UTC(),
	); err != nil {
		return fmt.Errorf("mark update run notified: %w", err)
	}
	return nil
}

// InstanceAuditTenantID returns the primary tenant UUID for installation-wide system audits.
func (p *PG) InstanceAuditTenantID(ctx context.Context) (string, error) {
	var tid string
	if err := p.pool.QueryRow(ctx, `SELECT tenant_id::text FROM public.admin_user ORDER BY instance_admin DESC, active DESC, created_at ASC, id ASC LIMIT 1`).Scan(&tid); err != nil {
		return "", err
	}
	return tid, nil
}

// ListUpdateRuns returns the newest update runs (default 30, max 200).
func (p *PG) ListUpdateRuns(ctx context.Context, limit int) ([]UpdateRun, error) {
	if limit < 1 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}
	rows, err := p.pool.Query(ctx, `SELECT id::text, product, from_version, to_version, trigger, status,
		backup_path, rollback_reason, error_message, triggered_by, updater_run_id, started_at, finished_at, notified_at,
		migrations_applied, db_restored
		FROM public.update_run
		ORDER BY started_at DESC, id DESC
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("list update runs: %w", err)
	}
	defer rows.Close()
	out := make([]UpdateRun, 0, limit)
	for rows.Next() {
		var r UpdateRun
		if err := rows.Scan(&r.ID, &r.Product, &r.FromVersion, &r.ToVersion, &r.Trigger, &r.Status,
			&r.BackupPath, &r.RollbackReason, &r.ErrorMessage, &r.TriggeredBy, &r.UpdaterRunID, &r.StartedAt, &r.FinishedAt, &r.NotifiedAt,
			&r.MigrationsApplied, &r.DBRestored); err != nil {
			return nil, fmt.Errorf("scan update run: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list update runs: %w", err)
	}
	return out, nil
}
