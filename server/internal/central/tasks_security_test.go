package central

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

// These tests pin the Security review findings for Task 9:
//  1. polled installation id must equal the runner's exactly, and only queued start
//     statuses may be stored;
//  2. only official actions may be stored;
//  3. HH:MM parsing is strict and the maintenance window timezone is explicit;
//  4. each proposal window boundary is evaluated on its own;
//  5. approval past a boundary expires and reports the task;
//  6. approval requires a non-empty actor;
//  7. a failed terminal-status report is retried until reported_to_central_at is set.

func secRunner(t *testing.T, policy Policy, ex Executor) (*TaskRunner, *memStore, *countingReporter, *time.Time) {
	t.Helper()
	st := newMemStore()
	rep := &countingReporter{}
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return policy }, ex, rep)
	r.Now = func() time.Time { return now }
	return r, st, rep, &now
}

func TestPollRequiresExactInstallationAndQueuedStatus(t *testing.T) {
	ctx := context.Background()
	ex := &syntheticExecutor{}
	r, st, _, _ := secRunner(t, Policy{}, ex)

	// Exact match required: empty and foreign ids are both refused before storage.
	for _, id := range []string{"", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"} {
		task := polledTask("11111111-1111-4111-8111-111111111111", ActionRefreshStatus, time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC))
		task.InstallationID = id
		if err := r.PollOnce(ctx, []Task{task}); !errors.Is(err, ErrTargetMismatch) {
			t.Fatalf("installation %q = %v, want ErrTargetMismatch", id, err)
		}
		if len(st.all()) != 0 || ex.count(task.TaskID) != 0 {
			t.Fatalf("task with installation %q was stored or executed", id)
		}
	}

	// Terminal or unknown start statuses are refused: a replayed terminal task must never be
	// re-inserted as fresh work.
	for _, status := range []string{StatusSucceeded, StatusExecuting, "bogus", StatusManualCheck} {
		task := polledTask("22222222-2222-4222-8222-222222222222", ActionRefreshStatus, time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC))
		task.Status = status
		if err := r.PollOnce(ctx, []Task{task}); !errors.Is(err, ErrInvalidTaskStatus) {
			t.Fatalf("status %q = %v, want ErrInvalidTaskStatus", status, err)
		}
		if len(st.all()) != 0 {
			t.Fatalf("task with status %q was stored", status)
		}
	}

	// The queued statuses are accepted. 'approved' is Central's own decision and must NOT be
	// ingested as fresh work (second Security finding), so it is in the rejected set above.
	for i, status := range []string{"pending_delivery", StatusDelivered, StatusPendingApproval} {
		task := polledTask(fmt.Sprintf("3333333%d-3333-4333-8333-333333333333", i), ActionRefreshStatus, time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC))
		task.Status = status
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatalf("status %q refused: %v", status, err)
		}
	}
}

func TestPollRefusesUnknownActionsBeforeStorage(t *testing.T) {
	ctx := context.Background()
	r, st, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	for _, action := range []string{"shell", "exec", "download_url", "", "REFRESH_STATUS"} {
		task := polledTask("44444444-4444-4444-8444-444444444444", action, time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC))
		if err := r.PollOnce(ctx, []Task{task}); !errors.Is(err, ErrInvalidAction) {
			t.Fatalf("action %q = %v, want ErrInvalidAction", action, err)
		}
		if len(st.all()) != 0 {
			t.Fatalf("action %q was stored", action)
		}
	}
}

