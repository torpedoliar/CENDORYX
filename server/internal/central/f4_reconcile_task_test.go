package central

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Task 14: after a restart, an upgrade task left 'executing' is resolved from the local
// update_run history. Success becomes succeeded; a rollback/failure after migrations becomes
// manual_recovery_required with the pre-upgrade backup reference; an ambiguous outcome becomes
// manual_check_required. The upgrade is never re-run, and no automatic MSI downgrade exists.

type stubUpdateRuns struct {
	runs []store.UpdateRun
	err  error
}

func (s *stubUpdateRuns) ListUpdateRuns(context.Context, int) ([]store.UpdateRun, error) {
	return s.runs, s.err
}

const reconcileInst = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

// executingUpgrade seeds one upgrade task left executing by a crash.
func executingUpgrade(t *testing.T, st *MemStore, id, updateRunID string, now time.Time) Task {
	t.Helper()
	meta := json.RawMessage(`{}`)
	if updateRunID != "" {
		meta, _ = json.Marshal(map[string]string{"update_run_id": updateRunID})
	}
	task := Task{
		TaskID: id, InstallationID: reconcileInst, ActionType: ActionUpgradeOfficial,
		Params: json.RawMessage(`{"release_id":"99999999-8888-4777-8666-555555555555"}`),
		Status: StatusExecuting, ExpiresAt: now.Add(time.Hour), UpdaterRunID: "upd-run-1", ResultMeta: meta,
	}
	if _, _, err := st.UpsertPolledTask(context.Background(), task, now); err != nil {
		t.Fatal(err)
	}
	return task
}

func reconcileRunner(st *MemStore, runs UpdateRunReader, now time.Time) (*TaskRunner, *countingReporter) {
	rep := &countingReporter{}
	r := NewTaskRunner(reconcileInst, st, func() Policy { return Policy{} }, &syntheticExecutor{}, rep)
	r.Now = func() time.Time { return now }
	r.UpdateRuns = runs
	return r, rep
}

