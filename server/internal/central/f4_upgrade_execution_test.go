package central

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// Task 13 MDM side: the upgrade runs only after approval, the update run is recorded before the
// bundle is applied, and a refused bundle never reaches apply.

type fakeUpgrader struct {
	recorded  int
	applied   int
	failed    int
	applyErr  error
	recordErr error
	lastRunID string
	order     []string
	// run is what Apply returns; zero means a completed upgrade.
	run UpgradeRun
}

func (f *fakeUpgrader) RecordRun(_ context.Context, _ Task, _ string) (string, error) {
	f.recorded++
	f.order = append(f.order, "record")
	if f.recordErr != nil {
		return "", f.recordErr
	}
	f.lastRunID = "run-central-1"
	return f.lastRunID, nil
}

func (f *fakeUpgrader) Apply(_ context.Context, _ Task, runID string) (UpgradeRun, error) {
	f.applied++
	f.order = append(f.order, "apply:"+runID)
	if f.applyErr != nil {
		return UpgradeRun{}, f.applyErr
	}
	if f.run.ID != "" {
		return f.run, nil
	}
	return UpgradeRun{ID: "upd-1", ToVersion: "0.3.0", Applied: true}, nil
}

func (f *fakeUpgrader) FailRun(_ context.Context, _ string, _ string) error {
	f.failed++
	f.order = append(f.order, "fail")
	return nil
}

func approvedUpgradeTask() Task {
	return Task{
		TaskID: "12121212-3434-4565-8787-909090909090", InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		ActionType: ActionUpgradeOfficial, Params: json.RawMessage(`{"release_id":"99999999-8888-4777-8666-555555555555"}`),
		Status: StatusApproved, ApprovedBy: "admin:owner@example.com", ApprovalMode: "admin",
	}
}

func TestUpgradeOfficialTaskExecution(t *testing.T) {
	ctx := context.Background()

	t.Run("records the run before applying", func(t *testing.T) {
		upg := &fakeUpgrader{}
		ex := &TaskExecutor{Upgrade: upg}
		_, meta, err := ex.Execute(ctx, approvedUpgradeTask())
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		if upg.recorded != 1 || upg.applied != 1 {
			t.Fatalf("recorded=%d applied=%d", upg.recorded, upg.applied)
		}
		if len(upg.order) < 2 || upg.order[0] != "record" || upg.order[1] != "apply:run-central-1" {
			t.Fatalf("order = %v, want record before apply", upg.order)
		}
		var payload map[string]string
		if err := json.Unmarshal(meta, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["update_run_id"] != "run-central-1" || payload["updater_run_id"] != "upd-1" || payload["to_version"] != "0.3.0" {
			t.Fatalf("meta = %s", meta)
		}
	})

	t.Run("refuses without approval", func(t *testing.T) {
		upg := &fakeUpgrader{}
		ex := &TaskExecutor{Upgrade: upg}
		task := approvedUpgradeTask()
		task.ApprovedBy, task.ApprovalMode = "", ""
		if _, _, err := ex.Execute(ctx, task); err == nil {
			t.Fatal("upgrade ran without approval")
		}
		if upg.recorded != 0 || upg.applied != 0 {
			t.Fatal("unapproved upgrade reached the upgrade path")
		}
	})

	t.Run("invalid bundle is refused and the run is marked failed", func(t *testing.T) {
		upg := &fakeUpgrader{applyErr: errors.New("bundle signature invalid")}
		ex := &TaskExecutor{Upgrade: upg}
		if _, _, err := ex.Execute(ctx, approvedUpgradeTask()); err == nil {
			t.Fatal("invalid bundle was treated as success")
		}
		if upg.failed != 1 {
			t.Fatalf("failed runs = %d, want 1", upg.failed)
		}
	})

	t.Run("record failure aborts before apply", func(t *testing.T) {
		upg := &fakeUpgrader{recordErr: errors.New("db unavailable")}
		ex := &TaskExecutor{Upgrade: upg}
		if _, _, err := ex.Execute(ctx, approvedUpgradeTask()); err == nil {
			t.Fatal("record failure was ignored")
		}
		if upg.applied != 0 {
			t.Fatal("bundle applied although the run could not be recorded")
		}
	})

	t.Run("upgrade is executable but unknown actions are not", func(t *testing.T) {
		if !ExecutableAction(ActionUpgradeOfficial) {
			t.Fatal("upgrade_official must be executable in Task 13")
		}
		for _, a := range []string{"shell", "exec", "download_url", ""} {
			if ExecutableAction(a) {
				t.Fatalf("%q must not be executable", a)
			}
		}
	})

	t.Run("central refuses upgrade past its window", func(t *testing.T) {
		now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
		st := NewMemStore()
		upg := &fakeUpgrader{}
		r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &TaskExecutor{Upgrade: upg}, nil)
		r.Now = func() time.Time { return now }
		end := now.Add(-time.Minute)
		task := approvedUpgradeTask()
		task.Status = StatusPendingApproval
		task.ExpiresAt = now.Add(time.Hour)
		task.WindowEnd = &end
		if _, _, err := st.UpsertPolledTask(context.Background(), task, now); err != nil {
			t.Fatal(err)
		}
		if err := r.ApproveAndExecute(context.Background(), task.TaskID, "admin@example.com"); !errors.Is(err, ErrTaskExpired) {
			t.Fatalf("approve past window = %v, want ErrTaskExpired", err)
		}
		if upg.applied != 0 {
			t.Fatal("upgrade executed outside its window")
		}
		_ = strings.TrimSpace
	})
}