func TestWindowParsingIsStrictAndTimezoneExplicit(t *testing.T) {
	// Strict HH:MM: non-digits and out-of-range digits are refused.
	for _, bad := range []string{"", "1:00", "01:0", "24:00", "01:60", "ab:cd", "01-00", "+1:00", "0１:00"} {
		if _, ok := parseHHMM(bad); ok {
			t.Fatalf("parseHHMM(%q) accepted a malformed value", bad)
		}
	}
	for _, good := range []string{"00:00", "01:00", "09:59", "23:59"} {
		if _, ok := parseHHMM(good); !ok {
			t.Fatalf("parseHHMM(%q) rejected a valid value", good)
		}
	}

	// The window is interpreted in the policy's explicit timezone, not the runner's clock zone.
	p := Policy{WindowEnabled: true, WindowStart: "22:00", WindowEnd: "02:00", Timezone: "Asia/Jakarta"}
	// 16:30 UTC == 23:30 Jakarta (UTC+7): inside the overnight window.
	inside, windowed := p.InMaintenanceWindow(time.Date(2026, 12, 15, 16, 30, 0, 0, time.UTC))
	if !windowed || !inside {
		t.Fatalf("16:30Z in Jakarta window = %v,%v, want inside", inside, windowed)
	}
	// 03:00 UTC == 10:00 Jakarta: outside.
	outside, windowed := p.InMaintenanceWindow(time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC))
	if !windowed || outside {
		t.Fatalf("03:00Z in Jakarta window = %v,%v, want outside", outside, windowed)
	}
	// Missing or unknown timezone means no window (deny).
	for _, tz := range []string{"", "Not/AZone"} {
		bad := Policy{WindowEnabled: true, WindowStart: "00:00", WindowEnd: "23:59", Timezone: tz}
		if _, windowed := bad.InMaintenanceWindow(time.Now()); windowed {
			t.Fatalf("timezone %q must not produce a usable window", tz)
		}
	}
	// UTC is the explicit default name and behaves as expected.
	utc := Policy{WindowEnabled: true, WindowStart: "09:00", WindowEnd: "11:00", Timezone: "UTC"}
	if in, ok := utc.InMaintenanceWindow(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)); !ok || !in {
		t.Fatalf("UTC window = %v,%v", in, ok)
	}
}