func TestReconcileUpgradeTaskPostRestart(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	runID := "00000000-0000-4000-8000-000000000042"

	t.Run("succeeded", func(t *testing.T) {
		st := NewMemStore()
		executingUpgrade(t, st, "11111111-1111-4111-8111-111111111111", runID, now)
		r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{{ID: runID, Status: "succeeded"}}}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetTask(ctx, "11111111-1111-4111-8111-111111111111")
		if got.Status != StatusSucceeded {
			t.Fatalf("status = %s, want succeeded", got.Status)
		}
	})

	t.Run("rolled back after migrations is manual recovery with the backup", func(t *testing.T) {
		st := NewMemStore()
		executingUpgrade(t, st, "22222222-2222-4222-8222-222222222222", runID, now)
		r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{{
			ID: runID, Status: "rolled_back", MigrationsApplied: true,
			BackupPath: "C:\\ProgramData\\Cendoryx\\updater-backups\\pre-update-20261215T095500Z.dump",
		}}}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetTask(ctx, "22222222-2222-4222-8222-222222222222")
		if got.Status != StatusManualRecovery {
			t.Fatalf("status = %s, want manual_recovery_required", got.Status)
		}
		// Only the basename survives: the directory is never copied into the task row.
		if got.BackupRef != "pre-update-20261215T095500Z.dump" {
			t.Fatalf("backup_ref = %q", got.BackupRef)
		}
	})

	t.Run("failed after a database restore is manual recovery", func(t *testing.T) {
		st := NewMemStore()
		executingUpgrade(t, st, "33333333-3333-4333-8333-333333333333", runID, now)
		r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{{
			ID: runID, Status: "failed", DBRestored: true, BackupPath: "pre-update-20261215T095500Z.dump",
		}}}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.GetTask(ctx, "33333333-3333-4333-8333-333333333333"); got.Status != StatusManualRecovery {
			t.Fatalf("status = %s, want manual_recovery_required", got.Status)
		}
	})

	t.Run("failed without migrations is a plain failure", func(t *testing.T) {
		st := NewMemStore()
		executingUpgrade(t, st, "44444444-4444-4444-8444-444444444444", runID, now)
		r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{{ID: runID, Status: "failed"}}}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.GetTask(ctx, "44444444-4444-4444-8444-444444444444"); got.Status != StatusFailed {
			t.Fatalf("status = %s, want failed", got.Status)
		}
	})

	t.Run("ambiguous outcome is manual check and never re-runs", func(t *testing.T) {
		st := NewMemStore()
		ex := &syntheticExecutor{}
		executingUpgrade(t, st, "55555555-5555-4555-8555-555555555555", runID, now)
		rep := &countingReporter{}
		r := NewTaskRunner(reconcileInst, st, func() Policy { return Policy{} }, ex, rep)
		r.Now = func() time.Time { return now }
		// The update history cannot be read: nothing proves what happened.
		r.UpdateRuns = &stubUpdateRuns{err: errors.New("database unavailable")}
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetTask(ctx, "55555555-5555-4555-8555-555555555555")
		if got.Status != StatusManualCheck {
			t.Fatalf("status = %s, want manual_check_required", got.Status)
		}
		if n := ex.count("55555555-5555-4555-8555-555555555555"); n != 0 {
			t.Fatalf("upgrade re-ran %d times", n)
		}
	})

	t.Run("no matching run is manual check", func(t *testing.T) {
		st := NewMemStore()
		executingUpgrade(t, st, "66666666-6666-4666-8666-666666666666", runID, now)
		r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{{ID: "other-run", Status: "succeeded"}}}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.GetTask(ctx, "66666666-6666-4666-8666-666666666666"); got.Status != StatusManualCheck {
			t.Fatalf("status = %s, want manual_check_required", got.Status)
		}
	})

	t.Run("a running row is ambiguous, so it is manual check with the backup at hand", func(t *testing.T) {
		st := NewMemStore()
		executingUpgrade(t, st, "77777777-7777-4777-8777-777777777777", runID, now)
		r, _ := reconcileRunner(st, &stubUpdateRuns{runs: []store.UpdateRun{{ID: runID, Status: "running", BackupPath: "pre.dump"}}}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetTask(ctx, "77777777-7777-4777-8777-777777777777")
		if got.Status != StatusManualCheck {
			t.Fatalf("running row = %+v, want manual_check_required", got)
		}
	})

	t.Run("a non-upgrade executing task still becomes manual check", func(t *testing.T) {
		st := NewMemStore()
		task := Task{
			TaskID: "88888888-8888-4888-8888-888888888888", InstallationID: reconcileInst,
			ActionType: ActionBackupLocal, Params: json.RawMessage(`{}`), Status: StatusExecuting,
			ExpiresAt: now.Add(time.Hour),
		}
		if _, _, err := st.UpsertPolledTask(ctx, task, now); err != nil {
			t.Fatal(err)
		}
		r, _ := reconcileRunner(st, &stubUpdateRuns{}, now)
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.GetTask(ctx, task.TaskID); got.Status != StatusManualCheck {
			t.Fatalf("status = %s, want manual_check_required", got.Status)
		}
	})
}

// TestUpgradeOutcomeClassification pins the decision table directly.
func TestUpgradeOutcomeClassification(t *testing.T) {
	cases := []struct {
		in       UpdateRunOutcome
		want     string
		recovery bool
	}{
		{UpdateRunOutcome{Status: "succeeded"}, StatusSucceeded, false},
		{UpdateRunOutcome{Status: "rolled_back", DatabaseMigrated: true}, StatusManualRecovery, true},
		{UpdateRunOutcome{Status: "failed", DatabaseMigrated: true}, StatusManualRecovery, true},
		{UpdateRunOutcome{Status: "rolled_back"}, StatusFailed, false},
		{UpdateRunOutcome{Status: "running"}, StatusManualCheck, false},
		{UpdateRunOutcome{Status: ""}, StatusManualCheck, false},
	}
	for _, tc := range cases {
		got, recovery := upgradeOutcome(tc.in)
		if got != tc.want || recovery != tc.recovery {
			t.Fatalf("%+v = %s,%v want %s,%v", tc.in, got, recovery, tc.want, tc.recovery)
		}
	}
}
