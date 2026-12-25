package central

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type outageReporter struct {
	countingReporter
	down bool
}

func (r *outageReporter) Report(ctx context.Context, t Task) error {
	if r.down {
		return errors.New("license server unreachable")
	}
	return r.countingReporter.Report(ctx, t)
}

func (r *outageReporter) statuses() (out []string) {
	for _, t := range r.reports {
		out = append(out, t.Status)
	}
	return out
}

func TestApprovalMadeDuringOutageIsSentAndRunOnce(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	const inst = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const id = "11111111-1111-4111-8111-111111111111"

	// serverStatus is what Central still says when it is reachable again.
	for serverStatus, wantReports := range map[string][]string{
		// the approval never arrived
		StatusPendingApproval: {StatusPendingApproval, StatusApproved, StatusExecuting, StatusSucceeded},
		// it arrived but the answer was lost
		StatusApproved: {StatusPendingApproval, StatusExecuting, StatusSucceeded},
	} {
		st, ex, rep := newMemStore(), &syntheticExecutor{}, &outageReporter{}
		r := NewTaskRunner(inst, st, func() Policy { return Policy{} }, ex, rep)
		r.Now = func() time.Time { return now }
		task := polledTask(id, ActionSyncLicense, now.Add(time.Hour))
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatal(err)
		}
		rep.down = true
		if err := r.ApproveAndExecute(ctx, id, "admin@example.invalid"); err == nil {
			t.Fatal("approval during an outage reported success")
		}
		task.Status = serverStatus
		// Still down: a poll neither runs the task nor fails the whole queue.
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatalf("%s: poll while down: %v", serverStatus, err)
		}
		if serverStatus == StatusPendingApproval && ex.count(id) != 0 {
			t.Fatalf("ran before Central had the approval")
		}
		rep.down = false
		for range 3 {
			if err := r.PollOnce(ctx, []Task{task}); err != nil {
				t.Fatalf("%s: %v", serverStatus, err)
			}
		}
		stored, _ := st.GetTask(ctx, id)
		if stored.Status != StatusSucceeded || ex.count(id) != 1 {
			t.Fatalf("%s: status=%s runs=%d, want succeeded once", serverStatus, stored.Status, ex.count(id))
		}
		if serverStatus == StatusPendingApproval {
			if got := rep.statuses(); !slices.Equal(got, wantReports) {
				t.Errorf("%s: reports = %v, want %v", serverStatus, got, wantReports)
			}
		}
	}
}

func TestApprovedTaskPastItsDeadlineIsNotRunAfterOutage(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()
	const id = "11111111-1111-4111-8111-111111111111"
	st, ex, rep := newMemStore(), &syntheticExecutor{}, &outageReporter{}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, ex, rep)
	r.Now = func() time.Time { return now }
	task := polledTask(id, ActionSyncLicense, now.Add(time.Minute))
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatal(err)
	}
	rep.down = true
	_ = r.ApproveAndExecute(ctx, id, "admin@example.invalid")
	rep.down = false
	r.Now = func() time.Time { return now.Add(time.Hour) }
	task.Status = StatusPendingApproval
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatal(err)
	}
	stored, _ := st.GetTask(ctx, id)
	if stored.Status != StatusExpired || ex.count(id) != 0 {
		t.Fatalf("status=%s runs=%d, want expired and never run", stored.Status, ex.count(id))
	}
}
