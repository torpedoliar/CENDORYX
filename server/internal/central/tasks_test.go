package central

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"testing"
	"time"
)

// memStore is an in-memory Store with the same compare-and-swap semantics as the SQL one.
// memStore/newMemStore remain as aliases used by the older tests.
type memStore = MemStore

func newMemStore() *MemStore { return NewMemStore() }

func (m *memStore) all() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.tasks))
	for _, t := range m.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}

// syntheticExecutor is an in-process no-op: it records how often it ran and never touches
// any network, shell, or live system.
type syntheticExecutor struct {
	mu   sync.Mutex
	runs map[string]int
	err  error
}

func (e *syntheticExecutor) Execute(_ context.Context, task Task) (string, json.RawMessage, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runs == nil {
		e.runs = map[string]int{}
	}
	e.runs[task.TaskID]++
	if e.err != nil {
		return "", nil, e.err
	}
	return "synthetic no-op", json.RawMessage(`{"synthetic":true}`), nil
}

func (e *syntheticExecutor) count(id string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[id]
}

type countingReporter struct {
	mu      sync.Mutex
	reports []Task
}

func (r *countingReporter) Report(_ context.Context, t Task) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reports = append(r.reports, t)
	return nil
}

func (r *countingReporter) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reports)
}

func polledTask(id, action string, expires time.Time) Task {
	// Central marks a task delivered when the installation polls it.
	return Task{
		TaskID: id, InstallationID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", ActionType: action,
		Params: json.RawMessage(`{}`), ExpiresAt: expires, Status: "delivered",
	}
}

