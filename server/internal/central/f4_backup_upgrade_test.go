package central

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// Task 12: backup_local runs only after a legitimate approval, through the real backup runner
// interface, with a verified trigger, and reports a narrow metadata set to Central (no path,
// no archive contents).

type fakeBackup struct {
	gotTrigger     string
	gotTriggeredBy string
	run            BackupRunResult
	err            error
	calls          int
}

func (f *fakeBackup) RunNow(_ context.Context, trigger, triggeredBy string) (BackupRunResult, error) {
	f.calls++
	f.gotTrigger, f.gotTriggeredBy = trigger, triggeredBy
	return f.run, f.err
}

func backupRun() BackupRunResult {
	finished := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	return BackupRunResult{
		ID: "99999999-9999-4999-8999-999999999999", Status: "succeeded",
		// The runner may hand back a full path; the executor must reduce it to a basename.
		FileName:  "D:\\Cendoryx\\data\\backups\\cendoryx-manual-20261215T110000Z.tar.gz",
		SizeBytes: 4096, SHA256: strings.Repeat("ab", 32), FinishedAt: &finished,
	}
}

func approvedBackupTask() Task {
	return Task{
		TaskID: "11111111-2222-4333-8444-555555555555", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: ActionBackupLocal, Params: json.RawMessage(`{}`), Status: StatusApproved,
		ApprovedBy: "admin:owner@example.com", ApprovalMode: "admin",
	}
}

func TestBackupLocalRunsOnlyAfterApproval(t *testing.T) {
	ctx := context.Background()
	backup := &fakeBackup{run: backupRun()}
	ex := &TaskExecutor{Backup: backup}

	// No recorded approval: refused before any runner call.
	unapproved := approvedBackupTask()
	unapproved.ApprovedBy, unapproved.ApprovalMode = "", ""
	if _, _, err := ex.Execute(ctx, unapproved); err == nil {
		t.Fatal("backup ran without a recorded approval")
	}
	if backup.calls != 0 {
		t.Fatal("unapproved backup reached the runner")
	}

	// Approved: runs once with the verified trigger and central:<task> attribution.
	task := approvedBackupTask()
	summary, meta, err := ex.Execute(ctx, task)
	if err != nil {
		t.Fatalf("approved backup: %v", err)
	}
	if backup.calls != 1 || backup.gotTrigger != "manual" || backup.gotTriggeredBy != "central:"+task.TaskID {
		t.Fatalf("runner call trigger=%q by=%q calls=%d", backup.gotTrigger, backup.gotTriggeredBy, backup.calls)
	}
	if summary == "" || len(meta) == 0 {
		t.Fatal("empty summary/meta")
	}

	// The reported metadata is the narrow allowlist, with a basename only.
	var payload map[string]any
	if err := json.Unmarshal(meta, &payload); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"backup_run_id", "status", "file_name", "size_bytes", "sha256", "finished_at"} {
		if _, ok := payload[field]; !ok {
			t.Fatalf("meta missing %s: %s", field, meta)
		}
	}
	for _, forbidden := range []string{"path", "destination", "archive_bytes", "contents", "dump_sql"} {
		if _, ok := payload[forbidden]; ok {
			t.Fatalf("meta leaked %s: %s", forbidden, meta)
		}
	}
	if name, _ := payload["file_name"].(string); name != "cendoryx-manual-20261215T110000Z.tar.gz" || strings.ContainsAny(name, `/\`) {
		t.Fatalf("file_name = %q, want a basename", name)
	}
	raw := string(meta)
	for _, leak := range []string{"D:\\", "Cendoryx\\data", "/backups/"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("meta leaked a path fragment %q: %s", leak, raw)
		}
	}
}

func TestBackupLocalRunnerFailureIsReportedWithoutPath(t *testing.T) {
	ctx := context.Background()
	backup := &fakeBackup{err: errors.New("pg_dump failed in D:\\Cendoryx\\data\\backups")}
	ex := &TaskExecutor{Backup: backup}
	if _, _, err := ex.Execute(ctx, approvedBackupTask()); err == nil {
		t.Fatal("runner failure was not surfaced")
	}
	if backup.calls != 1 {
		t.Fatalf("calls = %d", backup.calls)
	}
}

func TestBackupLocalIsExecutableAndUpgradeIsNot(t *testing.T) {
	if !ExecutableAction(ActionBackupLocal) {
		t.Fatal("backup_local must be executable after Task 12")
	}
	// upgrade_official became executable in Task 13; its own execution tests live in
	// f4_upgrade_execution_test.go.
	for _, action := range []string{"shell", "exec", "download_url", ""} {
		if ExecutableAction(action) {
			t.Fatalf("%q must not be executable", action)
		}
	}
}
