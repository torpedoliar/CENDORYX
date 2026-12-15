package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

// TestRemoteTaskExecutionPersistence runs against real PostgreSQL as the least-privilege
// runtime role, so a missing grant fails here instead of in production.
//
//   - insert-if-absent keeps the stored row on replay;
//   - status transitions are compare-and-swap;
//   - a crash-left 'executing' row becomes manual_check_required and is never resumed.
func TestRemoteTaskExecutionPersistence(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer p.Close()

	now := time.Now().UTC().Truncate(time.Second)
	taskID := newRemoteTaskProbeUUID(t)
	t.Cleanup(func() {
		_, _ = p.pool.Exec(context.Background(), "DELETE FROM public.remote_task_execution WHERE task_id = $1", taskID)
	})

	const inst = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	task := RemoteTaskExecution{
		TaskID: taskID, InstallationID: inst, ActionType: "backup_local",
		Params: json.RawMessage(`{}`), Status: "delivered", ExpiresAt: now.Add(time.Hour),
	}
	stored, created, err := p.UpsertRemoteTaskExecution(ctx, task, now)
	if err != nil || !created {
		t.Fatalf("first insert = %+v created=%v err=%v", stored, created, err)
	}

	// Replay of the same poll: existing row returned unchanged, created=false.
	replayed, created, err := p.UpsertRemoteTaskExecution(ctx, task, now.Add(time.Minute))
	if err != nil || created {
		t.Fatalf("replay created=%v err=%v", created, err)
	}
	if replayed.Status != "delivered" || !replayed.CreatedAt.Equal(stored.CreatedAt) {
		t.Fatalf("replay changed the row: %+v", replayed)
	}

	// Compare-and-swap: wrong source status is refused, right one moves.
	if _, err := p.TransitionRemoteTaskExecution(ctx, taskID, "pending_delivery", "approved", nil, now); !errors.Is(err, ErrRemoteTaskConflict) {
		t.Fatalf("wrong-from transition = %v, want ErrRemoteTaskConflict", err)
	}
	approvedAt := now
	approved, err := p.TransitionRemoteTaskExecution(ctx, taskID, "delivered", "approved", func(r *RemoteTaskExecution) {
		r.ApprovedBy = "admin:probe@example.com"
		r.ApprovedAt = &approvedAt
		r.ApprovalMode = "admin"
	}, now)
	if err != nil || approved.Status != "approved" || approved.ApprovedBy != "admin:probe@example.com" {
		t.Fatalf("approve = %+v, %v", approved, err)
	}

	// A second runner cannot re-approve (status is no longer 'delivered').
	if _, err := p.TransitionRemoteTaskExecution(ctx, taskID, "delivered", "approved", nil, now); !errors.Is(err, ErrRemoteTaskConflict) {
		t.Fatalf("double approve = %v, want ErrRemoteTaskConflict", err)
	}

	// Crash: the row is left 'executing'; startup reconciliation resolves it without re-running.
	if _, err := p.TransitionRemoteTaskExecution(ctx, taskID, "approved", "executing", nil, now); err != nil {
		t.Fatal(err)
	}
	n, err := p.MarkExecutingRemoteTasksOnStartup(ctx, now.Add(time.Minute))
	if err != nil || n < 1 {
		t.Fatalf("reconcile = %d, %v, want >=1", n, err)
	}
	after, err := p.GetRemoteTaskExecution(ctx, taskID)
	if err != nil || after.Status != "manual_check_required" {
		t.Fatalf("after reconcile = %+v, %v", after, err)
	}
	// Resuming from the interrupted state is not possible through the CAS path.
	if _, err := p.TransitionRemoteTaskExecution(ctx, taskID, "executing", "succeeded", nil, now); !errors.Is(err, ErrRemoteTaskConflict) {
		t.Fatalf("resume after reconcile = %v, want ErrRemoteTaskConflict", err)
	}

	// Report-failure bookkeeping is per row and bounded.
	if err := p.RecordRemoteTaskReportFailure(ctx, taskID, "central 500", 2, now); err != nil {
		t.Fatal(err)
	}
	flagged, err := p.GetRemoteTaskExecution(ctx, taskID)
	if err != nil || flagged.ReportError != "central 500" || flagged.ReportAttempts != 2 {
		t.Fatalf("report failure bookkeeping = %+v, %v", flagged, err)
	}

	if err := p.MarkRemoteTaskExecutionReported(ctx, taskID, now); err != nil {
		t.Fatal(err)
	}
	final, err := p.GetRemoteTaskExecution(ctx, taskID)
	if err != nil || final.ReportedAt == nil {
		t.Fatalf("reported stamp = %+v, %v", final, err)
	}

	// The pre-upgrade backup reference survives the CAS update, so a post-restart runbook can
	// name the restore point. Only a basename is ever stored.
	recTaskID := newRemoteTaskProbeUUID(t)
	t.Cleanup(func() {
		_, _ = p.pool.Exec(context.Background(), "DELETE FROM public.remote_task_execution WHERE task_id = $1", recTaskID)
	})
	if _, _, err := p.UpsertRemoteTaskExecution(ctx, RemoteTaskExecution{
		TaskID: recTaskID, InstallationID: inst, ActionType: "upgrade_official",
		Params: json.RawMessage(`{}`), Status: "executing", ExpiresAt: now.Add(time.Hour),
	}, now); err != nil {
		t.Fatal(err)
	}
	updated, err := p.TransitionRemoteTaskExecution(ctx, recTaskID, "executing", "manual_recovery_required", func(r *RemoteTaskExecution) {
		r.BackupRef = "pre-update-20261215T100000Z.dump"
	}, now)
	if err != nil || updated.BackupRef != "pre-update-20261215T100000Z.dump" {
		t.Fatalf("backup_ref = %+v, %v", updated, err)
	}
	reread, err := p.GetRemoteTaskExecution(ctx, recTaskID)
	if err != nil || reread.BackupRef != "pre-update-20261215T100000Z.dump" || reread.Status != "manual_recovery_required" {
		t.Fatalf("reread = %+v, %v", reread, err)
	}
}

func newRemoteTaskProbeUUID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 16)
	for i := range b {
		b[i] = byte(time.Now().UnixNano() >> (i % 8))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	const hex = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, v := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hex[v>>4], hex[v&0x0f])
	}
	return string(out)
}
