package central

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// Second round of Task 9 Security findings:
//  1. a poll must not ingest a task already in 'approved' or any terminal status as fresh work;
//  2. after identity validation, the normalized id is what every later step uses;
//  3. a failed terminal-report retry must be recorded per task and must not stop the rest of
//     the poll; permanent vs transient failures are distinguished so nothing is retried forever.

func TestPollRejectsApprovedAndTerminalStartStatuses(t *testing.T) {
	ctx := context.Background()
	r, st, _, _ := secRunner(t, Policy{}, &syntheticExecutor{})
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	// 'approved' is Central's own decision; accepting it would let a poll skip local approval.
	for _, status := range []string{StatusApproved, StatusSucceeded, StatusFailed, StatusRejected,
		StatusExpired, StatusCancelled, StatusManualCheck, StatusManualRecovery, StatusExecuting} {
		task := polledTask("11111111-1111-4111-8111-111111111111", ActionRefreshStatus, now.Add(time.Hour))
		task.Status = status
		if err := r.PollOnce(ctx, []Task{task}); !errors.Is(err, ErrInvalidTaskStatus) {
			t.Fatalf("status %q = %v, want ErrInvalidTaskStatus", status, err)
		}
		if len(st.all()) != 0 {
			t.Fatalf("status %q was stored", status)
		}
	}
	// The queued statuses remain acceptable.
	for i, status := range []string{"", "pending_delivery", StatusDelivered, StatusPendingApproval} {
		task := polledTask(string("2222222"+string(rune('0'+i)))+"-2222-4222-8222-222222222222", ActionRefreshStatus, now.Add(time.Hour))
		task.Status = status
		if err := r.PollOnce(ctx, []Task{task}); err != nil {
			t.Fatalf("status %q refused: %v", status, err)
		}
	}
}

// upperStore records exactly which installation id reached the store, to prove the runner
// persisted the normalized id rather than the raw request field.
type upperStore struct {
	*memStore
	seen []string
}

func (u *upperStore) UpsertPolledTask(ctx context.Context, t Task, now time.Time) (Task, bool, error) {
	u.seen = append(u.seen, t.InstallationID)
	return u.memStore.UpsertPolledTask(ctx, t, now)
}

func TestPollUsesNormalizedInstallationIDEverywhere(t *testing.T) {
	ctx := context.Background()
	ex := &syntheticExecutor{}
	base := newMemStore()
	st := &upperStore{memStore: base}
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, ex, &countingReporter{})
	r.Now = func() time.Time { return now }

	task := polledTask("33333333-3333-4333-8333-333333333333", ActionRefreshStatus, now.Add(time.Hour))
	// A differently-cased, padded id is the same id once normalized; the runner must accept it
	// and persist the canonical value it validated against.
	task.InstallationID = "  AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA "
	if err := r.PollOnce(ctx, []Task{task}); err != nil {
		t.Fatalf("normalized id refused: %v", err)
	}
	if len(st.seen) != 1 || st.seen[0] != "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" {
		t.Fatalf("stored installation id = %v, want the normalized runner id", st.seen)
	}
	if stored, _ := base.GetTask(ctx, task.TaskID); stored.InstallationID != "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" {
		t.Fatalf("stored task installation = %q", stored.InstallationID)
	}
}

// selectingReporter fails only for the task ids in failFor.
type selectingReporter struct {
	failFor map[string]error
	calls   map[string]int
}

func (s *selectingReporter) Report(_ context.Context, t Task) error {
	if s.calls == nil {
		s.calls = map[string]int{}
	}
	s.calls[t.TaskID]++
	if err, ok := s.failFor[t.TaskID]; ok {
		return err
	}
	return nil
}

func TestReportRetryFailureDoesNotStopPollAndIsBounded(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := newMemStore()
	brokenID := "44444444-4444-4444-8444-444444444444"
	okID := "55555555-5555-4555-8555-555555555555"
	rep := &selectingReporter{failFor: map[string]error{brokenID: errors.New("central 500")}}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &syntheticExecutor{}, rep)
	r.Now = func() time.Time { return now }

	// Two terminal-but-unreported tasks; one reporter always fails.
	for _, id := range []string{brokenID, okID} {
		task := polledTask(id, ActionRefreshStatus, now.Add(time.Hour))
		if _, _, err := st.UpsertPolledTask(ctx, task, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.TransitionTask(ctx, id, task.Status, StatusSucceeded, nil, now); err != nil {
			t.Fatal(err)
		}
	}

	// The retry round must not abort the poll, and must still report the healthy task.
	if err := r.PollOnce(ctx, nil); err != nil {
		t.Fatalf("poll aborted by a failed report: %v", err)
	}
	if rep.calls[okID] != 1 {
		t.Fatalf("healthy task reported %d times, want 1", rep.calls[okID])
	}
	// The broken task's failure is recorded on the row, with a bounded attempt count.
	broken, _ := st.GetTask(ctx, brokenID)
	if broken.ReportError == "" || broken.ReportAttempts != 1 {
		t.Fatalf("failed report not recorded: %+v", broken)
	}
	// Subsequent polls retry it, but only up to the bounded limit.
	for i := 0; i < 10; i++ {
		if err := r.PollOnce(ctx, nil); err != nil {
			t.Fatalf("poll aborted on retry %d: %v", i, err)
		}
	}
	broken, _ = st.GetTask(ctx, brokenID)
	if broken.ReportAttempts > MaxReportAttempts {
		t.Fatalf("attempts = %d, exceeds MaxReportAttempts %d", broken.ReportAttempts, MaxReportAttempts)
	}
	if rep.calls[brokenID] > MaxReportAttempts {
		t.Fatalf("reporter called %d times, exceeds bound", rep.calls[brokenID])
	}
}

func TestPermanentReportErrorStopsRetryingImmediately(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	st := newMemStore()
	id := "66666666-6666-4666-8666-666666666666"
	rep := &selectingReporter{failFor: map[string]error{id: &PermanentReportError{Reason: "task rejected by central schema"}}}
	r := NewTaskRunner("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", st, func() Policy { return Policy{} }, &syntheticExecutor{}, rep)
	r.Now = func() time.Time { return now }

	task := polledTask(id, ActionRefreshStatus, now.Add(time.Hour))
	if _, _, err := st.UpsertPolledTask(ctx, task, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.TransitionTask(ctx, id, task.Status, StatusSucceeded, nil, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := r.PollOnce(ctx, nil); err != nil {
			t.Fatalf("poll %d: %v", i, err)
		}
	}
	if rep.calls[id] != 1 {
		t.Fatalf("permanent error retried %d times, want 1", rep.calls[id])
	}
	stored, _ := st.GetTask(ctx, id)
	if !strings.Contains(stored.ReportError, "task rejected by central schema") {
		t.Fatalf("permanent failure not recorded: %+v", stored)
	}
	_ = time.Now
}
