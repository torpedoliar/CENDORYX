package licenseserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/testpg"
)

// TestPGStoreRemoteTaskAuthorizationAndReplay proves on real PostgreSQL that the queue is
// installation-scoped in SQL, that a foreign installation cannot cancel/report another's task,
// and that a terminal task survives replay.
func TestPGStoreRemoteTaskAuthorizationAndReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	_, pool := testpg.CentralDB(t, ctx, true)
	st := NewPGStore(pool)
	now := time.Now().UTC().Truncate(time.Second)
	custA, instA, _, _ := newPGSyntheticInstallation(t, st, now)
	_, instB, _, _ := newPGSyntheticInstallation(t, st, now)

	task, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instA,
		CustomerID:     custA.ID,
		// backup_local exercises the approval path without needing a license issuer; license
		// issuance on sync_license approval is covered by TestPGSyncLicenseApprovalIssuesOnce.
		ActionType:       TaskActionBackupLocal,
		Params:           []byte(`{}`),
		RequiresApproval: true,
		ProposedByLabel:  "ops@vendor.example",
		ExpiresAt:        now.Add(30 * time.Minute),
	}, map[string]any{"customer_id": custA.ID}, now)
	if err != nil {
		t.Fatalf("CreateRemoteTask: %v", err)
	}
	if task.Status != TaskStatusPendingDelivery || task.CustomerID != custA.ID {
		t.Fatalf("created task = %+v", task)
	}

	// Isolation: the other installation sees nothing and cannot cancel.
	if list, err := st.ListRemoteTasks(ctx, instB, now); err != nil || len(list) != 0 {
		t.Fatalf("foreign list = %d, %v, want 0", len(list), err)
	}
	if _, err := st.CancelRemoteTask(ctx, instB, task.ID, "actor", "actor@example", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign cancel = %v, want ErrNotFound", err)
	}
	if polled, err := st.PollRemoteTasks(ctx, instB, now); err != nil || len(polled) != 0 {
		t.Fatalf("foreign poll = %d, %v, want 0", len(polled), err)
	}

	// Owner poll delivers the task once and reports it as delivered.
	polled, err := st.PollRemoteTasks(ctx, instA, now)
	if err != nil || len(polled) != 1 || polled[0].Status != TaskStatusDelivered {
		t.Fatalf("owner poll = %+v, %v", polled, err)
	}

	// Foreign report cannot read or mutate it.
	foreign := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instB, TaskID: task.ID, Status: TaskStatusApproved,
	}}
	if _, _, err := st.ReportRemoteTask(ctx, foreign, now, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign report = %v, want ErrNotFound", err)
	}

	// Owner walks the state machine to succeeded.
	for _, status := range []string{TaskStatusPendingCustomerApprove, TaskStatusApproved, TaskStatusExecuting, TaskStatusSucceeded} {
		rep := TaskReportRequest{TaskReportPayload: TaskReportPayload{
			InstanceID: instA, TaskID: task.ID, Status: status, Summary: "step " + status,
		}}
		updated, _, err := st.ReportRemoteTask(ctx, rep, now, nil)
		if err != nil {
			t.Fatalf("report %s: %v", status, err)
		}
		if updated.Status != status {
			t.Fatalf("status after %s = %s", status, updated.Status)
		}
	}

	// Idempotent replay of the same terminal status returns the stored row unchanged.
	done := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instA, TaskID: task.ID, Status: TaskStatusSucceeded, Summary: "step succeeded",
	}}
	replayed, _, err := st.ReportRemoteTask(ctx, done, now, nil)
	if err != nil || replayed.Status != TaskStatusSucceeded {
		t.Fatalf("identical replay = %+v, %v", replayed, err)
	}
	// A different status on a terminal task is refused.
	rewind := TaskReportRequest{TaskReportPayload: TaskReportPayload{
		InstanceID: instA, TaskID: task.ID, Status: TaskStatusExecuting,
	}}
	if _, _, err := st.ReportRemoteTask(ctx, rewind, now, nil); !errors.Is(err, ErrTaskTerminal) {
		t.Fatalf("rewind = %v, want ErrTaskTerminal", err)
	}
	stored, err := st.ListRemoteTasks(ctx, instA, now)
	if err != nil || len(stored) != 1 || stored[0].Status != TaskStatusSucceeded {
		t.Fatalf("stored task after replays = %+v, %v", stored, err)
	}

	// Expiry: a proposal past its deadline becomes expired and is not delivered.
	expiring, err := st.CreateRemoteTask(ctx, RemoteTask{
		InstallationID: instA, CustomerID: custA.ID, ActionType: TaskActionRefreshStatus,
		Params: []byte(`{}`), ExpiresAt: now.Add(time.Minute), ProposedByLabel: "ops",
	}, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Minute)
	if polled, err := st.PollRemoteTasks(ctx, instA, later); err != nil || len(polled) != 0 {
		t.Fatalf("expired poll = %d, %v, want 0", len(polled), err)
	}
	stored, _ = st.ListRemoteTasks(ctx, instA, later)
	var sawExpired bool
	for _, task := range stored {
		if task.ID == expiring.ID && task.Status == TaskStatusExpired {
			sawExpired = true
		}
	}
	if !sawExpired {
		t.Fatal("past-deadline task was not marked expired")
	}

	// Audit rows exist for the operator-facing events.
	audit, err := st.ListAudit(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range audit {
		seen[e.Action] = true
	}
	for _, want := range []string{"task.propose", "task.customer_approved", "task.succeeded", "task.expired"} {
		if !seen[want] {
			t.Fatalf("audit action %q missing", want)
		}
	}
}
