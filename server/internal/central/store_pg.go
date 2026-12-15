package central

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// PGStore adapts *store.PG to the runner's Store interface. It is persistence only: no
// executor is wired here, so the runtime role can never run a remote action through the API.
type PGStore struct {
	DB *store.PG
}

func (p PGStore) toStore(t Task) store.RemoteTaskExecution {
	params := t.Params
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	meta := t.ResultMeta
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return store.RemoteTaskExecution{
		TaskID: t.TaskID, InstallationID: t.InstallationID, ActionType: t.ActionType,
		Params: params, Status: t.Status, ApprovalMode: t.ApprovalMode, ApprovedBy: t.ApprovedBy,
		ApprovedAt: t.ApprovedAt, ExpiresAt: t.ExpiresAt, WindowStart: t.WindowStart, WindowEnd: t.WindowEnd,
		StartedAt: t.StartedAt, FinishedAt: t.FinishedAt, UpdaterRunID: t.UpdaterRunID,
		ResultSummary: t.ResultSummary, ResultMeta: meta, ErrorMessage: t.ErrorMessage,
		ReportedAt: t.ReportedAt, BackupRef: t.BackupRef, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
}

func fromStore(r store.RemoteTaskExecution) Task {
	return Task{
		TaskID: r.TaskID, InstallationID: r.InstallationID, ActionType: r.ActionType, Params: r.Params,
		Status: r.Status, ApprovalMode: r.ApprovalMode, ApprovedBy: r.ApprovedBy, ApprovedAt: r.ApprovedAt,
		ExpiresAt: r.ExpiresAt, WindowStart: r.WindowStart, WindowEnd: r.WindowEnd,
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt, UpdaterRunID: r.UpdaterRunID,
		ResultSummary: r.ResultSummary, ResultMeta: r.ResultMeta, ErrorMessage: r.ErrorMessage,
		ReportError: r.ReportError, ReportAttempts: r.ReportAttempts,
		ReportedAt: r.ReportedAt, BackupRef: r.BackupRef, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}

func (p PGStore) UpsertPolledTask(ctx context.Context, t Task, now time.Time) (Task, bool, error) {
	stored, created, err := p.DB.UpsertRemoteTaskExecution(ctx, p.toStore(t), now)
	return fromStore(stored), created, err
}

func (p PGStore) GetTask(ctx context.Context, taskID string) (Task, error) {
	r, err := p.DB.GetRemoteTaskExecution(ctx, taskID)
	if errors.Is(err, store.ErrRemoteTaskNotFound) {
		return Task{}, ErrTaskNotFound
	}
	return fromStore(r), err
}

func (p PGStore) TransitionTask(ctx context.Context, taskID, from, to string, mutate func(*Task), now time.Time) (Task, error) {
	updated, err := p.DB.TransitionRemoteTaskExecution(ctx, taskID, from, to, func(r *store.RemoteTaskExecution) {
		if mutate == nil {
			return
		}
		t := fromStore(*r)
		mutate(&t)
		*r = p.toStore(t)
	}, now)
	if errors.Is(err, store.ErrRemoteTaskNotFound) || errors.Is(err, store.ErrRemoteTaskConflict) {
		return Task{}, ErrTaskNotFound
	}
	return fromStore(updated), err
}

func (p PGStore) MarkExecutingOnStartup(ctx context.Context, now time.Time) (int64, error) {
	return p.DB.MarkExecutingRemoteTasksOnStartup(ctx, now)
}

func (p PGStore) MarkReported(ctx context.Context, taskID string, now time.Time) error {
	return p.DB.MarkRemoteTaskExecutionReported(ctx, taskID, now)
}

func (p PGStore) RecordReportFailure(ctx context.Context, taskID, message string, attempts int, now time.Time) error {
	return p.DB.RecordRemoteTaskReportFailure(ctx, taskID, message, attempts, now)
}

func (p PGStore) ListTasks(ctx context.Context, instID string) ([]Task, error) {
	rows, err := p.DB.ListRemoteTaskExecutions(ctx, instID, 100)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromStore(r))
	}
	return out, nil
}

func (p PGStore) ListUnreportedTerminalTasks(ctx context.Context, instID string, now time.Time) ([]Task, error) {
	rows, err := p.DB.ListUnreportedTerminalRemoteTasks(ctx, instID, 50)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromStore(r))
	}
	return out, nil
}

func (p PGStore) ListExecutingTasks(ctx context.Context, instID string) ([]Task, error) {
	rows, err := p.DB.ListExecutingRemoteTasks(ctx, instID)
	if err != nil {
		return nil, err
	}
	out := make([]Task, 0, len(rows))
	for _, r := range rows {
		out = append(out, fromStore(r))
	}
	return out, nil
}
