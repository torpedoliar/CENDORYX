package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	// ErrRemoteTaskNotFound hides absence (task ids are not secrets but the row is the record).
	ErrRemoteTaskNotFound = errors.New("remote task execution not found")
	// ErrRemoteTaskConflict means the row is no longer in the expected status (compare-and-swap).
	ErrRemoteTaskConflict = errors.New("remote task execution is no longer in the expected status")
)

// RemoteTaskExecution is one row of public.remote_task_execution (migration 0062): the
// durable record of a task received from the central console, written before any execution.
type RemoteTaskExecution struct {
	TaskID         string
	InstallationID string
	ActionType     string
	Params         json.RawMessage
	Status         string
	ApprovalMode   string
	ApprovedBy     string
	ApprovedAt     *time.Time
	ExpiresAt      time.Time
	WindowStart    *time.Time
	WindowEnd      *time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
	UpdaterRunID   string
	ResultSummary  string
	ResultMeta     json.RawMessage
	ErrorMessage   string
	ReportError    string
	ReportAttempts int
	ReportedAt     *time.Time
	// BackupRef is the basename of the pre-upgrade backup when the outcome needs manual
	// recovery; the dump itself stays in the updater's data directory.
	BackupRef string
	CreatedAt time.Time
	UpdatedAt time.Time
}

const remoteTaskExecColumns = `task_id::text, installation_id::text, action_type, params_json, status,
	approval_mode, approved_by, approved_at, expires_at, window_start, window_end, started_at,
	finished_at, updater_run_id, result_summary, result_meta, error_message,
	report_error, report_attempts, reported_to_central_at, backup_ref, created_at, updated_at`