// TestTaskRunnerSafetyInvariants covers the plan's five invariants plus the approval binding
// rules from the Review Focus.
func TestTaskRunnerSafetyInvariants(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	policy := Policy{}
	newRunner := func(st Store, ex Executor, rep Reporter) *TaskRunner {
		r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return policy }, ex, rep)
		r.Now = func() time.Time { return now }
		return r
	}
	ctx := context.Background()

	t.Run("persistence before execution and idempotent replay", func(t *testing.T) {
		st, ex, rep := newMemStore(), &syntheticExecutor{}, &countingReporter{}
		r := newRunner(st, ex, rep)
		task := polledTask("11111111-1111-4111-8111-111111111111", ActionRefreshStatus, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		if ex.count(task.TaskID) != 1 {
			t.Fatalf("read-only task ran %d times, want 1", ex.count(task.TaskID))
		}
		stored, _ := st.GetTask(ctx, task.TaskID)
		if stored.Status != StatusSucceeded {
			t.Fatalf("stored status = %s, want succeeded", stored.Status)
		}
		// Replay of the same poll never re-executes and keeps the stored terminal status.
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		if ex.count(task.TaskID) != 1 {
			t.Fatalf("replayed poll re-executed the task (%d runs)", ex.count(task.TaskID))
		}
		again, _ := st.GetTask(ctx, task.TaskID)
		if again.Status != StatusSucceeded {
			t.Fatalf("replay changed status to %s", again.Status)
		}
		// Both real transitions are reported (executing, then succeeded), and the replay
		// adds nothing.
		if rep.count() != 2 {
			t.Fatalf("reports = %d, want 2 (executing, succeeded)", rep.count())
		}
	})

	t.Run("restart mid-execution becomes manual_check_required and never re-runs", func(t *testing.T) {
		st, ex := newMemStore(), &syntheticExecutor{}
		r := newRunner(st, ex, &countingReporter{})
		task := polledTask("22222222-2222-4222-8222-222222222222", ActionBackupLocal, now.Add(time.Hour))
		_, _, _ = st.UpsertPolledTask(ctx, task, now)
		if _, err := st.TransitionTask(ctx, task.TaskID, task.Status, StatusExecuting, nil, now); err != nil {
			t.Fatal(err)
		}
		if err := r.ReconcileStartup(ctx); err != nil {
			t.Fatal(err)
		}
		stored, _ := st.GetTask(ctx, task.TaskID)
		if stored.Status != StatusManualCheck {
			t.Fatalf("status = %s, want manual_check_required", stored.Status)
		}
		if ex.count(task.TaskID) != 0 {
			t.Fatal("reconciliation re-ran the action")
		}
	})

	t.Run("expiry and maintenance window refuse execution", func(t *testing.T) {
		st, ex := newMemStore(), &syntheticExecutor{}
		r := newRunner(st, ex, &countingReporter{})
		expired := polledTask("33333333-3333-4333-8333-333333333333", ActionRefreshStatus, now.Add(-time.Minute))
		if err := r.PollOnce(ctx, []Task{expired}); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st.GetTask(ctx, expired.TaskID); stored.Status != StatusExpired {
			t.Fatalf("past-deadline status = %s, want expired", stored.Status)
		}
		if ex.count(expired.TaskID) != 0 {
			t.Fatal("expired task executed")
		}
		itself := polledTask("44444444-4444-4444-8444-444444444444", ActionRefreshStatus, now.Add(time.Hour))
		ws, we := now.Add(-2*time.Hour), now.Add(-time.Hour)
		itself.WindowStart, itself.WindowEnd = &ws, &we
		if err := r.PollOnce(ctx, []Task{itself}); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st.GetTask(ctx, itself.TaskID); stored.Status != StatusExpired {
			t.Fatalf("outside-window status = %s, want expired", stored.Status)
		}
		if ex.count(itself.TaskID) != 0 {
			t.Fatal("task outside its window executed")
		}
	})

	t.Run("target mismatch is refused before storage", func(t *testing.T) {
		st, ex := newMemStore(), &syntheticExecutor{}
		r := newRunner(st, ex, &countingReporter{})
		foreign := polledTask("55555555-5555-4555-8555-555555555555", ActionRefreshStatus, now.Add(time.Hour))
		foreign.InstallationID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		if err := r.PollOnce(ctx, []Task{foreign}); !errors.Is(err, ErrTargetMismatch) {
			t.Fatalf("foreign task = %v, want ErrTargetMismatch", err)
		}
		if len(st.all()) != 0 || ex.count(foreign.TaskID) != 0 {
			t.Fatal("foreign task was stored or executed")
		}
	})

	t.Run("approval required by default; refresh runs immediately", func(t *testing.T) {
		st, ex := newMemStore(), &syntheticExecutor{}
		r := newRunner(st, ex, &countingReporter{})
		mutating := polledTask("66666666-6666-4666-8666-666666666666", ActionSyncLicense, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{mutating}); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st.GetTask(ctx, mutating.TaskID); stored.Status != StatusPendingApproval {
			t.Fatalf("mutating status = %s, want pending_customer_approval", stored.Status)
		}
		if ex.count(mutating.TaskID) != 0 {
			t.Fatal("mutating task executed without approval")
		}
		readOnly := polledTask("77777777-7777-4777-8777-777777777777", ActionRefreshStatus, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{readOnly}); err != nil {
			t.Fatal(err)
		}
		if ex.count(readOnly.TaskID) != 1 {
			t.Fatal("read-only task did not run immediately")
		}
	})
}