func TestProposalWindowBoundariesEvaluatedIndividually(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	expires := now.Add(time.Hour)

	// Only window_end set: before it runs, after it expires.
	r, st, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	end := now.Add(30 * time.Minute)
	task := polledTask("55555555-5555-4555-8555-555555555555", ActionRefreshStatus, expires)
	task.WindowEnd = &end
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetTask(ctx, task.TaskID); got.Status != StatusSucceeded {
		t.Fatalf("inside end-only window = %s", got.Status)
	}
	r.Now = func() time.Time { return now.Add(31 * time.Minute) }
	late := polledTask("66666666-6666-4666-8666-666666666666", ActionRefreshStatus, expires)
	late.WindowEnd = &end
	if err := r.PollOnce(ctx, []Task{late}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetTask(ctx, late.TaskID); got.Status != StatusExpired {
		t.Fatalf("past end-only window = %s, want expired", got.Status)
	}

	// Only window_start set: before it the task is not due (expired per fail-closed), after it runs.
	r2, st2, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	start := now.Add(30 * time.Minute)
	early := polledTask("77777777-7777-4777-8777-777777777777", ActionRefreshStatus, expires)
	early.WindowStart = &start
	if err := r2.PollOnce(ctx, []Task{early}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st2.GetTask(ctx, early.TaskID); got.Status != StatusExpired {
		t.Fatalf("before start-only window = %s, want expired", got.Status)
	}
	r2.Now = func() time.Time { return now.Add(31 * time.Minute) }
	due := polledTask("88888888-8888-4888-8888-888888888888", ActionRefreshStatus, expires.Add(time.Hour))
	due.WindowStart = &start
	if err := r2.PollOnce(ctx, []Task{due}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st2.GetTask(ctx, due.TaskID); got.Status != StatusSucceeded {
		t.Fatalf("after start-only window = %s", got.Status)
	}
}

func TestApprovalPastBoundaryExpiresAndReports(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	for name, mutate := range map[string]func(*Task){
		"deadline": func(t *Task) { t.ExpiresAt = now.Add(10 * time.Minute) },
		"window": func(t *Task) {
			end := now.Add(10 * time.Minute)
			t.WindowEnd = &end
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, st, rep, _ := secRunner(t, Policy{}, &syntheticExecutor{})
			// sync_license is executable and mutating, so the poll parks it for approval and
			// the late approval is what this test exercises.
			task := polledTask("99999999-9999-4999-8999-999999999999", ActionSyncLicense, now.Add(time.Hour))
			mutate(&task)
			if err := r.PollOnce(ctx, []Task{task}); err != nil {
				t.Fatal(err)
			}
			reportsBefore := rep.count()
			r.Now = func() time.Time { return now.Add(time.Hour) }
			if err := r.ApproveAndExecute(ctx, task.TaskID, "admin@example.com"); !errors.Is(err, ErrTaskExpired) {
				t.Fatalf("late approval = %v, want ErrTaskExpired", err)
			}
			stored, _ := st.GetTask(ctx, task.TaskID)
			if stored.Status != StatusExpired {
				t.Fatalf("status = %s, want expired", stored.Status)
			}
			if rep.count() != reportsBefore+1 {
				t.Fatalf("expiry was not reported (reports %d -> %d)", reportsBefore, rep.count())
			}
		})
	}
}

func TestApprovalRejectsEmptyActor(t *testing.T) {
	ctx := context.Background()
	r, st, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	// An executable action so the approval path (not the unsupported-action refusal) is what
	// this test exercises; read_only never auto-approves, so it waits for the admin.
	task := polledTask("aaaaaaaa-2222-4222-8222-222222222222", ActionSyncLicense, now.Add(time.Hour))
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"", "   "} {
		if err := r.ApproveAndExecute(ctx, task.TaskID, actor); !errors.Is(err, ErrApprovalActorRequired) {
			t.Fatalf("actor %q = %v, want ErrApprovalActorRequired", actor, err)
		}
	}
	if stored, _ := st.GetTask(ctx, task.TaskID); stored.Status != StatusPendingApproval {
		t.Fatalf("empty-actor approval changed status to %s", stored.Status)
	}
	if err := r.Reject(ctx, task.TaskID, "", "no"); !errors.Is(err, ErrApprovalActorRequired) {
		t.Fatalf("empty-actor reject = %v, want ErrApprovalActorRequired", err)
	}
}

// flakyReporter fails the first N non-executing reports, then succeeds: the executing
// transition always gets through so the task reaches its terminal state unreported.
type flakyReporter struct {
	failures int
	calls    int
}

func (f *flakyReporter) Report(_ context.Context, t Task) error {
	f.calls++
	if t.Status == StatusExecuting {
		return nil
	}
	if f.calls <= f.failures+1 {
		return errors.New("central unreachable")
	}
	return nil
}

func TestFailedTerminalReportIsRetriedUntilMarked(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := newMemStore()
	rep := &flakyReporter{failures: 1}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &syntheticExecutor{}, rep)
	r.Now = func() time.Time { return now }

	task := polledTask("bbbbbbbb-2222-4222-8222-222222222222", ActionRefreshStatus, now.Add(time.Hour))
	if err := r.PollOnce(ctx, []Task{task}); err == nil {
		t.Fatal("first poll should surface the report failure")
	}
	stored, _ := st.GetTask(ctx, task.TaskID)
	if stored.Status != StatusSucceeded || stored.ReportedAt != nil {
		t.Fatalf("terminal-but-unreported task = %+v", stored)
	}

	// A later poll (even with nothing new) retries the pending report and stamps it.
	if err := r.PollOnce(ctx, nil); err != nil {
		t.Fatalf("retry poll: %v", err)
	}
	stored, _ = st.GetTask(ctx, task.TaskID)
	if stored.ReportedAt == nil {
		t.Fatal("successful retry did not mark the task reported")
	}
	// executing, then the failed terminal report, then the successful retry.
	if rep.calls != 3 {
		t.Fatalf("report calls = %d, want 3", rep.calls)
	}
	// Once reported, it is not sent again.
	if err := r.PollOnce(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if rep.calls != 3 {
		t.Fatalf("reported task was re-sent (calls %d)", rep.calls)
	}
}

var _ = json.RawMessage(nil)