func scanRemoteTaskExecution(sc interface{ Scan(dest ...any) error }) (RemoteTaskExecution, error) {
	var r RemoteTaskExecution
	err := sc.Scan(&r.TaskID, &r.InstallationID, &r.ActionType, &r.Params, &r.Status,
		&r.ApprovalMode, &r.ApprovedBy, &r.ApprovedAt, &r.ExpiresAt, &r.WindowStart, &r.WindowEnd,
		&r.StartedAt, &r.FinishedAt, &r.UpdaterRunID, &r.ResultSummary, &r.ResultMeta,
		&r.ErrorMessage, &r.ReportError, &r.ReportAttempts, &r.ReportedAt, &r.BackupRef, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

// UpsertRemoteTaskExecution inserts a polled task once. When the row already exists it is
// returned unchanged (created=false): a replayed poll never resets stored progress.
func (p *PG) UpsertRemoteTaskExecution(ctx context.Context, t RemoteTaskExecution, now time.Time) (RemoteTaskExecution, bool, error) {
	if t.Status == "" {
		t.Status = "pending_delivery"
	}
	if len(t.Params) == 0 {
		t.Params = json.RawMessage(`{}`)
	}
	if len(t.ResultMeta) == 0 {
		t.ResultMeta = json.RawMessage(`{}`)
	}
	row := p.pool.QueryRow(ctx, `INSERT INTO public.remote_task_execution
		(task_id, installation_id, action_type, params_json, status, expires_at, window_start, window_end, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::jsonb, $5, $6, $7, $8, $9, $9)
		ON CONFLICT (task_id) DO NOTHING
		RETURNING `+remoteTaskExecColumns,
		t.TaskID, t.InstallationID, t.ActionType, string(t.Params), t.Status, t.ExpiresAt, t.WindowStart, t.WindowEnd, now)
	stored, err := scanRemoteTaskExecution(row)
	if err == nil {
		return stored, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return RemoteTaskExecution{}, false, fmt.Errorf("insert remote task execution: %w", err)
	}
	existing, err := p.GetRemoteTaskExecution(ctx, t.TaskID)
	return existing, false, err
}

// GetRemoteTaskExecution reads one row.
func (p *PG) GetRemoteTaskExecution(ctx context.Context, taskID string) (RemoteTaskExecution, error) {
	row := p.pool.QueryRow(ctx, `SELECT `+remoteTaskExecColumns+` FROM public.remote_task_execution WHERE task_id = $1::uuid`, taskID)
	r, err := scanRemoteTaskExecution(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return RemoteTaskExecution{}, ErrRemoteTaskNotFound
	}
	return r, err
}

// TransitionRemoteTaskExecution compare-and-swaps status: it updates only while the row is
// still in 'from', so two callers cannot both move a task forward. mutate may set extra fields.
func (p *PG) TransitionRemoteTaskExecution(ctx context.Context, taskID, from, to string, mutate func(*RemoteTaskExecution), now time.Time) (RemoteTaskExecution, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return RemoteTaskExecution{}, err
	}
	defer tx.Rollback(ctx)
	var cur RemoteTaskExecution
	cur, err = scanRemoteTaskExecution(tx.QueryRow(ctx, `SELECT `+remoteTaskExecColumns+`
		FROM public.remote_task_execution WHERE task_id = $1::uuid FOR UPDATE`, taskID))
	if errors.Is(err, pgx.ErrNoRows) {
		return RemoteTaskExecution{}, ErrRemoteTaskNotFound
	}
	if err != nil {
		return RemoteTaskExecution{}, err
	}
	if cur.Status != from {
		return RemoteTaskExecution{}, ErrRemoteTaskConflict
	}
	cur.Status = to
	cur.UpdatedAt = now
	if mutate != nil {
		mutate(&cur)
	}
	if _, err := tx.Exec(ctx, `UPDATE public.remote_task_execution SET
			status = $2, approval_mode = $3, approved_by = $4, approved_at = $5,
			started_at = $6, finished_at = $7, updater_run_id = $8,
			result_summary = $9, result_meta = $10::jsonb, error_message = $11,
			report_error = $12, report_attempts = $13,
			reported_to_central_at = $14, backup_ref = $16, updated_at = $15
		WHERE task_id = $1::uuid`,
		taskID, cur.Status, cur.ApprovalMode, cur.ApprovedBy, cur.ApprovedAt,
		cur.StartedAt, cur.FinishedAt, cur.UpdaterRunID,
		cur.ResultSummary, string(cur.ResultMeta), cur.ErrorMessage,
		cur.ReportError, cur.ReportAttempts, cur.ReportedAt, now, cur.BackupRef); err != nil {
		return RemoteTaskExecution{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RemoteTaskExecution{}, err
	}
	return cur, nil
}

// MarkExecutingRemoteTasksOnStartup resolves rows a crash left in 'executing'. They become
// manual_check_required and are never re-run automatically; the count is returned.
func (p *PG) MarkExecutingRemoteTasksOnStartup(ctx context.Context, now time.Time) (int64, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE public.remote_task_execution
		SET status = 'manual_check_required', updated_at = $1,
			error_message = CASE WHEN error_message = '' THEN 'interrupted by restart; verify manually' ELSE error_message END
		WHERE status = 'executing'`, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// RecordRemoteTaskReportFailure keeps the last delivery failure and the attempt count on the
// row, so a broken report is visible and bounded without stopping other tasks.
func (p *PG) RecordRemoteTaskReportFailure(ctx context.Context, taskID, message string, attempts int, now time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE public.remote_task_execution
		SET report_error = $2, report_attempts = $3, updated_at = $4
		WHERE task_id = $1::uuid`, taskID, message, attempts, now)
	return err
}

// MarkRemoteTaskExecutionReported stamps the row once Central accepted the outcome.
func (p *PG) MarkRemoteTaskExecutionReported(ctx context.Context, taskID string, now time.Time) error {
	_, err := p.pool.Exec(ctx, `UPDATE public.remote_task_execution SET reported_to_central_at = $2, updated_at = $2
		WHERE task_id = $1::uuid`, taskID, now)
	return err
}

// ListRemoteTaskExecutions returns an installation's stored queue, newest first.
func (p *PG) ListRemoteTaskExecutions(ctx context.Context, instID string, limit int) ([]RemoteTaskExecution, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `SELECT `+remoteTaskExecColumns+`
		FROM public.remote_task_execution WHERE installation_id = $1::uuid
		ORDER BY updated_at DESC, task_id LIMIT $2`, instID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteTaskExecution{}
	for rows.Next() {
		r, err := scanRemoteTaskExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListExecutingRemoteTasks returns the installation's rows still 'executing', oldest first,
// so startup reconciliation can resolve each from the local update history exactly once.
func (p *PG) ListExecutingRemoteTasks(ctx context.Context, instID string) ([]RemoteTaskExecution, error) {
	rows, err := p.pool.Query(ctx, `SELECT `+remoteTaskExecColumns+`
		FROM public.remote_task_execution
		WHERE installation_id = $1::uuid AND status = 'executing'
		ORDER BY updated_at ASC, task_id
		LIMIT 50`, instID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteTaskExecution{}
	for rows.Next() {
		r, err := scanRemoteTaskExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListUnreportedTerminalRemoteTasks returns terminal tasks whose outcome never reached
// Central, so a runner can retry the report instead of leaving Central blind.
func (p *PG) ListUnreportedTerminalRemoteTasks(ctx context.Context, instID string, limit int) ([]RemoteTaskExecution, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `SELECT `+remoteTaskExecColumns+`
		FROM public.remote_task_execution
		WHERE installation_id = $1::uuid AND reported_to_central_at IS NULL
			AND status IN ('succeeded', 'failed', 'rejected', 'expired', 'cancelled',
				'manual_check_required', 'manual_recovery_required')
		ORDER BY updated_at ASC, task_id
		LIMIT $2`, instID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteTaskExecution{}
	for rows.Next() {
		r, err := scanRemoteTaskExecution(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