// TestTaskApprovalBindingAndDefaultDeny covers approval preconditions, auto-approve policy,
// and manual-recovery terminality.
func TestTaskApprovalBindingAndDefaultDeny(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	newRunnerWith := func(policy Policy) (*TaskRunner, *memStore, *syntheticExecutor) {
		st, ex := newMemStore(), &syntheticExecutor{}
		r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return policy }, ex, &countingReporter{})
		r.Now = func() time.Time { return now }
		return r, st, ex
	}

	t.Run("approval records actor and time and is bound", func(t *testing.T) {
		r, st, ex := newRunnerWith(Policy{})
		task := polledTask("88888888-8888-4888-8888-888888888888", ActionSyncLicense, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		if err := r.ApproveAndExecute(ctx, task.TaskID, "admin@example.com"); err != nil {
			t.Fatal(err)
		}
		stored, _ := st.GetTask(ctx, task.TaskID)
		if stored.Status != StatusSucceeded || stored.ApprovedBy != "admin:admin@example.com" || stored.ApprovedAt == nil {
			t.Fatalf("stored = %+v", stored)
		}
		if ex.count(task.TaskID) != 1 {
			t.Fatal("approved task did not execute exactly once")
		}
		// A second approval cannot re-run it.
		if err := r.ApproveAndExecute(ctx, task.TaskID, "admin@example.com"); !errors.Is(err, ErrApprovalNotAllowed) {
			t.Fatalf("second approval = %v, want ErrApprovalNotAllowed", err)
		}
		if ex.count(task.TaskID) != 1 {
			t.Fatal("second approval re-executed the task")
		}
	})

	t.Run("auto-approve requires an open maintenance window", func(t *testing.T) {
		// Policy on, window disabled -> still waits for a human.
		r, st, ex := newRunnerWith(Policy{AutoApproveSyncLicense: true})
		closed := polledTask("99999999-9999-4999-8999-999999999999", ActionSyncLicense, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{closed}); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st.GetTask(ctx, closed.TaskID); stored.Status != StatusPendingApproval || ex.count(closed.TaskID) != 0 {
			t.Fatalf("no-window auto-approve executed: %+v", stored)
		}

		// Policy on, window open -> runs without a human.
		r2, st2, ex2 := newRunnerWith(Policy{AutoApproveSyncLicense: true, WindowEnabled: true, WindowStart: "09:00", WindowEnd: "11:00", Timezone: "UTC"})
		open := polledTask("aaaaaaaa-1111-4111-8111-111111111111", ActionSyncLicense, now.Add(time.Hour))
		if err := r2.PollOnce(ctx, []Task{open}); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st2.GetTask(ctx, open.TaskID); stored.Status != StatusSucceeded || ex2.count(open.TaskID) != 1 {
			t.Fatalf("in-window auto-approve = %+v", stored)
		}

		// Policy on, window crosses midnight and now is inside the late part.
		r3, st3, _ := newRunnerWith(Policy{AutoApproveSyncLicense: true, WindowEnabled: true, WindowStart: "22:00", WindowEnd: "02:00", Timezone: "UTC"})
		r3.Now = func() time.Time { return time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC) }
		late := polledTask("bbbbbbbb-1111-4111-8111-111111111111", ActionSyncLicense, now.Add(5*time.Hour))
		if err := r3.PollOnce(ctx, []Task{late}); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st3.GetTask(ctx, late.TaskID); stored.Status != StatusSucceeded {
			t.Fatalf("midnight-crossing window = %+v", stored)
		}
	})

	t.Run("approval after expiry is refused", func(t *testing.T) {
		r, st, ex := newRunnerWith(Policy{})
		task := polledTask("cccccccc-1111-4111-8111-111111111111", ActionSyncLicense, now.Add(10*time.Minute))
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		r.Now = func() time.Time { return now.Add(time.Hour) }
		if err := r.ApproveAndExecute(ctx, task.TaskID, "admin@example.com"); !errors.Is(err, ErrTaskExpired) {
			t.Fatalf("late approval = %v, want ErrTaskExpired", err)
		}
		if stored, _ := st.GetTask(ctx, task.TaskID); stored.Status != StatusExpired || ex.count(task.TaskID) != 0 {
			t.Fatalf("late approval = %+v", stored)
		}
	})

	t.Run("rejection reports and never executes", func(t *testing.T) {
		r, st, ex := newRunnerWith(Policy{})
		task := polledTask("dddddddd-1111-4111-8111-111111111111", ActionSyncLicense, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		if err := r.Reject(ctx, task.TaskID, "admin@example.com", "not now"); err != nil {
			t.Fatal(err)
		}
		if stored, _ := st.GetTask(ctx, task.TaskID); stored.Status != StatusRejected || ex.count(task.TaskID) != 0 {
			t.Fatalf("rejection = %+v", stored)
		}
	})

	t.Run("executor failure ends in failed and is not retried", func(t *testing.T) {
		st := newMemStore()
		ex := &syntheticExecutor{err: errors.New("synthetic failure")}
		r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, ex, &countingReporter{})
		r.Now = func() time.Time { return now }
		task := polledTask("eeeeeeee-1111-4111-8111-111111111111", ActionRefreshStatus, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		stored, _ := st.GetTask(ctx, task.TaskID)
		if stored.Status != StatusFailed || stored.ErrorMessage == "" {
			t.Fatalf("failure = %+v", stored)
		}
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		if ex.count(task.TaskID) != 1 {
			t.Fatal("failed task was retried on replay")
		}
	})
}
